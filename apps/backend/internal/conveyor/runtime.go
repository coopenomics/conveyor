package conveyor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/kandev/kandev/internal/auth/authn"
	"github.com/kandev/kandev/internal/auth/httpmw"
	"github.com/kandev/kandev/internal/events"
	"github.com/kandev/kandev/internal/events/bus"
	taskmodels "github.com/kandev/kandev/internal/task/models"
	taskservice "github.com/kandev/kandev/internal/task/service"
	"go.uber.org/zap"
)

// RuntimeDeps wires optional core BLAGODEV (Kandev) services into the isolated conveyor module.
type RuntimeDeps struct {
	TaskSvc  *taskservice.Service
	EventBus bus.EventBus
}

// CatalogWorkspace represents a workspace available for launching tasks.
type CatalogWorkspace struct {
	ID   string `db:"id" json:"id"`
	Name string `db:"name" json:"name"`
}

// CatalogRepository represents a repository registered in BLAGODEV.
type CatalogRepository struct {
	ID            string `db:"id" json:"id"`
	WorkspaceID   string `db:"workspace_id" json:"workspace_id"`
	Name          string `db:"name" json:"name"`
	LocalPath     string `db:"local_path" json:"local_path"`
	DefaultBranch string `db:"default_branch" json:"default_branch"`
}

// CatalogWorkflow represents a workflow available in BLAGODEV.
type CatalogWorkflow struct {
	ID          string `db:"id" json:"id"`
	WorkspaceID string `db:"workspace_id" json:"workspace_id"`
	Name        string `db:"name" json:"name"`
	Description string `db:"description" json:"description"`
}

// CatalogAgentProfile represents an enabled agent profile (e.g. PRD-аналитик, Аудитор).
type CatalogAgentProfile struct {
	ID      string `db:"id" json:"id"`
	AgentID string `db:"agent_id" json:"agent_id"`
	Name    string `db:"name" json:"name"`
	Model   string `db:"model" json:"model"`
}

// CatalogResponse bundles all BLAGODEV resources selectable from the Conveyor UI.
type CatalogResponse struct {
	Workspaces    []CatalogWorkspace    `json:"workspaces"`
	Repositories  []CatalogRepository   `json:"repositories"`
	Workflows     []CatalogWorkflow     `json:"workflows"`
	AgentProfiles []CatalogAgentProfile `json:"agent_profiles"`
}

// LinkedTaskSummary summarizes a live BLAGODEV task linked to a Blagorost issue via external_id.
type LinkedTaskSummary struct {
	TaskID     string `db:"id" json:"task_id"`
	Identifier string `db:"identifier" json:"identifier"`
	ExternalID string `db:"external_id" json:"external_id"`
	State      string `db:"state" json:"state"`
	WorkflowID string `db:"workflow_id" json:"workflow_id"`
	Title      string `db:"title" json:"title"`
	UpdatedAt  string `db:"updated_at" json:"updated_at"`
}

// LaunchIssueRequest defines parameters to move a Blagorost issue into active BLAGODEV execution (TASKS).
type LaunchIssueRequest struct {
	WorkspaceID    string   `json:"workspace_id"`
	RepositoryIDs  []string `json:"repository_ids"`
	WorkflowID     string   `json:"workflow_id"`
	AgentProfileID string   `json:"agent_profile_id"`
	ReleaseID      string   `json:"release_id"`
	StartAgent     *bool    `json:"start_agent"`
	AutoReview     *bool    `json:"auto_review"`
}

// EpicReviewWorkflowName is the canonical BLAGODEV workflow for BMAD epics with automated code review.
const EpicReviewWorkflowName = "Эпик (BMAD + Авто-ревью)"

// LaunchResult returns the created or existing BLAGODEV task info.
type LaunchResult struct {
	TaskID     string `json:"task_id"`
	Identifier string `json:"identifier"`
	ExternalID string `json:"external_id"`
	State      string `json:"state"`
	URL        string `json:"url"`
	Reused     bool   `json:"reused"`
}

// SetRuntimeDeps attaches core BLAGODEV services to BlagoBridge.
func (b *BlagoBridge) SetRuntimeDeps(deps RuntimeDeps) {
	b.mu.Lock()
	b.deps = deps
	b.mu.Unlock()
	if deps.TaskSvc != nil {
		deps.TaskSvc.SetMessageCreateHook(func(ctx context.Context, req *taskservice.CreateMessageRequest) string {
			return b.conveyorStageContextPrefix(ctx, req.TaskID, req.TaskSessionID)
		})
	}
}

func (b *BlagoBridge) runtimeDeps() RuntimeDeps {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.deps
}

// ListCatalog reads workspaces, repositories, workflows, and agent profiles directly from SQLite.
func (b *BlagoBridge) ListCatalog(ctx context.Context) (*CatalogResponse, error) {
	out := &CatalogResponse{
		Workspaces:    []CatalogWorkspace{},
		Repositories:  []CatalogRepository{},
		Workflows:     []CatalogWorkflow{},
		AgentProfiles: []CatalogAgentProfile{},
	}
	_ = b.store.reader.SelectContext(ctx, &out.Workspaces, `
		SELECT id, name FROM workspaces ORDER BY created_at ASC
	`)
	_ = b.store.reader.SelectContext(ctx, &out.Repositories, `
		SELECT id, workspace_id, name, COALESCE(local_path, '') AS local_path, COALESCE(default_branch, '') AS default_branch
		FROM repositories
		WHERE deleted_at IS NULL
		ORDER BY name ASC
	`)
	_ = b.store.reader.SelectContext(ctx, &out.Workflows, `
		SELECT id, workspace_id, name, COALESCE(description, '') AS description
		FROM workflows
		WHERE COALESCE(hidden, 0) = 0
		ORDER BY created_at ASC
	`)
	_ = b.store.reader.SelectContext(ctx, &out.AgentProfiles, `
		SELECT id, agent_id, name, COALESCE(model, '') AS model
		FROM agent_profiles
		WHERE deleted_at IS NULL AND COALESCE(enabled, 1) = 1
		ORDER BY sort_order ASC, name ASC
	`)
	return out, nil
}

// LinkedTasksByBlagoIssue returns a map[blagoIssueID]LinkedTaskSummary for all active tasks in BLAGODEV.
func (b *BlagoBridge) LinkedTasksByBlagoIssue(ctx context.Context) map[string]LinkedTaskSummary {
	res := make(map[string]LinkedTaskSummary)
	var rows []LinkedTaskSummary
	err := b.store.reader.SelectContext(ctx, &rows, `
		SELECT id, COALESCE(identifier, '') AS identifier, COALESCE(external_id, '') AS external_id,
		       COALESCE(state, '') AS state, COALESCE(workflow_id, '') AS workflow_id,
		       COALESCE(title, '') AS title, COALESCE(CAST(updated_at AS TEXT), '') AS updated_at
		FROM tasks
		WHERE external_id LIKE 'blago:%' AND archived_at IS NULL
	`)
	if err != nil {
		return res
	}
	for _, r := range rows {
		issueID := strings.TrimPrefix(r.ExternalID, "blago:")
		if issueID != "" {
			res[issueID] = r
		}
	}
	return res
}

func (b *BlagoBridge) findExistingTaskByExternalID(ctx context.Context, externalID string) (*LinkedTaskSummary, error) {
	var row LinkedTaskSummary
	err := b.store.reader.GetContext(ctx, &row, b.store.reader.Rebind(`
		SELECT id, COALESCE(identifier, '') AS identifier, COALESCE(external_id, '') AS external_id,
		       COALESCE(state, '') AS state, COALESCE(workflow_id, '') AS workflow_id,
		       COALESCE(title, '') AS title, COALESCE(CAST(updated_at AS TEXT), '') AS updated_at
		FROM tasks
		WHERE external_id = ? AND archived_at IS NULL
		LIMIT 1
	`), externalID)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// freshExternalID returns baseExtID unless an archived task already holds it, in which case
// it appends a nanosecond suffix so CreateTask does not silently return the archived task.
func (b *BlagoBridge) freshExternalID(ctx context.Context, baseExtID string) string {
	var archivedID string
	err := b.store.reader.GetContext(ctx, &archivedID, b.store.reader.Rebind(`
		SELECT id FROM tasks
		WHERE external_id = ? AND archived_at IS NOT NULL
		LIMIT 1
	`), baseExtID)
	if err == nil && archivedID != "" {
		return fmt.Sprintf("%s:%d", baseExtID, time.Now().UTC().UnixNano())
	}
	return baseExtID
}

func (b *BlagoBridge) resolveDefaults(ctx context.Context, workspaceID, workflowID, agentProfileID string, repoIDs []string) (string, string, string, []taskservice.TaskRepositoryInput) {
	cat, _ := b.ListCatalog(ctx)
	if workspaceID == "" && len(cat.Workspaces) > 0 {
		workspaceID = cat.Workspaces[0].ID
	}
	if workflowID == "" && len(cat.Workflows) > 0 {
		workflowID = cat.Workflows[0].ID
	}
	if agentProfileID == "" && len(cat.AgentProfiles) > 0 {
		// Prefer Antigravity / PRD-аналитик / Gemini profile when available
		for _, p := range cat.AgentProfiles {
			if strings.Contains(strings.ToLower(p.Model), "gemini") || strings.Contains(p.Name, "PRD") {
				agentProfileID = p.ID
				break
			}
		}
		if agentProfileID == "" {
			agentProfileID = cat.AgentProfiles[0].ID
		}
	}
	var repos []taskservice.TaskRepositoryInput
	for _, rid := range repoIDs {
		rid = strings.TrimSpace(rid)
		if rid != "" {
			repos = append(repos, taskservice.TaskRepositoryInput{RepositoryID: rid})
		}
	}
	return workspaceID, workflowID, agentProfileID, repos
}

func (b *BlagoBridge) resolveExactRoleProfileID(ctx context.Context, preferredRoles ...string) string {
	cat, _ := b.ListCatalog(ctx)
	for _, raw := range preferredRoles {
		roleLower := strings.ToLower(strings.TrimSpace(raw))
		if roleLower == "" {
			continue
		}
		for _, p := range cat.AgentProfiles {
			if strings.Contains(strings.ToLower(p.Name), roleLower) {
				return p.ID
			}
		}
	}
	return ""
}

func (b *BlagoBridge) healWorkflowStepProfile(ctx context.Context, workflowID, stepName, targetProfileID string) {
	var step struct {
		ID             string `db:"id"`
		AgentProfileID string `db:"agent_profile_id"`
	}
	stepErr := b.store.reader.GetContext(ctx, &step, b.store.reader.Rebind(`
		SELECT id, COALESCE(agent_profile_id, '') AS agent_profile_id
		FROM workflow_steps
		WHERE workflow_id = ? AND name = ?
		LIMIT 1
	`), workflowID, stepName)
	if stepErr != nil || step.ID == "" {
		return
	}
	currentID := strings.TrimSpace(step.AgentProfileID)
	needsRebind := currentID == ""
	if !needsRebind {
		var activeID string
		pErr := b.store.reader.GetContext(ctx, &activeID, b.store.reader.Rebind(`
			SELECT id FROM agent_profiles
			WHERE id = ? AND deleted_at IS NULL AND COALESCE(enabled, 1) = 1
			LIMIT 1
		`), currentID)
		if pErr != nil || activeID == "" {
			needsRebind = true
		}
	}
	if needsRebind && currentID != targetProfileID {
		_, _ = b.store.writer.ExecContext(ctx, b.store.writer.Rebind(`
			UPDATE workflow_steps SET agent_profile_id = ?, updated_at = ? WHERE id = ?
		`), targetProfileID, time.Now().UTC(), step.ID)
	}
}

// EnsureEpicReviewWorkflow creates (or reuses and self-heals) the dedicated BMAD Epic workflow
// with In Progress bound to Developer and Auto-Review bound to Auditor (when present).
//
//nolint:funlen // Workflow, step definitions, and event wiring are created in one transaction.
func (b *BlagoBridge) EnsureEpicReviewWorkflow(ctx context.Context, workspaceID string) (string, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return "", fmt.Errorf("conveyor: workspace_id is required")
	}

	devProfileID := b.resolveExactRoleProfileID(ctx, "разработчик", "dev")
	auditorProfileID := b.resolveExactRoleProfileID(ctx, "аудитор")

	var existingID string
	err := b.store.reader.GetContext(ctx, &existingID, b.store.reader.Rebind(`
		SELECT id FROM workflows
		WHERE workspace_id = ? AND name = ? AND COALESCE(hidden, 0) = 0
		ORDER BY created_at ASC
		LIMIT 1
	`), workspaceID, EpicReviewWorkflowName)
	if err == nil && existingID != "" {
		// Self-heal step bindings if unbound or if their previous profile was deleted/disabled.
		b.healWorkflowStepProfile(ctx, existingID, "In Progress", devProfileID)
		b.healWorkflowStepProfile(ctx, existingID, "Auto-Review", auditorProfileID)
		return existingID, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	now := time.Now().UTC()
	wfID := uuid.NewString()
	backlogID := uuid.NewString()
	inProgressID := uuid.NewString()
	autoReviewID := uuid.NewString()
	humanReviewID := uuid.NewString()
	doneID := uuid.NewString()

	marshalEvents := func(v any) string {
		raw, mErr := json.Marshal(v)
		if mErr != nil {
			return "{}"
		}
		return string(raw)
	}

	backlogEvents := marshalEvents(map[string]any{
		"on_turn_start": []map[string]any{{"type": "move_to_next"}},
	})
	inProgressEvents := marshalEvents(map[string]any{
		"on_enter":         []map[string]any{{"type": "auto_start_agent"}},
		"on_turn_complete": []map[string]any{{"type": "move_to_step", "config": map[string]any{"step_id": autoReviewID}}},
	})
	autoReviewEvents := marshalEvents(map[string]any{
		"on_enter":         []map[string]any{{"type": "auto_start_agent"}},
		"on_turn_complete": []map[string]any{{"type": "move_to_step", "config": map[string]any{"step_id": humanReviewID}}},
	})
	humanReviewEvents := marshalEvents(map[string]any{
		"on_turn_start": []map[string]any{{"type": "move_to_step", "config": map[string]any{"step_id": inProgressID}}},
	})
	doneEvents := marshalEvents(map[string]any{
		"on_turn_start": []map[string]any{{"type": "move_to_step", "config": map[string]any{"step_id": inProgressID}}},
	})

	reviewPrompt := "Ты — независимый ревьюер эпика BMAD.\n\n" +
		"1. Проверь git diff, архитектуру, граничные случаи и тесты (скиллы `bmad-code-review` и `bmad-review-edge-case-hunter`).\n" +
		"2. Не правь код молча — зафиксируй найденные дефекты и риски с точными путями файлов и строками.\n" +
		"3. Если всё чисто — дай краткое подтверждение готовности для Мастера.\n\n" +
		"Контекст задачи:\n{{task_prompt}}"

	tx, err := b.store.writer.BeginTxx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, tx.Rebind(`
		INSERT INTO workflows (id, workspace_id, name, description, prompt, hidden, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 0, ?, ?)
	`), wfID, workspaceID, EpicReviewWorkflowName,
		"Воркфлоу для эпиков BMAD из PRD: разработка с явным сигналом готовности → автоматическое ревью агентом-аудитором → приёмка Мастером.",
		"", now, now)
	if err != nil {
		return "", fmt.Errorf("conveyor: create epic review workflow: %w", err)
	}

	type stepSpec struct {
		id         string
		name       string
		pos        int
		color      string
		prompt     string
		events     string
		isStart    int
		showCmd    int
		profileID  string
		reqSignal  int
		completeOn int
	}
	steps := []stepSpec{
		{backlogID, "Backlog", 0, "bg-neutral-400", "", backlogEvents, 0, 0, "", 0, 0},
		{inProgressID, "In Progress", 1, "bg-blue-500", "", inProgressEvents, 1, 1, devProfileID, 1, 0},
		{autoReviewID, "Auto-Review", 2, "bg-purple-500", reviewPrompt, autoReviewEvents, 0, 1, auditorProfileID, 0, 0},
		{humanReviewID, "Human Review", 3, "bg-yellow-500", "", humanReviewEvents, 0, 1, "", 0, 0},
		{doneID, "Done", 4, "bg-green-500", "", doneEvents, 0, 0, "", 0, 1},
	}

	for _, st := range steps {
		_, err = tx.ExecContext(ctx, tx.Rebind(`
			INSERT INTO workflow_steps (
				id, workflow_id, name, position, color, prompt, events,
				allow_manual_move, is_start_step, show_in_command_panel,
				agent_profile_id, profile_session_start_policy, profile_session_end_policy,
				stage_type, auto_advance_requires_signal, cancel_triggers_turn_complete,
				complete_task_on_enter, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, 'reuse', 'park', 'custom', ?, 0, ?, ?, ?)
		`), st.id, wfID, st.name, st.pos, st.color, st.prompt, st.events,
			st.isStart, st.showCmd, st.profileID, st.reqSignal, st.completeOn, now, now)
		if err != nil {
			return "", fmt.Errorf("conveyor: create epic review step %s: %w", st.name, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}
	return wfID, nil
}

// LaunchIssue creates (or reuses) a native BLAGODEV task in TASKS for a Blagorost issue.
func (b *BlagoBridge) LaunchIssue(ctx context.Context, issueID string, req LaunchIssueRequest) (*LaunchResult, error) {
	deps := b.runtimeDeps()
	if deps.TaskSvc == nil {
		return nil, fmt.Errorf("conveyor: core task service unavailable")
	}
	issueID = strings.TrimSpace(issueID)
	if issueID == "" {
		return nil, fmt.Errorf("conveyor: issue_id is required")
	}

	var found *BlagoIssue
	for _, iss := range b.ListIssues("", "") {
		if strings.EqualFold(iss.ID, issueID) {
			cp := iss
			found = &cp
			break
		}
	}
	if found == nil {
		return nil, fmt.Errorf("%w: issue %q", ErrNotFound, issueID)
	}

	extID := "blago:" + found.ID
	if existing, err := b.findExistingTaskByExternalID(ctx, extID); err == nil && existing != nil {
		if req.ReleaseID != "" {
			_ = b.store.AttachReleaseTask(ctx, ReleaseTask{
				ReleaseID:    req.ReleaseID,
				KandevTaskID: existing.TaskID,
				BlagoIssueID: found.ID,
			})
		}
		return &LaunchResult{
			TaskID:     existing.TaskID,
			Identifier: existing.Identifier,
			ExternalID: extID,
			State:      existing.State,
			URL:        "/tasks/" + existing.TaskID,
			Reused:     true,
		}, nil
	}

	repoIDs := req.RepositoryIDs
	if len(repoIDs) == 0 && found.ComponentID != "" {
		if comp, err := b.store.GetComponent(ctx, found.ComponentID); err == nil && len(comp.RepoIDs) > 0 {
			repoIDs = comp.RepoIDs
		}
	}

	reqProfileID := req.AgentProfileID
	if strings.TrimSpace(reqProfileID) == "" {
		reqProfileID = b.resolveExactRoleProfileID(ctx, "разработчик", "dev")
	}
	wsID, wfID, profileID, repos := b.resolveDefaults(ctx, req.WorkspaceID, req.WorkflowID, reqProfileID, repoIDs)
	if wsID == "" {
		return nil, fmt.Errorf("conveyor: no workspace available in BLAGODEV")
	}
	if len(repos) == 0 {
		return nil, fmt.Errorf("сначала выберите репозиторий компонента (кнопка «Репозитории» в шапке)")
	}
	if req.AutoReview != nil && *req.AutoReview {
		epicWF, wfErr := b.EnsureEpicReviewWorkflow(ctx, wsID)
		if wfErr != nil {
			return nil, fmt.Errorf("conveyor: ensure epic review workflow: %w", wfErr)
		}
		if epicWF != "" {
			wfID = epicWF
		}
	}

	blagoUser := b.CurrentUserBlagoUsername(ctx)
	if blagoUser == "" {
		blagoUser = "ant"
	}
	desc := fmt.Sprintf(
		"Задача Благороста: **%s**\nПроект: %s (#%s) · Компонент: %s (#%s)\n\n%s\n\n---\nПравила BLAGODEV:\n- Используй MCP-сервер `blago` (`/mcp/blago`) для чтения артефактов, контекста и обновления релизов.\n- Работай прямо на поднятых дев-стендах, не поднимай дубли Docker-стеков в изолированных worktree.\n- Коммиты оформляй по канону `[%s][@%s] <type>: <действие> — <зачем>`.",
		found.ID, found.ProjectTitle, found.ProjectID, found.ComponentTitle, found.ComponentID, found.Description, found.ID, blagoUser,
	)

	startAgent := true
	if req.StartAgent != nil {
		startAgent = *req.StartAgent
	}

	meta := map[string]interface{}{
		"blago_issue_id":     found.ID,
		"blago_component_id": found.ComponentID,
		"blago_project_id":   found.ProjectID,
		"blago_user":         blagoUser,
	}
	if profileID != "" {
		meta[taskmodels.MetaKeyAgentProfileID] = profileID
	}

	authCtx := authn.WithIdentity(ctx, httpmw.SyntheticIdentity())
	created, err := deps.TaskSvc.CreateTask(authCtx, &taskservice.CreateTaskRequest{
		WorkspaceID:  wsID,
		WorkflowID:   wfID,
		Title:        fmt.Sprintf("[%s] %s", found.ID, found.Title),
		Description:  desc,
		Priority:     strings.ToLower(found.Priority),
		Repositories: repos,
		Metadata:     meta,
		StartAgent:   startAgent,
		ExternalID:   extID,
	})
	if err != nil {
		return nil, fmt.Errorf("conveyor: create BLAGODEV task: %w", err)
	}
	b.AssignTaskToUser(ctx, created.Task.ID, "")

	if req.ReleaseID != "" {
		_ = b.store.AttachReleaseTask(ctx, ReleaseTask{
			ReleaseID:    req.ReleaseID,
			KandevTaskID: created.Task.ID,
			BlagoIssueID: found.ID,
		})
	}

	return &LaunchResult{
		TaskID:     created.Task.ID,
		Identifier: created.Task.Identifier,
		ExternalID: extID,
		State:      string(created.Task.State),
		URL:        "/tasks/" + created.Task.ID,
		Reused:     false,
	}, nil
}

// LaunchComponentOrchestrator creates or opens the dedicated Component Orchestrator session in BLAGODEV.
func (b *BlagoBridge) LaunchComponentOrchestrator(ctx context.Context, componentID, workspaceID, agentProfileID, workflowID string) (*LaunchResult, error) {
	deps := b.runtimeDeps()
	if deps.TaskSvc == nil {
		return nil, fmt.Errorf("conveyor: core task service unavailable")
	}
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}

	extID := "conveyor:orchestrator:" + comp.BlagoID
	if existing, err := b.findExistingTaskByExternalID(ctx, extID); err == nil && existing != nil {
		_ = b.store.UpdateComponentCoordinator(ctx, comp.BlagoID, existing.TaskID)
		b.recordOrchestratorTask(ctx, comp, existing.TaskID)
		return &LaunchResult{
			TaskID:     existing.TaskID,
			Identifier: existing.Identifier,
			ExternalID: extID,
			State:      existing.State,
			URL:        "/tasks/" + existing.TaskID,
			Reused:     true,
		}, nil
	}

	if strings.TrimSpace(agentProfileID) == "" {
		agentProfileID = b.resolveExactRoleProfileID(ctx, "оркестратор")
	}
	wsID, wfID, profileID, repos := b.resolveDefaults(ctx, workspaceID, workflowID, agentProfileID, comp.RepoIDs)
	if wsID == "" {
		return nil, fmt.Errorf("conveyor: no workspace available in BLAGODEV")
	}
	if len(repos) == 0 {
		return nil, fmt.Errorf("сначала выберите репозиторий компонента (кнопка «Репозитории» в шапке)")
	}

	prompt := fmt.Sprintf(
		"Ты — **агент компонента #%s «%s»** (проект #%s) в системе BLAGODEV. Ты один ведёшь весь процесс компонента от начала до конца в этой единственной сессии: этапы конвейера (опциональные, настраиваются галочками) не переключают агента и не создают новых задач — при автоматическом переходе между этапами тебе придёт промпт этапа сюда же, при ручном переключении Мастером ты увидишь пометку об этапе в его следующем сообщении. Актуальный этап и включённые этапы смотри через `blago_get_pipeline_state`.\n\n"+
			"Описание компонента:\n%s\n\n"+
			"### Твои инструменты и правила:\n"+
			"1. У тебя подключён встроенный MCP-сервер `blago` (`/mcp/blago`): используй `blago_get_component`, `blago_search_artifacts`, `blago_read_artifact`, `blago_save_artifact`, `blago_query_project_chat`, `blago_list_project_meetings`.\n"+
			"2. Для управления релизами и задачами вызывай `blago_create_release`, `blago_create_issue_in_release`, `blago_advance_release_stage`, `blago_launch_issue`.\n"+
			"3. Поддерживай методологию BMAD (`bmad-create-prd`, `bmad-create-architecture`, `bmad-create-ux-design`, `bmad-create-epics-and-stories`, `doc-shoot`). Любая фаза опциональна — действуй по запросу Мастера.\n"+
			"4. **Жёсткое правило стендов и сборок:** работай прямо на поднятых дев-стендах (не поднимай дубли Docker-стеков). Тяжёлые сборки и тесты локально на дев-сервере НЕ запускай — отделяем машину разработки от раннеров.\n"+
			"5. **Стандарт веток, PR и CI:** все изменения веди в отдельной ветке (не пушь напрямую в `main`/`dev`). Пушь ветку на удалённый репозиторий, открывай PR, привязывай его через MCP `blago_attach_pr` (`kind: \"release\"`) и доводи быстрые CI-чеки на раннерах GitHub Actions (`gh pr checks` / ветка `ci/tests`) до зелёного. Если в репозитории ещё нет CI workflow — организуй его по стандарту `mono`.\n"+
			"6. Когда Мастер просит сделать релиз или фикс — создавай релиз/задачи в Благоросте и отправляй их в активный цех `TASKS` через `blago_launch_issue`. Без привязанного PR переход с этапа «Дев» дальше заблокирован. Этапы конвейера — опциональные (галочки Мастера): выключенные этапы пропускаются автоматически.",
		comp.BlagoID, comp.Title, comp.ProjectBlagoID, comp.Description,
	)

	meta := map[string]interface{}{
		"conveyor_role":      "orchestrator",
		"blago_component_id": comp.BlagoID,
		"blago_project_id":   comp.ProjectBlagoID,
	}
	if profileID != "" {
		meta[taskmodels.MetaKeyAgentProfileID] = profileID
	}

	authCtx := authn.WithIdentity(ctx, httpmw.SyntheticIdentity())
	created, err := deps.TaskSvc.CreateTask(authCtx, &taskservice.CreateTaskRequest{
		WorkspaceID:  wsID,
		WorkflowID:   wfID,
		Title:        fmt.Sprintf("#%s %s", comp.BlagoID, comp.Title),
		Description:  prompt,
		Priority:     "high",
		Repositories: repos,
		Metadata:     meta,
		StartAgent:   true,
		ExternalID:   extID,
	})
	if err != nil {
		return nil, fmt.Errorf("conveyor: create orchestrator task: %w", err)
	}
	b.AssignTaskToUser(ctx, created.Task.ID, "")

	_ = b.store.UpdateComponentCoordinator(ctx, comp.BlagoID, created.Task.ID)
	b.recordOrchestratorTask(ctx, comp, created.Task.ID)
	return &LaunchResult{
		TaskID:     created.Task.ID,
		Identifier: created.Task.Identifier,
		ExternalID: extID,
		State:      string(created.Task.State),
		URL:        "/tasks/" + created.Task.ID,
		Reused:     false,
	}, nil
}

// recordOrchestratorTask pins the single project-agent task onto the component
// pipeline so every stage transition and chat button resolves to it.
func (b *BlagoBridge) recordOrchestratorTask(ctx context.Context, comp *Component, taskID string) {
	if comp == nil || strings.TrimSpace(taskID) == "" {
		return
	}
	p, err := b.store.GetOrCreateComponentPipeline(ctx, comp)
	if err != nil {
		return
	}
	p.OrchestratorTaskID = taskID
	p.StageTasks[string(p.Stage)] = taskID
	_ = b.store.SavePipeline(ctx, p)
}

// LaunchBMADPhase starts a focused BMAD phase session (prd, arch, ux, epics, docs) for a component.
func (b *BlagoBridge) LaunchBMADPhase(ctx context.Context, componentID, phase, workspaceID, agentProfileID, workflowID string) (*LaunchResult, error) {
	deps := b.runtimeDeps()
	if deps.TaskSvc == nil {
		return nil, fmt.Errorf("conveyor: core task service unavailable")
	}
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}

	phaseTitles := map[string]struct {
		Label string
		Skill string
		Hint  string
	}{
		"prd":   {"PRD", "bmad-create-prd", "Проведи сбор продуктовых требований и сохрани результат через `blago_save_artifact` (scope=component, kind=prd)."},
		"arch":  {"Архитектура", "bmad-create-architecture", "Спроектируй техническую архитектуру на основе PRD и сохрани через `blago_save_artifact` (scope=component, kind=arch)."},
		"ux":    {"UX-дизайн", "bmad-create-ux-design", "Подготовь UX-спецификацию и сохрани через `blago_save_artifact` (scope=component, kind=ux)."},
		"epics": {"Эпики и задачи", "bmad-create-epics-and-stories", "Декомпозируй PRD и архитектуру на эпики и создай задачи в Благоросте через `blago_create_issue_in_release`."},
		"audit": {"Аудит и правки", "bmad-code-review", "Проведи аудит кода и пограничных случаев перед релизом (скиллы `bmad-code-review` и `bmad-review-edge-case-hunter`), зафиксируй дефекты и внеси правки."},
		"docs":  {"Документация", "doc-shoot", "Сними актуальные скриншоты и обнови пользовательскую документацию для компонента."},
	}
	phaseKey := strings.ToLower(strings.TrimSpace(phase))
	spec, ok := phaseTitles[phaseKey]
	if !ok {
		return nil, fmt.Errorf("conveyor: unknown BMAD phase %q", phase)
	}

	extID := fmt.Sprintf("conveyor:bmad:%s:%s", comp.BlagoID, phaseKey)
	if existing, err := b.findExistingTaskByExternalID(ctx, extID); err == nil && existing != nil {
		return &LaunchResult{
			TaskID:     existing.TaskID,
			Identifier: existing.Identifier,
			ExternalID: extID,
			State:      existing.State,
			URL:        "/tasks/" + existing.TaskID,
			Reused:     true,
		}, nil
	}

	if strings.TrimSpace(agentProfileID) == "" {
		if phaseKey == "audit" {
			agentProfileID = b.resolveExactRoleProfileID(ctx, "аудитор")
		} else {
			agentProfileID = b.resolveExactRoleProfileID(ctx, "аналитик", "prd")
		}
	}
	wsID, wfID, profileID, repos := b.resolveDefaults(ctx, workspaceID, workflowID, agentProfileID, comp.RepoIDs)
	if wsID == "" {
		return nil, fmt.Errorf("conveyor: no workspace available in BLAGODEV")
	}
	if len(repos) == 0 {
		return nil, fmt.Errorf("сначала выберите репозиторий компонента (кнопка «Репозитории» в шапке)")
	}

	desc := fmt.Sprintf(
		"Фаза BMAD: **%s** (скилл `%s`) для компонента **#%s %s** (проект #%s).\n\n%s\n\nИспользуй MCP `/mcp/blago` (`blago_get_component`, `blago_search_artifacts`, `blago_query_project_chat`) для получения актуального контекста.",
		spec.Label, spec.Skill, comp.BlagoID, comp.Title, comp.ProjectBlagoID, spec.Hint,
	)

	meta := map[string]interface{}{
		"conveyor_bmad_phase": phaseKey,
		"blago_component_id":  comp.BlagoID,
		"blago_project_id":    comp.ProjectBlagoID,
	}
	if profileID != "" {
		meta[taskmodels.MetaKeyAgentProfileID] = profileID
	}

	authCtx := authn.WithIdentity(ctx, httpmw.SyntheticIdentity())
	createExtID := b.freshExternalID(ctx, extID)
	created, err := deps.TaskSvc.CreateTask(authCtx, &taskservice.CreateTaskRequest{
		WorkspaceID:  wsID,
		WorkflowID:   wfID,
		Title:        fmt.Sprintf("[BMAD:%s #%s] %s", spec.Label, comp.BlagoID, comp.Title),
		Description:  desc,
		Priority:     "medium",
		Repositories: repos,
		Metadata:     meta,
		StartAgent:   true,
		ExternalID:   createExtID,
	})
	if err != nil {
		return nil, fmt.Errorf("conveyor: create BMAD phase task: %w", err)
	}
	b.AssignTaskToUser(ctx, created.Task.ID, "")

	return &LaunchResult{
		TaskID:     created.Task.ID,
		Identifier: created.Task.Identifier,
		ExternalID: createExtID,
		State:      string(created.Task.State),
		URL:        "/tasks/" + created.Task.ID,
		Reused:     false,
	}, nil
}

// SubscribeTaskEvents listens to BLAGODEV task.updated events and mirrors status changes
// back to Blagorost issues (`external_id = "blago:<ID>"`) via the serialized FIFO transport.
func (b *BlagoBridge) SubscribeTaskEvents(ctx context.Context) func() {
	deps := b.runtimeDeps()
	if deps.EventBus == nil {
		return func() {}
	}
	sub, err := deps.EventBus.Subscribe(events.TaskUpdated, func(evCtx context.Context, ev *bus.Event) error {
		data, ok := ev.Data.(map[string]interface{})
		if !ok {
			return nil
		}
		extID, _ := data["external_id"].(string)
		state, _ := data["state"].(string)
		if !strings.HasPrefix(extID, "blago:") || state == "" {
			return nil
		}
		issueID := strings.TrimPrefix(extID, "blago:")
		blagoStatus := mapKandevStateToBlago(state)
		if blagoStatus == "" {
			return nil
		}
		go b.syncIssueStatusToBlago(ctx, issueID, blagoStatus)
		return nil
	})
	if err != nil {
		b.logger.Warn("conveyor failed to subscribe to task.updated", zap.Error(err))
		return func() {}
	}
	return func() {
		_ = sub.Unsubscribe()
	}
}

func mapKandevStateToBlago(kandevState string) string {
	switch strings.ToUpper(strings.TrimSpace(kandevState)) {
	case "IN_PROGRESS", "SCHEDULING":
		return "IN_PROGRESS"
	case "REVIEW", "WAITING_FOR_INPUT":
		return "ON_REVIEW"
	case "COMPLETED":
		return "DONE"
	case "TODO":
		return "TODO"
	default:
		return ""
	}
}

var statusLineRe = regexp.MustCompile(`(?m)^status:\s*.*$`)

var validBlagoIssueStatuses = map[string]bool{
	"BACKLOG":     true,
	"TODO":        true,
	"IN_PROGRESS": true,
	"ON_REVIEW":   true,
	"DONE":        true,
	"CANCELLED":   true,
}

// UpdateIssueStatusInBlago updates a Blagorost issue's status in its markdown file and pushes
// the change via the current user's FIFO blago transport.
func (b *BlagoBridge) UpdateIssueStatusInBlago(ctx context.Context, issueID, newStatus string) error {
	newStatus = strings.ToUpper(strings.TrimSpace(newStatus))
	if !validBlagoIssueStatuses[newStatus] {
		return fmt.Errorf("недопустимый статус задачи: %q", newStatus)
	}
	var found *BlagoIssue
	for _, iss := range b.ListIssues("", "") {
		if strings.EqualFold(iss.ID, issueID) {
			cp := iss
			found = &cp
			break
		}
	}
	if found == nil || found.FilePath == "" {
		return fmt.Errorf("%w: issue %s", ErrNotFound, issueID)
	}
	if found.ComponentID != "" {
		if err := b.CheckComponentAccess(ctx, found.ComponentID); err != nil {
			return err
		}
	}
	if strings.EqualFold(found.Status, newStatus) {
		return nil
	}

	transport, userDir := b.TransportForContext(ctx)
	targetPath := found.FilePath
	// If user has an isolated Blago workspace, locate the matching issue file inside userDir.
	if userDir != "" && !strings.HasPrefix(targetPath, userDir) {
		if userSnap, err := ScanBlagoDir(userDir); err == nil {
			for _, uiss := range userSnap.Issues {
				if strings.EqualFold(uiss.ID, found.ID) && uiss.FilePath != "" {
					targetPath = uiss.FilePath
					break
				}
			}
		}
	}

	raw, err := os.ReadFile(targetPath)
	if err != nil {
		return fmt.Errorf("conveyor read issue file: %w", err)
	}
	text := string(raw)
	if !statusLineRe.MatchString(text) {
		return fmt.Errorf("conveyor: status field not found in %s", targetPath)
	}
	updated := statusLineRe.ReplaceAllString(text, "status: "+newStatus)
	if updated == text {
		return nil
	}
	if err := os.WriteFile(targetPath, []byte(updated), 0o644); err != nil {
		return fmt.Errorf("conveyor write blago issue status: %w", err)
	}
	if transport != nil {
		if err := transport.PushPaths(ctx, []string{found.ID}); err != nil {
			if isBlagoAuthError(err) {
				if uid := b.CurrentRequestUserID(ctx); uid != "" {
					_ = b.store.MarkUserBlagoSessionStatus(ctx, uid, "expired")
				}
			}
			return fmt.Errorf("blago push %s: %w", found.ID, err)
		}
	}
	if acc := b.CurrentUserBlagoAccount(ctx); acc != nil && acc.IsIsolated() {
		if snap, err := ScanBlagoDir(acc.BlagoDir); err == nil {
			b.mergeSnapshot(snap)
		}
	} else {
		_ = b.ScanAndSync(ctx)
	}
	return nil
}

func (b *BlagoBridge) syncIssueStatusToBlago(ctx context.Context, issueID, newStatus string) {
	if err := b.UpdateIssueStatusInBlago(ctx, issueID, newStatus); err != nil {
		b.logger.Warn("conveyor sync blago issue status failed", zap.String("issue_id", issueID), zap.Error(err))
	}
}
