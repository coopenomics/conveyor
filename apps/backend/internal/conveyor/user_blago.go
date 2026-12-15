package conveyor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kandev/kandev/internal/auth/authn"
)

// UserBlagoAccount binds a BLAGODEV user (users.id) to their Blagorost username & session state.
type UserBlagoAccount struct {
	UserID        string `db:"user_id" json:"user_id"`
	BlagoUsername string `db:"blago_username" json:"blago_username"`
	BlagoCoopname string `db:"blago_coopname" json:"blago_coopname"`
	BlagoEnv      string `db:"blago_env" json:"blago_env"`
	BlagoDir      string `db:"blago_dir" json:"blago_dir"`
	SessionStatus string `db:"session_status" json:"session_status"` // active | expired | unlinked
	LinkedAt      string `db:"linked_at" json:"linked_at"`
	UpdatedAt     string `db:"updated_at" json:"updated_at"`
}

// GetUserBlagoAccount returns the Blagorost binding for a BLAGODEV user_id.
func (s *Store) GetUserBlagoAccount(ctx context.Context, userID string) (*UserBlagoAccount, error) {
	var acc UserBlagoAccount
	err := s.reader.GetContext(ctx, &acc, `
		SELECT user_id, blago_username, blago_coopname, blago_env, blago_dir,
		       session_status, linked_at, updated_at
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
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO conveyor_user_blago_accounts (
			user_id, blago_username, blago_coopname, blago_env, blago_dir,
			session_status, linked_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			blago_username = excluded.blago_username,
			blago_coopname = excluded.blago_coopname,
			blago_env = excluded.blago_env,
			blago_dir = excluded.blago_dir,
			session_status = excluded.session_status,
			updated_at = excluded.updated_at
	`, acc.UserID, acc.BlagoUsername, acc.BlagoCoopname, acc.BlagoEnv, acc.BlagoDir,
		acc.SessionStatus, acc.LinkedAt, acc.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &acc, nil
}

// MarkUserBlagoSessionStatus updates session_status (e.g. "expired" or "unlinked").
func (s *Store) MarkUserBlagoSessionStatus(ctx context.Context, userID, status string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.writer.ExecContext(ctx, `
		UPDATE conveyor_user_blago_accounts
		SET session_status = ?, updated_at = ?
		WHERE user_id = ?
	`, status, now, userID)
	return err
}

// CurrentRequestUserID resolves the authenticated BLAGODEV user_id from Gin or context,
// falling back to the primary non-synthetic admin user when called from background/MCP context.
func (b *BlagoBridge) CurrentRequestUserID(ctx context.Context) string {
	if id, ok := authn.IdentityFromContext(ctx); ok && id.UserID != "" && !id.Synthetic {
		return id.UserID
	}
	// Fallback: primary real user in BLAGODEV users table (single-owner or background automation)
	var uid string
	if err := b.store.reader.GetContext(ctx, &uid, `
		SELECT id FROM users ORDER BY created_at ASC LIMIT 1
	`); err == nil && uid != "" {
		return uid
	}
	return ""
}

// CurrentUserBlagoUsername returns the linked Blagorost username for the current user,
// falling back to the active local blago CLI profile if not yet explicitly linked.
func (b *BlagoBridge) CurrentUserBlagoUsername(ctx context.Context) string {
	if uid := b.CurrentRequestUserID(ctx); uid != "" {
		if acc, err := b.store.GetUserBlagoAccount(ctx, uid); err == nil && acc != nil && acc.SessionStatus == "active" && acc.BlagoUsername != "" {
			return acc.BlagoUsername
		}
	}
	return b.blagoActiveUsername()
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

// LinkCurrentUserBlago binds the authenticated BLAGODEV user to their Blagorost username.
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
