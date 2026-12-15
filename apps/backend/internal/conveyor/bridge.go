package conveyor

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"
)

// Config holds BlagoBridge runtime settings.
type Config struct {
	BlagoDir        string
	BlagoBin        string
	DebounceWindow  time.Duration
	PollInterval    time.Duration
	DisableWatcher  bool
}

// DefaultConfig resolves BlagoBridge configuration from environment variables.
// Server-wide ~/blago/production is no longer used; each user authenticates into
// their own isolated workspace under <KANDEV_HOME_DIR>/blago-users/<user_id>/.
func DefaultConfig() Config {
	blagoDir := strings.TrimSpace(os.Getenv("CONVEYOR_BLAGO_DIR"))
	blagoBin := strings.TrimSpace(os.Getenv("CONVEYOR_BLAGO_BIN"))
	if blagoBin == "" {
		blagoBin = "blago"
	}
	poll := 5 * time.Minute
	if raw := strings.TrimSpace(os.Getenv("CONVEYOR_BLAGO_POLL_INTERVAL")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d >= 0 {
			poll = d
		}
	}
	return Config{
		BlagoDir:       blagoDir,
		BlagoBin:       blagoBin,
		DebounceWindow: 1500 * time.Millisecond,
		PollInterval:   poll,
	}
}

// BlagoBridge bridges ~/blago/production, SQLite conveyor_* tables, and BlagoTransport.
type BlagoBridge struct {
	cfg       Config
	store     *Store
	transport BlagoTransport
	logger    *zap.Logger

	mu             sync.RWMutex
	deps           RuntimeDeps
	snapshot       *BlagoSnapshot
	userTransports map[string]*CLITransport
	pendingLogins  map[string]*pendingPTYLogin
	syncingUsers   map[string]bool
	watcherActive  bool
	lastSyncAt     time.Time
	lastPullAt     time.Time
	lastError      string
}

// NewFromEnv initializes Store + BlagoBridge from environment configuration.
func NewFromEnv(writer, reader *sqlx.DB, logger *zap.Logger) (*BlagoBridge, error) {
	cfg := DefaultConfig()
	store, err := NewStore(writer, reader)
	if err != nil {
		return nil, err
	}
	var transport BlagoTransport
	if cfg.BlagoDir != "" {
		transport = NewCLITransport(cfg.BlagoBin, cfg.BlagoDir)
	}
	return NewBridge(cfg, store, transport, logger), nil
}

// NewBridge constructs a BlagoBridge with explicit dependencies (ideal for tests).
func NewBridge(cfg Config, store *Store, transport BlagoTransport, logger *zap.Logger) *BlagoBridge {
	if logger == nil {
		logger = zap.NewNop()
	}
	if cfg.DebounceWindow <= 0 {
		cfg.DebounceWindow = 1500 * time.Millisecond
	}
	return &BlagoBridge{
		cfg:       cfg,
		store:     store,
		transport: transport,
		logger:    logger,
	}
}

// Store returns the underlying SQLite conveyor store.
func (b *BlagoBridge) Store() *Store {
	return b.store
}

// Transport returns the BlagoTransport implementation.
func (b *BlagoBridge) Transport() BlagoTransport {
	return b.transport
}

// Snapshot returns the latest in-memory scan of ~/blago/production.
func (b *BlagoBridge) Snapshot() *BlagoSnapshot {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.snapshot
}

// Status returns live diagnostic metrics for BlagoBridge.
func (b *BlagoBridge) Status() SyncStatus {
	b.mu.RLock()
	defer b.mu.RUnlock()
	st := SyncStatus{
		Enabled:       b.cfg.BlagoDir != "",
		BlagoDir:      b.cfg.BlagoDir,
		BlagoUser:     b.blagoActiveUsername(),
		WatcherActive: b.watcherActive,
		LastError:     b.lastError,
	}
	if !b.lastSyncAt.IsZero() {
		st.LastSyncAt = b.lastSyncAt.UTC().Format(time.RFC3339)
	}
	if !b.lastPullAt.IsZero() {
		st.LastPullAt = b.lastPullAt.UTC().Format(time.RFC3339)
	}
	if b.snapshot != nil {
		st.ProjectsCount = len(b.snapshot.Projects)
		st.ComponentsCount = len(b.snapshot.Components)
		st.ArtifactsCount = len(b.snapshot.Artifacts)
		st.IssuesCount = len(b.snapshot.Issues)
	}
	return st
}

// Start runs initial scan, watches ~/blago/production with fsnotify (1.5s debounce),
// and periodically pulls updates until ctx is canceled.
func (b *BlagoBridge) Start(ctx context.Context) {
	defer func() {
		b.closeUserResources()
		if b.transport != nil {
			b.transport.Close()
		}
	}()

	if b.cfg.BlagoDir == "" {
		// Isolated per-user mode: hydrate snapshot from all active user workspaces and poll them periodically.
		if accounts, err := b.store.ListActiveUserBlagoAccounts(ctx); err == nil {
			for _, acc := range accounts {
				if snap, serr := ScanBlagoDir(acc.BlagoDir); serr == nil {
					b.mergeSnapshot(snap)
				}
			}
		}
		var pollTicker *time.Ticker
		var pollCh <-chan time.Time
		if b.cfg.PollInterval > 0 {
			pollTicker = time.NewTicker(b.cfg.PollInterval)
			defer pollTicker.Stop()
			pollCh = pollTicker.C
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-pollCh:
				if accounts, err := b.store.ListActiveUserBlagoAccounts(ctx); err == nil {
					for _, acc := range accounts {
						if _, serr := b.SyncUserBlago(ctx, acc.UserID); serr != nil {
							b.logger.Warn("conveyor periodic user blago sync failed",
								zap.String("user_id", acc.UserID), zap.Error(serr))
						}
					}
				}
			}
		}
	}

	if err := b.ScanAndSync(ctx); err != nil {
		b.logger.Warn("conveyor initial blago scan failed", zap.String("dir", b.cfg.BlagoDir), zap.Error(err))
	}

	var watcher *fsnotify.Watcher
	if !b.cfg.DisableWatcher {
		w, err := b.startWatcher()
		if err != nil {
			b.logger.Warn("conveyor fsnotify watcher unavailable", zap.Error(err))
		} else {
			watcher = w
			defer watcher.Close()
			b.mu.Lock()
			b.watcherActive = true
			b.mu.Unlock()
			defer func() {
				b.mu.Lock()
				b.watcherActive = false
				b.mu.Unlock()
			}()
		}
	}

	var pollTicker *time.Ticker
	var pollCh <-chan time.Time
	if b.cfg.PollInterval > 0 {
		pollTicker = time.NewTicker(b.cfg.PollInterval)
		defer pollTicker.Stop()
		pollCh = pollTicker.C
	}

	debounceTimer := time.NewTimer(time.Hour)
	debounceTimer.Stop()
	defer debounceTimer.Stop()
	debouncePending := false

	var watchEvents <-chan fsnotify.Event
	var watchErrors <-chan error
	if watcher != nil {
		watchEvents = watcher.Events
		watchErrors = watcher.Errors
	}

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-watchEvents:
			if !ok {
				watchEvents = nil
				continue
			}
			if shouldIgnoreWatchPath(ev.Name) {
				continue
			}
			if ev.Op&fsnotify.Create != 0 && watcher != nil {
				if info, err := os.Stat(ev.Name); err == nil && info.IsDir() {
					_ = watcher.Add(ev.Name)
				}
			}
			debounceTimer.Reset(b.cfg.DebounceWindow)
			debouncePending = true
		case err, ok := <-watchErrors:
			if !ok {
				watchErrors = nil
				continue
			}
			b.logger.Warn("conveyor fsnotify error", zap.Error(err))
		case <-debounceTimer.C:
			if !debouncePending {
				continue
			}
			debouncePending = false
			if err := b.ScanAndSync(ctx); err != nil {
				b.logger.Warn("conveyor debounced rescan failed", zap.Error(err))
			}
		case <-pollCh:
			if err := b.SyncNow(ctx, true); err != nil {
				b.logger.Warn("conveyor periodic blago pull failed", zap.Error(err))
			}
		}
	}
}

func shouldIgnoreWatchPath(path string) bool {
	parts := strings.Split(filepath.Clean(path), string(filepath.Separator))
	for _, p := range parts {
		switch p {
		case ".blago", ".git", "messages", "meetings", "rooms":
			return true
		}
	}
	return false
}

func (b *BlagoBridge) startWatcher() (*fsnotify.Watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	err = filepath.WalkDir(b.cfg.BlagoDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path != b.cfg.BlagoDir && shouldIgnoreWatchPath(path) {
			return filepath.SkipDir
		}
		return w.Add(path)
	})
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	return w, nil
}

// ScanAndSync rescans ~/blago/production and upserts projects, components, and artifacts into SQLite.
func (b *BlagoBridge) ScanAndSync(ctx context.Context) error {
	snap, err := ScanBlagoDir(b.cfg.BlagoDir)
	if err != nil {
		b.setError(err)
		return err
	}
	for _, p := range snap.Projects {
		if err := b.store.UpsertProject(ctx, p); err != nil {
			b.setError(err)
			return err
		}
	}
	for _, c := range snap.Components {
		if err := b.store.UpsertComponent(ctx, c); err != nil {
			b.setError(err)
			return err
		}
	}
	for _, a := range snap.Artifacts {
		if err := b.store.UpsertArtifact(ctx, a); err != nil {
			b.setError(err)
			return err
		}
	}

	b.mu.Lock()
	b.snapshot = snap
	b.lastSyncAt = time.Now().UTC()
	b.lastError = ""
	b.mu.Unlock()
	return nil
}

// SyncNow optionally pulls from Blagorost server via FIFO queue and rescans the working tree.
func (b *BlagoBridge) SyncNow(ctx context.Context, pull bool) error {
	if pull && b.transport != nil {
		if err := b.transport.Pull(ctx, ""); err != nil {
			b.setError(err)
			if isBlagoAuthError(err) {
				if uid := b.CurrentRequestUserID(ctx); uid != "" {
					_ = b.store.MarkUserBlagoSessionStatus(ctx, uid, "expired")
				}
			}
			return err
		}
		b.mu.Lock()
		b.lastPullAt = time.Now().UTC()
		b.mu.Unlock()
	}
	return b.ScanAndSync(ctx)
}

func (b *BlagoBridge) setError(err error) {
	b.mu.Lock()
	b.lastError = err.Error()
	b.mu.Unlock()
}

// ListIssues returns cached Blagorost issues filtered by optional projectID and componentID.
func (b *BlagoBridge) ListIssues(projectID, componentID string) []BlagoIssue {
	snap := b.Snapshot()
	if snap == nil {
		return []BlagoIssue{}
	}
	out := make([]BlagoIssue, 0)
	for _, iss := range snap.Issues {
		if projectID != "" && iss.ProjectID != projectID {
			continue
		}
		if componentID != "" && iss.ComponentID != componentID {
			continue
		}
		out = append(out, iss)
	}
	return out
}

// SaveArtifactRequest describes creating or saving an artifact into the canonical Blagorost folder.
type SaveArtifactRequest struct {
	Scope       ArtifactScope `json:"scope"`
	ScopeID     string        `json:"scope_id"`
	Title       string        `json:"title"`
	Content     string        `json:"content"`
	Kind        string        `json:"kind"`
	Filename    string        `json:"filename"`
	PublishMode PublishMode   `json:"publish_mode"`
}

var slugUnsafeRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func safeFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "artifact-" + uuid.NewString()[:8] + ".md"
	}
	base := filepath.Base(name)
	clean := slugUnsafeRe.ReplaceAllString(base, "-")
	clean = strings.Trim(clean, "-.")
	if clean == "" {
		clean = "artifact-" + uuid.NewString()[:8]
	}
	if filepath.Ext(clean) == "" {
		clean += ".md"
	}
	return clean
}

// SaveArtifact writes an artifact to disk in the target project/component requirements/ directory,
// records it in conveyor_artifacts, and either queues Blagorost push (`auto`) or marks `pending_approval` (`manual`).
func (b *BlagoBridge) SaveArtifact(ctx context.Context, req SaveArtifactRequest) (*Artifact, error) {
	if strings.TrimSpace(req.Title) == "" {
		return nil, fmt.Errorf("conveyor: artifact title is required")
	}
	if req.PublishMode == "" {
		req.PublishMode = PublishModeManual
	}

	var targetDir string
	switch req.Scope {
	case ScopeProject:
		p, err := b.store.GetProject(ctx, req.ScopeID)
		if err != nil {
			return nil, err
		}
		targetDir = filepath.Join(p.DirPath, "requirements")
	case ScopeComponent:
		c, err := b.store.GetComponent(ctx, req.ScopeID)
		if err != nil {
			return nil, err
		}
		targetDir = filepath.Join(c.DirPath, "requirements")
	default:
		return nil, fmt.Errorf("conveyor: unsupported artifact scope %q", req.Scope)
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return nil, fmt.Errorf("conveyor: mkdir requirements: %w", err)
	}

	fname := safeFilename(req.Filename)
	if req.Filename == "" {
		fname = safeFilename(req.Title + ".md")
	}
	fullPath := filepath.Join(targetDir, fname)

	pubStatus := PublishStatusPendingApproval
	blagoReqID := ""

	transport, _ := b.TransportForContext(ctx)
	if req.PublishMode == PublishModeAuto && transport != nil {
		if _, err := transport.CreateRequirement(ctx, req.ScopeID, req.Title, req.Content); err != nil {
			return nil, fmt.Errorf("conveyor: auto-publish requirement: %w", err)
		}
		if acc := b.CurrentUserBlagoAccount(ctx); acc != nil && acc.IsIsolated() {
			if snap, serr := ScanBlagoDir(acc.BlagoDir); serr == nil {
				b.mergeSnapshot(snap)
			}
		} else {
			_ = b.ScanAndSync(ctx)
		}
		pubStatus = PublishStatusPublished
	} else {
		if err := os.WriteFile(fullPath, []byte(req.Content), 0o644); err != nil {
			return nil, fmt.Errorf("conveyor: write artifact: %w", err)
		}
	}

	kind := req.Kind
	if kind == "" {
		kind = classifyArtifactKind(fullPath, req.Title, "")
	}
	art := Artifact{
		ID:            uuid.NewString(),
		Scope:         req.Scope,
		ScopeID:       req.ScopeID,
		BlagoReqID:    blagoReqID,
		Kind:          kind,
		Title:         req.Title,
		FilePath:      fullPath,
		PublishMode:   req.PublishMode,
		PublishStatus: pubStatus,
		UpdatedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	if err := b.store.UpsertArtifact(ctx, art); err != nil {
		return nil, err
	}
	saved, err := b.store.GetArtifact(ctx, art.ID)
	if err != nil {
		return &art, nil
	}
	return saved, nil
}

// PublishArtifact approves and pushes a local draft artifact into Blagorost via the FIFO queue.
func (b *BlagoBridge) PublishArtifact(ctx context.Context, artifactID string) (*Artifact, error) {
	art, err := b.store.GetArtifact(ctx, artifactID)
	if err != nil {
		return nil, err
	}
	transport, _ := b.TransportForContext(ctx)
	if transport == nil {
		return nil, fmt.Errorf("conveyor: blago transport unavailable")
	}

	if art.BlagoReqID != "" {
		if err := transport.PushPaths(ctx, []string{art.BlagoReqID}); err != nil {
			return nil, err
		}
	} else {
		raw, err := os.ReadFile(art.FilePath)
		if err != nil {
			return nil, fmt.Errorf("conveyor: read draft artifact: %w", err)
		}
		_, body := parseFrontmatter(raw)
		if _, err := transport.CreateRequirement(ctx, art.ScopeID, art.Title, body); err != nil {
			return nil, err
		}
	}

	if err := b.store.UpdateArtifactPublishStatus(ctx, art.ID, PublishStatusPublished, art.BlagoReqID); err != nil {
		return nil, err
	}
	if acc := b.CurrentUserBlagoAccount(ctx); acc != nil && acc.IsIsolated() {
		if snap, serr := ScanBlagoDir(acc.BlagoDir); serr == nil {
			b.mergeSnapshot(snap)
		}
	} else {
		_ = b.ScanAndSync(ctx)
	}
	return b.store.GetArtifact(ctx, art.ID)
}
