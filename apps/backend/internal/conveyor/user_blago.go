package conveyor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kandev/kandev/internal/auth/authn"
)

// UserBlagoAccount binds a BLAGODEV user (users.id) to their isolated Blagorost workspace,
// session state, and the exact project/component IDs returned by Blagorost for their credentials.
type UserBlagoAccount struct {
	UserID                  string `db:"user_id" json:"user_id"`
	BlagoUsername           string `db:"blago_username" json:"blago_username"`
	BlagoCoopname           string `db:"blago_coopname" json:"blago_coopname"`
	BlagoEnv                string `db:"blago_env" json:"blago_env"`
	BlagoDir                string `db:"blago_dir" json:"blago_dir"`
	SessionStatus           string `db:"session_status" json:"session_status"` // active | expired | unlinked
	AllowedProjectIDsJSON   string `db:"allowed_project_ids" json:"-"`
	AllowedComponentIDsJSON string `db:"allowed_component_ids" json:"-"`
	LastPullAt              string `db:"last_pull_at" json:"last_pull_at,omitempty"`
	LastError               string `db:"last_error" json:"last_error,omitempty"`
	LinkedAt                string `db:"linked_at" json:"linked_at"`
	UpdatedAt               string `db:"updated_at" json:"updated_at"`
}

// AllowedProjectIDs returns the parsed slice of project Blago IDs accessible to this user.
func (a *UserBlagoAccount) AllowedProjectIDs() []string {
	if a == nil || strings.TrimSpace(a.AllowedProjectIDsJSON) == "" {
		return nil
	}
	var ids []string
	_ = json.Unmarshal([]byte(a.AllowedProjectIDsJSON), &ids)
	return ids
}

// AllowedComponentIDs returns the parsed slice of component Blago IDs accessible to this user.
func (a *UserBlagoAccount) AllowedComponentIDs() []string {
	if a == nil || strings.TrimSpace(a.AllowedComponentIDsJSON) == "" {
		return nil
	}
	var ids []string
	_ = json.Unmarshal([]byte(a.AllowedComponentIDsJSON), &ids)
	return ids
}

// IsIsolated reports whether this account uses its own isolated per-user Blagorost directory.
func (a *UserBlagoAccount) IsIsolated() bool {
	return a != nil && strings.Contains(a.BlagoDir, "blago-users")
}

// GetUserBlagoAccount returns the Blagorost binding for a BLAGODEV user_id.
func (s *Store) GetUserBlagoAccount(ctx context.Context, userID string) (*UserBlagoAccount, error) {
	var acc UserBlagoAccount
	err := s.reader.GetContext(ctx, &acc, `
		SELECT user_id, blago_username, blago_coopname, blago_env, blago_dir,
		       session_status, allowed_project_ids, allowed_component_ids,
		       last_pull_at, last_error, linked_at, updated_at
		FROM conveyor_user_blago_accounts
		WHERE user_id = ?
	`, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &acc, nil
}

// UpsertUserBlagoAccount links or updates a BLAGODEV user's Blagorost account binding.
func (s *Store) UpsertUserBlagoAccount(ctx context.Context, acc UserBlagoAccount) (*UserBlagoAccount, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	if acc.LinkedAt == "" {
		acc.LinkedAt = now
	}
	acc.UpdatedAt = now
	if acc.BlagoCoopname == "" {
		acc.BlagoCoopname = "voskhod"
	}
	if acc.BlagoEnv == "" {
		acc.BlagoEnv = "production"
	}
	if acc.SessionStatus == "" {
		acc.SessionStatus = "active"
	}
	if strings.TrimSpace(acc.AllowedProjectIDsJSON) == "" {
		acc.AllowedProjectIDsJSON = "[]"
	}
	if strings.TrimSpace(acc.AllowedComponentIDsJSON) == "" {
		acc.AllowedComponentIDsJSON = "[]"
	}
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO conveyor_user_blago_accounts (
			user_id, blago_username, blago_coopname, blago_env, blago_dir,
			session_status, allowed_project_ids, allowed_component_ids,
			last_pull_at, last_error, linked_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			blago_username = excluded.blago_username,
			blago_coopname = excluded.blago_coopname,
			blago_env = excluded.blago_env,
			blago_dir = excluded.blago_dir,
			session_status = excluded.session_status,
			allowed_project_ids = CASE
				WHEN excluded.allowed_project_ids != '[]' THEN excluded.allowed_project_ids
				ELSE conveyor_user_blago_accounts.allowed_project_ids
			END,
			allowed_component_ids = CASE
				WHEN excluded.allowed_component_ids != '[]' THEN excluded.allowed_component_ids
				ELSE conveyor_user_blago_accounts.allowed_component_ids
			END,
			last_pull_at = CASE
				WHEN excluded.last_pull_at != '' THEN excluded.last_pull_at
				ELSE conveyor_user_blago_accounts.last_pull_at
			END,
			last_error = excluded.last_error,
			updated_at = excluded.updated_at
	`, acc.UserID, acc.BlagoUsername, acc.BlagoCoopname, acc.BlagoEnv, acc.BlagoDir,
		acc.SessionStatus, acc.AllowedProjectIDsJSON, acc.AllowedComponentIDsJSON,
		acc.LastPullAt, acc.LastError, acc.LinkedAt, acc.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return s.GetUserBlagoAccount(ctx, acc.UserID)
}

// UpdateUserBlagoAccess records the exact project/component IDs pulled under this user's token.
func (s *Store) UpdateUserBlagoAccess(ctx context.Context, userID string, projectIDs, componentIDs []string, lastErr string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	pJSON, _ := json.Marshal(projectIDs)
	cJSON, _ := json.Marshal(componentIDs)
	if projectIDs == nil {
		pJSON = []byte("[]")
	}
	if componentIDs == nil {
		cJSON = []byte("[]")
	}
	_, err := s.writer.ExecContext(ctx, `
		UPDATE conveyor_user_blago_accounts
		SET allowed_project_ids = ?, allowed_component_ids = ?, last_pull_at = ?, last_error = ?, updated_at = ?
		WHERE user_id = ?
	`, string(pJSON), string(cJSON), now, lastErr, now, userID)
	return err
}

// MarkUserBlagoSessionStatus updates session_status (e.g. "expired" or "unlinked").
func (s *Store) MarkUserBlagoSessionStatus(ctx context.Context, userID, status string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if status == "unlinked" {
		_, err := s.writer.ExecContext(ctx, `
			UPDATE conveyor_user_blago_accounts
			SET session_status = ?, allowed_project_ids = '[]', allowed_component_ids = '[]', last_error = '', updated_at = ?
			WHERE user_id = ?
		`, status, now, userID)
		return err
	}
	_, err := s.writer.ExecContext(ctx, `
		UPDATE conveyor_user_blago_accounts
		SET session_status = ?, updated_at = ?
		WHERE user_id = ?
	`, status, now, userID)
	return err
}

// CurrentRequestUserID resolves the authenticated BLAGODEV user_id from Gin or context,
// falling back to the primary admin user when called from background/MCP context.
func (b *BlagoBridge) CurrentRequestUserID(ctx context.Context) string {
	if id, ok := authn.IdentityFromContext(ctx); ok && id.UserID != "" && !id.Synthetic {
		return id.UserID
	}
	var uid string
	if err := b.store.reader.GetContext(ctx, &uid, `
		SELECT id FROM users ORDER BY created_at ASC LIMIT 1
	`); err == nil && uid != "" {
		return uid
	}
	return ""
}

// CurrentUserBlagoAccount returns the Blagorost account record for the current context user, if any.
func (b *BlagoBridge) CurrentUserBlagoAccount(ctx context.Context) *UserBlagoAccount {
	uid := b.CurrentRequestUserID(ctx)
	if uid == "" {
		return nil
	}
	acc, err := b.store.GetUserBlagoAccount(ctx, uid)
	if err != nil {
		return nil
	}
	return acc
}

// CurrentUserBlagoUsername returns the linked Blagorost username for the current user,
// falling back to the active local blago CLI profile if not yet explicitly linked.
func (b *BlagoBridge) CurrentUserBlagoUsername(ctx context.Context) string {
	if acc := b.CurrentUserBlagoAccount(ctx); acc != nil && acc.SessionStatus == "active" && acc.BlagoUsername != "" {
		return acc.BlagoUsername
	}
	return b.blagoActiveUsername()
}

// BlagoDirForContext returns the isolated per-user Blagorost workspace directory when active,
// falling back to the bridge's configured default directory.
func (b *BlagoBridge) BlagoDirForContext(ctx context.Context) string {
	if acc := b.CurrentUserBlagoAccount(ctx); acc != nil && acc.SessionStatus == "active" && strings.TrimSpace(acc.BlagoDir) != "" {
		return acc.BlagoDir
	}
	return b.cfg.BlagoDir
}

// TransportForContext returns the FIFO BlagoTransport bound to the current user's isolated
// Blagorost directory (so blago pull/push always runs under their personal token & permissions).
func (b *BlagoBridge) TransportForContext(ctx context.Context) (BlagoTransport, string) {
	if acc := b.CurrentUserBlagoAccount(ctx); acc != nil && acc.SessionStatus == "active" && acc.IsIsolated() {
		return b.getOrCreateUserTransport(acc.UserID, acc.BlagoDir), acc.BlagoDir
	}
	return b.transport, b.cfg.BlagoDir
}

// CheckProjectAccess verifies that the current user is allowed to access the given project.
// Enforced strictly when the user has an isolated Blagorost session (or is unlinked in multi-user mode).
func (b *BlagoBridge) CheckProjectAccess(ctx context.Context, projectID string) error {
	acc := b.CurrentUserBlagoAccount(ctx)
	if acc == nil || !acc.IsIsolated() {
		return nil
	}
	if acc.SessionStatus != "active" {
		return fmt.Errorf("%w: требуется вход в Благорост", ErrAccessDenied)
	}
	allowed := acc.AllowedProjectIDs()
	if len(allowed) == 0 && acc.LastPullAt == "" {
		return nil
	}
	for _, id := range allowed {
		if id == projectID {
			return nil
		}
	}
	return fmt.Errorf("%w: у пользователя @%s нет доступа к проекту #%s в Благоросте", ErrAccessDenied, acc.BlagoUsername, projectID)
}

// CheckComponentAccess verifies that the current user is allowed to access the given component.
func (b *BlagoBridge) CheckComponentAccess(ctx context.Context, componentID string) error {
	acc := b.CurrentUserBlagoAccount(ctx)
	if acc == nil || !acc.IsIsolated() {
		return nil
	}
	if acc.SessionStatus != "active" {
		return fmt.Errorf("%w: требуется вход в Благорост", ErrAccessDenied)
	}
	allowedComp := acc.AllowedComponentIDs()
	if len(allowedComp) == 0 && len(acc.AllowedProjectIDs()) == 0 && acc.LastPullAt == "" {
		return nil
	}
	for _, id := range allowedComp {
		if id == componentID {
			return nil
		}
	}
	// Also allow if the parent project is in AllowedProjectIDs
	if comp, err := b.store.GetComponent(ctx, componentID); err == nil && comp != nil {
		for _, pid := range acc.AllowedProjectIDs() {
			if pid == comp.ProjectBlagoID {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: у пользователя @%s нет доступа к компоненту #%s в Благоросте", ErrAccessDenied, acc.BlagoUsername, componentID)
}

// FilterProjectsForContext filters the project tree to only projects and components
// returned by Blagorost for the current user's isolated session.
func (b *BlagoBridge) FilterProjectsForContext(ctx context.Context, projects []Project) []Project {
	acc := b.CurrentUserBlagoAccount(ctx)
	if acc == nil || !acc.IsIsolated() {
		return projects
	}
	if acc.SessionStatus != "active" {
		return []Project{}
	}
	if len(acc.AllowedProjectIDs()) == 0 && acc.LastPullAt == "" {
		return projects
	}
	projSet := make(map[string]struct{}, len(acc.AllowedProjectIDs()))
	for _, id := range acc.AllowedProjectIDs() {
		projSet[id] = struct{}{}
	}
	compSet := make(map[string]struct{}, len(acc.AllowedComponentIDs()))
	for _, id := range acc.AllowedComponentIDs() {
		compSet[id] = struct{}{}
	}
	out := make([]Project, 0, len(projects))
	for _, p := range projects {
		if _, ok := projSet[p.BlagoID]; !ok {
			continue
		}
		if len(p.Components) > 0 && len(compSet) > 0 {
			filteredComps := make([]Component, 0, len(p.Components))
			for _, c := range p.Components {
				if _, ok := compSet[c.BlagoID]; ok {
					filteredComps = append(filteredComps, c)
				}
			}
			p.Components = filteredComps
		}
		out = append(out, p)
	}
	return out
}

// FilterPipelinesForContext filters dashboard pipelines to only components accessible to the current user.
func (b *BlagoBridge) FilterPipelinesForContext(ctx context.Context, items []DashboardPipelineItem) []DashboardPipelineItem {
	acc := b.CurrentUserBlagoAccount(ctx)
	if acc == nil || !acc.IsIsolated() {
		return items
	}
	if acc.SessionStatus != "active" {
		return []DashboardPipelineItem{}
	}
	if len(acc.AllowedComponentIDs()) == 0 && len(acc.AllowedProjectIDs()) == 0 && acc.LastPullAt == "" {
		return items
	}
	projSet := make(map[string]struct{}, len(acc.AllowedProjectIDs()))
	for _, id := range acc.AllowedProjectIDs() {
		projSet[id] = struct{}{}
	}
	compSet := make(map[string]struct{}, len(acc.AllowedComponentIDs()))
	for _, id := range acc.AllowedComponentIDs() {
		compSet[id] = struct{}{}
	}
	out := make([]DashboardPipelineItem, 0, len(items))
	for _, item := range items {
		_, okComp := compSet[item.ComponentBlagoID]
		_, okProj := projSet[item.ProjectBlagoID]
		if okComp || okProj {
			out = append(out, item)
		}
	}
	return out
}

// AssignTaskToUser sets the human assignee_user_id on a newly created BLAGODEV task
// so tasks launched from the Conveyor are never left Unassigned.
func (b *BlagoBridge) AssignTaskToUser(ctx context.Context, taskID, userID string) {
	if taskID == "" {
		return
	}
	if userID == "" {
		userID = b.CurrentRequestUserID(ctx)
	}
	if userID == "" {
		return
	}
	_, _ = b.store.writer.ExecContext(ctx, `
		UPDATE tasks SET assignee_user_id = ? WHERE id = ?
	`, userID, taskID)
}

func requestContextWithGinIdentity(c *gin.Context) context.Context {
	ctx := c.Request.Context()
	if id, ok := authn.FromGin(c); ok && id.UserID != "" {
		ctx = authn.WithIdentity(ctx, id)
	}
	return ctx
}

func isBlagoAuthError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "401") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "blago login") ||
		strings.Contains(lower, "сессия") ||
		strings.Contains(lower, "не авторизован")
}

// LinkCurrentUserBlago binds the authenticated BLAGODEV user to their Blagorost username (legacy quick-link).
func (b *BlagoBridge) LinkCurrentUserBlago(ctx context.Context, username, coopname, env string) (*UserBlagoAccount, error) {
	uid := b.CurrentRequestUserID(ctx)
	if uid == "" {
		return nil, fmt.Errorf("conveyor: authenticated user required")
	}
	username = strings.TrimPrefix(strings.TrimSpace(username), "@")
	if username == "" {
		return nil, fmt.Errorf("conveyor: blago_username is required")
	}
	return b.store.UpsertUserBlagoAccount(ctx, UserBlagoAccount{
		UserID:        uid,
		BlagoUsername: username,
		BlagoCoopname: strings.TrimSpace(coopname),
		BlagoEnv:      strings.TrimSpace(env),
		BlagoDir:      b.cfg.BlagoDir,
		SessionStatus: "active",
	})
}
