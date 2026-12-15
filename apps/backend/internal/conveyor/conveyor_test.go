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
