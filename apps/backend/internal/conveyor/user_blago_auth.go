package conveyor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// BlagoLoginResult is returned by POST /me/blago/login and /me/blago/login/2fa.
type BlagoLoginResult struct {
	Linked        bool   `json:"linked"`
	Requires2FA   bool   `json:"requires_2fa,omitempty"`
	ChallengeID   string `json:"challenge_id,omitempty"`
	Prompt        string `json:"prompt,omitempty"`
	SessionStatus string `json:"session_status"`
	BlagoUsername string `json:"blago_username,omitempty"`
	BlagoCoopname string `json:"blago_coopname,omitempty"`
	BlagoEnv      string `json:"blago_env,omitempty"`
	Isolated      bool   `json:"isolated"`
	Syncing       bool   `json:"syncing,omitempty"`
	ProjectsCount int    `json:"projects_count,omitempty"`
}

type pendingPTYLogin struct {
	id        string
	userID    string
	userDir   string
	envName   string
	cmd       *exec.Cmd
	ptmx      *os.File
	bufMu     sync.Mutex
	buf       bytes.Buffer
	doneCh    chan error
	createdAt time.Time
	closeOnce sync.Once
}

func (p *pendingPTYLogin) close() {
	p.closeOnce.Do(func() {
		if p.ptmx != nil {
			_ = p.ptmx.Close()
		}
		if p.cmd != nil && p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
	})
}

func (p *pendingPTYLogin) cleanOutput() string {
	p.bufMu.Lock()
	raw := p.buf.String()
	p.bufMu.Unlock()
	return stripANSI(raw)
}

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]|\x1b\][^\x07]*\x07|\r`)

func stripANSI(s string) string {
	return ansiEscapeRe.ReplaceAllString(s, "")
}

var safeUserDirRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// UserBlagoDir returns the isolated per-user Blagorost workspace directory:
// <KANDEV_HOME_DIR>/blago-users/<safeUserID>.
func (b *BlagoBridge) UserBlagoDir(userID string) (string, error) {
	safe := safeUserDirRe.ReplaceAllString(strings.TrimSpace(userID), "_")
	if safe == "" || safe == "." || safe == ".." || strings.Contains(safe, "..") {
		return "", fmt.Errorf("conveyor: invalid user_id")
	}
	base := strings.TrimSpace(os.Getenv("KANDEV_HOME_DIR"))
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", fmt.Errorf("conveyor: cannot resolve home dir for blago-users")
		}
		base = filepath.Join(home, ".kandev")
	}
	return filepath.Join(base, "blago-users", safe), nil
}

const defaultBlagoConfigJSON = `{
  "activeEnv": "production",
  "environments": {
    "production": {
      "api_url": "https://лк.цифровой-кооператив.рф/backend",
      "chain_url": "https://лк.цифровой-кооператив.рф/api",
      "chain_id": "6e37f9ac0f0ea717bfdbf57d1dd5d7f0e2d773227d9659a63bbf86eec0326c1b",
      "label": "Production",
      "coopname": "voskhod"
    }
  }
}
`

func (b *BlagoBridge) ensureUserBlagoWorkspace(userDir string) error {
	dotBlago := filepath.Join(userDir, ".blago")
	if err := os.MkdirAll(dotBlago, 0o700); err != nil {
		return fmt.Errorf("conveyor: create user blago dir: %w", err)
	}
	cfgPath := filepath.Join(dotBlago, "config.json")
	if _, err := os.Stat(cfgPath); err == nil {
		return nil
	}
	return os.WriteFile(cfgPath, []byte(defaultBlagoConfigJSON), 0o600)
}

func (b *BlagoBridge) getOrCreateUserTransport(userID, userDir string) *CLITransport {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.userTransports == nil {
		b.userTransports = make(map[string]*CLITransport)
	}
	if t, ok := b.userTransports[userID]; ok && t.workDir == userDir {
		return t
	}
	if old, ok := b.userTransports[userID]; ok {
		old.Close()
	}
	t := NewCLITransport(b.cfg.BlagoBin, userDir)
	b.userTransports[userID] = t
	return t
}

func (b *BlagoBridge) closeUserResources() {
	b.mu.Lock()
	transports := b.userTransports
	b.userTransports = nil
	logins := b.pendingLogins
	b.pendingLogins = nil
	b.mu.Unlock()
	for _, t := range transports {
		t.Close()
	}
	for _, p := range logins {
		p.close()
	}
}

func readBlagoSessionFile(userDir, envName string) (username, coopname string, ok bool) {
	if envName == "" {
		envName = "production"
	}
	sessPath := filepath.Join(userDir, ".blago", fmt.Sprintf("session.%s.json", envName))
	raw, err := os.ReadFile(sessPath)
	if err != nil {
		return "", "", false
	}
	var sess struct {
		AccessToken string `json:"accessToken"`
		Username    string `json:"username"`
	}
	if err := json.Unmarshal(raw, &sess); err != nil || strings.TrimSpace(sess.AccessToken) == "" {
		return "", "", false
	}
	coop := "voskhod"
	if cfgRaw, err := os.ReadFile(filepath.Join(userDir, ".blago", "config.json")); err == nil {
		var cfg struct {
			ActiveEnv    string `json:"activeEnv"`
			Environments map[string]struct {
				Coopname string `json:"coopname"`
			} `json:"environments"`
		}
		if json.Unmarshal(cfgRaw, &cfg) == nil {
			if e, exists := cfg.Environments[envName]; exists && e.Coopname != "" {
				coop = e.Coopname
			}
		}
	}
	return strings.TrimSpace(sess.Username), coop, true
}

// StartBlagoLogin authenticates the current BLAGODEV user into Blagorost via `blago login`
// inside their isolated directory (/home/admin/.kandev/blago-users/<user_id>/).
// Supports CoopID email+password, optional 2FA challenge, and WIF key.
func (b *BlagoBridge) StartBlagoLogin(ctx context.Context, email, password string) (*BlagoLoginResult, error) {
	uid := b.CurrentRequestUserID(ctx)
	if uid == "" {
		return nil, fmt.Errorf("conveyor: authenticated user required")
	}
	email = strings.TrimSpace(email)
	if email == "" || password == "" {
		return nil, fmt.Errorf("необходимо указать email и пароль Благороста")
	}
	userDir, err := b.UserBlagoDir(uid)
	if err != nil {
		return nil, err
	}
	if err := b.ensureUserBlagoWorkspace(userDir); err != nil {
		return nil, err
	}
	blagoBin := b.cfg.BlagoBin
	if blagoBin == "" {
		blagoBin = "blago"
	}

	cmd := exec.Command(blagoBin, "login")
	cmd.Dir = userDir
	cmd.Env = isolatedBlagoEnv(userDir)

	ptmx, err := pty.Start(cmd)
	if err != nil {
		return nil, fmt.Errorf("не удалось запустить blago login: %w", err)
	}

	pending := &pendingPTYLogin{
		id:        uuid.NewString(),
		userID:    uid,
		userDir:   userDir,
		envName:   "production",
		cmd:       cmd,
		ptmx:      ptmx,
		doneCh:    make(chan error, 1),
		createdAt: time.Now(),
	}

	// Drain PTY output continuously so child never blocks on stdout/stderr.
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := ptmx.Read(buf)
			if n > 0 {
				pending.bufMu.Lock()
				_, _ = pending.buf.Write(buf[:n])
				pending.bufMu.Unlock()
			}
			if rerr != nil {
				if !errors.Is(rerr, io.EOF) {
					// EIO is normal on Linux PTY when child exits.
				}
				break
			}
		}
		pending.doneCh <- cmd.Wait()
	}()

	// Step 1: wait for Email prompt, send email
	if err := waitForPTYPrompt(ctx, pending, 15*time.Second, "email", "логин"); err != nil {
		out := sanitizeLoginError(pending.cleanOutput(), email)
		pending.close()
		return nil, fmt.Errorf("ошибка запуска входа: %s", out)
	}
	if _, err := io.WriteString(ptmx, email+"\r"); err != nil {
		pending.close()
		return nil, fmt.Errorf("ошибка передачи email: %w", err)
	}

	// Step 2: wait for Password prompt, send password (never logged)
	if err := waitForPTYPrompt(ctx, pending, 15*time.Second, "пароль", "password", "wif"); err != nil {
		out := sanitizeLoginError(pending.cleanOutput(), email)
		pending.close()
		return nil, fmt.Errorf("ошибка входа: %s", out)
	}
	if _, err := io.WriteString(ptmx, password+"\r"); err != nil {
		pending.close()
		return nil, fmt.Errorf("ошибка передачи пароля: %w", err)
	}

	// Step 3: wait for either completion, 2FA prompt, or error
	return b.awaitPTYLoginOutcome(ctx, pending, email, true)
}

// SubmitBlagoLogin2FA sends the 2FA verification code (TOTP or email) to a waiting `blago login` PTY.
func (b *BlagoBridge) SubmitBlagoLogin2FA(ctx context.Context, challengeID, code string) (*BlagoLoginResult, error) {
	uid := b.CurrentRequestUserID(ctx)
	code = strings.TrimSpace(code)
	if challengeID == "" || code == "" {
		return nil, fmt.Errorf("укажите код подтверждения 2FA")
	}
	b.mu.Lock()
	var pending *pendingPTYLogin
	if b.pendingLogins != nil {
		pending = b.pendingLogins[challengeID]
		if pending != nil && pending.userID == uid {
			delete(b.pendingLogins, challengeID)
		} else {
			pending = nil
		}
	}
	b.mu.Unlock()
	if pending == nil {
		return nil, fmt.Errorf("сессия подтверждения 2FA истекла — войдите заново")
	}
	if _, err := io.WriteString(pending.ptmx, code+"\r"); err != nil {
		pending.close()
		return nil, fmt.Errorf("ошибка отправки 2FA-кода: %w", err)
	}
	return b.awaitPTYLoginOutcome(ctx, pending, "", false)
}

func (b *BlagoBridge) storePending2FA(pending *pendingPTYLogin) {
	b.mu.Lock()
	if b.pendingLogins == nil {
		b.pendingLogins = make(map[string]*pendingPTYLogin)
	}
	for k, v := range b.pendingLogins {
		if time.Since(v.createdAt) > 3*time.Minute {
			v.close()
			delete(b.pendingLogins, k)
		}
	}
	b.pendingLogins[pending.id] = pending
	b.mu.Unlock()

	challengeID := pending.id
	time.AfterFunc(3*time.Minute, func() {
		b.mu.Lock()
		p, ok := b.pendingLogins[challengeID]
		if ok && p == pending {
			delete(b.pendingLogins, challengeID)
		}
		b.mu.Unlock()
		if ok && p == pending {
			p.close()
		}
	})
}

func (b *BlagoBridge) awaitPTYLoginOutcome(ctx context.Context, pending *pendingPTYLogin, email string, allow2FA bool) (*BlagoLoginResult, error) {
	deadline := time.NewTimer(45 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			pending.close()
			return nil, ctx.Err()
		case <-deadline.C:
			out := sanitizeLoginError(pending.cleanOutput(), email)
			pending.close()
			return nil, fmt.Errorf("превышено время ожидания входа в Благорост (%s)", out)
		case waitErr := <-pending.doneCh:
			out := sanitizeLoginError(pending.cleanOutput(), email)
			pending.close()
			if waitErr != nil {
				if out == "" {
					out = waitErr.Error()
				}
				return nil, fmt.Errorf("вход в Благорост не выполнен: %s", out)
			}
			return b.finalizeBlagoLogin(ctx, pending.userID, pending.userDir, pending.envName)
		case <-ticker.C:
			if !allow2FA {
				continue
			}
			clean := pending.cleanOutput()
			lower := strings.ToLower(clean)
			if strings.Contains(lower, "код из приложения") || strings.Contains(lower, "код подтверждения") || strings.Contains(lower, "аутентификатора") {
				prompt := "Введите код подтверждения 2FA"
				if strings.Contains(lower, "приложения") || strings.Contains(lower, "аутентификатора") {
					prompt = "Введите 6-значный код из приложения-аутентификатора (TOTP)"
				} else if strings.Contains(lower, "письма") {
					prompt = "Введите код подтверждения из письма"
				}
				b.storePending2FA(pending)
				return &BlagoLoginResult{
					Linked:        false,
					Requires2FA:   true,
					ChallengeID:   pending.id,
					Prompt:        prompt,
					SessionStatus: "unlinked",
					Isolated:      true,
				}, nil
			}
		}
	}
}

func waitForPTYPrompt(ctx context.Context, pending *pendingPTYLogin, timeout time.Duration, needles ...string) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		lower := strings.ToLower(pending.cleanOutput())
		for _, n := range needles {
			if strings.Contains(lower, n) {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("timeout waiting for prompt")
		case err := <-pending.doneCh:
			if err != nil {
				return err
			}
			return fmt.Errorf("process exited unexpectedly")
		case <-ticker.C:
		}
	}
}

func sanitizeLoginError(cleanOut, email string) string {
	lines := strings.Split(cleanOut, "\n")
	var kept []string
	for _, line := range lines {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		lower := strings.ToLower(l)
		if strings.HasPrefix(lower, "email") || strings.HasPrefix(lower, "пароль") {
			continue
		}
		if email != "" && l == email {
			continue
		}
		kept = append(kept, l)
	}
	if len(kept) > 4 {
		kept = kept[len(kept)-4:]
	}
	return strings.Join(kept, " | ")
}

// IsUserSyncing reports whether a background blago pull is currently running for userID.
func (b *BlagoBridge) IsUserSyncing(userID string) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.syncingUsers != nil && b.syncingUsers[userID]
}

func (b *BlagoBridge) setUserSyncing(userID string, active bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.syncingUsers == nil {
		b.syncingUsers = make(map[string]bool)
	}
	if active {
		b.syncingUsers[userID] = true
	} else {
		delete(b.syncingUsers, userID)
	}
}

// TriggerUserBlagoSyncAsync launches a background `blago pull` for userID (deduplicated if already running).
func (b *BlagoBridge) TriggerUserBlagoSyncAsync(userID string) bool {
	if userID == "" {
		return false
	}
	b.mu.Lock()
	if b.syncingUsers == nil {
		b.syncingUsers = make(map[string]bool)
	}
	if b.syncingUsers[userID] {
		b.mu.Unlock()
		return true
	}
	b.syncingUsers[userID] = true
	b.mu.Unlock()

	go func() {
		defer b.setUserSyncing(userID, false)
		pullCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if _, syncErr := b.SyncUserBlago(pullCtx, userID); syncErr != nil {
			b.logger.Warn("conveyor background user blago sync failed",
				zap.String("user_id", userID), zap.Error(syncErr))
		}
	}()
	return true
}

func (b *BlagoBridge) finalizeBlagoLogin(ctx context.Context, userID, userDir, envName string) (*BlagoLoginResult, error) {
	username, coopname, ok := readBlagoSessionFile(userDir, envName)
	if !ok || username == "" {
		return nil, fmt.Errorf("сессия Благороста не сохранилась в %s", userDir)
	}
	acc, err := b.store.UpsertUserBlagoAccount(ctx, UserBlagoAccount{
		UserID:        userID,
		BlagoUsername: username,
		BlagoCoopname: coopname,
		BlagoEnv:      envName,
		BlagoDir:      userDir,
		SessionStatus: "active",
	})
	if err != nil {
		return nil, err
	}

	b.TriggerUserBlagoSyncAsync(userID)

	return &BlagoLoginResult{
		Linked:        true,
		SessionStatus: acc.SessionStatus,
		BlagoUsername: acc.BlagoUsername,
		BlagoCoopname: acc.BlagoCoopname,
		BlagoEnv:      acc.BlagoEnv,
		Isolated:      true,
		Syncing:       true,
	}, nil
}

// LogoutCurrentUserBlago deletes the user's on-disk Blagorost session token and clears their ACL.
func (b *BlagoBridge) LogoutCurrentUserBlago(ctx context.Context) error {
	uid := b.CurrentRequestUserID(ctx)
	if uid == "" {
		return nil
	}
	if acc, err := b.store.GetUserBlagoAccount(ctx, uid); err == nil && acc != nil && acc.IsIsolated() {
		matches, _ := filepath.Glob(filepath.Join(acc.BlagoDir, ".blago", "session.*.json"))
		for _, m := range matches {
			_ = os.Remove(m)
		}
		b.mu.Lock()
		if b.userTransports != nil {
			if t, ok := b.userTransports[uid]; ok {
				t.Close()
				delete(b.userTransports, uid)
			}
		}
		b.mu.Unlock()
	}
	return b.store.MarkUserBlagoSessionStatus(ctx, uid, "unlinked")
}

// SyncUserBlago runs `blago pull` inside the user's isolated directory under their personal token,
// updates their exact allowed_project_ids/allowed_component_ids from what Blagorost returned,
// and merges the fresh entities into the shared Conveyor store for team collaboration.
func (b *BlagoBridge) SyncUserBlago(ctx context.Context, userID string) (int, error) {
	acc, err := b.store.GetUserBlagoAccount(ctx, userID)
	if err != nil {
		return 0, err
	}
	if acc.BlagoDir == "" || acc.SessionStatus != "active" {
		return 0, fmt.Errorf("требуется вход в Благорост")
	}
	transport := b.getOrCreateUserTransport(acc.UserID, acc.BlagoDir)
	if err := transport.Pull(ctx, ""); err != nil {
		if isBlagoAuthError(err) {
			_ = b.store.MarkUserBlagoSessionStatus(ctx, acc.UserID, "expired")
		}
		_ = b.store.UpdateUserBlagoAccess(ctx, acc.UserID, acc.AllowedProjectIDs(), acc.AllowedComponentIDs(), err.Error())
		return 0, err
	}

	snap, err := ScanBlagoDir(acc.BlagoDir)
	if err != nil {
		return 0, err
	}

	projIDs := make([]string, 0, len(snap.Projects))
	for _, p := range snap.Projects {
		projIDs = append(projIDs, p.BlagoID)
	}
	sort.Strings(projIDs)

	compIDs := make([]string, 0, len(snap.Components))
	for _, c := range snap.Components {
		compIDs = append(compIDs, c.BlagoID)
	}
	sort.Strings(compIDs)

	if err := b.store.UpdateUserBlagoAccess(ctx, acc.UserID, projIDs, compIDs, ""); err != nil {
		return 0, err
	}

	// Merge fresh data into shared Conveyor store (projects, components, artifacts, issues)
	// so collaborators on the same component share one up-to-date pipeline & artifact view.
	for _, p := range snap.Projects {
		if err := b.store.UpsertProject(ctx, p); err != nil {
			return len(projIDs), err
		}
	}
	for _, c := range snap.Components {
		if err := b.store.UpsertComponent(ctx, c); err != nil {
			return len(projIDs), err
		}
	}
	for _, a := range snap.Artifacts {
		if err := b.store.UpsertArtifact(ctx, a); err != nil {
			return len(projIDs), err
		}
	}

	b.mergeSnapshot(snap)
	return len(projIDs), nil
}

func (b *BlagoBridge) mergeSnapshot(incoming *BlagoSnapshot) {
	if incoming == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.snapshot == nil {
		b.snapshot = incoming
		b.lastSyncAt = time.Now().UTC()
		b.lastPullAt = b.lastSyncAt
		b.lastError = ""
		return
	}
	// Merge projects by BlagoID
	projIdx := make(map[string]int, len(b.snapshot.Projects))
	for i, p := range b.snapshot.Projects {
		projIdx[p.BlagoID] = i
	}
	for _, p := range incoming.Projects {
		if idx, ok := projIdx[p.BlagoID]; ok {
			b.snapshot.Projects[idx] = p
		} else {
			projIdx[p.BlagoID] = len(b.snapshot.Projects)
			b.snapshot.Projects = append(b.snapshot.Projects, p)
		}
	}
	// Merge components by BlagoID
	compIdx := make(map[string]int, len(b.snapshot.Components))
	for i, c := range b.snapshot.Components {
		compIdx[c.BlagoID] = i
	}
	for _, c := range incoming.Components {
		if idx, ok := compIdx[c.BlagoID]; ok {
			b.snapshot.Components[idx] = c
		} else {
			compIdx[c.BlagoID] = len(b.snapshot.Components)
			b.snapshot.Components = append(b.snapshot.Components, c)
		}
	}
	// Merge issues by ID
	issueIdx := make(map[string]int, len(b.snapshot.Issues))
	for i, iss := range b.snapshot.Issues {
		issueIdx[iss.ID] = i
	}
	for _, iss := range incoming.Issues {
		if idx, ok := issueIdx[iss.ID]; ok {
			b.snapshot.Issues[idx] = iss
		} else {
			issueIdx[iss.ID] = len(b.snapshot.Issues)
			b.snapshot.Issues = append(b.snapshot.Issues, iss)
		}
	}
	b.lastSyncAt = time.Now().UTC()
	b.lastPullAt = b.lastSyncAt
	b.lastError = ""
}
