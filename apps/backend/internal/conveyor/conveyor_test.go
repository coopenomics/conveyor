package conveyor

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jmoiron/sqlx"
	"github.com/kandev/kandev/internal/auth/authn"
	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"
)

type fakeTransport struct {
	mu           sync.Mutex
	pulls        int
	createdReqs  []string
	pushedTarget [][]string
}

func (f *fakeTransport) Pull(ctx context.Context, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pulls++
	return nil
}

func (f *fakeTransport) CreateIssue(ctx context.Context, componentID, title, desc string) (string, error) {
	return "ISS-1", nil
}

func (f *fakeTransport) CreateRequirement(ctx context.Context, parentID, title, desc string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdReqs = append(f.createdReqs, parentID+":"+title)
	return "req-id-1", nil
}

func (f *fakeTransport) PushPaths(ctx context.Context, targets []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pushedTarget = append(f.pushedTarget, targets)
	return nil
}

func (f *fakeTransport) Close() {}

func newTestDB(t *testing.T) *sqlx.DB {
	t.Helper()
	db, err := sqlx.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func writeTestBlagoTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()

	projDir := filepath.Join(root, "7-blagorost")
	compDir := filepath.Join(projDir, "components", "79-conveyor")
	require.NoError(t, os.MkdirAll(filepath.Join(compDir, "requirements"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(compDir, "issues"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(projDir, "messages"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(projDir, "meetings"), 0o755))

	require.NoError(t, os.WriteFile(filepath.Join(projDir, "project.md"), []byte(`---
type: project
id: 7
title: Приложение "Благорост"
status: ACTIVE
hash: projhash7
---
Описание проекта Благорост.
`), 0o644))

	require.NoError(t, os.WriteFile(filepath.Join(compDir, "component.md"), []byte(`---
type: project
id: 79
title: Конвейер разработки v1
parent_hash: projhash7
status: PENDING
hash: comphash79
---
Описание компонента Конвейер.
`), 0o644))

	require.NoError(t, os.WriteFile(filepath.Join(compDir, "requirements", "5e-prd.md"), []byte(`---
type: story
id: 5eba9c7a-b25b-4e3c-8134-c08859ee5686
title: 'PRD: Конвейер разработки v1'
content_format: MARKDOWN
updated_at: '2026-12-15T08:00:00Z'
---
# PRD Content
`), 0o644))

	require.NoError(t, os.WriteFile(filepath.Join(compDir, "issues", "5E3-2-bridge.md"), []byte(`---
type: issue
id: 5E3-2
title: 'Эпик 2: Мост с Благоростом'
status: IN_PROGRESS
priority: MEDIUM
submaster: ant
creators:
  - ant
---
Описание эпика 2.
`), 0o644))

	// Messages/meetings must be ignored by artifact/project scanner
	require.NoError(t, os.WriteFile(filepath.Join(projDir, "messages", "chat.md"), []byte("chat log"), 0o644))

	return root
}

func TestStoreAndScanBlagoDir(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	store, err := NewStore(db, db)
	require.NoError(t, err)

	root := writeTestBlagoTree(t)
	tr := &fakeTransport{}
	bridge := NewBridge(Config{BlagoDir: root, DisableWatcher: true}, store, tr, nil)

	require.NoError(t, bridge.ScanAndSync(ctx))

	// Preserve local repo bindings across rescan
	require.NoError(t, store.UpdateComponentRepos(ctx, "79", []string{"mono", "conveyor"}))
	require.NoError(t, store.UpdateComponentCoordinator(ctx, "79", "coord-123"))
	require.NoError(t, bridge.ScanAndSync(ctx))

	comp, err := store.GetComponent(ctx, "79")
	require.NoError(t, err)
	require.Equal(t, "7", comp.ProjectBlagoID)
	require.Equal(t, []string{"mono", "conveyor"}, comp.RepoIDs)
	require.Equal(t, "coord-123", comp.CoordinatorID)

	arts, err := store.ListArtifacts(ctx, string(ScopeComponent), "79", "")
	require.NoError(t, err)
	require.Len(t, arts, 1)
	require.Equal(t, "prd", arts[0].Kind)
	require.Equal(t, PublishStatusPublished, arts[0].PublishStatus)

	issues := bridge.ListIssues("", "79")
	require.Len(t, issues, 1)
	require.Equal(t, "5E3-2", issues[0].ID)

	// Releases & tasks
	rel, err := store.CreateRelease(ctx, Release{ComponentBlagoID: "79", Name: "v1.0.0"})
	require.NoError(t, err)
	require.Equal(t, StageDev, rel.Stage)

	require.NoError(t, store.AttachReleaseTask(ctx, ReleaseTask{
		ReleaseID:    rel.ID,
		KandevTaskID: "task-uuid-1",
		BlagoIssueID: "5E3-2",
	}))
	require.NoError(t, store.UpdateReleaseStage(ctx, rel.ID, StageProd))

	releases, err := store.ListReleases(ctx, "79")
	require.NoError(t, err)
	require.Len(t, releases, 1)
	require.Equal(t, StageProd, releases[0].Stage)
	require.Len(t, releases[0].Tasks, 1)
}

func TestHTTPRoutesAndArtifactPublishModes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	db := newTestDB(t)
	store, err := NewStore(db, db)
	require.NoError(t, err)

	root := writeTestBlagoTree(t)
	tr := &fakeTransport{}
	bridge := NewBridge(Config{BlagoDir: root, DisableWatcher: true}, store, tr, nil)
	require.NoError(t, bridge.ScanAndSync(ctx))

	router := gin.New()
	RegisterRoutes(router, bridge)

	// 1. GET /api/v1/conveyor/projects
	req := httptest.NewRequest(http.MethodGet, "/api/v1/conveyor/projects", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var projResp struct {
		Projects []Project `json:"projects"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projResp))
	require.Len(t, projResp.Projects, 1)
	require.Len(t, projResp.Projects[0].Components, 1)

	// 2. POST /api/v1/conveyor/artifacts (manual draft -> pending_approval)
	draftBody, _ := json.Marshal(SaveArtifactRequest{
		Scope:       ScopeComponent,
		ScopeID:     "79",
		Title:       "UX Spec",
		Content:     "# UX Design\nDraft",
		Filename:    "ux-spec.md",
		PublishMode: PublishModeManual,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/conveyor/artifacts", bytes.NewReader(draftBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code)
	var artResp struct {
		Artifact Artifact `json:"artifact"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &artResp))
	require.Equal(t, PublishStatusPendingApproval, artResp.Artifact.PublishStatus)
	require.Empty(t, tr.createdReqs)

	// 3. POST /api/v1/conveyor/artifacts/:id/publish -> publishes via BlagoTransport
	req = httptest.NewRequest(http.MethodPost, "/api/v1/conveyor/artifacts/"+artResp.Artifact.ID+"/publish", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, tr.createdReqs, 1)
	require.Equal(t, "79:UX Spec", tr.createdReqs[0])

	// 4. POST /api/v1/conveyor/sync requires an active per-user Blagorost session
	req = httptest.NewRequest(http.MethodPost, "/api/v1/conveyor/sync", bytes.NewReader([]byte(`{"pull":true}`)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestBridgeWatcherDebouncesLocalEdit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	db := newTestDB(t)
	store, err := NewStore(db, db)
	require.NoError(t, err)

	root := writeTestBlagoTree(t)
	tr := &fakeTransport{}
	bridge := NewBridge(Config{
		BlagoDir:       root,
		DebounceWindow: 150 * time.Millisecond,
		PollInterval:   0,
	}, store, tr, nil)

	done := make(chan struct{})
	go func() {
		defer close(done)
		bridge.Start(ctx)
	}()

	require.Eventually(t, func() bool {
		return bridge.Status().WatcherActive
	}, 3*time.Second, 50*time.Millisecond)

	// Drop a new draft file into requirements/
	newFile := filepath.Join(root, "7-blagorost", "components", "79-conveyor", "requirements", "arch-draft.md")
	require.NoError(t, os.WriteFile(newFile, []byte("# Architecture Draft"), 0o644))

	require.Eventually(t, func() bool {
		arts, err := store.ListArtifacts(context.Background(), string(ScopeComponent), "79", "arch-draft")
		return err == nil && len(arts) == 1
	}, 3*time.Second, 50*time.Millisecond)

	cancel()
	<-done
}

func TestUserBlagoDirRejectsTraversal(t *testing.T) {
	bridge := &BlagoBridge{}
	for _, bad := range []string{"", "   ", ".", "..", "../etc", "foo..bar"} {
		_, err := bridge.UserBlagoDir(bad)
		require.Error(t, err, "expected error for userID=%q", bad)
	}
	dir, err := bridge.UserBlagoDir("user-123")
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(dir, filepath.Join("blago-users", "user-123")))
}

func TestFailClosedACLBeforeInitialSync(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	db := newTestDB(t)
	store, err := NewStore(db, db)
	require.NoError(t, err)

	root := writeTestBlagoTree(t)
	bridge := NewBridge(Config{BlagoDir: root, DisableWatcher: true}, store, &fakeTransport{}, nil)
	require.NoError(t, bridge.ScanAndSync(ctx))

	// Newly linked user whose initial blago pull has not finished yet (LastPullAt == "").
	_, err = store.UpsertUserBlagoAccount(ctx, UserBlagoAccount{
		UserID:        "user-new",
		BlagoUsername: "newbie",
		BlagoDir:      filepath.Join(t.TempDir(), "blago-users", "user-new"),
		SessionStatus: "active",
	})
	require.NoError(t, err)

	userCtx := authn.WithIdentity(ctx, authn.Identity{UserID: "user-new"})
	require.ErrorIs(t, bridge.CheckProjectAccess(userCtx, "7"), ErrAccessDenied)
	require.ErrorIs(t, bridge.CheckComponentAccess(userCtx, "79"), ErrAccessDenied)

	projects, err := store.ListProjects(ctx, true)
	require.NoError(t, err)
	require.Empty(t, bridge.FilterProjectsForContext(userCtx, projects))

	// Route-level ACL middleware must reject mutating component pipeline endpoints.
	router := gin.New()
	RegisterRoutes(router, bridge)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/conveyor/components/79/pipeline/prs", bytes.NewReader([]byte(`{"url":"https://github.com/coopenomics/conveyor/pull/1"}`)))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(userCtx)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestExtractSearchSnippetUTF8(t *testing.T) {
	text := strings.Repeat("Кооперативная экономика и конвейер разработки. ", 10) + "КлючевойМаркер" + strings.Repeat(" Продолжение кириллического текста.", 10)
	snippet, ok := extractSearchSnippet(text, "ключевоймаркер")
	require.True(t, ok)
	require.True(t, utf8.ValidString(snippet))
	require.Contains(t, snippet, "КлючевойМаркер")
}

func TestPipelineSingleProjectAgentAcrossStages(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	store, err := NewStore(db, db)
	require.NoError(t, err)

	root := writeTestBlagoTree(t)
	bridge := NewBridge(Config{BlagoDir: root, DisableWatcher: true}, store, &fakeTransport{}, nil)
	require.NoError(t, bridge.ScanAndSync(ctx))

	comp, err := store.GetComponent(ctx, "79")
	require.NoError(t, err)

	p, err := store.GetOrCreateComponentPipeline(ctx, comp)
	require.NoError(t, err)
	p.Stage = PipeDev
	p.BlackboxRequired = false
	p.AuditRound = 2
	// Legacy state: stale active task + historical per-stage audit tasks.
	// New model: one project-agent (orchestrator) task for the whole process.
	p.OrchestratorTaskID = "project-agent-task"
	p.ActiveTaskID = "stale-ci-task"
	p.StageTasks = map[string]string{}
	p.History = []PipelineHistoryEntry{
		{Timestamp: "2026-12-15T14:20:09Z", Actor: "master", Action: "transition", FromStage: "dev", ToStage: "audit", TaskID: "audit-task-old"},
		{Timestamp: "2026-12-15T16:48:30Z", Actor: "master", Action: "transition", FromStage: "dev", ToStage: "audit", TaskID: "audit-task-latest"},
	}
	p.PRs = []PipelinePR{{URL: "https://github.com/coopenomics/conveyor/pull/1", Kind: "release"}}
	require.NoError(t, store.SavePipeline(ctx, p))

	// Hydrating always surfaces the single project agent as the active chat.
	reloaded, err := store.GetOrCreateComponentPipeline(ctx, comp)
	require.NoError(t, err)
	require.Equal(t, "project-agent-task", reloaded.ActiveTaskID)
	require.Equal(t, "audit-task-latest", reloaded.StageTasks["audit"])

	// Manual Master move dev -> audit: same agent, no new task, context marked
	// dirty for the first-message prefix, audit round increments on entry.
	afterAudit, err := bridge.TransitionComponentPipeline(ctx, "79", TransitionPipelineRequest{
		TargetStage: PipeAudit,
		Note:        "Открыть аудит",
	})
	require.NoError(t, err)
	require.Equal(t, PipeAudit, afterAudit.Stage)
	require.Equal(t, "project-agent-task", afterAudit.ActiveTaskID)
	require.Equal(t, 3, afterAudit.AuditRound)
	require.Equal(t, GateOpen, afterAudit.GateStatus)
	require.True(t, afterAudit.StageContextDirty)

	// First-message hook names the stage exactly once, then clears the flag.
	prefix := bridge.conveyorStageContextPrefix(ctx, "project-agent-task", "")
	require.Contains(t, prefix, "Аудит")
	require.Contains(t, prefix, "Открыть аудит")
	require.Equal(t, "", bridge.conveyorStageContextPrefix(ctx, "project-agent-task", ""))

	// Returning audit -> dev keeps the same session and agent.
	afterDev, err := bridge.TransitionComponentPipeline(ctx, "79", TransitionPipelineRequest{
		TargetStage: PipeDev,
		Note:        "Возврат в Дев",
	})
	require.NoError(t, err)
	require.Equal(t, PipeDev, afterDev.Stage)
	require.Equal(t, "project-agent-task", afterDev.ActiveTaskID)
	require.True(t, afterDev.StageContextDirty)

	// Automatic move (approved flow) delivers into the same session and clears dirty.
	reenter, err := bridge.TransitionComponentPipeline(ctx, "79", TransitionPipelineRequest{
		TargetStage: PipeAudit,
		Note:        "Повторный вход в аудит",
	})
	require.NoError(t, err)
	require.Equal(t, 4, reenter.AuditRound)
	trueAuto := true
	afterDocs, err := bridge.TransitionComponentPipeline(ctx, "79", TransitionPipelineRequest{
		TargetStage:   PipeDocs,
		Actor:         "master:approved",
		RunAutomation: &trueAuto,
		Note:          "Аудит пройден",
	})
	require.NoError(t, err)
	require.Equal(t, PipeDocs, afterDocs.Stage)
	require.Equal(t, "project-agent-task", afterDocs.ActiveTaskID)
	require.False(t, afterDocs.StageContextDirty)
}

func TestPipelineOptionalTestnetAndApprovalStages(t *testing.T) {
	// Default: all optional stages enabled -> audit -> docs -> testnet -> approval -> prod
	require.Equal(t, PipeDocs, NextForwardStage(PipeAudit, true, true, true, true))
	require.Equal(t, PipeTestnet, NextForwardStage(PipeDocs, true, true, true, true))
	require.Equal(t, PipeApproval, NextForwardStage(PipeTestnet, true, true, true, true))
	require.Error(t, ValidatePipelineTransition(PipeAudit, PipeProd, true, true, true, true))

	// Docs + Testnet + Approval disabled -> audit goes straight to prod
	require.Equal(t, PipeProd, NextForwardStage(PipeAudit, false, false, false, false))
	require.NoError(t, ValidatePipelineTransition(PipeAudit, PipeProd, false, false, false, false))

	// Docs + Testnet disabled, Approval enabled -> audit -> approval -> prod
	require.Equal(t, PipeApproval, NextForwardStage(PipeAudit, false, false, false, true))
	require.NoError(t, ValidatePipelineTransition(PipeAudit, PipeApproval, false, false, false, true))
	require.Error(t, ValidatePipelineTransition(PipeAudit, PipeProd, false, false, false, true))

	// Docs enabled, Testnet disabled, Approval disabled -> docs -> prod
	require.Equal(t, PipeProd, NextForwardStage(PipeDocs, true, false, false, false))
	require.NoError(t, ValidatePipelineTransition(PipeDocs, PipeProd, true, false, false, false))

	// Testnet enabled, Approval disabled -> testnet -> prod
	require.Equal(t, PipeProd, NextForwardStage(PipeTestnet, false, false, true, false))
	require.NoError(t, ValidatePipelineTransition(PipeTestnet, PipeProd, false, false, true, false))

	// End-to-end persistence of options patch
	ctx := context.Background()
	db := newTestDB(t)
	store, err := NewStore(db, db)
	require.NoError(t, err)
	root := writeTestBlagoTree(t)
	bridge := NewBridge(Config{BlagoDir: root, DisableWatcher: true}, store, &fakeTransport{}, nil)
	require.NoError(t, bridge.ScanAndSync(ctx))

	f := false
	updated, err := bridge.UpdateComponentPipelineOptions(ctx, "79", PipelineOptionsPatch{
		DocsRequired:     &f,
		BlackboxRequired: &f,
		TestnetRequired:  &f,
		ApprovalRequired: &f,
	})
	require.NoError(t, err)
	require.False(t, updated.DocsRequired)
	require.False(t, updated.BlackboxRequired)
	require.False(t, updated.TestnetRequired)
	require.False(t, updated.ApprovalRequired)
}

func TestEnsureEpicReviewWorkflowAndProfileHealing(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	store, err := NewStore(db, db)
	require.NoError(t, err)

	// Provision minimal core tables used by EnsureEpicReviewWorkflow.
	_, err = db.Exec(`
		CREATE TABLE workspaces (id TEXT PRIMARY KEY, name TEXT, created_at TIMESTAMP);
		CREATE TABLE repositories (id TEXT PRIMARY KEY, workspace_id TEXT, name TEXT, local_path TEXT, default_branch TEXT, deleted_at TIMESTAMP);
		CREATE TABLE workflows (id TEXT PRIMARY KEY, workspace_id TEXT, name TEXT, description TEXT, prompt TEXT, hidden INTEGER DEFAULT 0, created_at TIMESTAMP, updated_at TIMESTAMP);
		CREATE TABLE workflow_steps (
			id TEXT PRIMARY KEY, workflow_id TEXT, name TEXT, position INTEGER, color TEXT, prompt TEXT, events TEXT,
			allow_manual_move INTEGER, is_start_step INTEGER, show_in_command_panel INTEGER,
			agent_profile_id TEXT, profile_session_start_policy TEXT, profile_session_end_policy TEXT,
			stage_type TEXT, auto_advance_requires_signal INTEGER, cancel_triggers_turn_complete INTEGER,
			complete_task_on_enter INTEGER, created_at TIMESTAMP, updated_at TIMESTAMP
		);
		CREATE TABLE agent_profiles (id TEXT PRIMARY KEY, agent_id TEXT, name TEXT, model TEXT, enabled INTEGER DEFAULT 1, sort_order INTEGER DEFAULT 0, deleted_at TIMESTAMP);
		INSERT INTO workspaces (id, name, created_at) VALUES ('ws-1', 'ВОСХОД', CURRENT_TIMESTAMP);
		INSERT INTO agent_profiles (id, agent_id, name, model, enabled, sort_order) VALUES
			('prof-dev', 'agy', 'Разработчик', 'gemini-4-neon', 1, 0),
			('prof-auditor-1', 'claude', 'Аудитор кода', 'claude-opus', 1, 1);
	`)
	require.NoError(t, err)

	root := writeTestBlagoTree(t)
	bridge := NewBridge(Config{BlagoDir: root, DisableWatcher: true}, store, &fakeTransport{}, nil)

	wfID, err := bridge.EnsureEpicReviewWorkflow(ctx, "ws-1")
	require.NoError(t, err)
	require.NotEmpty(t, wfID)

	var stepCount int
	require.NoError(t, db.Get(&stepCount, `SELECT COUNT(*) FROM workflow_steps WHERE workflow_id = ?`, wfID))
	require.Equal(t, 5, stepCount)

	var devAssigned string
	require.NoError(t, db.Get(&devAssigned, `SELECT agent_profile_id FROM workflow_steps WHERE workflow_id = ? AND name = 'In Progress'`, wfID))
	require.Equal(t, "prof-dev", devAssigned)

	var assignedProfile string
	require.NoError(t, db.Get(&assignedProfile, `SELECT agent_profile_id FROM workflow_steps WHERE workflow_id = ? AND name = 'Auto-Review'`, wfID))
	require.Equal(t, "prof-auditor-1", assignedProfile)

	var reviewPrompt string
	require.NoError(t, db.Get(&reviewPrompt, `SELECT prompt FROM workflow_steps WHERE workflow_id = ? AND name = 'Auto-Review'`, wfID))
	require.Contains(t, reviewPrompt, "{{task_prompt}}")

	// Calling again is idempotent.
	wfID2, err := bridge.EnsureEpicReviewWorkflow(ctx, "ws-1")
	require.NoError(t, err)
	require.Equal(t, wfID, wfID2)

	// Deleting Auditor without a replacement clears binding to "" (does not lock onto non-auditor fallback).
	_, err = db.Exec(`UPDATE agent_profiles SET deleted_at = CURRENT_TIMESTAMP WHERE id = 'prof-auditor-1'`)
	require.NoError(t, err)
	_, err = bridge.EnsureEpicReviewWorkflow(ctx, "ws-1")
	require.NoError(t, err)
	require.NoError(t, db.Get(&assignedProfile, `SELECT agent_profile_id FROM workflow_steps WHERE workflow_id = ? AND name = 'Auto-Review'`, wfID))
	require.Equal(t, "", assignedProfile)

	// Once a new Auditor profile is created with a new UUID, Auto-Review automatically binds to it.
	_, err = db.Exec(`INSERT INTO agent_profiles (id, agent_id, name, model, enabled, sort_order) VALUES ('prof-auditor-2', 'agy', 'Аудитор (новый)', 'gemini-pro', 1, 2)`)
	require.NoError(t, err)

	wfID3, err := bridge.EnsureEpicReviewWorkflow(ctx, "ws-1")
	require.NoError(t, err)
	require.Equal(t, wfID, wfID3)

	require.NoError(t, db.Get(&assignedProfile, `SELECT agent_profile_id FROM workflow_steps WHERE workflow_id = ? AND name = 'Auto-Review'`, wfID))
	require.Equal(t, "prof-auditor-2", assignedProfile)
}
