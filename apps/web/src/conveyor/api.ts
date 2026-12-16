import { fetchJson } from "@/lib/api/client";

export type ReleaseStage = "dev" | "audit" | "docs" | "testnet" | "prod" | "done";
export type PublishMode = "auto" | "manual";
export type PublishStatus = "draft_local" | "pending_approval" | "published";

export interface SyncStatus {
  enabled: boolean;
  blago_dir: string;
  blago_user?: string;
  watcher_active: boolean;
  last_sync_at: string;
  last_pull_at: string;
  last_error?: string;
  projects_count: number;
  components_count: number;
  artifacts_count: number;
  issues_count: number;
}

export interface ConveyorComponent {
  blago_id: string;
  project_blago_id: string;
  hash: string;
  slug: string;
  title: string;
  status: string;
  description: string;
  dir_path: string;
  coordinator_id: string;
  master_time_issue_id: string;
  repo_ids: string[];
  synced_at: string;
}

export interface ConveyorProject {
  blago_id: string;
  hash: string;
  slug: string;
  title: string;
  status: string;
  description: string;
  dir_path: string;
  repo_ids: string[];
  synced_at: string;
  components?: ConveyorComponent[];
}

export interface ConveyorArtifact {
  id: string;
  scope: "project" | "component" | "issue";
  scope_id: string;
  blago_req_id: string;
  kind: string;
  title: string;
  file_path: string;
  publish_mode: PublishMode;
  publish_status: PublishStatus;
  updated_at: string;
  content?: string;
}

export interface ConveyorReleaseTask {
  release_id: string;
  kandev_task_id: string;
  blago_issue_id: string;
}

export interface ConveyorRelease {
  id: string;
  component_blago_id: string;
  name: string;
  stage: ReleaseStage;
  workflow_id: string;
  created_at: string;
  released_at: string;
  tasks?: ConveyorReleaseTask[];
}

export interface BlagoIssue {
  id: string;
  title: string;
  project_id: string;
  component_id: string;
  project_title: string;
  component_title: string;
  status: string;
  priority: string;
  submaster: string;
  creators: string[];
  hash: string;
  file_path: string;
  description: string;
  updated_at: string;
}

export interface LinkedTaskSummary {
  task_id: string;
  identifier: string;
  external_id: string;
  state: string;
  workflow_id: string;
  title: string;
  updated_at: string;
}

export interface CatalogWorkspace {
  id: string;
  name: string;
}

export interface CatalogRepository {
  id: string;
  workspace_id: string;
  name: string;
  local_path: string;
  default_branch: string;
}

export interface CatalogWorkflow {
  id: string;
  workspace_id: string;
  name: string;
  description: string;
}

export interface CatalogAgentProfile {
  id: string;
  agent_id: string;
  name: string;
  model: string;
}

export interface CatalogResponse {
  workspaces: CatalogWorkspace[];
  repositories: CatalogRepository[];
  workflows: CatalogWorkflow[];
  agent_profiles: CatalogAgentProfile[];
}

export interface LaunchResult {
  task_id: string;
  identifier: string;
  external_id: string;
  state: string;
  url: string;
  reused: boolean;
}

export type PipelineStage =
  "prep" | "dev" | "ci" | "audit" | "docs" | "testnet" | "approval" | "prod" | "retro" | "done";
export type GateStatus = "open" | "running" | "waiting_approval" | "rejected";

export interface PipelineHistoryEntry {
  timestamp: string;
  actor: string;
  action: string;
  from_stage?: string;
  to_stage?: string;
  note?: string;
  task_id?: string;
}

export interface PipelinePR {
  url: string;
  repo?: string;
  title?: string;
  kind: "release" | "fix";
  created_at: string;
}

export interface ConveyorPipeline {
  id: string;
  component_blago_id: string;
  release_id: string;
  name: string;
  stage: PipelineStage;
  gate_status: GateStatus;
  prep_prd: string;
  prep_arch: string;
  prep_ux: string;
  prep_epics: string;
  docs_required: boolean;
  blackbox_required?: boolean;
  testnet_required?: boolean;
  approval_required?: boolean;
  audit_required?: boolean;
  retro_required?: boolean;
  enabled_stages?: string[];
  orchestrator_task_id?: string;
  stage_context_dirty?: boolean;
  stage_done?: Record<string, boolean>;
  audit_round: number;
  pending_target_stage: string;
  pending_summary: string;
  active_task_id: string;
  stage_tasks?: Record<string, string>;
  prs?: PipelinePR[];
  history: PipelineHistoryEntry[];
  created_at: string;
  updated_at: string;
  component_title?: string;
  project_title?: string;
  project_blago_id?: string;
}

export interface ComponentDetailResponse {
  component: ConveyorComponent;
  artifacts: ConveyorArtifact[];
  releases: ConveyorRelease[];
  issues: BlagoIssue[];
  linked_tasks?: Record<string, LinkedTaskSummary>;
  pipeline?: ConveyorPipeline;
}

export interface ChatMessageFile {
  date: string;
  file: string;
  content: string;
}

export interface MeetingEntry {
  name: string;
  date: string;
  is_memo: boolean;
  size_bytes: number;
  file_path: string;
  content?: string;
}

function postJson<T>(url: string, body?: unknown): Promise<T> {
  return fetchJson<T>(url, {
    init: {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: body !== undefined ? JSON.stringify(body) : undefined,
    },
  });
}

function patchJson<T>(url: string, body: unknown): Promise<T> {
  return fetchJson<T>(url, {
    init: {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    },
  });
}

export function getConveyorStatus() {
  return fetchJson<SyncStatus>("/api/v1/conveyor/status", { cache: "no-store" });
}

export function syncConveyor(pull: boolean) {
  return postJson<SyncStatus>("/api/v1/conveyor/sync", { pull });
}

export function listConveyorProjects() {
  return fetchJson<{ projects: ConveyorProject[] }>(
    "/api/v1/conveyor/projects?include_components=true",
    {
      cache: "no-store",
    },
  );
}

export function getComponentDetail(componentId: string) {
  return fetchJson<ComponentDetailResponse>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}`,
    {
      cache: "no-store",
    },
  );
}

export function getArtifactDetail(artifactId: string) {
  return fetchJson<{ artifact: ConveyorArtifact }>(
    `/api/v1/conveyor/artifacts/${encodeURIComponent(artifactId)}`,
    {
      cache: "no-store",
    },
  );
}

export function createConveyorArtifact(payload: {
  scope: "project" | "component";
  scope_id: string;
  title: string;
  content: string;
  kind?: string;
  filename?: string;
  publish_mode: PublishMode;
}) {
  return postJson<{ artifact: ConveyorArtifact }>("/api/v1/conveyor/artifacts", payload);
}

export function publishConveyorArtifact(artifactId: string) {
  return postJson<{ artifact: ConveyorArtifact }>(
    `/api/v1/conveyor/artifacts/${encodeURIComponent(artifactId)}/publish`,
  );
}

export function createComponentRelease(
  componentId: string,
  name: string,
  stage: ReleaseStage = "dev",
) {
  return postJson<{ release: ConveyorRelease }>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/releases`,
    { name, stage },
  );
}

export function updateReleaseStage(releaseId: string, stage: ReleaseStage) {
  return patchJson<{ id: string; stage: ReleaseStage }>(
    `/api/v1/conveyor/releases/${encodeURIComponent(releaseId)}`,
    { stage },
  );
}

export function attachReleaseTask(releaseId: string, kandevTaskId: string, blagoIssueId: string) {
  return postJson<{ task: ConveyorReleaseTask }>(
    `/api/v1/conveyor/releases/${encodeURIComponent(releaseId)}/tasks`,
    { kandev_task_id: kandevTaskId, blago_issue_id: blagoIssueId },
  );
}

export function getProjectChat(projectId: string, days = 14, query = "") {
  const qs = new URLSearchParams({ days: String(days) });
  if (query.trim()) qs.set("q", query.trim());
  return fetchJson<{ project_id: string; days: number; messages: ChatMessageFile[] }>(
    `/api/v1/conveyor/projects/${encodeURIComponent(projectId)}/chat?${qs.toString()}`,
    { cache: "no-store" },
  );
}

export function getProjectMeetings(projectId: string, name = "") {
  const qs = name ? `?name=${encodeURIComponent(name)}` : "";
  return fetchJson<{ project_id: string; meetings: MeetingEntry[] }>(
    `/api/v1/conveyor/projects/${encodeURIComponent(projectId)}/meetings${qs}`,
    { cache: "no-store" },
  );
}

export function getConveyorCatalog() {
  return fetchJson<CatalogResponse>("/api/v1/conveyor/catalog", { cache: "no-store" });
}

export function updateComponentRepos(componentId: string, repoIds: string[]) {
  return patchJson<{ component: ConveyorComponent }>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/repos`,
    { repo_ids: repoIds },
  );
}

export function launchBlagoIssue(
  issueId: string,
  payload: {
    workspace_id?: string;
    repository_ids?: string[];
    workflow_id?: string;
    agent_profile_id?: string;
    release_id?: string;
    auto_review?: boolean;
  },
) {
  return postJson<LaunchResult>(
    `/api/v1/conveyor/issues/${encodeURIComponent(issueId)}/launch`,
    payload,
  );
}

export function launchComponentOrchestrator(
  componentId: string,
  payload: {
    workspace_id?: string;
    agent_profile_id?: string;
    workflow_id?: string;
  },
) {
  return postJson<LaunchResult>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/orchestrator`,
    payload,
  );
}

export interface MasterTimeLog {
  id: string;
  component_blago_id: string;
  user_id: string;
  blago_issue_id: string;
  started_at: string;
  stopped_at: string;
  minutes: number;
  note: string;
  synced_to_blago: boolean;
}

export interface MasterTimeSummary {
  component_blago_id: string;
  master_time_issue_id: string;
  active_log: MasterTimeLog | null;
  total_minutes: number;
  logs: MasterTimeLog[];
}

export function launchBMADPhase(
  componentId: string,
  payload: {
    phase: "prd" | "arch" | "ux" | "epics" | "audit" | "docs";
    workspace_id?: string;
    agent_profile_id?: string;
    workflow_id?: string;
  },
) {
  return postJson<LaunchResult>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/bmad-phase`,
    payload,
  );
}

export interface GlobalActiveMasterTimer {
  active_log: MasterTimeLog | null;
  component_title?: string;
  project_blago_id?: string;
  project_title?: string;
}

export function getGlobalActiveMasterTimer() {
  return fetchJson<GlobalActiveMasterTimer>("/api/v1/conveyor/time/active", { cache: "no-store" });
}

export function getMasterTime(componentId: string) {
  return fetchJson<MasterTimeSummary>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/time`,
    {
      cache: "no-store",
    },
  );
}

export function startMasterTime(componentId: string) {
  return postJson<{ entry: MasterTimeLog; summary: MasterTimeSummary }>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/time/start`,
    {},
  );
}

export function stopMasterTime(componentId: string, note = "", minutes = 0) {
  return postJson<MasterTimeSummary>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/time/stop`,
    { note, minutes },
  );
}

export function logManualMasterTime(componentId: string, minutes: number, note = "") {
  return postJson<MasterTimeSummary>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/time/manual`,
    { minutes, note },
  );
}

export function listDashboardPipelines() {
  return fetchJson<{ pipelines: ConveyorPipeline[] }>("/api/v1/conveyor/pipelines", {
    cache: "no-store",
  });
}

export function updatePipelineOptions(
  componentId: string,
  patch: {
    prep_prd?: string;
    prep_arch?: string;
    prep_ux?: string;
    prep_epics?: string;
    docs_required?: boolean;
    blackbox_required?: boolean;
    testnet_required?: boolean;
    approval_required?: boolean;
    audit_required?: boolean;
    retro_required?: boolean;
    enabled_stages?: string[];
    stage_done?: Record<string, boolean>;
  },
) {
  return patchJson<{ pipeline: ConveyorPipeline }>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/pipeline/options`,
    patch,
  );
}

export function transitionPipeline(
  componentId: string,
  payload: {
    target_stage: PipelineStage;
    note?: string;
    run_automation?: boolean;
    force_new_task?: boolean;
  },
) {
  return postJson<{ pipeline: ConveyorPipeline }>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/pipeline/transition`,
    payload,
  );
}

export function sendStagePrompt(
  componentId: string,
  payload: { stage?: PipelineStage; phase?: string } = {},
) {
  return postJson<{ pipeline: ConveyorPipeline }>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/pipeline/stage-prompt`,
    payload,
  );
}

export function approvePipeline(componentId: string, note = "") {
  return postJson<{ pipeline: ConveyorPipeline }>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/pipeline/approve`,
    { note },
  );
}

export function rejectPipeline(componentId: string, returnTo: PipelineStage = "dev", reason = "") {
  return postJson<{ pipeline: ConveyorPipeline }>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/pipeline/reject`,
    { return_to: returnTo, reason },
  );
}

export function attachPipelinePR(
  componentId: string,
  pr: { url: string; repo?: string; title?: string; kind?: "release" | "fix" },
) {
  return postJson<{ pipeline: ConveyorPipeline }>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/pipeline/prs`,
    pr,
  );
}

export interface UserBlagoStatus {
  user_id?: string;
  linked: boolean;
  isolated?: boolean;
  syncing?: boolean;
  session_status: "active" | "expired" | "unlinked";
  blago_username: string;
  blago_coopname?: string;
  blago_env?: string;
  projects_count?: number;
  components_count?: number;
  last_pull_at?: string;
  last_error?: string;
  linked_at?: string;
}

export interface BlagoLoginResponse {
  linked: boolean;
  requires_2fa?: boolean;
  challenge_id?: string;
  prompt?: string;
  session_status: "active" | "expired" | "unlinked";
  blago_username?: string;
  blago_coopname?: string;
  blago_env?: string;
  isolated: boolean;
  syncing?: boolean;
  projects_count?: number;
}

export function getMyBlagoAccount() {
  return fetchJson<UserBlagoStatus>("/api/v1/conveyor/me/blago", { cache: "no-store" });
}

export function loginMyBlagoAccount(email: string, password: string) {
  return postJson<BlagoLoginResponse>("/api/v1/conveyor/me/blago/login", { email, password });
}

export function submitMyBlagoLogin2FA(challengeId: string, code: string) {
  return postJson<BlagoLoginResponse>("/api/v1/conveyor/me/blago/login/2fa", {
    challenge_id: challengeId,
    code,
  });
}

export function logoutMyBlagoAccount() {
  return postJson<UserBlagoStatus>("/api/v1/conveyor/me/blago/logout", {});
}

export function updateBlagoIssueStatus(issueId: string, status: string) {
  return patchJson<{ id: string; status: string }>(
    `/api/v1/conveyor/issues/${encodeURIComponent(issueId)}/status`,
    { status },
  );
}
