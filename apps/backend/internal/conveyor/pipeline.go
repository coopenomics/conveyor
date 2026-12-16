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
	AuditRequired      bool                   `db:"-" json:"audit_required"`
	RetroRequired      bool                   `db:"-" json:"retro_required"`
	EnabledStagesJSON  string                 `db:"enabled_stages_json" json:"-"`
	EnabledStages      []string               `db:"-" json:"enabled_stages"`
	OrchestratorTaskID string                 `db:"orchestrator_task_id" json:"orchestrator_task_id"`
	StageContextDirty  bool                   `db:"stage_context_dirty" json:"stage_context_dirty"`
	StageDoneJSON      string                 `db:"stage_done_json" json:"-"`
	StageDone          map[string]bool        `db:"-" json:"stage_done"`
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

func decodeStageDone(raw string) map[string]bool {
	out := make(map[string]bool)
	if strings.TrimSpace(raw) == "" {
		return out
	}
	var parsed map[string]bool
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return out
	}
	for k, v := range parsed {
		out[strings.TrimSpace(k)] = v
	}
	return out
}

func encodeStageDone(m map[string]bool) string {
	clean := make(map[string]bool, len(m))
	for k, v := range m {
		if strings.TrimSpace(k) != "" {
			clean[strings.TrimSpace(k)] = v
		}
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// EnableableStageKeys lists every checkbox-able segment of the conveyor line:
// prep items (prd/arch/ux/epics) plus the main strict stages. `prep` and `done`
// are structural and always present; every work stage can be switched off.
var EnableableStageKeys = []string{
	"prd", "arch", "ux", "epics",
	"dev", "ci", "audit", "docs", "testnet", "approval", "prod", "retro",
}

// canonicalStageOrder is the strict left-to-right order of pipeline stages.
var canonicalStageOrder = []PipelineStage{
	PipePrep, PipeDev, PipeCI, PipeAudit, PipeDocs, PipeTestnet, PipeApproval, PipeProd, PipeRetro, PipeDone,
}

func stageIndex(stage PipelineStage) int {
	for i, s := range canonicalStageOrder {
		if s == stage {
			return i
		}
	}
	return -1
}

// stageLabelRU is the human (Master-facing) name of a stage, used in prompts and first-message notes.
func stageLabelRU(stage PipelineStage) string {
	switch stage {
	case PipePrep:
		return "Проектирование"
	case PipeDev:
		return "Дев (Производство)"
	case PipeCI:
		return "Blackbox"
	case PipeAudit:
		return "Аудит"
	case PipeDocs:
		return "Документация"
	case PipeTestnet:
		return "Тестнет"
	case PipeApproval:
		return "Одобрение Мастера"
	case PipeProd:
		return "Продакшн"
	case PipeRetro:
		return "Ретро"
	case PipeDone:
		return "Готово"
	default:
		return string(stage)
	}
}

func decodeEnabledStages(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func encodeEnabledStages(keys []string) string {
	if len(keys) == 0 {
		return "[]"
	}
	b, err := json.Marshal(keys)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// effectiveEnabledStages resolves the enabled-stage set: the explicit list when
// stored, otherwise derived from the legacy *_required booleans (audit/retro on
// by default, prep items off only when their status is "disabled").
func effectiveEnabledStages(p *Pipeline) map[string]bool {
	set := make(map[string]bool, len(EnableableStageKeys))
	if stored := decodeEnabledStages(p.EnabledStagesJSON); len(stored) > 0 {
		for _, k := range stored {
			set[strings.TrimSpace(k)] = true
		}
		return set
	}
	if len(p.EnabledStages) > 0 {
		for _, k := range p.EnabledStages {
			set[strings.TrimSpace(k)] = true
		}
		return set
	}
	for _, k := range EnableableStageKeys {
		set[k] = true
	}
	if !p.BlackboxRequired {
		set["ci"] = false
	}
	if !p.DocsRequired {
		set["docs"] = false
	}
	if !p.TestnetRequired {
		set["testnet"] = false
	}
	if !p.ApprovalRequired {
		set["approval"] = false
	}
	if p.PrepPRD == "disabled" {
		set["prd"] = false
	}
	if p.PrepArch == "disabled" {
		set["arch"] = false
	}
	if p.PrepUX == "disabled" {
		set["ux"] = false
	}
	if p.PrepEpics == "disabled" {
		set["epics"] = false
	}
	return set
}

// syncEnabledStages projects the effective enabled set back onto the exposed
// fields (EnabledStages list, legacy *_required booleans, audit/retro flags).
func (p *Pipeline) syncEnabledStages() map[string]bool {
	set := effectiveEnabledStages(p)
	ordered := make([]string, 0, len(EnableableStageKeys))
	for _, k := range EnableableStageKeys {
		if set[k] {
			ordered = append(ordered, k)
		}
	}
	if patch.StageDone != nil {
		if p.StageDone == nil {
			p.StageDone = map[string]bool{}
		}
		for k, v := range *patch.StageDone {
			p.StageDone[strings.TrimSpace(k)] = v
		}
	}
	// Prep readiness is mirrored into stage_done so every stage shows one ✓ state.
	syncPrepDone := func(status, key string) {
		if p.StageDone == nil {
			p.StageDone = map[string]bool{}
		}
		if status == "done" {
			p.StageDone[key] = true
		} else if status != "disabled" {
			p.StageDone[key] = false
		}
	}
	syncPrepDone(p.PrepPRD, "prd")
	syncPrepDone(p.PrepArch, "arch")
	syncPrepDone(p.PrepUX, "ux")
	syncPrepDone(p.PrepEpics, "epics")
	p.EnabledStages = ordered
	p.EnabledStagesJSON = encodeEnabledStages(ordered)
	p.BlackboxRequired = set["ci"]
	p.DocsRequired = set["docs"]
	p.TestnetRequired = set["testnet"]
	p.ApprovalRequired = set["approval"]
	p.AuditRequired = set["audit"]
	p.RetroRequired = set["retro"]
	return set
}

func (p *Pipeline) stageEnabled(stage PipelineStage) bool {
	switch stage {
	case PipePrep, PipeDone:
		return true
	}
	return p.syncEnabledStages()[string(stage)]
}

func (s *Store) hydratePipeline(ctx context.Context, p *Pipeline) {
	p.History = decodeHistory(p.HistoryJSON)
	p.PRs = decodePRs(p.PRsJSON)
	p.StageTasks = decodeStageTasks(p.StageTasksJSON)
	p.StageDone = decodeStageDone(p.StageDoneJSON)
	// The single project-agent session is the component coordinator: backfill
	// orchestrator_task_id from it so chats/transitions never resolve to a
	// stale per-stage task from the previous model.
	if strings.TrimSpace(p.OrchestratorTaskID) == "" && strings.TrimSpace(p.ComponentBlagoID) != "" {
		var coord string
		_ = s.reader.GetContext(ctx, &coord, s.reader.Rebind(`SELECT coordinator_id FROM conveyor_components WHERE blago_id = ? LIMIT 1`), p.ComponentBlagoID)
		if strings.TrimSpace(coord) != "" {
			p.OrchestratorTaskID = coord
		}
	}
	// Backfill stage_tasks from history (newest entry wins) for pipelines created before stage_tasks_json existed.
	for i := len(p.History) - 1; i >= 0; i-- {
		h := p.History[i]
		if h.ToStage != "" && strings.TrimSpace(h.TaskID) != "" {
			if _, ok := p.StageTasks[h.ToStage]; !ok {
				p.StageTasks[h.ToStage] = strings.TrimSpace(h.TaskID)
			}
		}
	}
	p.syncEnabledStages()
	// One agent for the whole process: the chat shown for the pipeline is always
	// the orchestrator task, whatever the current stage is.
	if strings.TrimSpace(p.OrchestratorTaskID) != "" {
		p.ActiveTaskID = p.OrchestratorTaskID
	}
}

// GetOrCreateComponentPipeline returns the active pipeline for a component, creating one in `prep` if absent.
func (s *Store) GetOrCreateComponentPipeline(ctx context.Context, comp *Component) (*Pipeline, error) {
	var p Pipeline
	err := s.reader.GetContext(ctx, &p, s.reader.Rebind(`
		SELECT id, component_blago_id, release_id, name, stage, gate_status,
		       prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, testnet_required, approval_required, audit_round,
		       pending_target_stage, pending_summary, active_task_id, stage_tasks_json, prs_json, history_json, enabled_stages_json, orchestrator_task_id, stage_context_dirty, stage_done_json,
		       created_at, updated_at
		FROM conveyor_pipelines
		WHERE component_blago_id = ?
		ORDER BY CASE WHEN stage = 'done' THEN 1 ELSE 0 END, updated_at DESC
		LIMIT 1
	`), comp.BlagoID)
	if err == nil {
		s.hydratePipeline(ctx, &p)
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
			pending_target_stage, pending_summary, active_task_id, stage_tasks_json, prs_json, history_json, enabled_stages_json, orchestrator_task_id, stage_context_dirty, stage_done_json,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), created.ID, created.ComponentBlagoID, created.ReleaseID, created.Name, created.Stage, created.GateStatus,
		created.PrepPRD, created.PrepArch, created.PrepUX, created.PrepEpics, 1, 1, 1, 1, created.AuditRound,
		created.PendingTargetStage, created.PendingSummary, created.ActiveTaskID, created.StageTasksJSON, created.PRsJSON, created.HistoryJSON, "[]", "", 0, "{}",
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
		       pending_target_stage, pending_summary, active_task_id, stage_tasks_json, prs_json, history_json, enabled_stages_json, orchestrator_task_id, stage_context_dirty, stage_done_json,
		       created_at, updated_at
		FROM conveyor_pipelines WHERE id = ?
	`), id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.hydratePipeline(ctx, &p)
	return &p, nil
}

// SavePipeline persists all mutable fields of a Pipeline.
func (s *Store) SavePipeline(ctx context.Context, p *Pipeline) error {
	p.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	p.HistoryJSON = encodeHistory(p.History)
	p.PRsJSON = encodePRs(p.PRs)
	p.StageTasksJSON = encodeStageTasks(p.StageTasks)
	if p.StageDone == nil {
		p.StageDone = map[string]bool{}
	}
	p.StageDoneJSON = encodeStageDone(p.StageDone)
	p.syncEnabledStages()
	if strings.TrimSpace(p.OrchestratorTaskID) != "" {
		p.ActiveTaskID = p.OrchestratorTaskID
	}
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
	dirtyInt := 0
	if p.StageContextDirty {
		dirtyInt = 1
	}
	_, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		UPDATE conveyor_pipelines
		SET release_id = ?, name = ?, stage = ?, gate_status = ?,
		    prep_prd = ?, prep_arch = ?, prep_ux = ?, prep_epics = ?,
		    docs_required = ?, blackbox_required = ?, testnet_required = ?, approval_required = ?, audit_round = ?, pending_target_stage = ?,
		    pending_summary = ?, active_task_id = ?, stage_tasks_json = ?, prs_json = ?, history_json = ?, enabled_stages_json = ?, orchestrator_task_id = ?, stage_context_dirty = ?, stage_done_json = ?, updated_at = ?
		WHERE id = ?
	`), p.ReleaseID, p.Name, p.Stage, p.GateStatus,
		p.PrepPRD, p.PrepArch, p.PrepUX, p.PrepEpics,
		docsInt, bbInt, testnetInt, approvalInt, p.AuditRound, p.PendingTargetStage,
		p.PendingSummary, p.ActiveTaskID, p.StageTasksJSON, p.PRsJSON, p.HistoryJSON, p.EnabledStagesJSON, p.OrchestratorTaskID, dirtyInt, p.StageDoneJSON, p.UpdatedAt, p.ID)
	return err
}

// ListDashboardPipelines returns all pipelines that have left initial `prep` or have active gates/prep items.
func (s *Store) ListDashboardPipelines(ctx context.Context) ([]Pipeline, error) {
	var items []Pipeline
	err := s.reader.SelectContext(ctx, &items, `
		SELECT id, component_blago_id, release_id, name, stage, gate_status,
		       prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, testnet_required, approval_required, audit_round,
		       pending_target_stage, pending_summary, active_task_id, stage_tasks_json, prs_json, history_json, enabled_stages_json, orchestrator_task_id, stage_context_dirty, stage_done_json,
		       created_at, updated_at
		FROM conveyor_pipelines
		WHERE stage != 'done'
		  AND EXISTS (
			SELECT 1 FROM conveyor_components c
			WHERE c.blago_id = conveyor_pipelines.component_blago_id AND c.status = 'ACTIVE'
		  )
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
		s.hydratePipeline(ctx, &items[i])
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

// nextForwardStageEnabled walks the canonical order after `from` and returns the
// first enabled stage (all stages are optional checkboxes; prep/done are structural).
func nextForwardStageEnabled(from PipelineStage, enabled map[string]bool) PipelineStage {
	idx := stageIndex(from)
	if idx < 0 {
		return PipeDone
	}
	for i := idx + 1; i < len(canonicalStageOrder); i++ {
		st := canonicalStageOrder[i]
		if st == PipeDone || enabled[string(st)] {
			return st
		}
	}
	return PipeDone
}

func enabledSetFromBools(docsRequired, blackboxRequired, testnetRequired, approvalRequired bool) map[string]bool {
	set := make(map[string]bool, len(EnableableStageKeys))
	for _, k := range EnableableStageKeys {
		set[k] = true
	}
	set["docs"] = docsRequired
	set["ci"] = blackboxRequired
	set["testnet"] = testnetRequired
	set["approval"] = approvalRequired
	return set
}

// NextForwardStage returns the next active stage after `from`, skipping disabled optional stages.
// Legacy signature kept for compatibility; audit and retro are always on here.
func NextForwardStage(from PipelineStage, docsRequired, blackboxRequired, testnetRequired, approvalRequired bool) PipelineStage {
	return nextForwardStageEnabled(from, enabledSetFromBools(docsRequired, blackboxRequired, testnetRequired, approvalRequired))
}

// NextForwardStageForPipeline is NextForwardStage over the pipeline's own enabled-stage set.
func NextForwardStageForPipeline(from PipelineStage, p *Pipeline) PipelineStage {
	if p == nil {
		return PipeDone
	}
	return nextForwardStageEnabled(from, p.syncEnabledStages())
}

func validateTransitionEnabled(from, to PipelineStage, enabled map[string]bool) error {
	if stageIndex(to) < 0 {
		return fmt.Errorf("неизвестный этап %q", to)
	}
	if from == to {
		if from == PipeAudit || from == PipeCI {
			return nil // re-run Blackbox or re-audit round is explicitly allowed
		}
		return fmt.Errorf("конвейер уже находится на этапе %q", to)
	}
	if from == PipeDone {
		return fmt.Errorf("этап «Готово» терминальный: компонент завершён и готов к приёмке в Благоросте")
	}
	if to == PipeDone && from == PipePrep {
		return nil // Master closes a conveyor that never entered production
	}
	if to != PipeDone && !enabled[string(to)] {
		return fmt.Errorf("этап «%s» выключен галочкой в настройках конвейера", stageLabelRU(to))
	}
	if to == nextForwardStageEnabled(from, enabled) {
		return nil
	}
	// Manual movement is free left/right: any earlier stage is a valid return target.
	if stageIndex(to) < stageIndex(from) {
		return nil
	}
	return fmt.Errorf("переход %q → %q запрещён регламентом конвейера", from, to)
}

// ValidatePipelineTransition enforces the strict delivery order after entering `dev`.
// Legacy signature kept for compatibility; audit and retro are always on here.
func ValidatePipelineTransition(from, to PipelineStage, docsRequired, blackboxRequired, testnetRequired, approvalRequired bool) error {
	return validateTransitionEnabled(from, to, enabledSetFromBools(docsRequired, blackboxRequired, testnetRequired, approvalRequired))
}

// PipelineOptionsPatch updates optional checkboxes (PRD/Arch/UX/Epics statuses,
// docs/blackbox/testnet/approval/audit/retro, or the whole enabled-stage list).
type PipelineOptionsPatch struct {
	PrepPRD          *string          `json:"prep_prd"`
	PrepArch         *string          `json:"prep_arch"`
	PrepUX           *string          `json:"prep_ux"`
	PrepEpics        *string          `json:"prep_epics"`
	DocsRequired     *bool            `json:"docs_required"`
	BlackboxRequired *bool            `json:"blackbox_required"`
	TestnetRequired  *bool            `json:"testnet_required"`
	ApprovalRequired *bool            `json:"approval_required"`
	AuditRequired    *bool            `json:"audit_required"`
	RetroRequired    *bool            `json:"retro_required"`
	EnabledStages    *[]string        `json:"enabled_stages"`
	StageDone        *map[string]bool `json:"stage_done"`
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
	// Unified enabled-stage set: individual *_required patches fold into the
	// current set, then an explicit enabled_stages list (the Этапы drawer) wins.
	enabled := effectiveEnabledStages(p)
	applyOpt := func(key string, v *bool) {
		if v != nil {
			enabled[key] = *v
		}
	}
	applyOpt("ci", patch.BlackboxRequired)
	applyOpt("docs", patch.DocsRequired)
	applyOpt("testnet", patch.TestnetRequired)
	applyOpt("approval", patch.ApprovalRequired)
	applyOpt("audit", patch.AuditRequired)
	applyOpt("retro", patch.RetroRequired)
	// Direct prep-status patches may also switch a prep item off/on.
	applyPrepStatus := func(status *string, key string) {
		if status != nil && *status == "disabled" {
			enabled[key] = false
		}
	}
	applyPrepStatus(patch.PrepPRD, "prd")
	applyPrepStatus(patch.PrepArch, "arch")
	applyPrepStatus(patch.PrepUX, "ux")
	applyPrepStatus(patch.PrepEpics, "epics")
	if patch.EnabledStages != nil {
		enabled = make(map[string]bool, len(EnableableStageKeys))
		for _, k := range *patch.EnabledStages {
			enabled[strings.TrimSpace(k)] = true
		}
	}
	// Prep items double as stages: disabled <-> status "disabled".
	syncPrep := func(status *string, key string) {
		if !enabled[key] && *status != "disabled" {
			*status = "disabled"
		}
		if enabled[key] && *status == "disabled" {
			*status = "none"
		}
	}
	syncPrep(&p.PrepPRD, "prd")
	syncPrep(&p.PrepArch, "arch")
	syncPrep(&p.PrepUX, "ux")
	syncPrep(&p.PrepEpics, "epics")
	ordered := make([]string, 0, len(EnableableStageKeys))
	for _, k := range EnableableStageKeys {
		if enabled[k] {
			ordered = append(ordered, k)
		}
	}
	if patch.StageDone != nil {
		if p.StageDone == nil {
			p.StageDone = map[string]bool{}
		}
		for k, v := range *patch.StageDone {
			p.StageDone[strings.TrimSpace(k)] = v
		}
	}
	// Prep readiness is mirrored into stage_done so every stage shows one ✓ state.
	syncPrepDone := func(status, key string) {
		if p.StageDone == nil {
			p.StageDone = map[string]bool{}
		}
		if status == "done" {
			p.StageDone[key] = true
		} else if status != "disabled" {
			p.StageDone[key] = false
		}
	}
	syncPrepDone(p.PrepPRD, "prd")
	syncPrepDone(p.PrepArch, "arch")
	syncPrepDone(p.PrepUX, "ux")
	syncPrepDone(p.PrepEpics, "epics")
	p.EnabledStages = ordered
	p.EnabledStagesJSON = encodeEnabledStages(ordered)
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

// isAutomaticTransition reports whether a stage move was initiated by the agent
// side (advance/approve flow) rather than by the Master's manual click.
// Automatic moves deliver the stage prompt into the single project session;
// manual Master moves send nothing — the agent learns about the new stage from
// the first-message context prefix (see conveyorStageContextPrefix).
func isAutomaticTransition(actor string, runAuto *bool) bool {
	if runAuto != nil && !*runAuto {
		return false
	}
	switch strings.TrimSpace(actor) {
	case "orchestrator", "agent", "conveyor", "master:approved":
		return true
	default:
		return false
	}
}

// TransitionComponentPipeline moves the pipeline to a new stage. It never creates
// a new task or switches agents: the whole process lives in the single project
// agent session (orchestrator task). Automatic transitions additionally deliver
// the stage prompt into that same session; manual Master transitions only change
// the stage and mark the stage context dirty for the first-message prefix.
func (b *BlagoBridge) TransitionComponentPipeline(ctx context.Context, componentID string, req TransitionPipelineRequest) (*Pipeline, error) {
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	p, err := b.store.GetOrCreateComponentPipeline(ctx, comp)
	if err != nil {
		return nil, err
	}
	if err := validateTransitionEnabled(p.Stage, req.TargetStage, p.syncEnabledStages()); err != nil {
		return nil, err
	}
	switch req.TargetStage {
	case PipeCI, PipeAudit, PipeDocs, PipeTestnet, PipeProd:
		if len(p.PRs) == 0 {
			return nil, fmt.Errorf("нельзя перейти в %q без привязанного PR: создайте релизный PR на этапе «Дев» и привяжите его через кнопку «PR» или MCP blago_attach_pr", req.TargetStage)
		}
	}

	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = "master"
	}
	automatic := isAutomaticTransition(actor, req.RunAutomation)

	prevStage := p.Stage
	// Moving forward marks every enabled stage left behind as done (explicit,
	// unmarkable ✓), mirroring the prep readiness model across the whole line.
	if p.StageDone == nil {
		p.StageDone = map[string]bool{}
	}
	if stageIndex(req.TargetStage) > stageIndex(prevStage) {
		enabledNow := p.syncEnabledStages()
		for i := stageIndex(prevStage); i < stageIndex(req.TargetStage); i++ {
			st := canonicalStageOrder[i]
			if st == PipePrep {
				for _, pk := range []string{"prd", "arch", "ux", "epics"} {
					if enabledNow[pk] {
						p.StageDone[pk] = true
					}
				}
				continue
			}
			if enabledNow[string(st)] {
				p.StageDone[string(st)] = true
			}
		}
	}
	p.Stage = req.TargetStage
	p.PendingTargetStage = ""
	p.PendingSummary = ""
	if p.StageTasks == nil {
		p.StageTasks = make(map[string]string)
	}
	if req.TargetStage == PipeAudit && prevStage != PipeAudit {
		p.AuditRound++
	}

	if orchID := b.resolveOrchestratorTaskID(ctx, comp, p); orchID != "" {
		p.OrchestratorTaskID = orchID
	}
	taskID := p.OrchestratorTaskID
	p.ActiveTaskID = taskID

	switch req.TargetStage {
	case PipeApproval:
		p.GateStatus = GateWaitingApproval
		p.PendingTargetStage = string(nextForwardStageEnabled(PipeApproval, p.syncEnabledStages()))
		if strings.TrimSpace(req.Note) != "" {
			p.PendingSummary = strings.TrimSpace(req.Note)
		} else {
			p.PendingSummary = "Ожидается ручное одобрение Мастера для выкладки в Продакшн."
		}
	case PipeRetro:
		p.GateStatus = GateWaitingApproval
		p.PendingTargetStage = string(nextForwardStageEnabled(PipeRetro, p.syncEnabledStages()))
		if strings.TrimSpace(req.Note) != "" {
			p.PendingSummary = strings.TrimSpace(req.Note)
		} else {
			p.PendingSummary = "Релиз в Продакшне. Решение Мастера: начать новый релиз в «Дев» или завершить компонент в «Готово»."
		}
	default:
		p.GateStatus = GateOpen
	}

	now := time.Now().UTC().Format(time.RFC3339)
	p.History = append(p.History, PipelineHistoryEntry{
		Timestamp: now,
		Actor:     actor,
		Action:    "transition",
		FromStage: string(prevStage),
		ToStage:   string(req.TargetStage),
		Note:      strings.TrimSpace(req.Note),
		TaskID:    taskID,
	})

	// Automatic move: deliver the stage prompt into the same project session.
	// Manual move: send nothing; mark dirty so the agent's first next message
	// carries a short stage-context prefix.
	p.StageContextDirty = true
	if automatic && stageHasPrompt(req.TargetStage) {
		if err := b.deliverStagePrompt(ctx, comp, p, req.TargetStage, ""); err == nil {
			p.StageContextDirty = false
			p.History = append(p.History, PipelineHistoryEntry{
				Timestamp: time.Now().UTC().Format(time.RFC3339),
				Actor:     "conveyor",
				Action:    "stage_prompt",
				ToStage:   string(req.TargetStage),
				Note:      fmt.Sprintf("Промпт этапа «%s» отправлен агенту проекта в ту же сессию", stageLabelRU(req.TargetStage)),
				TaskID:    taskID,
			})
		}
	}

	if err := b.store.SavePipeline(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func stageHasPrompt(stage PipelineStage) bool {
	switch stage {
	case PipeCI, PipeAudit, PipeDocs, PipeTestnet, PipeProd:
		return true
	default:
		return false
	}
}

// resolveOrchestratorTaskID finds the single project-agent task for the component:
// recorded orchestrator id, component coordinator, the canonical external id,
// then legacy active/stage task ids. Returns "" when nothing reusable exists.
func (b *BlagoBridge) resolveOrchestratorTaskID(ctx context.Context, comp *Component, p *Pipeline) string {
	candidates := []string{}
	if p != nil {
		candidates = append(candidates, p.OrchestratorTaskID, p.ActiveTaskID)
	}
	if comp != nil {
		candidates = append(candidates, comp.CoordinatorID)
	}
	for _, cand := range candidates {
		if b.isStageTaskReusable(ctx, cand) {
			return strings.TrimSpace(cand)
		}
	}
	if comp != nil {
		if existing, err := b.findExistingTaskByExternalID(ctx, "conveyor:orchestrator:"+comp.BlagoID); err == nil && existing != nil && existing.TaskID != "" {
			return existing.TaskID
		}
	}
	if p != nil {
		for _, st := range []string{string(PipeDev), string(PipePrep)} {
			if tid := strings.TrimSpace(p.StageTasks[st]); tid != "" && b.isStageTaskReusable(ctx, tid) {
				return tid
			}
		}
	}
	return ""
}

// stagePromptText builds the standing instruction for an automated stage.
// The same texts are reused for automatic transitions and for the manual
// «Промпт этапа» button — both deliver into the single project session.
func stagePromptText(comp *Component, p *Pipeline, stage PipelineStage) string {
	prListText := "К релизу не привязан ни один PR."
	if p != nil && len(p.PRs) > 0 {
		var lines []string
		for _, pr := range p.PRs {
			lines = append(lines, fmt.Sprintf("- [%s] %s (%s)", pr.Kind, pr.URL, pr.Title))
		}
		prListText = "Привязанные PR релиза:\n" + strings.Join(lines, "\n")
	}
	auditRound := 0
	if p != nil {
		auditRound = p.AuditRound
	}
	switch stage {
	case PipeCI:
		return fmt.Sprintf(
			"Этап конвейера: **Blackbox** для компонента **#%s %s** (та же сессия, контекст сохранён).\n\n%s\n\n"+
				"1. **Гейт входа:** проверь список PR через MCP `blago_get_pipeline_state`. Если привязанных PR нет — остановись и вызови `blago_request_stage_transition` с `target_stage: \"dev\"`.\n"+
				"2. **Только удалённые раннеры:** локальные тяжёлые сборки и тесты на дев-сервере НЕ запускай. Запусти и доведи до зелёного внешний workflow `blackbox.yaml` на ветке PR (`gh workflow run blackbox.yaml --ref <ветка>` или через ветку `ci/tests`), используя правила разбора из скилла `night-blackbox`.\n"+
				"3. **Что чинишь сам:** отставшие автотесты (включая тесты в `mono`), ошибки линта, тайпчека и сборки. Пушь фиксы в ветку PR (или fix-PR через `blago_attach_pr` с `kind: \"fix\"`) и перезапускай workflow.\n"+
				"4. **Когда возвращаешь в Дев:** если сломана бизнес-логика продукта, есть спорное решение или Blackbox упал 2 раза подряд на одной ошибке — остановись и вызови `blago_request_stage_transition` с `target_stage: \"dev\"` и подробным отчётом Мастеру.\n"+
				"5. Когда все проверки зелёные — вызови `blago_request_stage_transition` с `target_stage: %q`.",
			comp.BlagoID, comp.Title, prListText, string(NextForwardStageForPipeline(PipeCI, p)),
		)
	case PipeAudit:
		return fmt.Sprintf(
			"Этап конвейера: **Аудит и правки (раунд %d)** для компонента **#%s %s** (та же сессия, контекст сохранён).\n\n%s\n\n"+
				"1. **Жёсткое правило входа:** первым шагом проверь список PR через MCP `blago_get_pipeline_state`. Если привязанных PR нет — **НЕ создавай PR сам и НЕ проводи аудит**, немедленно остановись и сообщи Мастеру вернуть конвейер на этап «Дев» для создания и привязки релизного PR.\n"+
				"2. Если PR привязаны — используй скиллы `bmad-code-review` и `bmad-review-edge-case-hunter` для проверки привязанных PR, диффов, тайпчеков и тестов.\n"+
				"3. Если вносишь правки — оформи fix-PR и зарегистрируй его через `blago_attach_pr` (`kind: \"fix\"`). Если всё чисто — вызови MCP `blago_request_stage_transition` для перехода на следующий этап (%q).",
			auditRound, comp.BlagoID, comp.Title, prListText, string(NextForwardStageForPipeline(PipeAudit, p)),
		)
	case PipeDocs:
		return fmt.Sprintf(
			"Этап конвейера: **Документация** для компонента **#%s %s** (та же сессия, контекст сохранён).\n\n"+
				"1. Проконтролируй, что все изменения компонента описаны полно и понятно.\n"+
				"2. Если требуется визуальная документация со скриншотами — используй скилл `doc-shoot`; в остальных случаях обнови текстовую/архитектурную документацию.\n"+
				"3. После завершения вызови MCP `blago_request_stage_transition` с `target_stage: %q`.",
			comp.BlagoID, comp.Title, string(NextForwardStageForPipeline(PipeDocs, p)),
		)
	case PipeTestnet:
		return fmt.Sprintf(
			"Этап конвейера: **Выкладка в Тестнет** для компонента **#%s %s** (та же сессия, контекст сохранён).\n\n"+
				"1. Выполни сборку и доставку изменений компонента на тестнет.\n"+
				"2. Проверь health/смоук-тесты на тестнете.\n"+
				"3. Вызови MCP `blago_request_stage_transition` с `target_stage: %q` и отчётом Мастеру.",
			comp.BlagoID, comp.Title, string(NextForwardStageForPipeline(PipeTestnet, p)),
		)
	case PipeProd:
		return fmt.Sprintf(
			"Этап конвейера: **Выкладка в Продакшн** (одобрено Мастером) для компонента **#%s %s** (та же сессия, контекст сохранён).\n\n"+
				"1. Выполни выкладку одобренного релиза в продакшн.\n"+
				"2. Проверь работоспособность и здоровье сервисов.\n"+
				"3. После подтверждения вызови MCP `blago_request_stage_transition` с `target_stage: %q` (на Ретроспективу Мастера).",
			comp.BlagoID, comp.Title, string(NextForwardStageForPipeline(PipeProd, p)),
		)
	default:
		return fmt.Sprintf(
			"Текущий этап конвейера компонента **#%s %s**: **%s**. Сессия та же, контекст сохранён; действуй по содержанию этого этапа и следующим инструкциям Мастера. Актуальное состояние — `blago_get_pipeline_state`.",
			comp.BlagoID, comp.Title, stageLabelRU(stage),
		)
	}
}

// phasePromptText builds the standing instruction for a BMAD prep phase. It is
// delivered into the single project session instead of launching a phase agent.
func phasePromptText(comp *Component, phase string) string {
	hints := map[string]struct{ Label, Skill, Hint string }{
		"prd":   {"PRD", "bmad-create-prd", "Проведи сбор продуктовых требований и сохрани результат через `blago_save_artifact` (scope=component, kind=prd)."},
		"arch":  {"Архитектура", "bmad-create-architecture", "Спроектируй техническую архитектуру на основе PRD и сохрани через `blago_save_artifact` (scope=component, kind=arch)."},
		"ux":    {"UX-дизайн", "bmad-create-ux-design", "Подготовь UX-спецификацию и сохрани через `blago_save_artifact` (scope=component, kind=ux)."},
		"epics": {"Эпики и задачи", "bmad-create-epics-and-stories", "Декомпозируй PRD и архитектуру на эпики и создай задачи в Благоросте через `blago_create_issue_in_release`."},
		"audit": {"Аудит и правки", "bmad-code-review", "Проведи аудит кода и пограничных случаев перед релизом (скиллы `bmad-code-review` и `bmad-review-edge-case-hunter`), зафиксируй дефекты и внеси правки."},
		"docs":  {"Документация", "doc-shoot", "Сними актуальные скриншоты и обнови пользовательскую документацию для компонента."},
	}
	spec, ok := hints[strings.ToLower(strings.TrimSpace(phase))]
	if !ok {
		return ""
	}
	return fmt.Sprintf(
		"Фаза конвейера: **%s** (скилл `%s`) для компонента **#%s %s** (та же сессия, контекст сохранён).\n\n%s\n\nИспользуй MCP `/mcp/blago` (`blago_get_component`, `blago_search_artifacts`, `blago_query_project_chat`) для получения актуального контекста.",
		spec.Label, spec.Skill, comp.BlagoID, comp.Title, spec.Hint,
	)
}

// deliverStagePrompt sends a stage (or BMAD phase) prompt into the single
// project-agent session. It never creates a task.
func (b *BlagoBridge) deliverStagePrompt(ctx context.Context, comp *Component, p *Pipeline, stage PipelineStage, phase string) error {
	deps := b.runtimeDeps()
	if deps.TaskSvc == nil {
		return nil
	}
	taskID := b.resolveOrchestratorTaskID(ctx, comp, p)
	if taskID == "" {
		return fmt.Errorf("агент проекта ещё не запущен: нажмите «Запустить агента» в шапке компонента")
	}
	text := ""
	if strings.TrimSpace(phase) != "" {
		text = phasePromptText(comp, phase)
	} else {
		text = stagePromptText(comp, p, stage)
	}
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("conveyor: пустой текст промпта этапа")
	}
	authCtx := authn.WithIdentity(ctx, httpmw.SyntheticIdentity())
	session, err := deps.TaskSvc.GetPrimarySession(authCtx, taskID)
	if err != nil {
		return fmt.Errorf("conveyor: primary session of project agent: %w", err)
	}
	_, err = deps.TaskSvc.CreateMessage(authCtx, &taskservice.CreateMessageRequest{
		TaskSessionID: session.ID,
		TaskID:        taskID,
		Content:       text,
		AuthorType:    "user",
		Type:          "message",
		Metadata: map[string]interface{}{
			"conveyor_stage_prompt": true,
			"conveyor_stage":        string(stage),
			"conveyor_phase":        strings.TrimSpace(phase),
		},
	})
	return err
}

// SendStagePrompt manually delivers the current stage (or BMAD phase) prompt
// into the project session — the "Промпт этапа" button in the UI. It clears the
// pending stage-context note without switching agents.
func (b *BlagoBridge) SendStagePrompt(ctx context.Context, componentID string, stage PipelineStage, phase string) (*Pipeline, error) {
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	p, err := b.store.GetOrCreateComponentPipeline(ctx, comp)
	if err != nil {
		return nil, err
	}
	target := stage
	if strings.TrimSpace(phase) == "" && target == "" {
		target = p.Stage
	}
	if err := b.deliverStagePrompt(ctx, comp, p, target, phase); err != nil {
		return nil, err
	}
	if orchID := b.resolveOrchestratorTaskID(ctx, comp, p); orchID != "" {
		p.OrchestratorTaskID = orchID
		p.ActiveTaskID = orchID
	}
	p.StageContextDirty = false
	note := fmt.Sprintf("Промпт этапа «%s» отправлен Мастером в сессию агента проекта", stageLabelRU(target))
	if strings.TrimSpace(phase) != "" {
		note = fmt.Sprintf("Промпт фазы «%s» отправлен Мастером в сессию агента проекта", phase)
	}
	p.History = append(p.History, PipelineHistoryEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Actor:     "master",
		Action:    "stage_prompt",
		ToStage:   string(p.Stage),
		Note:      note,
		TaskID:    p.OrchestratorTaskID,
	})
	if err := b.store.SavePipeline(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// conveyorStageContextPrefix is the first-message hook: after a manual Master
// stage switch the agent's session is untouched (nothing was sent), so the
// Master's first message in the new stage gets a one-line prefix naming the
// stage. The dirty flag is cleared exactly once.
func (b *BlagoBridge) conveyorStageContextPrefix(ctx context.Context, taskID, sessionID string) string {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" && strings.TrimSpace(sessionID) != "" {
		_ = b.store.reader.GetContext(ctx, &taskID, b.store.reader.Rebind(`SELECT task_id FROM task_sessions WHERE id = ? LIMIT 1`), strings.TrimSpace(sessionID))
	}
	if taskID == "" {
		return ""
	}
	var p Pipeline
	err := b.store.reader.GetContext(ctx, &p, b.store.reader.Rebind(`
		SELECT id, component_blago_id, release_id, name, stage, gate_status,
		       prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, testnet_required, approval_required, audit_round,
		       pending_target_stage, pending_summary, active_task_id, stage_tasks_json, prs_json, history_json, enabled_stages_json, orchestrator_task_id, stage_context_dirty, stage_done_json,
		       created_at, updated_at
		FROM conveyor_pipelines
		WHERE orchestrator_task_id = ? AND stage_context_dirty != 0
		ORDER BY updated_at DESC
		LIMIT 1
	`), taskID)
	if err != nil {
		return ""
	}
	b.store.hydratePipeline(ctx, &p)
	noteSuffix := ""
	for i := len(p.History) - 1; i >= 0; i-- {
		if p.History[i].Action == "transition" {
			if n := strings.TrimSpace(p.History[i].Note); n != "" {
				noteSuffix = " Заметка Мастера при переходе: " + n
			}
			break
		}
	}
	_, _ = b.store.writer.ExecContext(ctx, b.store.writer.Rebind(`UPDATE conveyor_pipelines SET stage_context_dirty = 0 WHERE id = ?`), p.ID)
	return fmt.Sprintf("[Этап конвейера: Мастер вручную установил этап «%s». Это та же сессия и тот же контекст — просто теперь действуем в рамках этого этапа; актуальное состояние доступно через blago_get_pipeline_state.%s]", stageLabelRU(p.Stage), noteSuffix)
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
	if err := validateTransitionEnabled(p.Stage, target, p.syncEnabledStages()); err != nil {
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
