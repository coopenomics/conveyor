package conveyor

import (
	"fmt"

	"github.com/jmoiron/sqlx"
)

const schemaDDL = `
CREATE TABLE IF NOT EXISTS conveyor_projects (
	blago_id TEXT PRIMARY KEY,
	hash TEXT NOT NULL DEFAULT '',
	slug TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	dir_path TEXT NOT NULL DEFAULT '',
	repo_ids_json TEXT NOT NULL DEFAULT '[]',
	synced_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS conveyor_components (
	blago_id TEXT PRIMARY KEY,
	project_blago_id TEXT NOT NULL,
	hash TEXT NOT NULL DEFAULT '',
	slug TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	dir_path TEXT NOT NULL DEFAULT '',
	coordinator_id TEXT NOT NULL DEFAULT '',
	master_time_issue_id TEXT NOT NULL DEFAULT '',
	repo_ids_json TEXT NOT NULL DEFAULT '[]',
	synced_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_conveyor_components_project
	ON conveyor_components(project_blago_id);

CREATE TABLE IF NOT EXISTS conveyor_releases (
	id TEXT PRIMARY KEY,
	component_blago_id TEXT NOT NULL,
	name TEXT NOT NULL,
	stage TEXT NOT NULL DEFAULT 'dev',
	workflow_id TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	released_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_conveyor_releases_component
	ON conveyor_releases(component_blago_id);

CREATE TABLE IF NOT EXISTS conveyor_release_tasks (
	release_id TEXT NOT NULL,
	kandev_task_id TEXT NOT NULL,
	blago_issue_id TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (release_id, kandev_task_id)
);

CREATE INDEX IF NOT EXISTS idx_conveyor_release_tasks_issue
	ON conveyor_release_tasks(blago_issue_id);

CREATE TABLE IF NOT EXISTS conveyor_artifacts (
	id TEXT PRIMARY KEY,
	scope TEXT NOT NULL,
	scope_id TEXT NOT NULL,
	blago_req_id TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'other',
	title TEXT NOT NULL,
	file_path TEXT NOT NULL,
	publish_mode TEXT NOT NULL DEFAULT 'manual',
	publish_status TEXT NOT NULL DEFAULT 'draft_local',
	updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_conveyor_artifacts_scope
	ON conveyor_artifacts(scope, scope_id);

CREATE UNIQUE INDEX IF NOT EXISTS idx_conveyor_artifacts_file_path
	ON conveyor_artifacts(file_path);

CREATE TABLE IF NOT EXISTS conveyor_master_time_logs (
	id TEXT PRIMARY KEY,
	component_blago_id TEXT NOT NULL,
	user_id TEXT NOT NULL,
	blago_issue_id TEXT NOT NULL DEFAULT '',
	started_at TEXT NOT NULL,
	stopped_at TEXT NOT NULL DEFAULT '',
	minutes INTEGER NOT NULL DEFAULT 0,
	note TEXT NOT NULL DEFAULT '',
	synced_to_blago INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_conveyor_master_time_component
	ON conveyor_master_time_logs(component_blago_id);

CREATE TABLE IF NOT EXISTS conveyor_pipelines (
	id TEXT PRIMARY KEY,
	component_blago_id TEXT NOT NULL,
	release_id TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	stage TEXT NOT NULL DEFAULT 'prep',
	gate_status TEXT NOT NULL DEFAULT 'open',
	prep_prd TEXT NOT NULL DEFAULT 'none',
	prep_arch TEXT NOT NULL DEFAULT 'none',
	prep_ux TEXT NOT NULL DEFAULT 'none',
	prep_epics TEXT NOT NULL DEFAULT 'none',
	docs_required INTEGER NOT NULL DEFAULT 1,
	blackbox_required INTEGER NOT NULL DEFAULT 1,
	testnet_required INTEGER NOT NULL DEFAULT 1,
	approval_required INTEGER NOT NULL DEFAULT 1,
	audit_round INTEGER NOT NULL DEFAULT 0,
	pending_target_stage TEXT NOT NULL DEFAULT '',
	pending_summary TEXT NOT NULL DEFAULT '',
	active_task_id TEXT NOT NULL DEFAULT '',
	stage_tasks_json TEXT NOT NULL DEFAULT '{}',
	prs_json TEXT NOT NULL DEFAULT '[]',
	history_json TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_conveyor_pipelines_component
	ON conveyor_pipelines(component_blago_id);

CREATE TABLE IF NOT EXISTS conveyor_user_blago_accounts (
	user_id TEXT PRIMARY KEY,
	blago_username TEXT NOT NULL,
	blago_coopname TEXT NOT NULL DEFAULT 'voskhod',
	blago_env TEXT NOT NULL DEFAULT 'production',
	blago_dir TEXT NOT NULL DEFAULT '',
	session_status TEXT NOT NULL DEFAULT 'active',
	allowed_project_ids TEXT NOT NULL DEFAULT '[]',
	allowed_component_ids TEXT NOT NULL DEFAULT '[]',
	last_pull_at TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	linked_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
`

// InitSchema idempotently creates all conveyor_* tables without touching upstream Kandev schema.
func InitSchema(db *sqlx.DB) error {
	if db == nil {
		return fmt.Errorf("conveyor: nil database handle")
	}
	if _, err := db.Exec(schemaDDL); err != nil {
		return fmt.Errorf("conveyor: init schema: %w", err)
	}
	// Additive column migrations for existing databases (ignore duplicate column errors).
	_, _ = db.Exec(`ALTER TABLE conveyor_pipelines ADD COLUMN prs_json TEXT NOT NULL DEFAULT '[]'`)
	_, _ = db.Exec(`ALTER TABLE conveyor_pipelines ADD COLUMN stage_tasks_json TEXT NOT NULL DEFAULT '{}'`)
	_, _ = db.Exec(`ALTER TABLE conveyor_pipelines ADD COLUMN blackbox_required INTEGER NOT NULL DEFAULT 1`)
	_, _ = db.Exec(`ALTER TABLE conveyor_pipelines ADD COLUMN testnet_required INTEGER NOT NULL DEFAULT 1`)
	_, _ = db.Exec(`ALTER TABLE conveyor_pipelines ADD COLUMN approval_required INTEGER NOT NULL DEFAULT 1`)
	_, _ = db.Exec(`ALTER TABLE conveyor_pipelines ADD COLUMN enabled_stages_json TEXT NOT NULL DEFAULT '[]'`)
	_, _ = db.Exec(`ALTER TABLE conveyor_pipelines ADD COLUMN orchestrator_task_id TEXT NOT NULL DEFAULT ''`)
	_, _ = db.Exec(`ALTER TABLE conveyor_pipelines ADD COLUMN stage_context_dirty INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.Exec(`ALTER TABLE conveyor_pipelines ADD COLUMN stage_done_json TEXT NOT NULL DEFAULT '{}'`)
	_, _ = db.Exec(`ALTER TABLE conveyor_user_blago_accounts ADD COLUMN allowed_project_ids TEXT NOT NULL DEFAULT '[]'`)
	_, _ = db.Exec(`ALTER TABLE conveyor_user_blago_accounts ADD COLUMN allowed_component_ids TEXT NOT NULL DEFAULT '[]'`)
	_, _ = db.Exec(`ALTER TABLE conveyor_user_blago_accounts ADD COLUMN last_pull_at TEXT NOT NULL DEFAULT ''`)
	_, _ = db.Exec(`ALTER TABLE conveyor_user_blago_accounts ADD COLUMN last_error TEXT NOT NULL DEFAULT ''`)
	return nil
}
