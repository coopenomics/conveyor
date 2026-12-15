import { useCallback, useEffect, useMemo, useState } from "react";
import {
  IconArrowLeft,
  IconCheck,
  IconChevronDown,
  IconChevronRight,
  IconCloudUpload,
  IconExternalLink,
  IconFileText,
  IconFolder,
  IconGitBranch,
  IconMessageCircle,
  IconPlayerPlay,
  IconPlus,
  IconRefresh,
  IconRobot,
  IconRocket,
  IconSearch,
  IconStack2,
  IconX,
} from "@tabler/icons-react";
import { linkToTask } from "@/lib/links";
import { useRouter } from "@/lib/routing/client-router";
import {
  type BlagoIssue,
  type CatalogResponse,
  type ChatMessageFile,
  type ComponentDetailResponse,
  type ConveyorArtifact,
  type ConveyorPipeline,
  type ConveyorProject,
  type MeetingEntry,
  type PublishMode,
  type ReleaseStage,
  type SyncStatus,
  approvePipeline,
  attachReleaseTask,
  createComponentRelease,
  createConveyorArtifact,
  getArtifactDetail,
  getComponentDetail,
  getConveyorCatalog,
  getConveyorStatus,
  getProjectChat,
  getProjectMeetings,
  launchBMADPhase,
  launchBlagoIssue,
  launchComponentOrchestrator,
  listConveyorProjects,
  listDashboardPipelines,
  publishConveyorArtifact,
  syncConveyor,
  updateBlagoIssueStatus,
  updateComponentRepos,
  updateReleaseStage,
} from "./api";
import { BlagoAccountBadge } from "./BlagoAccountBadge";
import { ConveyorMarkdown } from "./ConveyorMarkdown";
import { GlobalMasterTimerPill, MasterTimeWidget } from "./MasterTimeWidget";
import { MiniPipelineProgress, PipelineBar, stageLabel } from "./PipelineBar";
import { TaskDetailRoute } from "../task-detail-route";

type ComponentTab = "releases" | "artifacts" | "context" | "orchestrator";

const RELEASE_STAGES: { id: ReleaseStage; label: string }[] = [
  { id: "dev", label: "Дев-стенд" },
  { id: "audit", label: "PR и Аудит" },
  { id: "docs", label: "Документация" },
  { id: "testnet", label: "Тестнет" },
  { id: "prod", label: "Прод" },
  { id: "done", label: "Завершён" },
];

const STATUS_BADGE_MAP: Record<string, string> = {
  DONE: "bg-emerald-500/15 text-emerald-500 border-emerald-500/30",
  IN_PROGRESS: "bg-blue-500/15 text-blue-500 border-blue-500/30",
  ON_REVIEW: "bg-amber-500/15 text-amber-500 border-amber-500/30",
  ACTIVE: "bg-emerald-500/15 text-emerald-500 border-emerald-500/30",
  PENDING: "bg-amber-500/15 text-amber-500 border-amber-500/30",
  BACKLOG: "bg-muted text-muted-foreground border-border",
  TODO: "bg-muted text-muted-foreground border-border",
};

function statusBadgeClass(status: string): string {
  return STATUS_BADGE_MAP[status?.toUpperCase()] ?? "bg-muted text-muted-foreground border-border";
}

function compareDescId(a: string, b: string): number {
  const na = Number.parseInt(a, 10);
  const nb = Number.parseInt(b, 10);
  if (!Number.isNaN(na) && !Number.isNaN(nb) && na !== nb) {
    return nb - na;
  }
  return b.localeCompare(a);
}

export function ConveyorView({ componentId }: { componentId?: string }) {
  const router = useRouter();
  const [status, setStatus] = useState<SyncStatus | null>(null);
  const [projects, setProjects] = useState<ConveyorProject[]>([]);
  const [dashboardPipelines, setDashboardPipelines] = useState<ConveyorPipeline[]>([]);
  const [loadingTree, setLoadingTree] = useState(true);
  const [syncing, setSyncing] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [expandedProjects, setExpandedProjects] = useState<Record<string, boolean>>({});

  const [selectedCompId, setSelectedCompId] = useState<string>(componentId ?? "");
  const [detail, setDetail] = useState<ComponentDetailResponse | null>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);
  const [activeTab, setActiveTab] = useState<ComponentTab>("orchestrator");

  // Issue detail drawer/modal & launch modal
  const [selectedIssue, setSelectedIssue] = useState<BlagoIssue | null>(null);
  const [catalog, setCatalog] = useState<CatalogResponse | null>(null);
  const [launchModalIssue, setLaunchModalIssue] = useState<BlagoIssue | null>(null);
  const [launchRepoId, setLaunchRepoId] = useState("");
  const [launchWorkflowId, setLaunchWorkflowId] = useState("");
  const [launchProfileId, setLaunchProfileId] = useState("");
  const [launchReleaseId, setLaunchReleaseId] = useState("");
  const [launchAutoReview, setLaunchAutoReview] = useState(false);
  const [launching, setLaunching] = useState(false);

  // Orchestrator & component agents chat state
  const [orchProfileId, setOrchProfileId] = useState("");
  const [orchBusy, setOrchBusy] = useState(false);
  const [savingRepos, setSavingRepos] = useState(false);
  const [showReposModal, setShowReposModal] = useState(false);
  const [activeAgentTaskId, setActiveAgentTaskId] = useState<string>("");

  // Artifact viewer & creator state
  const [selectedArtifact, setSelectedArtifact] = useState<ConveyorArtifact | null>(null);
  const [showNewArtifact, setShowNewArtifact] = useState(false);
  const [newArtTitle, setNewArtTitle] = useState("");
  const [newArtKind, setNewArtKind] = useState("prd");
  const [newArtMode, setNewArtMode] = useState<PublishMode>("manual");
  const [newArtContent, setNewArtContent] = useState("");
  const [savingArt, setSavingArt] = useState(false);
  const [publishingArtId, setPublishingArtId] = useState<string | null>(null);

  // Release modal state
  const [showReleaseModal, setShowReleaseModal] = useState(false);
  const [newReleaseName, setNewReleaseName] = useState("");
  const [newReleaseIssues, setNewReleaseIssues] = useState<string[]>([]);
  const [creatingRelease, setCreatingRelease] = useState(false);

  // Context (chat + meetings) state
  const [chatDays, setChatDays] = useState(14);
  const [chatQuery, setChatQuery] = useState("");
  const [chatMessages, setChatMessages] = useState<ChatMessageFile[]>([]);
  const [meetings, setMeetings] = useState<MeetingEntry[]>([]);
  const [selectedMeeting, setSelectedMeeting] = useState<MeetingEntry | null>(null);
  const [loadingContext, setLoadingContext] = useState(false);

  const loadTree = useCallback(async () => {
    setLoadingTree(true);
    try {
      const [st, pr, cat, pipes] = await Promise.all([
        getConveyorStatus(),
        listConveyorProjects(),
        getConveyorCatalog().catch(() => null),
        listDashboardPipelines().catch(() => ({ pipelines: [] })),
      ]);
      setStatus(st);
      setDashboardPipelines(pipes.pipelines ?? []);
      if (cat) {
        setCatalog(cat);
        if (!launchWorkflowId && cat.workflows?.[0]) setLaunchWorkflowId(cat.workflows[0].id);
        const profiles = cat.agent_profiles ?? [];
        const findProfile = (...keywords: string[]) => {
          for (const kw of keywords) {
            const match = profiles.find((p) => p.name.toLowerCase().includes(kw));
            if (match) return match;
          }
          return profiles.find((p) => p.model.toLowerCase().includes("gemini")) ?? profiles[0];
        };
        const devProfile = findProfile("разработчик", "dev");
        const orchProfile = findProfile("оркестратор", "аналитик", "prd");
        if (devProfile && !launchProfileId) setLaunchProfileId(devProfile.id);
        if (orchProfile && !orchProfileId) setOrchProfileId(orchProfile.id);
      }
      const sortedProjects = (pr.projects ?? []).map((p) => ({
        ...p,
        components: [...(p.components ?? [])].sort((a, b) => compareDescId(a.blago_id, b.blago_id)),
      }));
      setProjects(sortedProjects);

      setExpandedProjects((prev) => {
        if (Object.keys(prev).length > 0) return prev;
        const next: Record<string, boolean> = {};
        for (const p of sortedProjects) {
          if ((p.components?.length ?? 0) > 0) {
            next[p.blago_id] =
              p.blago_id === "7" || p.components?.some((c) => c.blago_id === componentId) === true;
          }
        }
        return next;
      });
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось загрузить проекты Благороста");
    } finally {
      setLoadingTree(false);
    }
  }, [componentId, selectedCompId]);

  useEffect(() => {
    void loadTree();
  }, [loadTree]);

  useEffect(() => {
    setSelectedCompId(componentId ?? "");
    if (!componentId) {
      setDetail(null);
    }
  }, [componentId]);

  const loadComponent = useCallback(async (compId: string) => {
    if (!compId) return;
    setLoadingDetail(true);
    setSelectedArtifact(null);
    setSelectedMeeting(null);
    setSelectedIssue(null);
    try {
      const data = await getComponentDetail(compId);
      setDetail(data);
      setActiveAgentTaskId(data.component.coordinator_id || data.pipeline?.active_task_id || "");
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось загрузить компонент");
    } finally {
      setLoadingDetail(false);
    }
  }, []);

  useEffect(() => {
    if (selectedCompId) {
      void loadComponent(selectedCompId);
    }
  }, [selectedCompId, loadComponent]);

  const loadContext = useCallback(async () => {
    const projectId = detail?.component.project_blago_id;
    if (!projectId) return;
    setLoadingContext(true);
    try {
      const [chatResp, meetResp] = await Promise.all([
        getProjectChat(projectId, chatDays, chatQuery),
        getProjectMeetings(projectId),
      ]);
      setChatMessages(chatResp.messages ?? []);
      setMeetings(meetResp.meetings ?? []);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось загрузить контекст проекта");
    } finally {
      setLoadingContext(false);
    }
  }, [detail?.component.project_blago_id, chatDays, chatQuery]);

  useEffect(() => {
    if (activeTab === "context" && detail?.component.project_blago_id) {
      void loadContext();
    }
  }, [activeTab, detail?.component.project_blago_id, loadContext]);

  const handleSelectComponent = (compId: string) => {
    setErrorMsg(null);
    setSelectedCompId(compId);
    router.push(`/conveyor/components/${encodeURIComponent(compId)}`);
  };

  const handleSync = async (pull: boolean) => {
    setSyncing(true);
    setErrorMsg(null);
    try {
      await syncConveyor(pull);
      window.dispatchEvent(new Event("blago-sync-started"));
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Ошибка синхронизации с Благоростом");
    } finally {
      setSyncing(false);
    }
  };

  const handleOpenArtifact = async (artId: string) => {
    setErrorMsg(null);
    try {
      const res = await getArtifactDetail(artId);
      setSelectedArtifact(res.artifact);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось открыть артефакт");
    }
  };

  const handleSaveArtifact = async () => {
    if (!detail || !newArtTitle.trim()) return;
    setSavingArt(true);
    setErrorMsg(null);
    try {
      const res = await createConveyorArtifact({
        scope: "component",
        scope_id: detail.component.blago_id,
        title: newArtTitle.trim(),
        content: newArtContent,
        kind: newArtKind,
        publish_mode: newArtMode,
      });
      setShowNewArtifact(false);
      setNewArtTitle("");
      setNewArtContent("");
      await loadComponent(detail.component.blago_id);
      setSelectedArtifact(res.artifact);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось сохранить артефакт");
    } finally {
      setSavingArt(false);
    }
  };

  const handlePublishArtifact = async (artId: string) => {
    if (!detail) return;
    setPublishingArtId(artId);
    setErrorMsg(null);
    try {
      const res = await publishConveyorArtifact(artId);
      await loadComponent(detail.component.blago_id);
      setSelectedArtifact(res.artifact);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось опубликовать артефакт");
    } finally {
      setPublishingArtId(null);
    }
  };

  const handleCreateRelease = async () => {
    if (!detail || !newReleaseName.trim()) return;
    setCreatingRelease(true);
    setErrorMsg(null);
    try {
      const res = await createComponentRelease(
        detail.component.blago_id,
        newReleaseName.trim(),
        "dev",
      );
      const releaseId = res.release?.id;
      if (releaseId && newReleaseIssues.length > 0) {
        await Promise.all(
          newReleaseIssues.map((issueId) =>
            attachReleaseTask(releaseId, `blago:${issueId}`, issueId),
          ),
        );
      }
      setShowReleaseModal(false);
      setNewReleaseName("");
      setNewReleaseIssues([]);
      await loadComponent(detail.component.blago_id);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось создать релиз");
    } finally {
      setCreatingRelease(false);
    }
  };

  const handleStageChange = async (releaseId: string, stage: ReleaseStage) => {
    if (!detail) return;
    setErrorMsg(null);
    try {
      await updateReleaseStage(releaseId, stage);
      await loadComponent(detail.component.blago_id);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось сменить этап релиза");
    }
  };

  const handleAttachIssueToRelease = async (releaseId: string, issueId: string) => {
    if (!detail) return;
    setErrorMsg(null);
    try {
      await attachReleaseTask(releaseId, `blago:${issueId}`, issueId);
      await loadComponent(detail.component.blago_id);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось привязать задачу к релизу");
    }
  };

  const openLaunchModal = (iss: BlagoIssue) => {
    setLaunchModalIssue(iss);
    const defaultRepo = detail?.component.repo_ids?.[0] ?? catalog?.repositories?.[0]?.id ?? "";
    setLaunchRepoId(defaultRepo);
    setLaunchReleaseId(detail?.releases?.[0]?.id ?? "");
    const titleLower = (iss.title || "").toLowerCase();
    const isEpic =
      titleLower.includes("эпик") ||
      titleLower.includes("epic") ||
      detail?.pipeline?.prep_epics === "done" ||
      detail?.pipeline?.prep_prd === "done";
    setLaunchAutoReview(isEpic);
  };

  const handleLaunchIssue = async () => {
    if (!launchModalIssue) return;
    setLaunching(true);
    setErrorMsg(null);
    try {
      const res = await launchBlagoIssue(launchModalIssue.id, {
        repository_ids: launchRepoId ? [launchRepoId] : undefined,
        workflow_id: launchAutoReview ? undefined : launchWorkflowId || undefined,
        agent_profile_id: launchProfileId || undefined,
        release_id: launchReleaseId || undefined,
        auto_review: launchAutoReview,
      });
      setLaunchModalIssue(null);
      router.push(res.url);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось запустить задачу в BLAGODEV");
    } finally {
      setLaunching(false);
    }
  };

  const handleLaunchOrchestrator = async () => {
    if (!detail) return;
    setOrchBusy(true);
    setErrorMsg(null);
    try {
      const res = await launchComponentOrchestrator(detail.component.blago_id, {
        agent_profile_id: orchProfileId || undefined,
        workflow_id: launchWorkflowId || undefined,
      });
      setDetail((prev) =>
        prev
          ? {
              ...prev,
              component: { ...prev.component, coordinator_id: res.task_id },
            }
          : prev,
      );
      setActiveAgentTaskId(res.task_id);
      setActiveTab("orchestrator");
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось запустить Агента-оркестратора");
    } finally {
      setOrchBusy(false);
    }
  };

  const handleLaunchBMAD = async (phase: "prd" | "arch" | "ux" | "epics" | "audit" | "docs") => {
    if (!detail) return;
    setOrchBusy(true);
    setErrorMsg(null);
    try {
      let profileId = orchProfileId || undefined;
      if (catalog?.agent_profiles) {
        if (phase === "audit") {
          const auditor = catalog.agent_profiles.find((p) =>
            p.name.toLowerCase().includes("аудитор"),
          );
          if (auditor) profileId = auditor.id;
        } else {
          const analyst = catalog.agent_profiles.find((p) => {
            const name = p.name.toLowerCase();
            return name.includes("аналитик") || name.includes("prd");
          });
          if (analyst) profileId = analyst.id;
        }
      }
      const res = await launchBMADPhase(detail.component.blago_id, {
        phase,
        agent_profile_id: profileId,
        workflow_id: launchWorkflowId || undefined,
      });
      router.push(res.url);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось запустить фазу BMAD");
    } finally {
      setOrchBusy(false);
    }
  };

  const handleToggleComponentRepo = async (repoId: string) => {
    if (!detail) return;
    setSavingRepos(true);
    setErrorMsg(null);
    try {
      const current = detail.component.repo_ids ?? [];
      const next = current.includes(repoId)
        ? current.filter((r) => r !== repoId)
        : [...current, repoId];
      await updateComponentRepos(detail.component.blago_id, next);
      await loadComponent(detail.component.blago_id);
    } catch (err) {
      setErrorMsg(
        err instanceof Error ? err.message : "Не удалось обновить репозитории компонента",
      );
    } finally {
      setSavingRepos(false);
    }
  };

  const handleOpenMeeting = async (name: string) => {
    const projectId = detail?.component.project_blago_id;
    if (!projectId) return;
    setErrorMsg(null);
    try {
      const res = await getProjectMeetings(projectId, name);
      if (res.meetings?.[0]) {
        setSelectedMeeting(res.meetings[0]);
      }
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Не удалось открыть транскрипцию");
    }
  };

  const filteredProjects = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return projects;
    return projects
      .map((p) => {
        const projMatch = p.title.toLowerCase().includes(q) || p.blago_id.includes(q);
        const comps = (p.components ?? []).filter(
          (c) => projMatch || c.title.toLowerCase().includes(q) || c.blago_id.includes(q),
        );
        if (!projMatch && comps.length === 0) return null;
        return { ...p, components: comps };
      })
      .filter((p): p is ConveyorProject => p !== null);
  }, [projects, search]);

  const parentProject = useMemo(
    () => projects.find((p) => p.blago_id === detail?.component.project_blago_id),
    [projects, detail?.component.project_blago_id],
  );

  // Screen 1: Full-width Projects -> Components directory (/conveyor)
  if (!selectedCompId) {
    return (
      <div className="flex h-full min-h-0 w-full flex-col bg-background text-foreground">
        <header className="flex flex-wrap items-center justify-between gap-3 border-b border-border bg-card/40 px-6 py-4">
          <div className="flex items-center gap-2.5">
            <IconStack2 className="h-5 w-5 text-primary" />
            <div>
              <h1 className="text-base font-semibold">Проекты и компоненты Благороста</h1>
              {status && (
                <div className="flex items-center gap-2 text-xs text-muted-foreground">
                  <span
                    className={`inline-block h-2 w-2 rounded-full ${
                      status.watcher_active ? "bg-emerald-500" : "bg-amber-500"
                    }`}
                  />
                  <span>
                    BlagoBridge{status.blago_user ? ` (${status.blago_user})` : ""} ·{" "}
                    {status.projects_count} пр. · {status.components_count} комп. ·{" "}
                    {status.artifacts_count} арт. · {status.issues_count} задач
                  </span>
                </div>
              )}
            </div>
          </div>

          <div className="flex items-center gap-2">
            <GlobalMasterTimerPill
              onSelectComponent={handleSelectComponent}
              onError={(m) => setErrorMsg(m)}
            />
            <BlagoAccountBadge
              onError={(m) => setErrorMsg(m)}
              onAuthChanged={() => {
                void loadTree();
              }}
            />
            <div className="relative w-64">
              <IconSearch className="pointer-events-none absolute top-2 left-2.5 h-3.5 w-3.5 text-muted-foreground" />
              <input
                type="text"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder="Поиск проекта или компонента..."
                className="w-full rounded-md border border-border bg-background py-1.5 pr-2.5 pl-8 text-xs focus:border-primary focus:outline-none"
              />
            </div>
            <button
              type="button"
              onClick={() => void handleSync(false)}
              disabled={syncing}
              title="Пересканировать ~/blago/production"
              className="rounded-md border border-border p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
            >
              <IconRefresh className={`h-4 w-4 ${syncing ? "animate-spin" : ""}`} />
            </button>
            <button
              type="button"
              onClick={() => void handleSync(true)}
              disabled={syncing}
              title="Выполнить blago pull и обновить"
              className="rounded-md border border-border px-3 py-1.5 text-xs font-medium hover:bg-muted disabled:opacity-50"
            >
              Pull из Благороста
            </button>
          </div>
        </header>

        {errorMsg && (
          <div className="flex items-center justify-between border-b border-destructive/30 bg-destructive/10 px-6 py-2 text-xs text-destructive">
            <span>{errorMsg}</span>
            <button
              type="button"
              onClick={() => setErrorMsg(null)}
              className="p-0.5 hover:opacity-70"
            >
              <IconX className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        <div className="flex-1 overflow-y-auto p-6">
          {loadingTree ? (
            <div className="text-sm text-muted-foreground">Загрузка дерева Благороста...</div>
          ) : (
            <div className="flex w-full flex-col gap-6">
              {/* Active Pipelines Dashboard */}
              {dashboardPipelines.length > 0 && (
                <section>
                  <div className="mb-3 flex items-center justify-between">
                    <h2 className="text-sm font-semibold">
                      Активные конвейеры ({dashboardPipelines.length})
                    </h2>
                  </div>
                  <div className="flex flex-col gap-3">
                    {dashboardPipelines.map((p) => {
                      const isWaiting = p.gate_status === "waiting_approval";
                      return (
                        <div
                          key={p.id}
                          className={`flex flex-col justify-between gap-3 rounded-lg border p-4 ${
                            isWaiting
                              ? "border-amber-500/60 bg-amber-500/5"
                              : "border-border bg-card"
                          }`}
                        >
                          <div>
                            <div className="flex items-start justify-between gap-2">
                              <button
                                type="button"
                                onClick={() => handleSelectComponent(p.component_blago_id)}
                                className="text-left hover:text-primary"
                              >
                                <div className="text-[11px] text-muted-foreground">
                                  {p.project_title || `Проект #${p.project_blago_id}`}
                                </div>
                                <div className="text-sm font-semibold">
                                  <span className="mr-1 font-mono text-xs text-primary">
                                    #{p.component_blago_id}
                                  </span>
                                  {p.component_title || p.name}
                                </div>
                              </button>
                              <span
                                className={`shrink-0 rounded-full border px-2 py-0.5 text-[10px] font-medium ${
                                  isWaiting
                                    ? "border-amber-500/40 bg-amber-500/15 text-amber-500"
                                    : "border-primary/40 bg-primary/10 text-primary"
                                }`}
                              >
                                {stageLabel(p.stage)}
                              </span>
                            </div>
                            {isWaiting && p.pending_summary && (
                              <p className="mt-2 text-xs text-amber-500">{p.pending_summary}</p>
                            )}
                            <div className="mt-3">
                              <MiniPipelineProgress pipeline={p} />
                            </div>
                          </div>

                          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-2.5 text-xs">
                            <span className="text-[11px] text-muted-foreground">
                              {p.audit_round > 0
                                ? `Аудит: раунд ${p.audit_round}`
                                : `PR: ${p.prs?.length ?? 0}`}
                            </span>
                            <div className="flex items-center gap-2">
                              {isWaiting && (
                                <button
                                  type="button"
                                  onClick={async () => {
                                    try {
                                      await approvePipeline(
                                        p.component_blago_id,
                                        "Одобрено с дашборда",
                                      );
                                      await loadTree();
                                    } catch (err) {
                                      setErrorMsg(
                                        err instanceof Error ? err.message : "Ошибка одобрения",
                                      );
                                    }
                                  }}
                                  className="rounded bg-emerald-600 px-2.5 py-1 text-[11px] font-medium text-white hover:opacity-90"
                                >
                                  Одобрить
                                </button>
                              )}
                              <button
                                type="button"
                                onClick={() => handleSelectComponent(p.component_blago_id)}
                                className="rounded border border-border px-2.5 py-1 text-[11px] hover:border-primary hover:text-primary"
                              >
                                Открыть →
                              </button>
                            </div>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </section>
              )}

              {/* Full-width Projects -> Components directory */}
              <section className="flex flex-col gap-3">
                <h2 className="text-sm font-semibold">Все проекты и компоненты</h2>
                {filteredProjects.map((proj) => {
                  const comps = proj.components ?? [];
                  const isExpanded = search.trim() !== "" || expandedProjects[proj.blago_id];
                  return (
                    <div key={proj.blago_id} className="rounded-lg border border-border bg-card">
                      <button
                        type="button"
                        onClick={() =>
                          setExpandedProjects((prev) => ({
                            ...prev,
                            [proj.blago_id]: !prev[proj.blago_id],
                          }))
                        }
                        className="flex w-full items-center gap-2.5 px-4 py-3 text-left hover:bg-muted/40"
                      >
                        {isExpanded ? (
                          <IconChevronDown className="h-4 w-4 shrink-0 text-muted-foreground" />
                        ) : (
                          <IconChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" />
                        )}
                        <IconFolder className="h-4 w-4 shrink-0 text-amber-500/80" />
                        <span className="font-mono text-xs text-muted-foreground">
                          #{proj.blago_id}
                        </span>
                        <span className="flex-1 truncate text-sm font-semibold">{proj.title}</span>
                        <span className="rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground">
                          {comps.length} комп.
                        </span>
                      </button>

                      {isExpanded && comps.length > 0 && (
                        <div className="grid grid-cols-1 gap-2 border-t border-border/70 p-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
                          {comps.map((comp) => (
                            <button
                              key={comp.blago_id}
                              type="button"
                              onClick={() => handleSelectComponent(comp.blago_id)}
                              className="flex flex-col items-start gap-1 rounded-md border border-border bg-background p-3 text-left transition-colors hover:border-primary hover:bg-primary/5"
                            >
                              <div className="flex w-full items-center justify-between gap-2">
                                <span className="font-mono text-[11px] font-semibold text-primary">
                                  #{comp.blago_id}
                                </span>
                                <span
                                  className={`rounded-full border px-1.5 py-0.5 text-[10px] font-medium ${statusBadgeClass(
                                    comp.status,
                                  )}`}
                                >
                                  {comp.status || "ACTIVE"}
                                </span>
                              </div>
                              <div className="line-clamp-2 text-xs font-medium text-foreground">
                                {comp.title}
                              </div>
                            </button>
                          ))}
                        </div>
                      )}
                    </div>
                  );
                })}
              </section>
            </div>
          )}
        </div>
      </div>
    );
  }

  // Screen 2: Full-width Component Workspace (/conveyor/components/:id)
  return (
    <div className="flex h-full min-h-0 w-full flex-col bg-background text-foreground">
      {/* Main content pane */}
      <main className="flex min-w-0 flex-1 flex-col overflow-hidden">
        {errorMsg && (
          <div className="flex items-center justify-between border-b border-destructive/30 bg-destructive/10 px-4 py-2 text-xs text-destructive">
            <span>{errorMsg}</span>
            <button
              type="button"
              onClick={() => setErrorMsg(null)}
              className="p-0.5 hover:opacity-70"
            >
              <IconX className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        {loadingDetail && !detail ? (
          <div className="p-6 text-sm text-muted-foreground">Загрузка компонента...</div>
        ) : !detail ? (
          <div className="flex flex-1 items-center justify-center p-6 text-sm text-muted-foreground">
            Выберите компонент в дереве слева.
          </div>
        ) : (
          <>
            {/* Component header (clean & compact) */}
            <header className="border-b border-border bg-card/30 px-5 pt-3 pb-0">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <button
                    type="button"
                    onClick={() => router.push("/conveyor")}
                    className="inline-flex items-center gap-1 rounded border border-border bg-background px-2 py-0.5 text-xs font-medium text-foreground hover:border-primary hover:text-primary"
                  >
                    <IconArrowLeft className="h-3.5 w-3.5" />
                    <span>Проекты</span>
                  </button>
                  <span className="text-xs text-muted-foreground">
                    {parentProject?.title ?? `Проект #${detail.component.project_blago_id}`} /
                  </span>
                  <h1 className="truncate text-sm font-semibold">
                    <span className="mr-1 font-mono text-xs text-primary">
                      #{detail.component.blago_id}
                    </span>
                    {detail.component.title}
                  </h1>
                  <span
                    className={`rounded-full border px-2 py-0.5 text-[10px] font-medium ${statusBadgeClass(
                      detail.component.status,
                    )}`}
                    title="Ончейн-статус компонента (меняется через подпись в ЛК Благороста)"
                  >
                    {detail.component.status || "ACTIVE"}
                  </span>
                </div>

                <div className="flex shrink-0 flex-wrap items-center gap-2 text-xs">
                  <GlobalMasterTimerPill
                    excludeComponentId={detail.component.blago_id}
                    onSelectComponent={handleSelectComponent}
                    onError={(m) => setErrorMsg(m)}
                  />
                  <BlagoAccountBadge
                    onError={(m) => setErrorMsg(m)}
                    onAuthChanged={() => {
                      void loadTree();
                      if (selectedCompId) void loadComponent(selectedCompId);
                    }}
                  />
                  <button
                    type="button"
                    onClick={() => setShowReposModal(true)}
                    className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 text-xs text-muted-foreground hover:border-primary hover:text-foreground"
                  >
                    <IconGitBranch className="h-3.5 w-3.5" />
                    <span>Репозитории ({detail.component.repo_ids?.length ?? 0})</span>
                  </button>
                  <MasterTimeWidget
                    componentId={detail.component.blago_id}
                    onError={(m) => setErrorMsg(m)}
                  />
                  <button
                    type="button"
                    onClick={() => void handleSync(false)}
                    disabled={syncing}
                    title="Обновить из Благороста"
                    className="rounded border border-border p-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                  >
                    <IconRefresh className={`h-3.5 w-3.5 ${syncing ? "animate-spin" : ""}`} />
                  </button>
                </div>
              </div>

              {/* Tabs — Agents chat first */}
              <div className="mt-2.5 flex flex-wrap gap-1">
                {(
                  [
                    { id: "orchestrator", label: "Агенты конвейера", icon: IconRobot },
                    {
                      id: "releases",
                      label: `Релизы и Задачи (${detail.issues.length})`,
                      icon: IconRocket,
                    },
                    {
                      id: "artifacts",
                      label: `Артефакты (${detail.artifacts.length})`,
                      icon: IconFileText,
                    },
                    { id: "context", label: "Контекст (Чаты и Звонки)", icon: IconMessageCircle },
                  ] as const
                ).map((tab) => {
                  const Icon = tab.icon;
                  const active = activeTab === tab.id;
                  return (
                    <button
                      key={tab.id}
                      type="button"
                      onClick={() => setActiveTab(tab.id)}
                      className={`flex items-center gap-1.5 whitespace-nowrap border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                        active
                          ? "border-primary text-primary"
                          : "border-transparent text-muted-foreground hover:text-foreground"
                      }`}
                    >
                      <Icon className="h-3.5 w-3.5" />
                      <span>{tab.label}</span>
                    </button>
                  );
                })}
              </div>
            </header>

            {/* Continuous Horizontal Delivery Pipeline Bar (100% width) */}
            {detail.pipeline && (
              <PipelineBar
                pipeline={detail.pipeline}
                onUpdated={(nextPipeline) => {
                  const prevStage = detail.pipeline?.stage;
                  const prevTaskId = detail.pipeline?.active_task_id;
                  setDetail((prev) => (prev ? { ...prev, pipeline: nextPipeline } : prev));
                  if (
                    nextPipeline.stage !== prevStage ||
                    nextPipeline.active_task_id !== prevTaskId
                  ) {
                    if (nextPipeline.active_task_id) {
                      setActiveAgentTaskId(nextPipeline.active_task_id);
                      setActiveTab("orchestrator");
                    } else {
                      setActiveAgentTaskId(detail.component.coordinator_id || "");
                    }
                  }
                }}
                onRunPrepPhase={(phase) => void handleLaunchBMAD(phase)}
                onOpenAgentTask={(tid) => {
                  setActiveAgentTaskId(tid);
                  setActiveTab("orchestrator");
                }}
                onError={(msg) => setErrorMsg(msg)}
              />
            )}

            {/* Tab content */}
            <div
              className={`min-h-0 flex-1 ${activeTab === "orchestrator" ? "flex flex-col overflow-hidden" : "overflow-y-auto p-5"}`}
            >
              {activeTab === "releases" && (
                <div className="flex flex-col gap-6">
                  {/* Releases section */}
                  <section>
                    <div className="mb-3 flex items-center justify-between gap-2">
                      <h2 className="text-sm font-semibold">
                        Релизы компонента ({detail.releases.length})
                      </h2>
                      <button
                        type="button"
                        onClick={() => setShowReleaseModal(true)}
                        className="flex shrink-0 items-center gap-1 whitespace-nowrap rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90"
                      >
                        <IconPlus className="h-3.5 w-3.5" />
                        <span>Создать релиз</span>
                      </button>
                    </div>

                    {detail.releases.length === 0 ? (
                      <div className="rounded-lg border border-dashed border-border p-4 text-xs text-muted-foreground">
                        Релизов пока нет. Нажмите «Создать релиз», чтобы сгруппировать пачку задач
                        компонента и вести её по этапам конвейера.
                      </div>
                    ) : (
                      <div className="flex flex-col gap-3">
                        {detail.releases.map((rel) => (
                          <div key={rel.id} className="rounded-lg border border-border bg-card p-4">
                            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                              <div className="flex items-center gap-2">
                                <IconRocket className="h-4 w-4 text-primary" />
                                <span className="font-medium text-sm">{rel.name}</span>
                                <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                                  Задач: {rel.tasks?.length ?? 0}
                                </span>
                              </div>
                              <span className="text-[11px] text-muted-foreground">
                                {new Date(rel.created_at).toLocaleString()}
                              </span>
                            </div>
                            <div className="flex flex-wrap items-center gap-1.5">
                              {RELEASE_STAGES.map((st, idx) => {
                                const currentIdx = RELEASE_STAGES.findIndex(
                                  (s) => s.id === rel.stage,
                                );
                                const isCurrent = st.id === rel.stage;
                                const isPassed = idx < currentIdx;
                                return (
                                  <button
                                    key={st.id}
                                    type="button"
                                    onClick={() => void handleStageChange(rel.id, st.id)}
                                    className={`flex items-center gap-1 rounded-md border px-2.5 py-1 text-xs transition-colors ${
                                      isCurrent
                                        ? "border-primary bg-primary/15 font-medium text-primary"
                                        : isPassed
                                          ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-500"
                                          : "border-border bg-background text-muted-foreground hover:bg-muted"
                                    }`}
                                  >
                                    {isPassed && <IconCheck className="h-3 w-3" />}
                                    <span>{st.label}</span>
                                  </button>
                                );
                              })}
                            </div>
                            {rel.tasks && rel.tasks.length > 0 && (
                              <div className="mt-3 flex flex-wrap gap-1.5 border-t border-border/60 pt-2.5">
                                {rel.tasks.map((rt) => (
                                  <span
                                    key={rt.kandev_task_id}
                                    className="rounded border border-border bg-muted/50 px-2 py-0.5 font-mono text-[11px]"
                                  >
                                    {rt.blago_issue_id || rt.kandev_task_id}
                                  </span>
                                ))}
                              </div>
                            )}
                          </div>
                        ))}
                      </div>
                    )}
                  </section>

                  {/* Issues table + inline detail panel */}
                  <section className="grid grid-cols-1 gap-4 lg:grid-cols-12">
                    <div className={selectedIssue ? "lg:col-span-7" : "lg:col-span-12"}>
                      <h2 className="mb-3 text-sm font-semibold">
                        Задачи и эпики Благороста ({detail.issues.length})
                      </h2>
                      {detail.issues.length === 0 ? (
                        <div className="rounded-lg border border-dashed border-border p-4 text-xs text-muted-foreground">
                          В компоненте пока нет задач.
                        </div>
                      ) : (
                        <div className="overflow-x-auto rounded-lg border border-border">
                          <table className="w-full text-left text-xs">
                            <thead className="border-b border-border bg-muted/40 text-muted-foreground">
                              <tr>
                                <th className="px-3 py-2 font-medium">ID</th>
                                <th className="px-3 py-2 font-medium">Задача</th>
                                <th className="px-3 py-2 font-medium">Статус</th>
                                <th className="px-3 py-2 font-medium">BLAGODEV</th>
                                <th className="px-3 py-2 font-medium">Субмастер</th>
                              </tr>
                            </thead>
                            <tbody className="divide-y divide-border">
                              {detail.issues.map((iss) => {
                                const isSel = selectedIssue?.id === iss.id;
                                const linked = detail.linked_tasks?.[iss.id];
                                return (
                                  <tr
                                    key={iss.id}
                                    onClick={() => setSelectedIssue(isSel ? null : iss)}
                                    className={`cursor-pointer transition-colors ${
                                      isSel ? "bg-primary/10" : "hover:bg-muted/40"
                                    }`}
                                  >
                                    <td className="whitespace-nowrap px-3 py-2 font-mono text-[11px] font-medium text-primary">
                                      {iss.id}
                                    </td>
                                    <td className="px-3 py-2">{iss.title}</td>
                                    <td
                                      className="whitespace-nowrap px-3 py-2"
                                      onClick={(e) => e.stopPropagation()}
                                    >
                                      <select
                                        value={iss.status}
                                        onChange={async (e) => {
                                          const nextStatus = e.target.value;
                                          const prevStatus = iss.status;
                                          setDetail((prev) =>
                                            prev
                                              ? {
                                                  ...prev,
                                                  issues: prev.issues.map((item) =>
                                                    item.id === iss.id
                                                      ? { ...item, status: nextStatus }
                                                      : item,
                                                  ),
                                                }
                                              : prev,
                                          );
                                          try {
                                            await updateBlagoIssueStatus(iss.id, nextStatus);
                                          } catch (err) {
                                            setDetail((prev) =>
                                              prev
                                                ? {
                                                    ...prev,
                                                    issues: prev.issues.map((item) =>
                                                      item.id === iss.id
                                                        ? { ...item, status: prevStatus }
                                                        : item,
                                                    ),
                                                  }
                                                : prev,
                                            );
                                            setErrorMsg(
                                              err instanceof Error
                                                ? err.message
                                                : "Не удалось обновить статус задачи",
                                            );
                                          }
                                        }}
                                        className={`cursor-pointer rounded-full border px-2 py-0.5 text-[10px] font-medium focus:outline-none ${statusBadgeClass(
                                          iss.status,
                                        )}`}
                                        title="Сменить статус задачи в Благоросте"
                                      >
                                        {[
                                          "BACKLOG",
                                          "TODO",
                                          "IN_PROGRESS",
                                          "ON_REVIEW",
                                          "DONE",
                                          "CANCELLED",
                                        ].map((st) => (
                                          <option
                                            key={st}
                                            value={st}
                                            className="bg-background text-foreground"
                                          >
                                            {st}
                                          </option>
                                        ))}
                                      </select>
                                    </td>
                                    <td
                                      className="whitespace-nowrap px-3 py-2"
                                      onClick={(e) => e.stopPropagation()}
                                    >
                                      {linked ? (
                                        <button
                                          type="button"
                                          onClick={() => router.push(linkToTask(linked.task_id))}
                                          className="inline-flex items-center gap-1 rounded border border-emerald-500/40 bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-500 hover:bg-emerald-500/20"
                                        >
                                          <IconExternalLink className="h-3 w-3" />
                                          <span>{linked.state || "Открыть"}</span>
                                        </button>
                                      ) : (
                                        <button
                                          type="button"
                                          onClick={() => openLaunchModal(iss)}
                                          className="inline-flex items-center gap-1 rounded border border-border px-2 py-0.5 text-[10px] text-muted-foreground hover:border-primary hover:text-primary"
                                        >
                                          <IconPlayerPlay className="h-3 w-3" />
                                          <span>В работу</span>
                                        </button>
                                      )}
                                    </td>
                                    <td className="whitespace-nowrap px-3 py-2 text-muted-foreground">
                                      {iss.submaster}
                                    </td>
                                  </tr>
                                );
                              })}
                            </tbody>
                          </table>
                        </div>
                      )}
                    </div>

                    {selectedIssue && (
                      <div className="lg:col-span-5">
                        <div className="sticky top-0 rounded-lg border border-border bg-card">
                          <div className="flex items-start justify-between gap-2 border-b border-border px-4 py-3">
                            <div className="min-w-0">
                              <div className="flex items-center gap-2">
                                <span className="font-mono text-xs font-semibold text-primary">
                                  {selectedIssue.id}
                                </span>
                                <span
                                  className={`rounded-full border px-2 py-0.5 text-[10px] font-medium ${statusBadgeClass(
                                    selectedIssue.status,
                                  )}`}
                                >
                                  {selectedIssue.status}
                                </span>
                              </div>
                              <div className="mt-1 text-sm font-semibold">
                                {selectedIssue.title}
                              </div>
                            </div>
                            <button
                              type="button"
                              onClick={() => setSelectedIssue(null)}
                              className="rounded p-1 text-muted-foreground hover:bg-muted"
                            >
                              <IconX className="h-4 w-4" />
                            </button>
                          </div>

                          <div className="max-h-[60vh] overflow-y-auto p-4">
                            <div className="mb-3 flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
                              <div className="flex items-center gap-2">
                                <span>Приоритет: {selectedIssue.priority || "—"}</span>
                                <span>·</span>
                                <span>Субмастер: {selectedIssue.submaster || "—"}</span>
                              </div>
                              {detail.linked_tasks?.[selectedIssue.id] ? (
                                <button
                                  type="button"
                                  onClick={() =>
                                    router.push(
                                      linkToTask(detail.linked_tasks![selectedIssue.id].task_id),
                                    )
                                  }
                                  className="inline-flex items-center gap-1 rounded-md bg-emerald-600 px-2.5 py-1 text-xs font-medium text-white hover:opacity-90"
                                >
                                  <IconExternalLink className="h-3.5 w-3.5" />
                                  <span>Открыть в BLAGODEV</span>
                                </button>
                              ) : (
                                <button
                                  type="button"
                                  onClick={() => openLaunchModal(selectedIssue)}
                                  className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90"
                                >
                                  <IconPlayerPlay className="h-3.5 w-3.5" />
                                  <span>Запустить в BLAGODEV</span>
                                </button>
                              )}
                            </div>

                            <ConveyorMarkdown
                              content={selectedIssue.description || "(Описание не заполнено)"}
                              stripFrontmatter={false}
                            />

                            {detail.releases.length > 0 && (
                              <div className="mt-4 border-t border-border pt-3">
                                <div className="mb-1.5 text-[11px] font-medium text-muted-foreground">
                                  Включить задачу в релиз:
                                </div>
                                <div className="flex flex-wrap gap-1.5">
                                  {detail.releases.map((rel) => {
                                    const attached = rel.tasks?.some(
                                      (t) => t.blago_issue_id === selectedIssue.id,
                                    );
                                    return (
                                      <button
                                        key={rel.id}
                                        type="button"
                                        disabled={attached}
                                        onClick={() =>
                                          void handleAttachIssueToRelease(rel.id, selectedIssue.id)
                                        }
                                        className={`rounded border px-2 py-0.5 text-xs ${
                                          attached
                                            ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-500"
                                            : "border-border hover:bg-muted"
                                        }`}
                                      >
                                        {attached ? `✓ ${rel.name}` : `+ ${rel.name}`}
                                      </button>
                                    );
                                  })}
                                </div>
                              </div>
                            )}

                            <div className="mt-3 truncate font-mono text-[10px] text-muted-foreground">
                              {selectedIssue.file_path}
                            </div>
                          </div>
                        </div>
                      </div>
                    )}
                  </section>
                </div>
              )}

              {activeTab === "artifacts" && (
                <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
                  <div className="lg:col-span-4 flex min-w-0 flex-col gap-3">
                    <div className="flex items-center justify-between gap-2">
                      <h2 className="truncate text-sm font-semibold">Артефакты</h2>
                      <button
                        type="button"
                        onClick={() => setShowNewArtifact((v) => !v)}
                        className="flex shrink-0 items-center gap-1 whitespace-nowrap rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90"
                      >
                        <IconPlus className="h-3.5 w-3.5" />
                        <span>Новый</span>
                      </button>
                    </div>

                    {showNewArtifact && (
                      <div className="flex flex-col gap-2 rounded-lg border border-border bg-card p-3">
                        <input
                          type="text"
                          value={newArtTitle}
                          onChange={(e) => setNewArtTitle(e.target.value)}
                          placeholder="Название (напр. UX-дизайн)"
                          className="w-full min-w-0 rounded border border-border bg-background px-2.5 py-1.5 text-xs"
                        />
                        <div className="flex flex-col gap-2">
                          <select
                            value={newArtKind}
                            onChange={(e) => setNewArtKind(e.target.value)}
                            className="w-full min-w-0 rounded border border-border bg-background px-2 py-1 text-xs"
                          >
                            <option value="prd">PRD</option>
                            <option value="arch">Архитектура</option>
                            <option value="ux">Дизайн / UX</option>
                            <option value="bpmn">BPMN</option>
                            <option value="mermaid">Mermaid</option>
                            <option value="other">Документ</option>
                          </select>
                          <select
                            value={newArtMode}
                            onChange={(e) => setNewArtMode(e.target.value as PublishMode)}
                            className="w-full min-w-0 rounded border border-border bg-background px-2 py-1 text-xs"
                          >
                            <option value="manual">Черновик (утвердить вручную)</option>
                            <option value="auto">Сразу в Благорост (auto)</option>
                          </select>
                        </div>
                        <textarea
                          rows={6}
                          value={newArtContent}
                          onChange={(e) => setNewArtContent(e.target.value)}
                          placeholder="# Содержимое артефакта в Markdown..."
                          className="w-full min-w-0 rounded border border-border bg-background p-2 font-mono text-xs"
                        />
                        <div className="flex justify-end gap-2">
                          <button
                            type="button"
                            onClick={() => setShowNewArtifact(false)}
                            className="rounded border border-border px-2.5 py-1 text-xs"
                          >
                            Отмена
                          </button>
                          <button
                            type="button"
                            onClick={() => void handleSaveArtifact()}
                            disabled={savingArt || !newArtTitle.trim()}
                            className="rounded bg-primary px-3 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50"
                          >
                            {savingArt ? "Сохранение..." : "Сохранить"}
                          </button>
                        </div>
                      </div>
                    )}

                    <div className="flex flex-col gap-1.5">
                      {detail.artifacts.length === 0 ? (
                        <div className="rounded-lg border border-dashed border-border p-4 text-xs text-muted-foreground">
                          Артефактов пока нет.
                        </div>
                      ) : (
                        detail.artifacts.map((art) => {
                          const active = selectedArtifact?.id === art.id;
                          return (
                            <div
                              key={art.id}
                              onClick={() => void handleOpenArtifact(art.id)}
                              className={`cursor-pointer rounded-lg border p-3 transition-colors ${
                                active
                                  ? "border-primary bg-primary/10"
                                  : "border-border bg-card hover:bg-muted/40"
                              }`}
                            >
                              <div className="flex items-start justify-between gap-2">
                                <div className="min-w-0">
                                  <div className="truncate text-xs font-medium">{art.title}</div>
                                  <div className="mt-1 flex items-center gap-2 text-[10px] text-muted-foreground">
                                    <span className="rounded bg-muted px-1.5 py-0.5 uppercase">
                                      {art.kind}
                                    </span>
                                    <span>
                                      {art.publish_status === "published"
                                        ? "Опубликован"
                                        : art.publish_status === "pending_approval"
                                          ? "Ждёт утверждения"
                                          : "Черновик"}
                                    </span>
                                  </div>
                                </div>
                                {art.publish_status !== "published" && (
                                  <button
                                    type="button"
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      void handlePublishArtifact(art.id);
                                    }}
                                    disabled={publishingArtId === art.id}
                                    className="flex shrink-0 items-center gap-1 rounded border border-emerald-500/40 bg-emerald-500/15 px-2 py-1 text-[10px] font-medium text-emerald-500 hover:bg-emerald-500/25 disabled:opacity-50"
                                  >
                                    <IconCloudUpload className="h-3 w-3" />
                                    <span>
                                      {publishingArtId === art.id ? "..." : "В Благорост"}
                                    </span>
                                  </button>
                                )}
                              </div>
                            </div>
                          );
                        })
                      )}
                    </div>
                  </div>

                  <div className="lg:col-span-8 min-w-0">
                    {selectedArtifact ? (
                      <div className="flex flex-col rounded-lg border border-border bg-card">
                        <div className="flex items-center justify-between border-b border-border px-4 py-2.5">
                          <div className="min-w-0">
                            <div className="truncate text-sm font-semibold">
                              {selectedArtifact.title}
                            </div>
                            <div className="truncate font-mono text-[10px] text-muted-foreground">
                              {selectedArtifact.file_path}
                            </div>
                          </div>
                        </div>
                        <div className="max-h-[70vh] overflow-y-auto p-5">
                          <ConveyorMarkdown
                            content={selectedArtifact.content || ""}
                            stripFrontmatter={true}
                          />
                        </div>
                      </div>
                    ) : (
                      <div className="flex h-64 items-center justify-center rounded-lg border border-dashed border-border text-xs text-muted-foreground">
                        Выберите артефакт слева для просмотра.
                      </div>
                    )}
                  </div>
                </div>
              )}

              {activeTab === "context" && (
                <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
                  <div className="lg:col-span-7 flex min-w-0 flex-col gap-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <h2 className="text-sm font-semibold">Проектный чат (messages/)</h2>
                      <div className="flex flex-wrap items-center gap-2">
                        <input
                          type="text"
                          value={chatQuery}
                          onChange={(e) => setChatQuery(e.target.value)}
                          placeholder="Фильтр по тексту..."
                          className="rounded border border-border bg-background px-2 py-1 text-xs"
                        />
                        <select
                          value={chatDays}
                          onChange={(e) => setChatDays(Number(e.target.value))}
                          className="rounded border border-border bg-background px-2 py-1 text-xs"
                        >
                          <option value={7}>7 дней</option>
                          <option value={14}>14 дней</option>
                          <option value={30}>30 дней</option>
                          <option value={90}>90 дней</option>
                        </select>
                        <button
                          type="button"
                          onClick={() => void loadContext()}
                          className="rounded border border-border px-2 py-1 text-xs hover:bg-muted"
                        >
                          Найти
                        </button>
                      </div>
                    </div>

                    {loadingContext ? (
                      <div className="text-xs text-muted-foreground">Загрузка чата...</div>
                    ) : chatMessages.length === 0 ? (
                      <div className="rounded-lg border border-dashed border-border p-4 text-xs text-muted-foreground">
                        Сообщений за выбранный период не найдено.
                      </div>
                    ) : (
                      <div className="flex flex-col gap-3">
                        {chatMessages.map((m) => (
                          <div key={m.file} className="rounded-lg border border-border bg-card p-4">
                            <div className="mb-2 font-mono text-[11px] font-semibold text-primary">
                              {m.date}
                            </div>
                            <ConveyorMarkdown content={m.content} stripFrontmatter={true} />
                          </div>
                        ))}
                      </div>
                    )}
                  </div>

                  <div className="lg:col-span-5 flex min-w-0 flex-col gap-3">
                    <h2 className="text-sm font-semibold">
                      Транскрипции звонков ({meetings.length})
                    </h2>
                    {meetings.length === 0 ? (
                      <div className="rounded-lg border border-dashed border-border p-4 text-xs text-muted-foreground">
                        Транскрипций звонков для этого проекта нет.
                      </div>
                    ) : (
                      <div className="flex flex-col gap-1.5">
                        {meetings.map((mt) => (
                          <button
                            key={mt.name}
                            type="button"
                            onClick={() => void handleOpenMeeting(mt.name)}
                            className={`rounded-lg border p-2.5 text-left text-xs transition-colors ${
                              selectedMeeting?.name === mt.name
                                ? "border-primary bg-primary/10"
                                : "border-border bg-card hover:bg-muted/40"
                            }`}
                          >
                            <div className="truncate font-mono text-[11px] font-medium">
                              {mt.name}
                            </div>
                            <div className="mt-0.5 text-[10px] text-muted-foreground">
                              {mt.is_memo ? "Заметка (memo)" : "Транскрипция"} · {mt.size_bytes} Б
                            </div>
                          </button>
                        ))}
                      </div>
                    )}

                    {selectedMeeting && (
                      <div className="rounded-lg border border-border bg-card p-4">
                        <div className="mb-2 font-mono text-xs font-semibold">
                          {selectedMeeting.name}
                        </div>
                        <div className="max-h-96 overflow-y-auto">
                          <ConveyorMarkdown
                            content={selectedMeeting.content || "(Пусто)"}
                            stripFrontmatter={true}
                          />
                        </div>
                      </div>
                    )}
                  </div>
                </div>
              )}

              {activeTab === "orchestrator" &&
                (() => {
                  const agentTabs: { id: string; label: string; role: string }[] = [];
                  if (detail.component.coordinator_id) {
                    agentTabs.push({
                      id: detail.component.coordinator_id,
                      label: "Оркестратор",
                      role: "Координатор компонента",
                    });
                  }
                  if (
                    detail.pipeline?.active_task_id &&
                    detail.pipeline.active_task_id !== detail.component.coordinator_id
                  ) {
                    agentTabs.push({
                      id: detail.pipeline.active_task_id,
                      label: `Агент: ${stageLabel(detail.pipeline.stage)}`,
                      role: "Текущий этап",
                    });
                  }
                  for (const [issueId, lt] of Object.entries(detail.linked_tasks ?? {})) {
                    if (!agentTabs.some((t) => t.id === lt.task_id)) {
                      agentTabs.push({
                        id: lt.task_id,
                        label: issueId,
                        role: lt.title,
                      });
                    }
                  }
                  const currentChatId = activeAgentTaskId || agentTabs[0]?.id || "";

                  if (!currentChatId) {
                    return (
                      <div className="flex flex-1 items-center justify-center p-6">
                        <div className="flex max-w-md flex-col items-center gap-4 rounded-xl border border-border bg-card p-6 text-center">
                          <div className="flex h-11 w-11 items-center justify-center rounded-full bg-primary/10 text-primary">
                            <IconRobot className="h-6 w-6" />
                          </div>
                          <div>
                            <h2 className="text-sm font-semibold">
                              Агент-оркестратор компонента #{detail.component.blago_id}
                            </h2>
                            <p className="mt-1 text-xs text-muted-foreground">
                              Полноценный чат с оркестратором откроется прямо здесь. Он видит этап
                              конвейера, артефакты, чаты и управляет задачами компонента через MCP
                              `/mcp/blago`.
                            </p>
                          </div>
                          {catalog && catalog.agent_profiles.length > 0 && (
                            <div className="flex w-full items-center gap-2 text-xs">
                              <label className="shrink-0 text-muted-foreground">Профиль:</label>
                              <select
                                value={orchProfileId}
                                onChange={(e) => setOrchProfileId(e.target.value)}
                                className="flex-1 rounded-md border border-border bg-background px-2.5 py-1.5 text-xs"
                              >
                                {catalog.agent_profiles.map((p) => (
                                  <option key={p.id} value={p.id}>
                                    {p.name} {p.model ? `(${p.model})` : ""}
                                  </option>
                                ))}
                              </select>
                            </div>
                          )}
                          <button
                            type="button"
                            disabled={orchBusy}
                            onClick={() => void handleLaunchOrchestrator()}
                            className="inline-flex items-center gap-1.5 rounded-md bg-primary px-4 py-2 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                          >
                            <IconRobot className="h-4 w-4" />
                            <span>
                              {orchBusy
                                ? "Запуск Оркестратора..."
                                : "Запустить Агента-оркестратора"}
                            </span>
                          </button>
                        </div>
                      </div>
                    );
                  }

                  return (
                    <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
                      {/* Agent switcher bar */}
                      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-muted/20 px-4 py-1.5">
                        <div className="flex flex-wrap items-center gap-1.5">
                          {agentTabs.map((ag) => {
                            const isCurrent = ag.id === currentChatId;
                            return (
                              <button
                                key={ag.id}
                                type="button"
                                onClick={() => setActiveAgentTaskId(ag.id)}
                                title={ag.role}
                                className={`inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs transition-colors ${
                                  isCurrent
                                    ? "border-primary bg-primary/15 font-medium text-primary"
                                    : "border-border bg-background text-muted-foreground hover:text-foreground"
                                }`}
                              >
                                <IconRobot className="h-3.5 w-3.5" />
                                <span>{ag.label}</span>
                              </button>
                            );
                          })}
                          {!detail.component.coordinator_id && (
                            <button
                              type="button"
                              disabled={orchBusy}
                              onClick={() => void handleLaunchOrchestrator()}
                              className="inline-flex items-center gap-1 rounded-md border border-dashed border-border px-2.5 py-1 text-xs text-muted-foreground hover:border-primary hover:text-primary"
                            >
                              <IconPlus className="h-3.5 w-3.5" />
                              <span>Запустить Оркестратора</span>
                            </button>
                          )}
                        </div>
                      </div>

                      {/* Full native BLAGODEV agent chat workspace (no simple=1) */}
                      <div className="min-h-0 flex-1 overflow-hidden">
                        <TaskDetailRoute key={currentChatId} taskId={currentChatId} />
                      </div>
                    </div>
                  );
                })()}
            </div>
          </>
        )}
      </main>

      {/* Modal: Component Repositories */}
      {showReposModal && detail && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={() => setShowReposModal(false)}
        >
          <div
            className="w-full max-w-2xl rounded-lg border border-border bg-card p-5 shadow-lg"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="mb-3 flex items-center justify-between">
              <div className="flex items-center gap-2 text-sm font-semibold">
                <IconGitBranch className="h-4 w-4 text-primary" />
                <span>Репозитории компонента #{detail.component.blago_id}</span>
              </div>
              <button
                type="button"
                onClick={() => setShowReposModal(false)}
                className="rounded p-1 text-muted-foreground hover:bg-muted"
              >
                <IconX className="h-4 w-4" />
              </button>
            </div>
            <p className="mb-3 text-xs text-muted-foreground">
              Выбранные репозитории автоматически подставляются при запуске Оркестратора, задач и
              автоматизаций этапов.
            </p>
            <div className="grid max-h-72 grid-cols-2 gap-1.5 overflow-y-auto sm:grid-cols-3">
              {(catalog?.repositories ?? []).map((repo) => {
                const checked = detail.component.repo_ids?.includes(repo.id) ?? false;
                return (
                  <label
                    key={repo.id}
                    className={`flex cursor-pointer items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs transition-colors ${
                      checked
                        ? "border-primary bg-primary/10 font-medium text-primary"
                        : "border-border bg-background text-muted-foreground hover:bg-muted/40"
                    }`}
                  >
                    <input
                      type="checkbox"
                      checked={checked}
                      disabled={savingRepos}
                      onChange={() => void handleToggleComponentRepo(repo.id)}
                    />
                    <span className="truncate">{repo.name}</span>
                  </label>
                );
              })}
            </div>
            <div className="mt-4 flex justify-end">
              <button
                type="button"
                onClick={() => setShowReposModal(false)}
                className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground"
              >
                Готово
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Modal: Launch Blagorost Issue in BLAGODEV (TASKS) */}
      {launchModalIssue && detail && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={() => setLaunchModalIssue(null)}
        >
          <div
            className="w-full max-w-md rounded-lg border border-border bg-card p-5 shadow-lg"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="mb-3 flex items-center justify-between">
              <h3 className="text-sm font-semibold">Запустить {launchModalIssue.id} в BLAGODEV</h3>
              <button
                type="button"
                onClick={() => setLaunchModalIssue(null)}
                className="rounded p-1 text-muted-foreground hover:bg-muted"
              >
                <IconX className="h-4 w-4" />
              </button>
            </div>
            <p className="mb-3 text-xs text-muted-foreground">{launchModalIssue.title}</p>

            <div className="flex flex-col gap-3">
              <div>
                <label className="mb-1 block text-xs font-medium text-muted-foreground">
                  Репозиторий
                </label>
                <select
                  value={launchRepoId}
                  onChange={(e) => setLaunchRepoId(e.target.value)}
                  className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs"
                >
                  {(catalog?.repositories ?? []).map((r) => (
                    <option key={r.id} value={r.id}>
                      {r.name}
                    </option>
                  ))}
                </select>
              </div>

              <div>
                <label className="mb-1 block text-xs font-medium text-muted-foreground">
                  Воркфлоу
                </label>
                <select
                  value={launchWorkflowId}
                  disabled={launchAutoReview}
                  onChange={(e) => setLaunchWorkflowId(e.target.value)}
                  className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs disabled:opacity-60"
                >
                  {(catalog?.workflows ?? []).map((w) => (
                    <option key={w.id} value={w.id}>
                      {w.name}
                    </option>
                  ))}
                </select>
                <label className="mt-2 flex cursor-pointer items-start gap-2 text-xs">
                  <input
                    type="checkbox"
                    checked={launchAutoReview}
                    onChange={(e) => setLaunchAutoReview(e.target.checked)}
                    className="mt-0.5"
                  />
                  <span>
                    Авто-ревью при переходе в Review{" "}
                    <span className="text-muted-foreground">
                      (воркфлоу «Эпик (BMAD + Авто-ревью)»)
                    </span>
                  </span>
                </label>
              </div>

              <div>
                <label className="mb-1 block text-xs font-medium text-muted-foreground">
                  Профиль агента
                </label>
                <select
                  value={launchProfileId}
                  onChange={(e) => setLaunchProfileId(e.target.value)}
                  className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs"
                >
                  {(catalog?.agent_profiles ?? []).map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name} {p.model ? `(${p.model})` : ""}
                    </option>
                  ))}
                </select>
              </div>

              {detail.releases.length > 0 && (
                <div>
                  <label className="mb-1 block text-xs font-medium text-muted-foreground">
                    Привязать к релизу (опционально)
                  </label>
                  <select
                    value={launchReleaseId}
                    onChange={(e) => setLaunchReleaseId(e.target.value)}
                    className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs"
                  >
                    <option value="">Без привязки к релизу</option>
                    {detail.releases.map((rel) => (
                      <option key={rel.id} value={rel.id}>
                        {rel.name}
                      </option>
                    ))}
                  </select>
                </div>
              )}

              <div className="mt-1 flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setLaunchModalIssue(null)}
                  className="rounded-md border border-border px-3 py-1.5 text-xs hover:bg-muted"
                >
                  Отмена
                </button>
                <button
                  type="button"
                  disabled={launching}
                  onClick={() => void handleLaunchIssue()}
                  className="inline-flex items-center gap-1 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                >
                  <IconPlayerPlay className="h-3.5 w-3.5" />
                  <span>{launching ? "Запуск..." : "В работу"}</span>
                </button>
              </div>
            </div>
          </div>
        </div>
      )}

      {/* Modal: Create Release */}
      {showReleaseModal && detail && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={() => setShowReleaseModal(false)}
        >
          <div
            className="w-full max-w-md rounded-lg border border-border bg-card p-5 shadow-lg"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="mb-3 flex items-center justify-between">
              <h3 className="text-sm font-semibold">
                Новый релиз компонента #{detail.component.blago_id}
              </h3>
              <button
                type="button"
                onClick={() => setShowReleaseModal(false)}
                className="rounded p-1 text-muted-foreground hover:bg-muted"
              >
                <IconX className="h-4 w-4" />
              </button>
            </div>

            <div className="flex flex-col gap-3">
              <div>
                <label className="mb-1 block text-xs font-medium text-muted-foreground">
                  Название релиза
                </label>
                <input
                  type="text"
                  autoFocus
                  value={newReleaseName}
                  onChange={(e) => setNewReleaseName(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && newReleaseName.trim()) {
                      void handleCreateRelease();
                    }
                  }}
                  placeholder="Например: v1.0.0 — Первый релиз"
                  className="w-full rounded-md border border-border bg-background px-3 py-1.5 text-xs focus:border-primary focus:outline-none"
                />
              </div>

              {detail.issues.length > 0 && (
                <div>
                  <label className="mb-1 block text-xs font-medium text-muted-foreground">
                    Включить задачи-эпики (опционально)
                  </label>
                  <div className="max-h-48 overflow-y-auto rounded-md border border-border bg-background p-2">
                    {detail.issues.map((iss) => {
                      const checked = newReleaseIssues.includes(iss.id);
                      return (
                        <label
                          key={iss.id}
                          className="flex cursor-pointer items-center gap-2 rounded px-1.5 py-1 text-xs hover:bg-muted/50"
                        >
                          <input
                            type="checkbox"
                            checked={checked}
                            onChange={() =>
                              setNewReleaseIssues((prev) =>
                                checked ? prev.filter((id) => id !== iss.id) : [...prev, iss.id],
                              )
                            }
                          />
                          <span className="font-mono text-[11px] text-primary">{iss.id}</span>
                          <span className="truncate">{iss.title}</span>
                        </label>
                      );
                    })}
                  </div>
                </div>
              )}

              <div className="mt-1 flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setShowReleaseModal(false)}
                  className="rounded-md border border-border px-3 py-1.5 text-xs hover:bg-muted"
                >
                  Отмена
                </button>
                <button
                  type="button"
                  onClick={() => void handleCreateRelease()}
                  disabled={creatingRelease || !newReleaseName.trim()}
                  className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                >
                  {creatingRelease ? "Создание..." : "Создать релиз"}
                </button>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
