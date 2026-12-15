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
	AuditRound         int                    `db:"audit_round" json:"audit_round"`
	PendingTargetStage string                 `db:"pending_target_stage" json:"pending_target_stage"`
	PendingSummary     string                 `db:"pending_summary" json:"pending_summary"`
	ActiveTaskID       string                 `db:"active_task_id" json:"active_task_id"`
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

func (s *Store) hydratePipeline(p *Pipeline) {
	p.History = decodeHistory(p.HistoryJSON)
	p.PRs = decodePRs(p.PRsJSON)
}

// GetOrCreateComponentPipeline returns the active pipeline for a component, creating one in `prep` if absent.
func (s *Store) GetOrCreateComponentPipeline(ctx context.Context, comp *Component) (*Pipeline, error) {
	var p Pipeline
	err := s.reader.GetContext(ctx, &p, s.reader.Rebind(`
		SELECT id, component_blago_id, release_id, name, stage, gate_status,
		       prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, audit_round,
		       pending_target_stage, pending_summary, active_task_id, prs_json, history_json,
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
		AuditRound:       0,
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
			prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, audit_round,
			pending_target_stage, pending_summary, active_task_id, prs_json, history_json,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), created.ID, created.ComponentBlagoID, created.ReleaseID, created.Name, created.Stage, created.GateStatus,
		created.PrepPRD, created.PrepArch, created.PrepUX, created.PrepEpics, 1, 1, created.AuditRound,
		created.PendingTargetStage, created.PendingSummary, created.ActiveTaskID, created.PRsJSON, created.HistoryJSON,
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
		       prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, audit_round,
		       pending_target_stage, pending_summary, active_task_id, prs_json, history_json,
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
	docsInt := 0
	if p.DocsRequired {
		docsInt = 1
	}
	bbInt := 0
	if p.BlackboxRequired {
		bbInt = 1
	}
	_, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		UPDATE conveyor_pipelines
		SET release_id = ?, name = ?, stage = ?, gate_status = ?,
		    prep_prd = ?, prep_arch = ?, prep_ux = ?, prep_epics = ?,
		    docs_required = ?, blackbox_required = ?, audit_round = ?, pending_target_stage = ?,
		    pending_summary = ?, active_task_id = ?, prs_json = ?, history_json = ?, updated_at = ?
		WHERE id = ?
	`), p.ReleaseID, p.Name, p.Stage, p.GateStatus,
		p.PrepPRD, p.PrepArch, p.PrepUX, p.PrepEpics,
		docsInt, bbInt, p.AuditRound, p.PendingTargetStage,
		p.PendingSummary, p.ActiveTaskID, p.PRsJSON, p.HistoryJSON, p.UpdatedAt, p.ID)
	return err
}

// ListDashboardPipelines returns all pipelines that have left initial `prep` or have active gates/prep items.
func (s *Store) ListDashboardPipelines(ctx context.Context) ([]Pipeline, error) {
	var items []Pipeline
	err := s.reader.SelectContext(ctx, &items, `
		SELECT id, component_blago_id, release_id, name, stage, gate_status,
		       prep_prd, prep_arch, prep_ux, prep_epics, docs_required, blackbox_required, audit_round,
		       pending_target_stage, pending_summary, active_task_id, prs_json, history_json,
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

// ValidatePipelineTransition enforces the strict delivery order after entering `dev`.
func ValidatePipelineTransition(from, to PipelineStage, docsRequired, blackboxRequired bool) error {
	if from == to {
		if from == PipeAudit || from == PipeCI {
			return nil // re-run Blackbox or re-audit round is explicitly allowed
		}
		return fmt.Errorf("конвейер уже находится на этапе %q", to)
	}
	switch from {
	case PipePrep:
		if to == PipeDev {
			return nil
		}
	case PipeDev:
		if to == PipeCI && blackboxRequired {
			return nil
		}
		if to == PipeAudit && !blackboxRequired {
			return nil
		}
	case PipeCI:
		if to == PipeAudit || to == PipeDev {
			return nil
		}
	case PipeAudit:
		if to == PipeDev || to == PipeCI {
			return nil
		}
		if to == PipeDocs && docsRequired {
			return nil
		}
		if to == PipeTestnet && !docsRequired {
			return nil
		}
	case PipeDocs:
		if to == PipeTestnet || to == PipeDev || to == PipeAudit {
			return nil
		}
	case PipeTestnet:
		if to == PipeApproval || to == PipeDev || to == PipeCI || to == PipeAudit {
			return nil
		}
	case PipeApproval:
		if to == PipeProd || to == PipeDev || to == PipeAudit {
			return nil
		}
	case PipeProd:
		if to == PipeRetro || to == PipeDev {
			return nil
		}
	case PipeRetro:
		if to == PipeDone || to == PipeDev {
			return nil // explicit Master decision: complete component or start new release cycle
		}
	case PipeDone:
		return fmt.Errorf("этап «Готово» терминальный: компонент завершён и готов к приёмке в Благоросте")
	}
	return fmt.Errorf("переход %q → %q запрещён регламентом конвейера", from, to)
}

// PipelineOptionsPatch updates optional checkboxes (PRD/Arch/UX/Epics statuses, docs_required, blackbox_required).
type PipelineOptionsPatch struct {
	PrepPRD          *string `json:"prep_prd"`
	PrepArch         *string `json:"prep_arch"`
	PrepUX           *string `json:"prep_ux"`
	PrepEpics        *string `json:"prep_epics"`
	DocsRequired     *bool   `json:"docs_required"`
	BlackboxRequired *bool   `json:"blackbox_required"`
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
	if err := ValidatePipelineTransition(p.Stage, req.TargetStage, p.DocsRequired, p.BlackboxRequired); err != nil {
		return nil, err
	}
	if (req.TargetStage == PipeCI || req.TargetStage == PipeAudit) && len(p.PRs) == 0 {
		return nil, fmt.Errorf("нельзя перейти в %q без привязанного PR: создайте релизный PR на этапе «Дев» и привяжите его через кнопку «PR» или MCP blago_attach_pr", req.TargetStage)
	}

	prevStage := p.Stage
	p.Stage = req.TargetStage
	p.PendingTargetStage = ""
	p.PendingSummary = ""

	if req.TargetStage == PipeAudit {
		p.AuditRound++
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
	default:
		p.GateStatus = GateOpen
		if runAuto {
			if tid, err := b.triggerStageAutomation(ctx, comp, p, req.TargetStage); err == nil && tid != "" {
				taskID = tid
				p.ActiveTaskID = tid
				p.GateStatus = GateRunning
			}
		}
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
	if err := ValidatePipelineTransition(p.Stage, target, p.DocsRequired, p.BlackboxRequired); err != nil {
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

// triggerStageAutomation automatically starts the stage-specific BLAGODEV agent on stage entry.
func (b *BlagoBridge) triggerStageAutomation(ctx context.Context, comp *Component, p *Pipeline, stage PipelineStage) (string, error) {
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

	var title, prompt, preferredRole string
	switch stage {
	case PipeCI:
		title = fmt.Sprintf("[Blackbox · #%s] %s", comp.BlagoID, comp.Title)
		preferredRole = "релиз"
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
		preferredRole = "аудитор"
		prompt = fmt.Sprintf(
			"Автоматический этап конвейера: **Аудит и правки (раунд %d)** для компонента **#%s %s**.\n\n%s\n\n"+
				"1. **Жёсткое правило входа:** первым шагом проверь список PR через MCP `blago_get_pipeline_state`. Если привязанных PR нет — **НЕ создавай PR сам и НЕ проводи аудит**, немедленно остановись и сообщи Мастеру вернуть конвейер на этап «Дев» для создания и привязки релизного PR.\n"+
				"2. Если PR привязаны — используй скиллы `bmad-code-review` и `bmad-review-edge-case-hunter` для проверки привязанных PR, диффов, тайпчеков и тестов.\n"+
				"3. Если вносишь правки — оформи fix-PR и зарегистрируй его через `blago_attach_pr` (`kind: \"fix\"`). Если всё чисто — вызови MCP `blago_request_stage_transition` для перехода на следующий этап.",
			p.AuditRound, comp.BlagoID, comp.Title, prListText,
		)
	case PipeDocs:
		title = fmt.Sprintf("[Документация · #%s] %s", comp.BlagoID, comp.Title)
		preferredRole = "prd"
		prompt = fmt.Sprintf(
			"Автоматический этап конвейера: **Документация** для компонента **#%s %s**.\n\n"+
				"1. Проконтролируй, что все изменения компонента описаны полно и понятно.\n"+
				"2. Если требуется визуальная документация со скриншотами — используй скилл `doc-shoot`; в остальных случаях обнови текстовую/архитектурную документацию.\n"+
				"3. После завершения вызови MCP `blago_request_stage_transition` с `target_stage: \"testnet\"`.",
			comp.BlagoID, comp.Title,
		)
	case PipeTestnet:
		title = fmt.Sprintf("[Тестнет · #%s] %s", comp.BlagoID, comp.Title)
		preferredRole = "релиз"
		prompt = fmt.Sprintf(
			"Автоматический этап конвейера: **Выкладка в Тестнет** для компонента **#%s %s**.\n\n"+
				"1. Выполни сборку и доставку изменений компонента на тестнет.\n"+
				"2. Проверь health/смоук-тесты на тестнете.\n"+
				"3. Вызови MCP `blago_request_stage_transition` с `target_stage: \"approval\"` и отчётом для одобрения Мастером.",
			comp.BlagoID, comp.Title,
		)
	case PipeProd:
		title = fmt.Sprintf("[Продакшн · #%s] %s", comp.BlagoID, comp.Title)
		preferredRole = "релиз"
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
	profileID := ""
	for _, prof := range cat.AgentProfiles {
		if strings.Contains(strings.ToLower(prof.Name), preferredRole) {
			profileID = prof.ID
			break
		}
	}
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
	})
	if err != nil {
		return "", err
	}
	b.AssignTaskToUser(ctx, created.Task.ID, "")
	return created.Task.ID, nil
}
