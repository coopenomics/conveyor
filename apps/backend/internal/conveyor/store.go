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
	"github.com/jmoiron/sqlx"
)

// ErrNotFound is returned when a conveyor entity does not exist.
var ErrNotFound = errors.New("conveyor: not found")

// Store provides SQLite persistence for conveyor_* tables.
type Store struct {
	writer *sqlx.DB
	reader *sqlx.DB
}

// NewStore initializes schema and returns a Store. If reader is nil, writer is used for reads.
func NewStore(writer, reader *sqlx.DB) (*Store, error) {
	if writer == nil {
		return nil, fmt.Errorf("conveyor: nil writer db")
	}
	if reader == nil {
		reader = writer
	}
	if err := InitSchema(writer); err != nil {
		return nil, err
	}
	return &Store{writer: writer, reader: reader}, nil
}

func decodeStringSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func encodeStringSlice(items []string) string {
	if items == nil {
		items = []string{}
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// UpsertProject inserts or updates a Blagorost project while preserving local repo_ids_json.
func (s *Store) UpsertProject(ctx context.Context, p Project) error {
	if p.SyncedAt == "" {
		p.SyncedAt = time.Now().UTC().Format(time.RFC3339)
	}
	repoJSON := p.RepoIDsJSON
	if repoJSON == "" {
		repoJSON = encodeStringSlice(p.RepoIDs)
	}
	_, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		INSERT INTO conveyor_projects (
			blago_id, hash, slug, title, status, description, dir_path, repo_ids_json, synced_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(blago_id) DO UPDATE SET
			hash = excluded.hash,
			slug = excluded.slug,
			title = excluded.title,
			status = excluded.status,
			description = excluded.description,
			dir_path = excluded.dir_path,
			synced_at = excluded.synced_at
	`), p.BlagoID, p.Hash, p.Slug, p.Title, p.Status, p.Description, p.DirPath, repoJSON, p.SyncedAt)
	return err
}

// UpsertComponent inserts or updates a Blagorost component while preserving local coordinator_id,
// master_time_issue_id, and repo_ids_json.
func (s *Store) UpsertComponent(ctx context.Context, c Component) error {
	if c.SyncedAt == "" {
		c.SyncedAt = time.Now().UTC().Format(time.RFC3339)
	}
	repoJSON := c.RepoIDsJSON
	if repoJSON == "" {
		repoJSON = encodeStringSlice(c.RepoIDs)
	}
	_, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		INSERT INTO conveyor_components (
			blago_id, project_blago_id, hash, slug, title, status, description, dir_path,
			coordinator_id, master_time_issue_id, repo_ids_json, synced_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(blago_id) DO UPDATE SET
			project_blago_id = excluded.project_blago_id,
			hash = excluded.hash,
			slug = excluded.slug,
			title = excluded.title,
			status = excluded.status,
			description = excluded.description,
			dir_path = excluded.dir_path,
			synced_at = excluded.synced_at
	`), c.BlagoID, c.ProjectBlagoID, c.Hash, c.Slug, c.Title, c.Status, c.Description, c.DirPath,
		c.CoordinatorID, c.MasterTimeIssueID, repoJSON, c.SyncedAt)
	return err
}

// UpsertArtifact inserts or updates an artifact indexed by file_path.
func (s *Store) UpsertArtifact(ctx context.Context, a Artifact) error {
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	if a.UpdatedAt == "" {
		a.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if a.PublishMode == "" {
		a.PublishMode = PublishModeManual
	}
	if a.PublishStatus == "" {
		a.PublishStatus = PublishStatusDraftLocal
	}
	_, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		INSERT INTO conveyor_artifacts (
			id, scope, scope_id, blago_req_id, kind, title, file_path,
			publish_mode, publish_status, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(file_path) DO UPDATE SET
			scope = excluded.scope,
			scope_id = excluded.scope_id,
			blago_req_id = CASE WHEN excluded.blago_req_id != '' THEN excluded.blago_req_id ELSE conveyor_artifacts.blago_req_id END,
			kind = excluded.kind,
			title = excluded.title,
			publish_status = CASE
				WHEN excluded.blago_req_id != '' THEN 'published'
				ELSE conveyor_artifacts.publish_status
			END,
			updated_at = excluded.updated_at
	`), a.ID, a.Scope, a.ScopeID, a.BlagoReqID, a.Kind, a.Title, a.FilePath,
		a.PublishMode, a.PublishStatus, a.UpdatedAt)
	return err
}

// ListProjects returns all synced projects ordered by numeric/lexicographic blago_id.
func (s *Store) ListProjects(ctx context.Context, includeComponents bool) ([]Project, error) {
	var projects []Project
	if err := s.reader.SelectContext(ctx, &projects, `
		SELECT blago_id, hash, slug, title, status, description, dir_path, repo_ids_json, synced_at
		FROM conveyor_projects
		ORDER BY CAST(blago_id AS INTEGER), blago_id
	`); err != nil {
		return nil, err
	}
	for i := range projects {
		projects[i].RepoIDs = decodeStringSlice(projects[i].RepoIDsJSON)
	}
	if includeComponents && len(projects) > 0 {
		comps, err := s.ListComponents(ctx, "")
		if err != nil {
			return nil, err
		}
		byProj := make(map[string][]Component, len(projects))
		for _, c := range comps {
			byProj[c.ProjectBlagoID] = append(byProj[c.ProjectBlagoID], c)
		}
		for i := range projects {
			projects[i].Components = byProj[projects[i].BlagoID]
		}
	}
	if projects == nil {
		projects = []Project{}
	}
	return projects, nil
}

// GetProject returns a single project by blago_id.
func (s *Store) GetProject(ctx context.Context, blagoID string) (*Project, error) {
	var p Project
	err := s.reader.GetContext(ctx, &p, s.reader.Rebind(`
		SELECT blago_id, hash, slug, title, status, description, dir_path, repo_ids_json, synced_at
		FROM conveyor_projects WHERE blago_id = ?
	`), blagoID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.RepoIDs = decodeStringSlice(p.RepoIDsJSON)
	comps, err := s.ListComponents(ctx, blagoID)
	if err != nil {
		return nil, err
	}
	p.Components = comps
	return &p, nil
}

// ListComponents returns components, optionally filtered by project_blago_id.
func (s *Store) ListComponents(ctx context.Context, projectBlagoID string) ([]Component, error) {
	var comps []Component
	var err error
	if projectBlagoID != "" {
		err = s.reader.SelectContext(ctx, &comps, s.reader.Rebind(`
			SELECT blago_id, project_blago_id, hash, slug, title, status, description, dir_path,
			       coordinator_id, master_time_issue_id, repo_ids_json, synced_at
			FROM conveyor_components
			WHERE project_blago_id = ?
			ORDER BY CAST(blago_id AS INTEGER), blago_id
		`), projectBlagoID)
	} else {
		err = s.reader.SelectContext(ctx, &comps, `
			SELECT blago_id, project_blago_id, hash, slug, title, status, description, dir_path,
			       coordinator_id, master_time_issue_id, repo_ids_json, synced_at
			FROM conveyor_components
			ORDER BY CAST(project_blago_id AS INTEGER), CAST(blago_id AS INTEGER), blago_id
		`)
	}
	if err != nil {
		return nil, err
	}
	for i := range comps {
		comps[i].RepoIDs = decodeStringSlice(comps[i].RepoIDsJSON)
	}
	if comps == nil {
		comps = []Component{}
	}
	return comps, nil
}

// GetComponent returns a single component by blago_id.
func (s *Store) GetComponent(ctx context.Context, blagoID string) (*Component, error) {
	var c Component
	err := s.reader.GetContext(ctx, &c, s.reader.Rebind(`
		SELECT blago_id, project_blago_id, hash, slug, title, status, description, dir_path,
		       coordinator_id, master_time_issue_id, repo_ids_json, synced_at
		FROM conveyor_components WHERE blago_id = ?
	`), blagoID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.RepoIDs = decodeStringSlice(c.RepoIDsJSON)
	return &c, nil
}

// UpdateComponentRepos updates repo_ids_json for a component.
func (s *Store) UpdateComponentRepos(ctx context.Context, blagoID string, repoIDs []string) error {
	res, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		UPDATE conveyor_components SET repo_ids_json = ? WHERE blago_id = ?
	`), encodeStringSlice(repoIDs), blagoID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateComponentCoordinator binds a native Kandev coordinator_id to a component.
func (s *Store) UpdateComponentCoordinator(ctx context.Context, blagoID, coordinatorID string) error {
	res, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		UPDATE conveyor_components SET coordinator_id = ? WHERE blago_id = ?
	`), coordinatorID, blagoID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateComponentMasterTimeIssue records the technical Master time issue ID on a component.
func (s *Store) UpdateComponentMasterTimeIssue(ctx context.Context, blagoID, issueID string) error {
	res, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		UPDATE conveyor_components SET master_time_issue_id = ? WHERE blago_id = ?
	`), issueID, blagoID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListArtifacts queries artifacts with optional scope, scope_id, and substring filter.
func (s *Store) ListArtifacts(ctx context.Context, scope, scopeID, query string) ([]Artifact, error) {
	var args []any
	var conds []string
	if scope != "" {
		conds = append(conds, "scope = ?")
		args = append(args, scope)
	}
	if scopeID != "" {
		conds = append(conds, "scope_id = ?")
		args = append(args, scopeID)
	}
	if strings.TrimSpace(query) != "" {
		like := "%" + strings.ToLower(strings.TrimSpace(query)) + "%"
		conds = append(conds, "(LOWER(title) LIKE ? OR LOWER(file_path) LIKE ? OR LOWER(kind) LIKE ?)")
		args = append(args, like, like, like)
	}
	q := `SELECT id, scope, scope_id, blago_req_id, kind, title, file_path, publish_mode, publish_status, updated_at
	      FROM conveyor_artifacts`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY updated_at DESC, title ASC"

	var items []Artifact
	if err := s.reader.SelectContext(ctx, &items, s.reader.Rebind(q), args...); err != nil {
		return nil, err
	}
	if items == nil {
		items = []Artifact{}
	}
	return items, nil
}

// GetArtifact fetches an artifact by its conveyor id or blago_req_id.
func (s *Store) GetArtifact(ctx context.Context, id string) (*Artifact, error) {
	var a Artifact
	err := s.reader.GetContext(ctx, &a, s.reader.Rebind(`
		SELECT id, scope, scope_id, blago_req_id, kind, title, file_path, publish_mode, publish_status, updated_at
		FROM conveyor_artifacts
		WHERE id = ? OR blago_req_id = ?
		LIMIT 1
	`), id, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// UpdateArtifactPublishStatus updates publish_status (and optionally blago_req_id).
func (s *Store) UpdateArtifactPublishStatus(ctx context.Context, id string, status PublishStatus, blagoReqID string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		UPDATE conveyor_artifacts
		SET publish_status = ?,
		    blago_req_id = CASE WHEN ? != '' THEN ? ELSE blago_req_id END,
		    updated_at = ?
		WHERE id = ?
	`), status, blagoReqID, blagoReqID, now, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateRelease inserts a new release for a component.
func (s *Store) CreateRelease(ctx context.Context, r Release) (*Release, error) {
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	if r.Stage == "" {
		r.Stage = StageDev
	}
	if !ValidReleaseStage(r.Stage) {
		return nil, fmt.Errorf("conveyor: invalid release stage %q", r.Stage)
	}
	if r.CreatedAt == "" {
		r.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		INSERT INTO conveyor_releases (id, component_blago_id, name, stage, workflow_id, created_at, released_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`), r.ID, r.ComponentBlagoID, r.Name, r.Stage, r.WorkflowID, r.CreatedAt, r.ReleasedAt)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ListReleases returns all releases for a component along with their linked tasks.
func (s *Store) ListReleases(ctx context.Context, componentBlagoID string) ([]Release, error) {
	var releases []Release
	if err := s.reader.SelectContext(ctx, &releases, s.reader.Rebind(`
		SELECT id, component_blago_id, name, stage, workflow_id, created_at, released_at
		FROM conveyor_releases
		WHERE component_blago_id = ?
		ORDER BY created_at DESC
	`), componentBlagoID); err != nil {
		return nil, err
	}
	for i := range releases {
		tasks, err := s.ListReleaseTasks(ctx, releases[i].ID)
		if err != nil {
			return nil, err
		}
		releases[i].Tasks = tasks
	}
	if releases == nil {
		releases = []Release{}
	}
	return releases, nil
}

// UpdateReleaseStage transitions a release to a new stage.
func (s *Store) UpdateReleaseStage(ctx context.Context, releaseID string, stage ReleaseStage) error {
	if !ValidReleaseStage(stage) {
		return fmt.Errorf("conveyor: invalid release stage %q", stage)
	}
	releasedAt := ""
	if stage == StageDone {
		releasedAt = time.Now().UTC().Format(time.RFC3339)
	}
	res, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		UPDATE conveyor_releases
		SET stage = ?,
		    released_at = CASE WHEN ? != '' THEN ? ELSE released_at END
		WHERE id = ?
	`), stage, releasedAt, releasedAt, releaseID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// AttachReleaseTask links a Kandev task and Blagorost issue to a release.
func (s *Store) AttachReleaseTask(ctx context.Context, rt ReleaseTask) error {
	_, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		INSERT INTO conveyor_release_tasks (release_id, kandev_task_id, blago_issue_id)
		VALUES (?, ?, ?)
		ON CONFLICT(release_id, kandev_task_id) DO UPDATE SET
			blago_issue_id = excluded.blago_issue_id
	`), rt.ReleaseID, rt.KandevTaskID, rt.BlagoIssueID)
	return err
}

// ListReleaseTasks returns all tasks attached to a release.
func (s *Store) ListReleaseTasks(ctx context.Context, releaseID string) ([]ReleaseTask, error) {
	var tasks []ReleaseTask
	if err := s.reader.SelectContext(ctx, &tasks, s.reader.Rebind(`
		SELECT release_id, kandev_task_id, blago_issue_id
		FROM conveyor_release_tasks
		WHERE release_id = ?
		ORDER BY blago_issue_id, kandev_task_id
	`), releaseID); err != nil {
		return nil, err
	}
	if tasks == nil {
		tasks = []ReleaseTask{}
	}
	return tasks, nil
}

// CreateMasterTimeLog records a new Master time log entry.
func (s *Store) CreateMasterTimeLog(ctx context.Context, entry MasterTimeLog) (*MasterTimeLog, error) {
	if entry.ID == "" {
		entry.ID = uuid.NewString()
	}
	if entry.StartedAt == "" {
		entry.StartedAt = time.Now().UTC().Format(time.RFC3339)
	}
	synced := 0
	if entry.SyncedToBlago {
		synced = 1
	}
	_, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		INSERT INTO conveyor_master_time_logs (
			id, component_blago_id, user_id, blago_issue_id, started_at, stopped_at, minutes, note, synced_to_blago
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), entry.ID, entry.ComponentBlagoID, entry.UserID, entry.BlagoIssueID,
		entry.StartedAt, entry.StoppedAt, entry.Minutes, entry.Note, synced)
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// ListMasterTimeLogs lists time logs for a component.
func (s *Store) ListMasterTimeLogs(ctx context.Context, componentBlagoID string) ([]MasterTimeLog, error) {
	var logs []MasterTimeLog
	if err := s.reader.SelectContext(ctx, &logs, s.reader.Rebind(`
		SELECT id, component_blago_id, user_id, blago_issue_id, started_at, stopped_at, minutes, note, synced_to_blago
		FROM conveyor_master_time_logs
		WHERE component_blago_id = ?
		ORDER BY started_at DESC
	`), componentBlagoID); err != nil {
		return nil, err
	}
	if logs == nil {
		logs = []MasterTimeLog{}
	}
	return logs, nil
}

// GetActiveMasterTimeLog returns the currently running timer for a component, if any.
func (s *Store) GetActiveMasterTimeLog(ctx context.Context, componentBlagoID string) (*MasterTimeLog, error) {
	var entry MasterTimeLog
	err := s.reader.GetContext(ctx, &entry, s.reader.Rebind(`
		SELECT id, component_blago_id, user_id, blago_issue_id, started_at, stopped_at, minutes, note, synced_to_blago
		FROM conveyor_master_time_logs
		WHERE component_blago_id = ? AND stopped_at = ''
		ORDER BY started_at DESC
		LIMIT 1
	`), componentBlagoID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// GetAnyActiveMasterTimeLog returns the single globally running Master timer across all components, if any.
func (s *Store) GetAnyActiveMasterTimeLog(ctx context.Context) (*MasterTimeLog, error) {
	var entry MasterTimeLog
	err := s.reader.GetContext(ctx, &entry, `
		SELECT id, component_blago_id, user_id, blago_issue_id, started_at, stopped_at, minutes, note, synced_to_blago
		FROM conveyor_master_time_logs
		WHERE stopped_at = ''
		ORDER BY started_at DESC
		LIMIT 1
	`)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// FinishMasterTimeLog completes a Master time session and stores its Blagorost sync state.
func (s *Store) FinishMasterTimeLog(ctx context.Context, id, blagoIssueID, stoppedAt string, minutes int, note string, synced bool) error {
	syncedInt := 0
	if synced {
		syncedInt = 1
	}
	_, err := s.writer.ExecContext(ctx, s.writer.Rebind(`
		UPDATE conveyor_master_time_logs
		SET blago_issue_id = CASE WHEN ? != '' THEN ? ELSE blago_issue_id END,
		    stopped_at = ?,
		    minutes = ?,
		    note = ?,
		    synced_to_blago = ?
		WHERE id = ?
	`), blagoIssueID, blagoIssueID, stoppedAt, minutes, note, syncedInt, id)
	return err
}
