package conveyor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/kandev/kandev/internal/auth/authn"
	"github.com/kandev/kandev/internal/auth/httpmw"
	taskmodels "github.com/kandev/kandev/internal/task/models"
	taskservice "github.com/kandev/kandev/internal/task/service"
)

// PipelineStage represents a deterministic step in the delivery conveyor.
type PipelineStage string

const (
	PipePrep     PipelineStage = "prep"
	PipeDev      PipelineStage = "dev"
	PipeCI       PipelineStage = "ci"
	PipeAudit    PipelineStage = "audit"
	PipeDocs     PipelineStage = "docs"
	PipeTestnet  PipelineStage = "testnet"
	PipeApproval PipelineStage = "approval"
	PipeProd     PipelineStage = "prod"
	PipeRetro    PipelineStage = "retro"
	PipeDone     PipelineStage = "done"
)

// GateStatus tracks whether a pipeline stage is open, running automation, or blocked on Master approval.
type GateStatus string

const (
	GateOpen            GateStatus = "open"
	GateRunning         GateStatus = "running"
	GateWaitingApproval GateStatus = "waiting_approval"
	GateRejected        GateStatus = "rejected"
)

// PipelineHistoryEntry records a transition, approval, rejection, or automation trigger.
type PipelineHistoryEntry struct {
	Timestamp string `json:"timestamp"`
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	FromStage string `json:"from_stage,omitempty"`
	ToStage   string `json:"to_stage,omitempty"`
	Note      string `json:"note,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
}

// PipelinePR links a release or fix Pull Request to a component pipeline.
type PipelinePR struct {
	URL       string `json:"url"`
	Repo      string `json:"repo,omitempty"`
	Title     string `json:"title,omitempty"`
	Kind      string `json:"kind"` // "release" | "fix"
	CreatedAt string `json:"created_at"`
}

// Pipeline is the stateful delivery machine for a component (or its active release).
type Pipeline struct {
	ID                 string                 `db:"id" json:"id"`
	ComponentBlagoID   string                 `db:"component_blago_id" json:"component_blago_id"`
	ReleaseID          string                 `db:"release_id" json:"release_id"`
	Name               string                 `db:"name" json:"name"`
	Stage              PipelineStage          `db:"stage" json:"stage"`
	GateStatus         GateStatus             `db:"gate_status" json:"gate_status"`
	PrepPRD            string                 `db:"prep_prd" json:"prep_prd"`
	PrepArch           string                 `db:"prep_arch" json:"prep_arch"`
	PrepUX             string                 `db:"prep_ux" json:"prep_ux"`
	PrepEpics          string                 `db:"prep_epics" json:"prep_epics"`
	DocsRequired       bool                   `db:"docs_required" json:"docs_required"`
	BlackboxRequired   bool                   `db:"blackbox_required" json:"blackbox_required"`
	TestnetRequired    bool                   `db:"testnet_required" json:"testnet_required"`
	ApprovalRequired   bool                   `db:"approval_required" json:"approval_required"`
	AuditRound         int                    `db:"audit_round" json:"audit_round"`
	PendingTargetStage string                 `db:"pending_target_stage" json:"pending_target_stage"`
	PendingSummary     string                 `db:"pending_summary" json:"pending_summary"`
	ActiveTaskID       string                 `db:"active_task_id" json:"active_task_id"`
	StageTasksJSON     string                 `db:"stage_tasks_json" json:"-"`
	StageTasks         map[string]string      `db:"-" json:"stage_tasks"`
	PRsJSON            string                 `db:"prs_json" json:"-"`
	PRs                []PipelinePR           `db:"-" json:"prs"`
	HistoryJSON        string                 `db:"history_json" json:"-"`
	History            []PipelineHistoryEntry `db:"-" json:"history"`
	CreatedAt          string                 `db:"created_at" json:"created_at"`
	UpdatedAt          string                 `db:"updated_at" json:"updated_at"`

	// Enriched fields for dashboard view
	ComponentTitle string `db:"-" json:"component_title,omitempty"`
	ProjectTitle   string `db:"-" json:"project_title,omitempty"`
	ProjectBlagoID string `db:"-" json:"project_blago_id,omitempty"`
}

func decodeHistory(raw string) []PipelineHistoryEntry {
	if strings.TrimSpace(raw) == "" {
		return []PipelineHistoryEntry{}
	}
	var out []PipelineHistoryEntry
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []PipelineHistoryEntry{}
	}
	return out
}

func encodeHistory(entries []PipelineHistoryEntry) string {
	if entries == nil {
		entries = []PipelineHistoryEntry{}
	}
	if len(entries) > 60 {
		entries = entries[len(entries)-60:]
	}
	b, err := json.Marshal(entries)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodePRs(raw string) []PipelinePR {
	if strings.TrimSpace(raw) == "" {
		return []PipelinePR{}
	}
	var out []PipelinePR
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []PipelinePR{}
	}
	return out
}

func encodePRs(items []PipelinePR) string {
	if items == nil {
		items = []PipelinePR{}
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeStageTasks(raw string) map[string]string {
	out := make(map[string]string)
	if strings.TrimSpace(raw) == "" {
		return out
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed == nil {
		return out
	}
	for k, v := range parsed {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func encodeStageTasks(m map[string]string) string {
	if len(m) == 0 {
		return "{}"
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func stageHasDedicatedAgent(stage PipelineStage) bool {
	switch stage {
	case PipeCI, PipeAudit, PipeDocs, PipeTestnet, PipeProd:
		return true
	default:
		return false
	}
}

func (s *Store) hydratePipeline(p *Pipeline) {
	p.History = decodeHistory(p.HistoryJSON)
	p.PRs = decodePRs(p.PRsJSON)
	p.StageTasks = decodeStageTasks(p.StageTasksJSON)
	// Backfill stage_tasks from history (newest entry wins) for pipelines created before stage_tasks_json existed.
	for i := len(p.History) - 1; i >= 0; i-- {
		h := p.History[i]
		if h.ToStage != "" && strings.TrimSpace(h.TaskID) != "" {
			if _, ok := p.StageTasks[h.ToStage]; !ok {
				p.StageTasks[h.ToStage] = strings.TrimSpace(h.TaskID)
			}
		}
	}
	// Keep active_task_id aligned with the current stage so returning to dev/prep never shows a stale stage agent.
	if !stageHasDedicatedAgent(p.Stage) {
		p.ActiveTaskID = p.StageTasks[string(p.Stage)]
	} else if p.ActiveTaskID == "" {
		p.ActiveTaskID = p.StageTasks[string(p.Stage)]
	}
}

// GetOrCreateComponentPipeline returns the active pipeline for a component, creating one in `prep` if absent.
func (s *Store) GetOrCreateComponentPipeline(ctx context.Context, comp *Component) (*Pipeline, error) {
	var p Pipeline
	err := s.reader.GetContext(ctx, &p, s.reader.Rebind(`
		SELECT id, component_blago_id, release_id, name, stage, gate_status,
		       prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, testnet_required, approval_required, audit_round,
		       pending_target_stage, pending_summary, active_task_id, stage_tasks_json, prs_json, history_json,
		       created_at, updated_at
		FROM conveyor_pipelines
		WHERE component_blago_id = ?
		ORDER BY CASE WHEN stage = 'done' THEN 1 ELSE 0 END, updated_at DESC
		LIMIT 1
	`), comp.BlagoID)
	if err == nil {
		s.hydratePipeline(&p)
		return &p, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	hist := []PipelineHistoryEntry{{
		Timestamp: now,
		Actor:     "system",
		Action:    "created",
		ToStage:   string(PipePrep),
		Note:      "Конвейер компонента инициализирован",
	}}
	created := Pipeline{
		ID:               uuid.NewString(),
		ComponentBlagoID: comp.BlagoID,
		Name:             comp.Title,
		Stage:            PipePrep,
		GateStatus:       GateOpen,
		PrepPRD:          "none",
		PrepArch:         "none",
		PrepUX:           "none",
		PrepEpics:        "none",
		DocsRequired:     true,
		BlackboxRequired: true,
		TestnetRequired:  true,
		ApprovalRequired: true,
		AuditRound:       0,
		StageTasksJSON:   "{}",
		StageTasks:       map[string]string{},
		PRsJSON:          "[]",
		PRs:              []PipelinePR{},
		HistoryJSON:      encodeHistory(hist),
		History:          hist,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	_, err = s.writer.ExecContext(ctx, s.writer.Rebind(`
		INSERT INTO conveyor_pipelines (
			id, component_blago_id, release_id, name, stage, gate_status,
			prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, testnet_required, approval_required, audit_round,
			pending_target_stage, pending_summary, active_task_id, stage_tasks_json, prs_json, history_json,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), created.ID, created.ComponentBlagoID, created.ReleaseID, created.Name, created.Stage, created.GateStatus,
		created.PrepPRD, created.PrepArch, created.PrepUX, created.PrepEpics, 1, 1, 1, 1, created.AuditRound,
		created.PendingTargetStage, created.PendingSummary, created.ActiveTaskID, created.StageTasksJSON, created.PRsJSON, created.HistoryJSON,
		created.CreatedAt, created.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// GetPipeline fetches a pipeline by ID.
func (s *Store) GetPipeline(ctx context.Context, id string) (*Pipeline, error) {
	var p Pipeline
	err := s.reader.GetContext(ctx, &p, s.reader.Rebind(`
		SELECT id, component_blago_id, release_id, name, stage, gate_status,
		       prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, testnet_required, approval_required, audit_round,
		       pending_target_stage, pending_summary, active_task_id, stage_tasks_json, prs_json, history_json,
		       created_at, updated_at
		FROM conveyor_pipelines WHERE id = ?
	`), id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.hydratePipeline(&p)
	return &p, nil
}

// SavePipeline persists all mutable fields of a Pipeline.
func (s *Store) SavePipeline(ctx context.Context, p *Pipeline) error {
	p.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	p.HistoryJSON = encodeHistory(p.History)
	p.PRsJSON = encodePRs(p.PRs)
	p.StageTasksJSON = encodeStageTasks(p.StageTasks)
	docsInt := 0
	if p.DocsRequired {
		docsInt = 1
	}
	bbInt := 0
	if p.BlackboxRequired {
		bbInt = 1
	}
	testnetInt := 0
	if p.TestnetRequired {
		testnetInt = 1
	}
	approvalInt := 0
	if p.ApprovalRequired {
		approvalInt = 1
	}
	_, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		UPDATE conveyor_pipelines
		SET release_id = ?, name = ?, stage = ?, gate_status = ?,
		    prep_prd = ?, prep_arch = ?, prep_ux = ?, prep_epics = ?,
		    docs_required = ?, blackbox_required = ?, testnet_required = ?, approval_required = ?, audit_round = ?, pending_target_stage = ?,
		    pending_summary = ?, active_task_id = ?, stage_tasks_json = ?, prs_json = ?, history_json = ?, updated_at = ?
		WHERE id = ?
	`), p.ReleaseID, p.Name, p.Stage, p.GateStatus,
		p.PrepPRD, p.PrepArch, p.PrepUX, p.PrepEpics,
		docsInt, bbInt, testnetInt, approvalInt, p.AuditRound, p.PendingTargetStage,
		p.PendingSummary, p.ActiveTaskID, p.StageTasksJSON, p.PRsJSON, p.HistoryJSON, p.UpdatedAt, p.ID)
	return err
}

// ListDashboardPipelines returns all pipelines that have left initial `prep` or have active gates/prep items.
func (s *Store) ListDashboardPipelines(ctx context.Context) ([]Pipeline, error) {
	var items []Pipeline
	err := s.reader.SelectContext(ctx, &items, `
		SELECT id, component_blago_id, release_id, name, stage, gate_status,
		       prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, testnet_required, approval_required, audit_round,
		       pending_target_stage, pending_summary, active_task_id, stage_tasks_json, prs_json, history_json,
		       created_at, updated_at
		FROM conveyor_pipelines
		WHERE stage != 'done'
		ORDER BY
			CASE WHEN gate_status = 'waiting_approval' THEN 0 ELSE 1 END,
			updated_at DESC
	`)
	if err != nil {
		return nil, err
	}
	projects, _ := s.ListProjects(ctx, true)
	compMeta := make(map[string]struct {
		compTitle string
		projID    string
		projTitle string
	})
	for _, proj := range projects {
		for _, c := range proj.Components {
			compMeta[c.BlagoID] = struct {
				compTitle string
				projID    string
				projTitle string
			}{c.Title, proj.BlagoID, proj.Title}
		}
	}
	for i := range items {
		s.hydratePipeline(&items[i])
		if m, ok := compMeta[items[i].ComponentBlagoID]; ok {
			items[i].ComponentTitle = m.compTitle
			items[i].ProjectBlagoID = m.projID
			items[i].ProjectTitle = m.projTitle
		}
	}
	if items == nil {
		items = []Pipeline{}
	}
	return items, nil
}

// NextForwardStage returns the next active stage after `from`, skipping disabled optional stages.
func NextForwardStage(from PipelineStage, docsRequired, blackboxRequired, testnetRequired, approvalRequired bool) PipelineStage {
	switch from {
	case PipeDev:
		if blackboxRequired {
			return PipeCI
		}
		return PipeAudit
	case PipeAudit:
		if docsRequired {
			return PipeDocs
		}
		return stageAfterDocs(testnetRequired, approvalRequired)
	case PipeDocs:
		return stageAfterDocs(testnetRequired, approvalRequired)
	case PipeTestnet:
		return stageBeforeProd(approvalRequired)
	}
	return fixedNextStage[from]
}

// fixedNextStage lists transitions that do not depend on the optional-stage toggles.
var fixedNextStage = map[PipelineStage]PipelineStage{
	PipePrep:     PipeDev,
	PipeCI:       PipeAudit,
	PipeApproval: PipeProd,
	PipeProd:     PipeRetro,
	PipeRetro:    PipeDone,
}

func stageAfterDocs(testnetRequired, approvalRequired bool) PipelineStage {
	if testnetRequired {
		return PipeTestnet
	}
	return stageBeforeProd(approvalRequired)
}

func stageBeforeProd(approvalRequired bool) PipelineStage {
	if approvalRequired {
		return PipeApproval
	}
	return PipeProd
}

// allowedBackwardStages lists stages a pipeline may return to. Retro and Prod may only
// restart the cycle in Dev (explicit Master decision: new release cycle).
var allowedBackwardStages = map[PipelineStage][]PipelineStage{
	PipeCI:       {PipeDev},
	PipeAudit:    {PipeDev, PipeCI},
	PipeDocs:     {PipeDev, PipeAudit},
	PipeTestnet:  {PipeDev, PipeCI, PipeAudit},
	PipeApproval: {PipeDev, PipeAudit},
	PipeProd:     {PipeDev},
	PipeRetro:    {PipeDev},
}

// ValidatePipelineTransition enforces the strict delivery order after entering `dev`.
func ValidatePipelineTransition(from, to PipelineStage, docsRequired, blackboxRequired, testnetRequired, approvalRequired bool) error {
	if from == to {
		if from == PipeAudit || from == PipeCI {
			return nil // re-run Blackbox or re-audit round is explicitly allowed
		}
		return fmt.Errorf("конвейер уже находится на этапе %q", to)
	}
	if from == PipeDone {
		return fmt.Errorf("этап «Готово» терминальный: компонент завершён и готов к приёмке в Благоросте")
	}
	if to == NextForwardStage(from, docsRequired, blackboxRequired, testnetRequired, approvalRequired) {
		return nil
	}
	for _, allowed := range allowedBackwardStages[from] {
		if to == allowed {
			return nil
		}
	}
	return fmt.Errorf("переход %q → %q запрещён регламентом конвейера", from, to)
}

// PipelineOptionsPatch updates optional checkboxes (PRD/Arch/UX/Epics statuses, docs/blackbox/testnet/approval).
type PipelineOptionsPatch struct {
	PrepPRD          *string `json:"prep_prd"`
	PrepArch         *string `json:"prep_arch"`
	PrepUX           *string `json:"prep_ux"`
	PrepEpics        *string `json:"prep_epics"`
	DocsRequired     *bool   `json:"docs_required"`
	BlackboxRequired *bool   `json:"blackbox_required"`
	TestnetRequired  *bool   `json:"testnet_required"`
	ApprovalRequired *bool   `json:"approval_required"`
}

// UpdateComponentPipelineOptions updates optional prep checkboxes and stage flags.
func (b *BlagoBridge) UpdateComponentPipelineOptions(ctx context.Context, componentID string, patch PipelineOptionsPatch) (*Pipeline, error) {
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	p, err := b.store.GetOrCreateComponentPipeline(ctx, comp)
	if err != nil {
		return nil, err
	}
	if patch.PrepPRD != nil {
		p.PrepPRD = *patch.PrepPRD
	}
	if patch.PrepArch != nil {
		p.PrepArch = *patch.PrepArch
	}
	if patch.PrepUX != nil {
		p.PrepUX = *patch.PrepUX
	}
	if patch.PrepEpics != nil {
		p.PrepEpics = *patch.PrepEpics
	}
	if patch.DocsRequired != nil {
		p.DocsRequired = *patch.DocsRequired
	}
	if patch.BlackboxRequired != nil {
		p.BlackboxRequired = *patch.BlackboxRequired
	}
	if patch.TestnetRequired != nil {
		p.TestnetRequired = *patch.TestnetRequired
	}
	if patch.ApprovalRequired != nil {
		p.ApprovalRequired = *patch.ApprovalRequired
	}
	if err := b.store.SavePipeline(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// TransitionPipelineRequest moves a component pipeline to the next strict stage and optionally runs stage automation.
type TransitionPipelineRequest struct {
	TargetStage   PipelineStage `json:"target_stage"`
	Note          string        `json:"note"`
	Actor         string        `json:"actor"`
	RunAutomation *bool         `json:"run_automation"`
	ForceNewTask  bool          `json:"force_new_task"`
}

func stageExternalID(pipelineID string, stage PipelineStage) string {
	return fmt.Sprintf("conveyor:stage:%s:%s", pipelineID, stage)
}

func (b *BlagoBridge) isStageTaskReusable(ctx context.Context, taskID string) bool {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return false
	}
	var id string
	err := b.store.reader.GetContext(ctx, &id, b.store.reader.Rebind(`
		SELECT id FROM tasks WHERE id = ? AND archived_at IS NULL LIMIT 1
	`), taskID)
	if err == nil && id != "" {
		return true
	}
	// In isolated unit tests where core `tasks` table is not provisioned, keep recorded IDs reusable when TaskSvc is nil.
	if b.runtimeDeps().TaskSvc == nil && err != nil && !errors.Is(err, sql.ErrNoRows) {
		return true
	}
	return false
}

func (b *BlagoBridge) findExistingStageTaskID(ctx context.Context, p *Pipeline, stage PipelineStage) string {
	if p == nil {
		return ""
	}
	if p.StageTasks != nil {
		if tid := strings.TrimSpace(p.StageTasks[string(stage)]); tid != "" && b.isStageTaskReusable(ctx, tid) {
			return tid
		}
	}
	if existing, err := b.findExistingTaskByExternalID(ctx, stageExternalID(p.ID, stage)); err == nil && existing != nil && existing.TaskID != "" {
		return existing.TaskID
	}
	for i := len(p.History) - 1; i >= 0; i-- {
		h := p.History[i]
		if h.ToStage == string(stage) && strings.TrimSpace(h.TaskID) != "" && b.isStageTaskReusable(ctx, h.TaskID) {
			return strings.TrimSpace(h.TaskID)
		}
	}
	return ""
}

// TransitionComponentPipeline validates and performs a pipeline stage transition, triggering stage automation.
func (b *BlagoBridge) TransitionComponentPipeline(ctx context.Context, componentID string, req TransitionPipelineRequest) (*Pipeline, error) {
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	p, err := b.store.GetOrCreateComponentPipeline(ctx, comp)
	if err != nil {
		return nil, err
	}
	if err := ValidatePipelineTransition(p.Stage, req.TargetStage, p.DocsRequired, p.BlackboxRequired, p.TestnetRequired, p.ApprovalRequired); err != nil {
		return nil, err
	}
	if (req.TargetStage == PipeCI || req.TargetStage == PipeAudit) && len(p.PRs) == 0 {
		return nil, fmt.Errorf("нельзя перейти в %q без привязанного PR: создайте релизный PR на этапе «Дев» и привяжите его через кнопку «PR» или MCP blago_attach_pr", req.TargetStage)
	}

	prevStage := p.Stage
	p.Stage = req.TargetStage
	p.PendingTargetStage = ""
	p.PendingSummary = ""
	if p.StageTasks == nil {
		p.StageTasks = make(map[string]string)
	}

	runAuto := true
	if req.RunAutomation != nil {
		runAuto = *req.RunAutomation
	}

	taskID := ""
	switch req.TargetStage {
	case PipeApproval:
		p.GateStatus = GateWaitingApproval
		p.PendingTargetStage = string(PipeProd)
		if strings.TrimSpace(req.Note) != "" {
			p.PendingSummary = strings.TrimSpace(req.Note)
		} else {
			p.PendingSummary = "Тестнет пройден. Ожидается ручное одобрение Мастера для выкладки в Продакшн."
		}
		p.ActiveTaskID = ""
	case PipeRetro:
		p.GateStatus = GateWaitingApproval
		p.PendingTargetStage = string(PipeDone)
		if strings.TrimSpace(req.Note) != "" {
			p.PendingSummary = strings.TrimSpace(req.Note)
		} else {
			p.PendingSummary = "Релиз в Продакшне. Решение Мастера: начать новый релиз в «Дев» или завершить компонент в «Готово»."
		}
		p.ActiveTaskID = ""
	case PipeDone:
		p.GateStatus = GateOpen
		p.ActiveTaskID = ""
	case PipePrep, PipeDev:
		p.GateStatus = GateOpen
		p.ActiveTaskID = p.StageTasks[string(req.TargetStage)]
	default:
		p.GateStatus = GateOpen
		taskID = b.enterAutomatedStage(ctx, comp, p, req, runAuto)
	}

	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = "master"
	}
	p.History = append(p.History, PipelineHistoryEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Actor:     actor,
		Action:    "transition",
		FromStage: string(prevStage),
		ToStage:   string(req.TargetStage),
		Note:      strings.TrimSpace(req.Note),
		TaskID:    taskID,
	})

	if err := b.store.SavePipeline(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// enterAutomatedStage reuses the recorded stage task and session when one exists, otherwise
// starts the stage agent. It returns the task ID bound to the stage ("" when none started).
func (b *BlagoBridge) enterAutomatedStage(ctx context.Context, comp *Component, p *Pipeline, req TransitionPipelineRequest, runAuto bool) string {
	stageKey := string(req.TargetStage)
	if !req.ForceNewTask {
		if existing := b.findExistingStageTaskID(ctx, p, req.TargetStage); existing != "" {
			// Reuse the existing stage task & session as-is without creating a new task or poking the agent.
			p.ActiveTaskID = existing
			p.StageTasks[stageKey] = existing
			return existing
		}
	}
	if req.TargetStage == PipeAudit {
		p.AuditRound++
	}
	p.ActiveTaskID = ""
	if !runAuto {
		return ""
	}
	tid, err := b.triggerStageAutomation(ctx, comp, p, req.TargetStage, req.ForceNewTask)
	if err != nil || tid == "" {
		return ""
	}
	p.ActiveTaskID = tid
	p.StageTasks[stageKey] = tid
	p.GateStatus = GateRunning
	return tid
}

// RequestPipelineTransition lets an Orchestrator agent request Master approval to advance the pipeline.
func (b *BlagoBridge) RequestPipelineTransition(ctx context.Context, componentID string, target PipelineStage, summary string) (*Pipeline, error) {
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	p, err := b.store.GetOrCreateComponentPipeline(ctx, comp)
	if err != nil {
		return nil, err
	}
	if err := ValidatePipelineTransition(p.Stage, target, p.DocsRequired, p.BlackboxRequired, p.TestnetRequired, p.ApprovalRequired); err != nil {
		return nil, err
	}
	p.GateStatus = GateWaitingApproval
	p.PendingTargetStage = string(target)
	p.PendingSummary = strings.TrimSpace(summary)
	p.History = append(p.History, PipelineHistoryEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Actor:     "orchestrator",
		Action:    "request_approval",
		FromStage: string(p.Stage),
		ToStage:   string(target),
		Note:      p.PendingSummary,
	})
	if err := b.store.SavePipeline(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// ApproveComponentPipeline approves a pending gate (advancing to pending_target_stage or prod) and triggers automation.
func (b *BlagoBridge) ApproveComponentPipeline(ctx context.Context, componentID, note string) (*Pipeline, error) {
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	p, err := b.store.GetOrCreateComponentPipeline(ctx, comp)
	if err != nil {
		return nil, err
	}
	target := PipelineStage(p.PendingTargetStage)
	if target == "" && p.Stage == PipeApproval {
		target = PipeProd
	}
	if target == "" {
		return nil, fmt.Errorf("нет ожидающего одобрения перехода")
	}
	auto := true
	return b.TransitionComponentPipeline(ctx, componentID, TransitionPipelineRequest{
		TargetStage:   target,
		Note:          strings.TrimSpace(note),
		Actor:         "master:approved",
		RunAutomation: &auto,
	})
}

// RejectComponentPipeline returns the pipeline to `dev` (or `audit`) with Master feedback.
func (b *BlagoBridge) RejectComponentPipeline(ctx context.Context, componentID string, returnTo PipelineStage, reason string) (*Pipeline, error) {
	if returnTo == "" {
		returnTo = PipeDev
	}
	auto := returnTo == PipeAudit || returnTo == PipeCI
	return b.TransitionComponentPipeline(ctx, componentID, TransitionPipelineRequest{
		TargetStage:   returnTo,
		Note:          "Возврат Мастером: " + strings.TrimSpace(reason),
		Actor:         "master:rejected",
		RunAutomation: &auto,
	})
}

// AttachPipelinePR links a release or fix PR URL to a component pipeline (idempotent by URL).
func (b *BlagoBridge) AttachPipelinePR(ctx context.Context, componentID string, pr PipelinePR) (*Pipeline, error) {
	pr.URL = strings.TrimSpace(pr.URL)
	if pr.URL == "" {
		return nil, fmt.Errorf("conveyor: PR url is required")
	}
	if pr.Kind != "fix" {
		pr.Kind = "release"
	}
	if pr.CreatedAt == "" {
		pr.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	p, err := b.store.GetOrCreateComponentPipeline(ctx, comp)
	if err != nil {
		return nil, err
	}
	exists := false
	for i := range p.PRs {
		if strings.EqualFold(p.PRs[i].URL, pr.URL) {
			p.PRs[i] = pr
			exists = true
			break
		}
	}
	if !exists {
		p.PRs = append(p.PRs, pr)
	}
	p.History = append(p.History, PipelineHistoryEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Actor:     "conveyor",
		Action:    "attach_pr",
		ToStage:   string(p.Stage),
		Note:      fmt.Sprintf("[%s] %s", pr.Kind, pr.URL),
	})
	if err := b.store.SavePipeline(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// triggerStageAutomation automatically starts the stage-specific BLAGODEV agent on first stage entry
// (or when explicitly forced). Subsequent entries reuse the existing stage task via findExistingStageTaskID.
//
//nolint:cyclop,funlen // One switch builds the stage-specific prompt and agent role for each pipeline stage.
func (b *BlagoBridge) triggerStageAutomation(ctx context.Context, comp *Component, p *Pipeline, stage PipelineStage, forceNew bool) (string, error) {
	deps := b.runtimeDeps()
	if deps.TaskSvc == nil {
		return "", nil
	}

	prListText := "К релизу не привязан ни один PR."
	if len(p.PRs) > 0 {
		var lines []string
		for _, pr := range p.PRs {
			lines = append(lines, fmt.Sprintf("- [%s] %s (%s)", pr.Kind, pr.URL, pr.Title))
		}
		prListText = "Привязанные PR релиза:\n" + strings.Join(lines, "\n")
	}

	var title, prompt string
	var preferredRoles []string
	switch stage {
	case PipeCI:
		title = fmt.Sprintf("[Blackbox · #%s] %s", comp.BlagoID, comp.Title)
		preferredRoles = []string{"релиз", "оркестратор"}
		prompt = fmt.Sprintf(
			"Автоматический этап конвейера: **Blackbox** для компонента **#%s %s**.\n\n%s\n\n"+
				"1. **Гейт входа:** проверь список PR через MCP `blago_get_pipeline_state`. Если привязанных PR нет — остановись и вызови `blago_request_stage_transition` с `target_stage: \"dev\"`.\n"+
				"2. **Только удалённые раннеры:** локальные тяжёлые сборки и тесты на дев-сервере НЕ запускай. Запусти и доведи до зелёного внешний workflow `blackbox.yaml` на ветке PR (`gh workflow run blackbox.yaml --ref <ветка>` или через ветку `ci/tests`), используя правила разбора из скилла `night-blackbox`.\n"+
				"3. **Что чинишь сам:** отставшие автотесты (включая тесты в `mono`), ошибки линта, тайпчека и сборки. Пушь фиксы в ветку PR (или fix-PR через `blago_attach_pr` с `kind: \"fix\"`) и перезапускай workflow.\n"+
				"4. **Когда возвращаешь в Дев:** если сломана бизнес-логика продукта, есть спорное решение или Blackbox упал 2 раза подряд на одной ошибке — остановись и вызови `blago_request_stage_transition` с `target_stage: \"dev\"` и подробным отчётом Мастеру.\n"+
				"5. Когда все проверки зелёные — вызови `blago_request_stage_transition` с `target_stage: \"audit\"`.",
			comp.BlagoID, comp.Title, prListText,
		)
	case PipeAudit:
		title = fmt.Sprintf("[Аудит #%d · #%s] %s", p.AuditRound, comp.BlagoID, comp.Title)
		preferredRoles = []string{"аудитор"}
		prompt = fmt.Sprintf(
			"Автоматический этап конвейера: **Аудит и правки (раунд %d)** для компонента **#%s %s**.\n\n%s\n\n"+
				"1. **Жёсткое правило входа:** первым шагом проверь список PR через MCP `blago_get_pipeline_state`. Если привязанных PR нет — **НЕ создавай PR сам и НЕ проводи аудит**, немедленно остановись и сообщи Мастеру вернуть конвейер на этап «Дев» для создания и привязки релизного PR.\n"+
				"2. Если PR привязаны — используй скиллы `bmad-code-review` и `bmad-review-edge-case-hunter` для проверки привязанных PR, диффов, тайпчеков и тестов.\n"+
				"3. Если вносишь правки — оформи fix-PR и зарегистрируй его через `blago_attach_pr` (`kind: \"fix\"`). Если всё чисто — вызови MCP `blago_request_stage_transition` для перехода на следующий этап.",
			p.AuditRound, comp.BlagoID, comp.Title, prListText,
		)
	case PipeDocs:
		title = fmt.Sprintf("[Документация · #%s] %s", comp.BlagoID, comp.Title)
		preferredRoles = []string{"аналитик", "prd"}
		nextAfterDocs := NextForwardStage(PipeDocs, p.DocsRequired, p.BlackboxRequired, p.TestnetRequired, p.ApprovalRequired)
		prompt = fmt.Sprintf(
			"Автоматический этап конвейера: **Документация** для компонента **#%s %s**.\n\n"+
				"1. Проконтролируй, что все изменения компонента описаны полно и понятно.\n"+
				"2. Если требуется визуальная документация со скриншотами — используй скилл `doc-shoot`; в остальных случаях обнови текстовую/архитектурную документацию.\n"+
				"3. После завершения вызови MCP `blago_request_stage_transition` с `target_stage: %q`.",
			comp.BlagoID, comp.Title, string(nextAfterDocs),
		)
	case PipeTestnet:
		title = fmt.Sprintf("[Тестнет · #%s] %s", comp.BlagoID, comp.Title)
		preferredRoles = []string{"релиз", "оркестратор"}
		nextAfterTestnet := NextForwardStage(PipeTestnet, p.DocsRequired, p.BlackboxRequired, p.TestnetRequired, p.ApprovalRequired)
		prompt = fmt.Sprintf(
			"Автоматический этап конвейера: **Выкладка в Тестнет** для компонента **#%s %s**.\n\n"+
				"1. Выполни сборку и доставку изменений компонента на тестнет.\n"+
				"2. Проверь health/смоук-тесты на тестнете.\n"+
				"3. Вызови MCP `blago_request_stage_transition` с `target_stage: %q` и отчётом Мастеру.",
			comp.BlagoID, comp.Title, string(nextAfterTestnet),
		)
	case PipeProd:
		title = fmt.Sprintf("[Продакшн · #%s] %s", comp.BlagoID, comp.Title)
		preferredRoles = []string{"релиз", "оркестратор"}
		prompt = fmt.Sprintf(
			"Автоматический этап конвейера: **Выкладка в Продакшн** (одобрено Мастером) для компонента **#%s %s**.\n\n"+
				"1. Выполни выкладку одобренного релиза в продакшн.\n"+
				"2. Проверь работоспособность и здоровье сервисов.\n"+
				"3. После подтверждения вызови MCP `blago_request_stage_transition` с `target_stage: \"retro\"` (на Ретроспективу Мастера).",
			comp.BlagoID, comp.Title,
		)
	default:
		return "", nil
	}

	cat, _ := b.ListCatalog(ctx)
	profileID := b.resolveExactRoleProfileID(ctx, preferredRoles...)
	wfID := ""
	for _, wf := range cat.Workflows {
		if strings.EqualFold(strings.TrimSpace(wf.Name), "development") {
			wfID = wf.ID
			break
		}
	}

	wsID, resolvedWF, resolvedProfile, repos := b.resolveDefaults(ctx, "", wfID, profileID, comp.RepoIDs)
	if wsID == "" {
		return "", fmt.Errorf("no workspace available")
	}
	if len(repos) == 0 {
		return "", fmt.Errorf("сначала выберите репозиторий компонента (кнопка «Репозитории» в шапке)")
	}

	meta := map[string]interface{}{
		"conveyor_pipeline_id": p.ID,
		"conveyor_stage":       string(stage),
		"blago_component_id":   comp.BlagoID,
	}
	if resolvedProfile != "" {
		meta[taskmodels.MetaKeyAgentProfileID] = resolvedProfile
	}

	extID := stageExternalID(p.ID, stage)
	if forceNew {
		extID = fmt.Sprintf("%s:%d", extID, time.Now().UTC().UnixNano())
	} else {
		extID = b.freshExternalID(ctx, extID)
	}

	authCtx := authn.WithIdentity(ctx, httpmw.SyntheticIdentity())
	created, err := deps.TaskSvc.CreateTask(authCtx, &taskservice.CreateTaskRequest{
		WorkspaceID:  wsID,
		WorkflowID:   resolvedWF,
		Title:        title,
		Description:  prompt,
		Priority:     "high",
		Repositories: repos,
		Metadata:     meta,
		StartAgent:   true,
		ExternalID:   extID,
	})
	if err != nil {
		return "", err
	}
	b.AssignTaskToUser(ctx, created.Task.ID, "")
	return created.Task.ID, nil
}
