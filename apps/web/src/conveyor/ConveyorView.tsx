import { useCallback, useEffect, useMemo, useState } from "react";
import {
  IconCheck,
  IconChevronDown,
  IconChevronRight,
  IconCloudUpload,
  IconFileText,
  IconFolder,
  IconGitBranch,
  IconMessageCircle,
  IconPlus,
  IconRefresh,
  IconRobot,
  IconRocket,
  IconSearch,
  IconStack2,
} from "@tabler/icons-react";
import { useRouter } from "@/lib/routing/client-router";
import {
  type ChatMessageFile,
  type ComponentDetailResponse,
  type ConveyorArtifact,
  type ConveyorProject,
  type MeetingEntry,
  type PublishMode,
  type ReleaseStage,
  type SyncStatus,
  createComponentRelease,
  createConveyorArtifact,
  getArtifactDetail,
  getComponentDetail,
  getConveyorStatus,
  getProjectChat,
  getProjectMeetings,
  listConveyorProjects,
  publishConveyorArtifact,
  syncConveyor,
  updateReleaseStage,
} from "./api";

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
  DONE: "bg-emerald-500/15 text-emerald-400 border-emerald-500/30",
  IN_PROGRESS: "bg-blue-500/15 text-blue-400 border-blue-500/30",
  ON_REVIEW: "bg-amber-500/15 text-amber-400 border-amber-500/30",
  ACTIVE: "bg-emerald-500/15 text-emerald-400 border-emerald-500/30",
  PENDING: "bg-amber-500/15 text-amber-400 border-amber-500/30",
  BACKLOG: "bg-muted text-muted-foreground border-border",
  TODO: "bg-muted text-muted-foreground border-border",
};

function statusBadgeClass(status: string): string {
  return STATUS_BADGE_MAP[status?.toUpperCase()] ?? "bg-muted text-muted-foreground border-border";
}

export function ConveyorView({ componentId }: { componentId?: string }) {
  const router = useRouter();
  const [status, setStatus] = useState<SyncStatus | null>(null);
  const [projects, setProjects] = useState<ConveyorProject[]>([]);
  const [loadingTree, setLoadingTree] = useState(true);
  const [syncing, setSyncing] = useState(false);
  const [search, setSearch] = useState("");
  const [expandedProjects, setExpandedProjects] = useState<Record<string, boolean>>({});

  const [selectedCompId, setSelectedCompId] = useState<string>(componentId ?? "");
  const [detail, setDetail] = useState<ComponentDetailResponse | null>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);
  const [activeTab, setActiveTab] = useState<ComponentTab>("releases");

  // Artifact viewer & creator state
  const [selectedArtifact, setSelectedArtifact] = useState<ConveyorArtifact | null>(null);
  const [showNewArtifact, setShowNewArtifact] = useState(false);
  const [newArtTitle, setNewArtTitle] = useState("");
  const [newArtKind, setNewArtKind] = useState("prd");
  const [newArtMode, setNewArtMode] = useState<PublishMode>("manual");
  const [newArtContent, setNewArtContent] = useState("");
  const [savingArt, setSavingArt] = useState(false);
  const [publishingArtId, setPublishingArtId] = useState<string | null>(null);

  // Release creator state
  const [newReleaseName, setNewReleaseName] = useState("");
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
      const [st, pr] = await Promise.all([getConveyorStatus(), listConveyorProjects()]);
      setStatus(st);
      setProjects(pr.projects ?? []);

      setExpandedProjects((prev) => {
        if (Object.keys(prev).length > 0) return prev;
        const next: Record<string, boolean> = {};
        for (const p of pr.projects ?? []) {
          if ((p.components?.length ?? 0) > 0) {
            next[p.blago_id] = p.blago_id === "7" || p.components?.some((c) => c.blago_id === componentId) === true;
          }
        }
        return next;
      });

      if (!selectedCompId && !componentId) {
        const comp79 = pr.projects?.flatMap((p) => p.components ?? []).find((c) => c.blago_id === "79");
        const firstComp = comp79 ?? pr.projects?.flatMap((p) => p.components ?? [])[0];
        if (firstComp) {
          setSelectedCompId(firstComp.blago_id);
        }
      }
    } finally {
      setLoadingTree(false);
    }
  }, [componentId, selectedCompId]);

  useEffect(() => {
    void loadTree();
  }, [loadTree]);

  useEffect(() => {
    if (componentId && componentId !== selectedCompId) {
      setSelectedCompId(componentId);
    }
  }, [componentId, selectedCompId]);

  const loadComponent = useCallback(async (compId: string) => {
    if (!compId) return;
    setLoadingDetail(true);
    setSelectedArtifact(null);
    setSelectedMeeting(null);
    try {
      const data = await getComponentDetail(compId);
      setDetail(data);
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
    setSelectedCompId(compId);
    router.push(`/conveyor/components/${encodeURIComponent(compId)}`);
  };

  const handleSync = async (pull: boolean) => {
    setSyncing(true);
    try {
      const st = await syncConveyor(pull);
      setStatus(st);
      await loadTree();
      if (selectedCompId) {
        await loadComponent(selectedCompId);
      }
    } finally {
      setSyncing(false);
    }
  };

  const handleOpenArtifact = async (artId: string) => {
    const res = await getArtifactDetail(artId);
    setSelectedArtifact(res.artifact);
  };

  const handleSaveArtifact = async () => {
    if (!detail || !newArtTitle.trim()) return;
    setSavingArt(true);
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
    } finally {
      setSavingArt(false);
    }
  };

  const handlePublishArtifact = async (artId: string) => {
    if (!detail) return;
    setPublishingArtId(artId);
    try {
      const res = await publishConveyorArtifact(artId);
      await loadComponent(detail.component.blago_id);
      setSelectedArtifact(res.artifact);
    } finally {
      setPublishingArtId(null);
    }
  };

  const handleCreateRelease = async () => {
    if (!detail || !newReleaseName.trim()) return;
    setCreatingRelease(true);
    try {
      await createComponentRelease(detail.component.blago_id, newReleaseName.trim(), "dev");
      setNewReleaseName("");
      await loadComponent(detail.component.blago_id);
    } finally {
      setCreatingRelease(false);
    }
  };

  const handleStageChange = async (releaseId: string, stage: ReleaseStage) => {
    if (!detail) return;
    await updateReleaseStage(releaseId, stage);
    await loadComponent(detail.component.blago_id);
  };

  const handleOpenMeeting = async (name: string) => {
    const projectId = detail?.component.project_blago_id;
    if (!projectId) return;
    const res = await getProjectMeetings(projectId, name);
    if (res.meetings?.[0]) {
      setSelectedMeeting(res.meetings[0]);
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

  return (
    <div className="flex h-full min-h-0 w-full bg-background text-foreground">
      {/* Left pane: Blagorost Projects -> Components tree */}
      <aside className="flex w-80 shrink-0 flex-col border-r border-border bg-card/40">
        <div className="flex items-center justify-between border-b border-border px-3 py-2.5">
          <div className="flex items-center gap-2 font-medium text-sm">
            <IconStack2 className="h-4 w-4 text-primary" />
            <span>Конвейер Благороста</span>
          </div>
          <div className="flex items-center gap-1">
            <button
              type="button"
              onClick={() => void handleSync(false)}
              disabled={syncing}
              title="Пересканировать ~/blago/production"
              className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
            >
              <IconRefresh className={`h-4 w-4 ${syncing ? "animate-spin" : ""}`} />
            </button>
            <button
              type="button"
              onClick={() => void handleSync(true)}
              disabled={syncing}
              title="Выполнить blago pull и обновить"
              className="rounded border border-border px-2 py-0.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
            >
              Pull
            </button>
          </div>
        </div>

        <div className="border-b border-border p-2">
          <div className="relative">
            <IconSearch className="pointer-events-none absolute top-2 left-2.5 h-3.5 w-3.5 text-muted-foreground" />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Поиск проекта или компонента..."
              className="w-full rounded-md border border-border bg-background py-1.5 pr-2 pl-8 text-xs focus:border-primary focus:outline-none"
            />
          </div>
        </div>

        <div className="flex-1 overflow-y-auto p-1.5">
          {loadingTree ? (
            <div className="p-3 text-xs text-muted-foreground">Загрузка дерева Благороста...</div>
          ) : (
            filteredProjects.map((proj) => {
              const comps = proj.components ?? [];
              const isExpanded = search.trim() !== "" || expandedProjects[proj.blago_id];
              return (
                <div key={proj.blago_id} className="mb-1">
                  <button
                    type="button"
                    onClick={() =>
                      setExpandedProjects((prev) => ({
                        ...prev,
                        [proj.blago_id]: !prev[proj.blago_id],
                      }))
                    }
                    className="flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-xs font-medium hover:bg-muted/70"
                  >
                    {isExpanded ? (
                      <IconChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                    ) : (
                      <IconChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                    )}
                    <IconFolder className="h-3.5 w-3.5 shrink-0 text-amber-500/80" />
                    <span className="truncate flex-1">{proj.title}</span>
                    <span className="text-[10px] text-muted-foreground">{comps.length}</span>
                  </button>

                  {isExpanded && comps.length > 0 && (
                    <div className="mt-0.5 ml-4 flex flex-col gap-0.5 border-l border-border/60 pl-2">
                      {comps.map((comp) => {
                        const active = comp.blago_id === selectedCompId;
                        return (
                          <button
                            key={comp.blago_id}
                            type="button"
                            onClick={() => handleSelectComponent(comp.blago_id)}
                            className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors ${
                              active
                                ? "bg-primary/15 font-medium text-primary"
                                : "text-muted-foreground hover:bg-muted/60 hover:text-foreground"
                            }`}
                          >
                            <span className="truncate">
                              <span className="mr-1 font-mono text-[10px] opacity-70">#{comp.blago_id}</span>
                              {comp.title}
                            </span>
                          </button>
                        );
                      })}
                    </div>
                  )}
                </div>
              );
            })
          )}
        </div>

        {/* Footer bridge status */}
        {status && (
          <div className="border-t border-border bg-muted/30 px-3 py-2 text-[11px] text-muted-foreground">
            <div className="flex items-center justify-between">
              <span className="flex items-center gap-1.5">
                <span
                  className={`inline-block h-2 w-2 rounded-full ${
                    status.watcher_active ? "bg-emerald-500" : "bg-amber-500"
                  }`}
                />
                BlagoBridge
              </span>
              <span>
                {status.projects_count} пр. · {status.components_count} комп. · {status.artifacts_count} арт.
              </span>
            </div>
          </div>
        )}
      </aside>

      {/* Main content pane */}
      <main className="flex min-w-0 flex-1 flex-col overflow-hidden">
        {loadingDetail && !detail ? (
          <div className="p-6 text-sm text-muted-foreground">Загрузка компонента...</div>
        ) : !detail ? (
          <div className="flex flex-1 items-center justify-center p-6 text-sm text-muted-foreground">
            Выберите компонент в дереве слева.
          </div>
        ) : (
          <>
            {/* Component header */}
            <header className="border-b border-border bg-card/30 px-6 py-4">
              <div className="flex flex-wrap items-start justify-between gap-4">
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2 text-xs text-muted-foreground">
                    <span>{parentProject?.title ?? `Проект #${detail.component.project_blago_id}`}</span>
                    <span>/</span>
                    <span className="font-mono">Компонент #{detail.component.blago_id}</span>
                  </div>
                  <div className="mt-1 flex items-center gap-3">
                    <h1 className="truncate text-lg font-semibold">{detail.component.title}</h1>
                    <span
                      className={`rounded-full border px-2 py-0.5 text-[11px] font-medium ${statusBadgeClass(
                        detail.component.status,
                      )}`}
                    >
                      {detail.component.status || "ACTIVE"}
                    </span>
                  </div>
                  {detail.component.description && (
                    <p className="mt-1.5 line-clamp-2 text-xs text-muted-foreground">
                      {detail.component.description}
                    </p>
                  )}
                </div>

                <div className="flex items-center gap-2 text-xs">
                  <span className="rounded-md border border-emerald-500/30 bg-emerald-500/10 px-2.5 py-1 text-emerald-400">
                    MCP /mcp/blago активен
                  </span>
                </div>
              </div>

              {/* Tabs */}
              <div className="mt-4 flex gap-1 border-b border-border/60 -mb-4">
                {(
                  [
                    { id: "releases", label: `Релизы и Задачи (${detail.issues.length})`, icon: IconRocket },
                    { id: "artifacts", label: `Артефакты (${detail.artifacts.length})`, icon: IconFileText },
                    { id: "context", label: "Контекст (Чаты и Звонки)", icon: IconMessageCircle },
                    { id: "orchestrator", label: "Агент-оркестратор", icon: IconRobot },
                  ] as const
                ).map((tab) => {
                  const Icon = tab.icon;
                  const active = activeTab === tab.id;
                  return (
                    <button
                      key={tab.id}
                      type="button"
                      onClick={() => setActiveTab(tab.id)}
                      className={`flex items-center gap-1.5 border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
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

            {/* Tab content */}
            <div className="flex-1 overflow-y-auto p-6">
              {activeTab === "releases" && (
                <div className="flex flex-col gap-6">
                  {/* Releases section */}
                  <section>
                    <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                      <h2 className="text-sm font-semibold">Релизы компонента</h2>
                      <div className="flex items-center gap-2">
                        <input
                          type="text"
                          value={newReleaseName}
                          onChange={(e) => setNewReleaseName(e.target.value)}
                          placeholder="Название релиза (напр. v1.0.0)"
                          className="rounded-md border border-border bg-background px-2.5 py-1 text-xs focus:border-primary focus:outline-none"
                        />
                        <button
                          type="button"
                          onClick={() => void handleCreateRelease()}
                          disabled={creatingRelease || !newReleaseName.trim()}
                          className="flex items-center gap-1 rounded-md bg-primary px-3 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                        >
                          <IconPlus className="h-3.5 w-3.5" />
                          <span>Создать релиз</span>
                        </button>
                      </div>
                    </div>

                    {detail.releases.length === 0 ? (
                      <div className="rounded-lg border border-dashed border-border p-4 text-xs text-muted-foreground">
                        Релизов пока нет. Создайте первый релиз, чтобы вести пачку эпиков по этапам конвейера.
                      </div>
                    ) : (
                      <div className="flex flex-col gap-3">
                        {detail.releases.map((rel) => (
                          <div key={rel.id} className="rounded-lg border border-border bg-card p-4">
                            <div className="mb-3 flex items-center justify-between">
                              <div className="flex items-center gap-2">
                                <IconRocket className="h-4 w-4 text-primary" />
                                <span className="font-medium text-sm">{rel.name}</span>
                              </div>
                              <span className="text-[11px] text-muted-foreground">
                                {new Date(rel.created_at).toLocaleString()}
                              </span>
                            </div>
                            <div className="flex flex-wrap items-center gap-1.5">
                              {RELEASE_STAGES.map((st, idx) => {
                                const currentIdx = RELEASE_STAGES.findIndex((s) => s.id === rel.stage);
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
                                          ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-400"
                                          : "border-border bg-background text-muted-foreground hover:bg-muted"
                                    }`}
                                  >
                                    {isPassed && <IconCheck className="h-3 w-3" />}
                                    <span>{st.label}</span>
                                  </button>
                                );
                              })}
                            </div>
                          </div>
                        ))}
                      </div>
                    )}
                  </section>

                  {/* Issues table */}
                  <section>
                    <h2 className="mb-3 text-sm font-semibold">Задачи и эпики Благороста ({detail.issues.length})</h2>
                    {detail.issues.length === 0 ? (
                      <div className="rounded-lg border border-dashed border-border p-4 text-xs text-muted-foreground">
                        В компоненте пока нет задач.
                      </div>
                    ) : (
                      <div className="overflow-hidden rounded-lg border border-border">
                        <table className="w-full text-left text-xs">
                          <thead className="border-b border-border bg-muted/40 text-muted-foreground">
                            <tr>
                              <th className="px-3 py-2 font-medium">ID</th>
                              <th className="px-3 py-2 font-medium">Задача</th>
                              <th className="px-3 py-2 font-medium">Статус</th>
                              <th className="px-3 py-2 font-medium">Приоритет</th>
                              <th className="px-3 py-2 font-medium">Субмастер</th>
                            </tr>
                          </thead>
                          <tbody className="divide-y divide-border">
                            {detail.issues.map((iss) => (
                              <tr key={iss.id} className="hover:bg-muted/30">
                                <td className="whitespace-nowrap px-3 py-2 font-mono text-[11px] font-medium">
                                  {iss.id}
                                </td>
                                <td className="px-3 py-2">{iss.title}</td>
                                <td className="whitespace-nowrap px-3 py-2">
                                  <span
                                    className={`rounded-full border px-2 py-0.5 text-[10px] font-medium ${statusBadgeClass(
                                      iss.status,
                                    )}`}
                                  >
                                    {iss.status}
                                  </span>
                                </td>
                                <td className="whitespace-nowrap px-3 py-2 text-muted-foreground">{iss.priority}</td>
                                <td className="whitespace-nowrap px-3 py-2 text-muted-foreground">{iss.submaster}</td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    )}
                  </section>
                </div>
              )}

              {activeTab === "artifacts" && (
                <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
                  <div className="lg:col-span-5 flex flex-col gap-3">
                    <div className="flex items-center justify-between">
                      <h2 className="text-sm font-semibold">Артефакты компонента</h2>
                      <button
                        type="button"
                        onClick={() => setShowNewArtifact((v) => !v)}
                        className="flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground"
                      >
                        <IconPlus className="h-3.5 w-3.5" />
                        <span>Новый артефакт</span>
                      </button>
                    </div>

                    {showNewArtifact && (
                      <div className="flex flex-col gap-2 rounded-lg border border-border bg-card p-3">
                        <input
                          type="text"
                          value={newArtTitle}
                          onChange={(e) => setNewArtTitle(e.target.value)}
                          placeholder="Название артефакта (напр. UX-дизайн)"
                          className="rounded border border-border bg-background px-2.5 py-1.5 text-xs"
                        />
                        <div className="flex gap-2">
                          <select
                            value={newArtKind}
                            onChange={(e) => setNewArtKind(e.target.value)}
                            className="rounded border border-border bg-background px-2 py-1 text-xs"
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
                            className="flex-1 rounded border border-border bg-background px-2 py-1 text-xs"
                          >
                            <option value="manual">Локальный черновик (утверждение вручную)</option>
                            <option value="auto">Сразу опубликовать в Благорост (auto)</option>
                          </select>
                        </div>
                        <textarea
                          rows={6}
                          value={newArtContent}
                          onChange={(e) => setNewArtContent(e.target.value)}
                          placeholder="# Содержимое артефакта в Markdown..."
                          className="rounded border border-border bg-background p-2 font-mono text-xs"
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
                                    <span className="rounded bg-muted px-1.5 py-0.5 uppercase">{art.kind}</span>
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
                                    className="flex shrink-0 items-center gap-1 rounded border border-emerald-500/40 bg-emerald-500/15 px-2 py-1 text-[10px] font-medium text-emerald-400 hover:bg-emerald-500/25 disabled:opacity-50"
                                  >
                                    <IconCloudUpload className="h-3 w-3" />
                                    <span>{publishingArtId === art.id ? "..." : "В Благорост"}</span>
                                  </button>
                                )}
                              </div>
                            </div>
                          );
                        })
                      )}
                    </div>
                  </div>

                  <div className="lg:col-span-7">
                    {selectedArtifact ? (
                      <div className="flex flex-col rounded-lg border border-border bg-card">
                        <div className="flex items-center justify-between border-b border-border px-4 py-2.5">
                          <div>
                            <div className="text-sm font-semibold">{selectedArtifact.title}</div>
                            <div className="font-mono text-[10px] text-muted-foreground">
                              {selectedArtifact.file_path}
                            </div>
                          </div>
                        </div>
                        <pre className="max-h-[65vh] overflow-auto whitespace-pre-wrap p-4 font-mono text-xs leading-relaxed">
                          {selectedArtifact.content || "(Пустой файл)"}
                        </pre>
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
                  <div className="lg:col-span-7 flex flex-col gap-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <h2 className="text-sm font-semibold">Проектный чат (messages/)</h2>
                      <div className="flex items-center gap-2">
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
                      <div className="flex flex-col gap-2">
                        {chatMessages.map((m) => (
                          <div key={m.file} className="rounded-lg border border-border bg-card p-3">
                            <div className="mb-1.5 font-mono text-[11px] font-medium text-primary">{m.date}</div>
                            <pre className="max-h-60 overflow-auto whitespace-pre-wrap font-mono text-xs text-muted-foreground">
                              {m.content}
                            </pre>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>

                  <div className="lg:col-span-5 flex flex-col gap-3">
                    <h2 className="text-sm font-semibold">Транскрипции звонков ({meetings.length})</h2>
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
                            <div className="font-mono text-[11px] font-medium">{mt.name}</div>
                            <div className="mt-0.5 text-[10px] text-muted-foreground">
                              {mt.is_memo ? "Заметка (memo)" : "Транскрипция"} · {mt.size_bytes} Б
                            </div>
                          </button>
                        ))}
                      </div>
                    )}

                    {selectedMeeting && (
                      <div className="rounded-lg border border-border bg-card p-3">
                        <div className="mb-2 font-mono text-xs font-medium">{selectedMeeting.name}</div>
                        <pre className="max-h-80 overflow-auto whitespace-pre-wrap font-mono text-xs">
                          {selectedMeeting.content || "(Пусто)"}
                        </pre>
                      </div>
                    )}
                  </div>
                </div>
              )}

              {activeTab === "orchestrator" && (
                <div className="flex max-w-2xl flex-col gap-4">
                  <div className="rounded-lg border border-border bg-card p-4">
                    <div className="flex items-center gap-2 text-sm font-semibold">
                      <IconRobot className="h-4 w-4 text-primary" />
                      <span>Агент-оркестратор компонента #{detail.component.blago_id}</span>
                    </div>
                    <p className="mt-1.5 text-xs text-muted-foreground">
                      Привязка нативного координатора Kandev и запуск фаз BMAD (PRD → Архитектура → Дизайн →
                      Декомпозиция → Релиз) подключаются в Эпике 5 (5E3-5).
                    </p>
                    <div className="mt-3 flex flex-wrap gap-2 text-xs">
                      <span className="flex items-center gap-1 rounded border border-border bg-background px-2.5 py-1">
                        <IconGitBranch className="h-3.5 w-3.5 text-muted-foreground" />
                        Репозиториев: {detail.component.repo_ids?.length ?? 0}
                      </span>
                      <span className="rounded border border-border bg-background px-2.5 py-1">
                        Coordinator ID: {detail.component.coordinator_id || "не назначен"}
                      </span>
                    </div>
                  </div>
                </div>
              )}
            </div>
          </>
        )}
      </main>
    </div>
  );
}
