import { fetchJson } from "@/lib/api/client";

export type ReleaseStage = "dev" | "audit" | "docs" | "testnet" | "prod" | "done";
export type PublishMode = "auto" | "manual";
export type PublishStatus = "draft_local" | "pending_approval" | "published";

export interface SyncStatus {
  enabled: boolean;
  blago_dir: string;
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

export interface ComponentDetailResponse {
  component: ConveyorComponent;
  artifacts: ConveyorArtifact[];
  releases: ConveyorRelease[];
  issues: BlagoIssue[];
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

export function getConveyorStatus() {
  return fetchJson<SyncStatus>("/api/v1/conveyor/status", { cache: "no-store" });
}

export function syncConveyor(pull: boolean) {
  return fetchJson<SyncStatus>("/api/v1/conveyor/sync", {
    method: "POST",
    body: JSON.stringify({ pull }),
  });
}

export function listConveyorProjects() {
  return fetchJson<{ projects: ConveyorProject[] }>("/api/v1/conveyor/projects?include_components=true", {
    cache: "no-store",
  });
}

export function getComponentDetail(componentId: string) {
  return fetchJson<ComponentDetailResponse>(`/api/v1/conveyor/components/${encodeURIComponent(componentId)}`, {
    cache: "no-store",
  });
}

export function getArtifactDetail(artifactId: string) {
  return fetchJson<{ artifact: ConveyorArtifact }>(`/api/v1/conveyor/artifacts/${encodeURIComponent(artifactId)}`, {
    cache: "no-store",
  });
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
  return fetchJson<{ artifact: ConveyorArtifact }>("/api/v1/conveyor/artifacts", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export function publishConveyorArtifact(artifactId: string) {
  return fetchJson<{ artifact: ConveyorArtifact }>(
    `/api/v1/conveyor/artifacts/${encodeURIComponent(artifactId)}/publish`,
    { method: "POST" },
  );
}

export function createComponentRelease(componentId: string, name: string, stage: ReleaseStage = "dev") {
  return fetchJson<{ release: ConveyorRelease }>(
    `/api/v1/conveyor/components/${encodeURIComponent(componentId)}/releases`,
    {
      method: "POST",
      body: JSON.stringify({ name, stage }),
    },
  );
}

export function updateReleaseStage(releaseId: string, stage: ReleaseStage) {
  return fetchJson<{ id: string; stage: ReleaseStage }>(
    `/api/v1/conveyor/releases/${encodeURIComponent(releaseId)}`,
    {
      method: "PATCH",
      body: JSON.stringify({ stage }),
    },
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
