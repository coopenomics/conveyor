package conveyor

import "time"

// ReleaseStage represents a stage in the declarative BMAD release pipeline.
type ReleaseStage string

const (
	StageDev     ReleaseStage = "dev"
	StageAudit   ReleaseStage = "audit"
	StageDocs    ReleaseStage = "docs"
	StageTestnet ReleaseStage = "testnet"
	StageProd    ReleaseStage = "prod"
	StageDone    ReleaseStage = "done"
)

// ValidReleaseStage checks whether stage is a known pipeline stage.
func ValidReleaseStage(s ReleaseStage) bool {
	switch s {
	case StageDev, StageAudit, StageDocs, StageTestnet, StageProd, StageDone:
		return true
	default:
		return false
	}
}

// ArtifactScope defines the parent entity of an artifact.
type ArtifactScope string

const (
	ScopeProject   ArtifactScope = "project"
	ScopeComponent ArtifactScope = "component"
	ScopeIssue     ArtifactScope = "issue"
)

// PublishMode controls whether saving an artifact auto-pushes to Blagorost.
type PublishMode string

const (
	PublishModeAuto   PublishMode = "auto"
	PublishModeManual PublishMode = "manual"
)

// PublishStatus tracks the synchronization state of an artifact.
type PublishStatus string

const (
	PublishStatusDraftLocal      PublishStatus = "draft_local"
	PublishStatusPendingApproval PublishStatus = "pending_approval"
	PublishStatusPublished       PublishStatus = "published"
)

// Project mirrors a root Blagorost project in SQLite.
type Project struct {
	BlagoID     string      `db:"blago_id" json:"blago_id"`
	Hash        string      `db:"hash" json:"hash"`
	Slug        string      `db:"slug" json:"slug"`
	Title       string      `db:"title" json:"title"`
	Status      string      `db:"status" json:"status"`
	Description string      `db:"description" json:"description"`
	DirPath     string      `db:"dir_path" json:"dir_path"`
	RepoIDsJSON string      `db:"repo_ids_json" json:"-"`
	RepoIDs     []string    `db:"-" json:"repo_ids"`
	SyncedAt    string      `db:"synced_at" json:"synced_at"`
	Components  []Component `db:"-" json:"components,omitempty"`
}

// Component mirrors a Blagorost component under a root project.
type Component struct {
	BlagoID           string   `db:"blago_id" json:"blago_id"`
	ProjectBlagoID    string   `db:"project_blago_id" json:"project_blago_id"`
	Hash              string   `db:"hash" json:"hash"`
	Slug              string   `db:"slug" json:"slug"`
	Title             string   `db:"title" json:"title"`
	Status            string   `db:"status" json:"status"`
	Description       string   `db:"description" json:"description"`
	DirPath           string   `db:"dir_path" json:"dir_path"`
	CoordinatorID     string   `db:"coordinator_id" json:"coordinator_id"`
	MasterTimeIssueID string   `db:"master_time_issue_id" json:"master_time_issue_id"`
	RepoIDsJSON       string   `db:"repo_ids_json" json:"-"`
	RepoIDs           []string `db:"-" json:"repo_ids"`
	SyncedAt          string   `db:"synced_at" json:"synced_at"`
}

// Release groups a batch of epic issues into a single component release pipeline.
type Release struct {
	ID               string        `db:"id" json:"id"`
	ComponentBlagoID string        `db:"component_blago_id" json:"component_blago_id"`
	Name             string        `db:"name" json:"name"`
	Stage            ReleaseStage  `db:"stage" json:"stage"`
	WorkflowID       string        `db:"workflow_id" json:"workflow_id"`
	CreatedAt        string        `db:"created_at" json:"created_at"`
	ReleasedAt       string        `db:"released_at" json:"released_at"`
	Tasks            []ReleaseTask `db:"-" json:"tasks,omitempty"`
}

// ReleaseTask links a Kandev task and Blagorost issue to a component Release.
type ReleaseTask struct {
	ReleaseID    string `db:"release_id" json:"release_id"`
	KandevTaskID string `db:"kandev_task_id" json:"kandev_task_id"`
	BlagoIssueID string `db:"blago_issue_id" json:"blago_issue_id"`
}

// Artifact represents a requirement/document/diagram attached to a project, component, or issue.
type Artifact struct {
	ID            string        `db:"id" json:"id"`
	Scope         ArtifactScope `db:"scope" json:"scope"`
	ScopeID       string        `db:"scope_id" json:"scope_id"`
	BlagoReqID    string        `db:"blago_req_id" json:"blago_req_id"`
	Kind          string        `db:"kind" json:"kind"`
	Title         string        `db:"title" json:"title"`
	FilePath      string        `db:"file_path" json:"file_path"`
	PublishMode   PublishMode   `db:"publish_mode" json:"publish_mode"`
	PublishStatus PublishStatus `db:"publish_status" json:"publish_status"`
	UpdatedAt     string        `db:"updated_at" json:"updated_at"`
	Content       string        `db:"-" json:"content,omitempty"`
}

// MasterTimeLog tracks Master (human coordinator) time sessions for a component.
type MasterTimeLog struct {
	ID               string `db:"id" json:"id"`
	ComponentBlagoID string `db:"component_blago_id" json:"component_blago_id"`
	UserID           string `db:"user_id" json:"user_id"`
	BlagoIssueID     string `db:"blago_issue_id" json:"blago_issue_id"`
	StartedAt        string `db:"started_at" json:"started_at"`
	StoppedAt        string `db:"stopped_at" json:"stopped_at"`
	Minutes          int    `db:"minutes" json:"minutes"`
	Note             string `db:"note" json:"note"`
	SyncedToBlago    bool   `db:"synced_to_blago" json:"synced_to_blago"`
}

// BlagoIssue is an in-memory representation of a Blagorost issue parsed from issues/*.md.
type BlagoIssue struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	ProjectID      string   `json:"project_id"`
	ComponentID    string   `json:"component_id"`
	ProjectTitle   string   `json:"project_title"`
	ComponentTitle string   `json:"component_title"`
	Status         string   `json:"status"`
	Priority       string   `json:"priority"`
	Submaster      string   `json:"submaster"`
	Creators       []string `json:"creators"`
	Hash           string   `json:"hash"`
	ProjectHash    string   `json:"project_hash"`
	FilePath       string   `json:"file_path"`
	Description    string   `json:"description"`
	UpdatedAt      string   `json:"updated_at"`
}

// BlagoSnapshot is an immutable point-in-time scan of ~/blago/production.
type BlagoSnapshot struct {
	RootDir    string       `json:"root_dir"`
	ScannedAt  time.Time    `json:"scanned_at"`
	Projects   []Project    `json:"projects"`
	Components []Component  `json:"components"`
	Artifacts  []Artifact   `json:"artifacts"`
	Issues     []BlagoIssue `json:"issues"`
}

// SyncStatus reports the live operational status of BlagoBridge.
type SyncStatus struct {
	Enabled         bool   `json:"enabled"`
	BlagoDir        string `json:"blago_dir"`
	BlagoUser       string `json:"blago_user,omitempty"`
	WatcherActive   bool   `json:"watcher_active"`
	LastSyncAt      string `json:"last_sync_at"`
	LastPullAt      string `json:"last_pull_at"`
	LastError       string `json:"last_error,omitempty"`
	ProjectsCount   int    `json:"projects_count"`
	ComponentsCount int    `json:"components_count"`
	ArtifactsCount  int    `json:"artifacts_count"`
	IssuesCount     int    `json:"issues_count"`
}
