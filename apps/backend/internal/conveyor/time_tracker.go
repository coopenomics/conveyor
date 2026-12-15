package conveyor

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"time"
)

// MasterTimeSummary returns the active timer, total logged minutes, and history for a component.
type MasterTimeSummary struct {
	ComponentBlagoID  string          `json:"component_blago_id"`
	MasterTimeIssueID string          `json:"master_time_issue_id"`
	ActiveLog         *MasterTimeLog  `json:"active_log"`
	TotalMinutes      int             `json:"total_minutes"`
	Logs              []MasterTimeLog `json:"logs"`
}

// GetMasterTimeSummary returns Master time tracking state for a component.
func (b *BlagoBridge) GetMasterTimeSummary(ctx context.Context, componentID string) (*MasterTimeSummary, error) {
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	logs, err := b.store.ListMasterTimeLogs(ctx, comp.BlagoID)
	if err != nil {
		return nil, err
	}
	var active *MasterTimeLog
	total := 0
	for i := range logs {
		total += logs[i].Minutes
		if logs[i].StoppedAt == "" && active == nil {
			cp := logs[i]
			active = &cp
		}
	}
	return &MasterTimeSummary{
		ComponentBlagoID:  comp.BlagoID,
		MasterTimeIssueID: comp.MasterTimeIssueID,
		ActiveLog:         active,
		TotalMinutes:      total,
		Logs:              logs,
	}, nil
}

// GlobalActiveMasterTimer describes the single globally running Master timer across all components.
type GlobalActiveMasterTimer struct {
	ActiveLog      *MasterTimeLog `json:"active_log"`
	ComponentTitle string         `json:"component_title,omitempty"`
	ProjectBlagoID string         `json:"project_blago_id,omitempty"`
	ProjectTitle   string         `json:"project_title,omitempty"`
}

// GetGlobalActiveMasterTimer returns whichever Master timer is currently running across all components.
func (b *BlagoBridge) GetGlobalActiveMasterTimer(ctx context.Context) (*GlobalActiveMasterTimer, error) {
	active, err := b.store.GetAnyActiveMasterTimeLog(ctx)
	if err != nil {
		return &GlobalActiveMasterTimer{ActiveLog: nil}, nil
	}
	res := &GlobalActiveMasterTimer{ActiveLog: active}
	if comp, cerr := b.store.GetComponent(ctx, active.ComponentBlagoID); cerr == nil && comp != nil {
		res.ComponentTitle = comp.Title
		res.ProjectBlagoID = comp.ProjectBlagoID
		if proj, perr := b.store.GetProject(ctx, comp.ProjectBlagoID); perr == nil && proj != nil {
			res.ProjectTitle = proj.Title
		}
	}
	return res, nil
}

// StartMasterTimer begins a new Master coordination timer for a component (idempotent if already running).
// If another component has an active timer, it is stopped and logged automatically first so only one
// global Master timer runs at a time.
func (b *BlagoBridge) StartMasterTimer(ctx context.Context, componentID, userID string) (*MasterTimeLog, error) {
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	if active, err := b.store.GetActiveMasterTimeLog(ctx, comp.BlagoID); err == nil && active != nil {
		return active, nil
	}
	// Auto-stop any active timer on another component so only one Master timer runs globally.
	if other, err := b.store.GetAnyActiveMasterTimeLog(ctx); err == nil && other != nil && other.ComponentBlagoID != comp.BlagoID {
		_, _ = b.StopMasterTimer(ctx, other.ComponentBlagoID, "Автостоп при переключении на компонент #"+comp.BlagoID, 0)
	}
	if strings.TrimSpace(userID) == "" {
		userID = b.CurrentUserBlagoUsername(ctx)
		if userID == "" {
			userID = "master"
		}
	}
	return b.store.CreateMasterTimeLog(ctx, MasterTimeLog{
		ComponentBlagoID: comp.BlagoID,
		UserID:           userID,
		BlagoIssueID:     comp.MasterTimeIssueID,
		StartedAt:        time.Now().UTC().Format(time.RFC3339),
	})
}

// LogManualMasterTime records explicit hours/minutes directly into the component's Master production task
// without stopping any currently running timer.
func (b *BlagoBridge) LogManualMasterTime(ctx context.Context, componentID, note string, minutes int) (*MasterTimeSummary, error) {
	if minutes <= 0 {
		return nil, fmt.Errorf("укажите положительное количество минут")
	}
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	user := b.CurrentUserBlagoUsername(ctx)
	if user == "" {
		user = "master"
	}
	created, err := b.store.CreateMasterTimeLog(ctx, MasterTimeLog{
		ComponentBlagoID: comp.BlagoID,
		UserID:           user,
		BlagoIssueID:     comp.MasterTimeIssueID,
		StartedAt:        nowStr,
		StoppedAt:        nowStr,
		Minutes:          minutes,
		Note:             strings.TrimSpace(note),
	})
	if err != nil {
		return nil, err
	}
	issueID, _, synced := b.ensureAndLogMasterIssue(ctx, comp, minutes, strings.TrimSpace(note), now)
	if err := b.store.FinishMasterTimeLog(ctx, created.ID, issueID, nowStr, minutes, strings.TrimSpace(note), synced); err != nil {
		return nil, err
	}
	return b.GetMasterTimeSummary(ctx, comp.BlagoID)
}

// StopMasterTimer stops the running timer (or logs explicit manualMinutes), ensures the technical
// `[MASTER] Координация компонента: <Название>` issue exists in Blagorost, records the hours into it,
// and pushes via the serialized FIFO BlagoTransport.
func (b *BlagoBridge) StopMasterTimer(ctx context.Context, componentID, note string, manualMinutes int) (*MasterTimeSummary, error) {
	comp, err := b.store.GetComponent(ctx, componentID)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)

	active, _ := b.store.GetActiveMasterTimeLog(ctx, comp.BlagoID)
	minutes := manualMinutes
	var logID string

	if active != nil {
		logID = active.ID
		if minutes <= 0 {
			if started, perr := time.Parse(time.RFC3339, active.StartedAt); perr == nil {
				diff := now.Sub(started).Minutes()
				minutes = int(math.Ceil(diff))
			}
			if minutes < 1 {
				minutes = 1
			}
		}
	} else {
		if minutes <= 0 {
			return nil, fmt.Errorf("conveyor: no active timer and minutes <= 0")
		}
		user := b.CurrentUserBlagoUsername(ctx)
		if user == "" {
			user = "master"
		}
		created, err := b.store.CreateMasterTimeLog(ctx, MasterTimeLog{
			ComponentBlagoID: comp.BlagoID,
			UserID:           user,
			BlagoIssueID:     comp.MasterTimeIssueID,
			StartedAt:        nowStr,
			StoppedAt:        nowStr,
			Minutes:          minutes,
			Note:             strings.TrimSpace(note),
		})
		if err != nil {
			return nil, err
		}
		logID = created.ID
	}

	// Ensure technical Master coordination issue exists in Blagorost
	issueID, issuePath, synced := b.ensureAndLogMasterIssue(ctx, comp, minutes, strings.TrimSpace(note), now)

	if err := b.store.FinishMasterTimeLog(ctx, logID, issueID, nowStr, minutes, strings.TrimSpace(note), synced); err != nil {
		return nil, err
	}
	_ = issuePath
	return b.GetMasterTimeSummary(ctx, comp.BlagoID)
}

func (b *BlagoBridge) ensureAndLogMasterIssue(ctx context.Context, comp *Component, minutes int, note string, ts time.Time) (string, string, bool) {
	masterTitle := fmt.Sprintf("Управление производством: %s", comp.Title)
	issueID := strings.TrimSpace(comp.MasterTimeIssueID)

	findIssue := func(id, title string) *BlagoIssue {
		for _, iss := range b.ListIssues("", comp.BlagoID) {
			if id != "" && strings.EqualFold(iss.ID, id) {
				cp := iss
				return &cp
			}
			if title != "" && strings.EqualFold(strings.TrimSpace(iss.Title), title) {
				cp := iss
				return &cp
			}
		}
		return nil
	}

	transport, _ := b.TransportForContext(ctx)
	found := findIssue(issueID, masterTitle)
	if found == nil && transport != nil {
		desc := fmt.Sprintf(
			"Единая задача учёта времени Мастера по управлению производством компонента #%s «%s».\n"+
				"Находится в работе до завершения компонента. Время агентов-исполнителей сюда не записывается.",
			comp.BlagoID, comp.Title,
		)
		if _, err := transport.CreateIssue(ctx, comp.BlagoID, masterTitle, desc); err == nil {
			if acc := b.CurrentUserBlagoAccount(ctx); acc != nil && acc.IsIsolated() {
				if snap, serr := ScanBlagoDir(acc.BlagoDir); serr == nil {
					b.mergeSnapshot(snap)
				}
			} else {
				_ = b.ScanAndSync(ctx)
			}
			found = findIssue("", masterTitle)
		}
	}

	if found == nil {
		return issueID, "", false
	}

	if comp.MasterTimeIssueID != found.ID {
		_ = b.store.UpdateComponentMasterTimeIssue(ctx, comp.BlagoID, found.ID)
	}

	if found.FilePath == "" {
		return found.ID, "", false
	}

	// Ensure the single Master production task stays IN_PROGRESS and append time entry
	hours := float64(minutes) / 60.0
	line := fmt.Sprintf("\n- **%s** — %d мин (%.2f ч)", ts.Format("2006-01-02 15:04 UTC"), minutes, hours)
	if note != "" {
		line += ": " + note
	}
	raw, err := os.ReadFile(found.FilePath)
	if err != nil {
		return found.ID, found.FilePath, false
	}
	text := string(raw)
	if strings.EqualFold(found.Status, "BACKLOG") || strings.EqualFold(found.Status, "TODO") {
		text = statusLineRe.ReplaceAllString(text, "status: IN_PROGRESS")
	}
	updated := strings.TrimRight(text, "\n") + line + "\n"
	if err := os.WriteFile(found.FilePath, []byte(updated), 0o644); err != nil {
		return found.ID, found.FilePath, false
	}

	if transport != nil {
		if err := transport.PushPaths(ctx, []string{found.ID}); err != nil {
			if isBlagoAuthError(err) {
				if uid := b.CurrentRequestUserID(ctx); uid != "" {
					_ = b.store.MarkUserBlagoSessionStatus(ctx, uid, "expired")
				}
			}
			return found.ID, found.FilePath, false
		}
		if acc := b.CurrentUserBlagoAccount(ctx); acc != nil && acc.IsIsolated() {
			if snap, serr := ScanBlagoDir(acc.BlagoDir); serr == nil {
				b.mergeSnapshot(snap)
			}
		} else {
			_ = b.ScanAndSync(ctx)
		}
		return found.ID, found.FilePath, true
	}
	return found.ID, found.FilePath, false
}
