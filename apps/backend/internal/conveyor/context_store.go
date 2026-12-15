package conveyor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ErrAccessDenied is returned when the caller does not have Blagorost ACL access to a project's chat/meetings.
var ErrAccessDenied = errors.New("conveyor: access denied to project context")

// ChatMessageFile represents one day's messages file in <project>/messages/YYYY-MM-DD.md.
type ChatMessageFile struct {
	Date    string `json:"date"`
	File    string `json:"file"`
	Content string `json:"content"`
}

// MeetingEntry describes a call transcription or memo file in meetings/.
type MeetingEntry struct {
	Name      string `json:"name"`
	Date      string `json:"date"`
	IsMemo    bool   `json:"is_memo"`
	SizeBytes int64  `json:"size_bytes"`
	FilePath  string `json:"file_path"`
	Content   string `json:"content,omitempty"`
}

// blagoActiveUsername reads the active blago CLI profile username from .blago/config.json (if present).
func (b *BlagoBridge) blagoActiveUsername() string {
	if b.cfg.BlagoDir == "" {
		return ""
	}
	for _, candidate := range []string{
		filepath.Join(b.cfg.BlagoDir, ".blago", "config.json"),
		filepath.Join(b.cfg.BlagoDir, ".blago", "session.json"),
	} {
		data, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		var cfg map[string]any
		if err := json.Unmarshal(data, &cfg); err != nil {
			continue
		}
		for _, k := range []string{"username", "user", "account"} {
			if s, ok := cfg[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

// checkProjectContextACL verifies that the caller (if specified) matches the active blago profile
// that pulled the project's messages/ and meetings/. Because blago CLI only pulls rooms/messages
// accessible to the authenticated user's token, a different user must not read them.
func (b *BlagoBridge) checkProjectContextACL(aclUser string) error {
	aclUser = strings.TrimSpace(aclUser)
	if aclUser == "" {
		return nil
	}
	active := b.blagoActiveUsername()
	if active == "" {
		return nil
	}
	if !strings.EqualFold(aclUser, active) {
		return fmt.Errorf("%w: user %q does not match active blago profile %q", ErrAccessDenied, aclUser, active)
	}
	return nil
}

func (b *BlagoBridge) projectDirForContext(ctx context.Context, proj *Project) string {
	if acc := b.CurrentUserBlagoAccount(ctx); acc != nil && acc.SessionStatus == "active" && acc.IsIsolated() {
		if proj.Slug != "" {
			candidate := filepath.Join(acc.BlagoDir, proj.Slug)
			if st, err := os.Stat(candidate); err == nil && st.IsDir() {
				return candidate
			}
		}
		matches, _ := filepath.Glob(filepath.Join(acc.BlagoDir, proj.BlagoID+"-*"))
		for _, m := range matches {
			if st, err := os.Stat(m); err == nil && st.IsDir() {
				return m
			}
		}
		return filepath.Join(acc.BlagoDir, proj.Slug)
	}
	return proj.DirPath
}

// QueryProjectChat reads project chat messages from <project>/messages/*.md for the last `days` days,
// optionally filtering lines/blocks by substring `query`. Kept strictly separate from conveyor_artifacts.
func (b *BlagoBridge) QueryProjectChat(ctx context.Context, projectID string, days int, query string, aclUser string) ([]ChatMessageFile, error) {
	if err := b.checkProjectContextACL(aclUser); err != nil {
		return nil, err
	}
	if err := b.CheckProjectAccess(ctx, projectID); err != nil {
		return nil, err
	}
	proj, err := b.store.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if days <= 0 {
		days = 7
	}
	if days > 90 {
		days = 90
	}

	msgDir := filepath.Join(b.projectDirForContext(ctx, proj), "messages")
	entries, err := os.ReadDir(msgDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []ChatMessageFile{}, nil
		}
		return nil, err
	}

	cutoff := time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02")
	lowerQuery := strings.ToLower(strings.TrimSpace(query))

	var files []ChatMessageFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			continue
		}
		dateStr := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		if len(dateStr) >= 10 && dateStr[:10] < cutoff {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(msgDir, entry.Name()))
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(raw))
		if text == "" {
			continue
		}
		if lowerQuery != "" && !strings.Contains(strings.ToLower(text), lowerQuery) {
			continue
		}
		files = append(files, ChatMessageFile{
			Date:    dateStr,
			File:    entry.Name(),
			Content: text,
		})
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].Date > files[j].Date
	})
	if files == nil {
		files = []ChatMessageFile{}
	}
	return files, nil
}

// ListProjectMeetings lists meeting transcriptions and memos under <project>/meetings/
// (and optionally reads a single meeting if meetingName is provided).
func (b *BlagoBridge) ListProjectMeetings(ctx context.Context, projectID, meetingName, aclUser string) ([]MeetingEntry, error) {
	if err := b.checkProjectContextACL(aclUser); err != nil {
		return nil, err
	}
	if err := b.CheckProjectAccess(ctx, projectID); err != nil {
		return nil, err
	}
	proj, err := b.store.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}

	meetDir := filepath.Join(b.projectDirForContext(ctx, proj), "meetings")
	entries, err := os.ReadDir(meetDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []MeetingEntry{}, nil
		}
		return nil, err
	}

	meetingName = strings.TrimSpace(meetingName)
	if meetingName != "" && (strings.Contains(meetingName, "/") || strings.Contains(meetingName, "\\") || strings.Contains(meetingName, "..")) {
		return nil, fmt.Errorf("conveyor: invalid meeting name %q", meetingName)
	}

	var out []MeetingEntry
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			continue
		}
		if meetingName != "" && entry.Name() != meetingName {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		fullPath := filepath.Join(meetDir, entry.Name())
		dateStr := entry.Name()
		if len(dateStr) >= 10 {
			dateStr = dateStr[:10]
		}
		item := MeetingEntry{
			Name:      entry.Name(),
			Date:      dateStr,
			IsMemo:    strings.HasSuffix(strings.ToLower(entry.Name()), ".memo.md"),
			SizeBytes: info.Size(),
			FilePath:  fullPath,
		}
		if meetingName != "" {
			if raw, err := os.ReadFile(fullPath); err == nil {
				item.Content = strings.TrimSpace(string(raw))
			}
		}
		out = append(out, item)
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Name > out[j].Name
	})
	if out == nil {
		out = []MeetingEntry{}
	}
	return out, nil
}
