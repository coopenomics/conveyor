import { useState } from "react";
import {
  IconAlertTriangle,
  IconArrowBackUp,
  IconArrowRight,
  IconCheck,
  IconChecklist,
  IconGitPullRequest,
  IconHistory,
  IconPlayerPlay,
  IconPlus,
  IconSend,
  IconShieldCheck,
  IconX,
} from "@tabler/icons-react";
import {
  type ConveyorPipeline,
  type PipelineStage,
  approvePipeline,
  attachPipelinePR,
  rejectPipeline,
  sendStagePrompt,
  transitionPipeline,
  updatePipelineOptions,
} from "./api";

export const PIPELINE_STEPS: { id: PipelineStage; label: string; short: string }[] = [
  { id: "prep", label: "Проектирование", short: "Проект." },
  { id: "dev", label: "Производство (Дев)", short: "Дев" },
  { id: "ci", label: "Blackbox", short: "Blackbox" },
  { id: "audit", label: "Аудит и правки", short: "Аудит" },
  { id: "docs", label: "Документация", short: "Доки" },
  { id: "testnet", label: "Тестнет", short: "Тестнет" },
  { id: "approval", label: "Одобрение Мастера", short: "Одобрение" },
  { id: "prod", label: "Продакшн", short: "Прод" },
  { id: "retro", label: "Ретроспектива", short: "Ретро" },
  { id: "done", label: "Завершён", short: "Готово" },
];

const PREP_ITEMS: {
  key: "prep_prd" | "prep_arch" | "prep_ux" | "prep_epics";
  phase: "prd" | "arch" | "ux" | "epics";
  label: string;
  short: string;
}[] = [
  { key: "prep_prd", phase: "prd", label: "PRD", short: "PRD" },
  { key: "prep_arch", phase: "arch", label: "Архитектура", short: "Арх." },
  { key: "prep_ux", phase: "ux", label: "UX-дизайн", short: "UX" },
  { key: "prep_epics", phase: "epics", label: "Эпики", short: "Эпики" },
];

// Every segment of the line is an optional stage with its own checkbox.
// Prep items are segments too (no single "Проект." stage): their enabled
// state lives in enabled_stages, their completion in prep_* statuses.
const ALL_STAGE_KEYS: { key: string; label: string }[] = [
  ...PREP_ITEMS.map((i) => ({ key: i.phase, label: i.label })),
  { key: "dev", label: "Дев" },
  { key: "ci", label: "Blackbox" },
  { key: "audit", label: "Аудит" },
  { key: "docs", label: "Документация" },
  { key: "testnet", label: "Тестнет" },
  { key: "approval", label: "Одобрение" },
  { key: "prod", label: "Продакшн" },
  { key: "retro", label: "Ретро" },
];

export function stageLabel(stage: string): string {
  return PIPELINE_STEPS.find((s) => s.id === stage)?.label ?? stage;
}

export function enabledStageSet(pipeline: ConveyorPipeline): Set<string> {
  if (pipeline.enabled_stages && pipeline.enabled_stages.length > 0) {
    return new Set(pipeline.enabled_stages);
  }
  const set = new Set(ALL_STAGE_KEYS.map((s) => s.key));
  if (!(pipeline.blackbox_required ?? true)) set.delete("ci");
  if (!pipeline.docs_required) set.delete("docs");
  if (!(pipeline.testnet_required ?? true)) set.delete("testnet");
  if (!(pipeline.approval_required ?? true)) set.delete("approval");
  if (pipeline.audit_required === false) set.delete("audit");
  if (pipeline.retro_required === false) set.delete("retro");
  for (const item of PREP_ITEMS) {
    if (pipeline[item.key] === "disabled") set.delete(item.phase);
  }
  return set;
}

function isStageSkipped(stage: PipelineStage, pipeline: ConveyorPipeline): boolean {
  if (stage === "prep" || stage === "done") return false;
  return !enabledStageSet(pipeline).has(stage);
}

const MAIN_ORDER: PipelineStage[] = [
  "prep",
  "dev",
  "ci",
  "audit",
  "docs",
  "testnet",
  "approval",
  "prod",
  "retro",
  "done",
];

function nextForwardStage(from: PipelineStage, pipeline: ConveyorPipeline): PipelineStage {
  const enabled = enabledStageSet(pipeline);
  const idx = MAIN_ORDER.indexOf(from);
  for (let i = idx + 1; i < MAIN_ORDER.length; i++) {
    const st = MAIN_ORDER[i];
    if (st === "done" || enabled.has(st)) return st;
  }
  return "done";
}

type LineSegment = {
  id: string;
  short: string;
  state: "done" | "current" | "todo" | "off";
  title: string;
};

function lineSegments(pipeline: ConveyorPipeline): LineSegment[] {
  const enabled = enabledStageSet(pipeline);
  const segs: LineSegment[] = [];
  const stageIdx = MAIN_ORDER.indexOf(pipeline.stage);
  let prepCurrentAssigned = false;
  for (const item of PREP_ITEMS) {
    const isEnabled = enabled.has(item.phase) && pipeline[item.key] !== "disabled";
    const done = pipeline[item.key] === "done" || pipeline.stage_done?.[item.phase] === true;
    let state: LineSegment["state"] = "todo";
    if (!isEnabled) state = "off";
    else if (done) state = "done";
    else if (pipeline.stage === "prep" && !prepCurrentAssigned) {
      state = "current";
      prepCurrentAssigned = true;
    }
    segs.push({ id: item.phase, short: item.short, state, title: item.label });
  }
  for (const st of PIPELINE_STEPS) {
    if (st.id === "prep") continue;
    const idx = MAIN_ORDER.indexOf(st.id);
    const isEnabled = st.id === "done" || enabled.has(st.id);
    let state: LineSegment["state"] = "todo";
    if (!isEnabled) state = "off";
    else if (idx === stageIdx) state = "current";
    else if (
      pipeline.stage_done?.[st.id] === true ||
      (pipeline.stage_done?.[st.id] === undefined && idx < stageIdx)
    )
      state = "done";
    if (st.id === "audit" && pipeline.audit_round > 0 && state !== "off") {
      segs.push({
        id: st.id,
        short: st.short,
        state,
        title: `${st.label} #${pipeline.audit_round}`,
      });
    } else {
      segs.push({ id: st.id, short: st.short, state, title: st.label });
    }
  }
  return segs;
}

/** Compact visual progress bar with green fill and stage ticks (reusable in Dashboard cards). */
export function MiniPipelineProgress({ pipeline }: { pipeline: ConveyorPipeline }) {
  const currentIdx = Math.max(
    0,
    PIPELINE_STEPS.findIndex((s) => s.id === pipeline.stage),
  );
  const pct = Math.round((currentIdx / (PIPELINE_STEPS.length - 1)) * 100);

  return (
    <div className="w-full">
      <div className="relative h-1.5 w-full overflow-hidden rounded-full bg-muted">
        <div
          className={`h-full rounded-full transition-all ${
            pipeline.gate_status === "waiting_approval" ? "bg-amber-500" : "bg-emerald-500"
          }`}
          style={{ width: `${Math.max(pct, 6)}%` }}
        />
      </div>
      <div className="mt-1.5 flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
        {PIPELINE_STEPS.map((st, idx) => {
          const isSkipped = isStageSkipped(st.id, pipeline);
          const isCurrent = idx === currentIdx;
          const isPassed = idx < currentIdx && !isSkipped;
          return (
            <span
              key={st.id}
              className={`truncate ${
                isSkipped
                  ? "line-through opacity-40"
                  : isCurrent
                    ? "font-semibold text-foreground"
                    : isPassed
                      ? "text-emerald-600 dark:text-emerald-400"
                      : "opacity-60"
              }`}
            >
              {st.short}
            </span>
          );
        })}
      </div>
    </div>
  );
}

export function PipelineBar({
  pipeline,
  onUpdated,
  onRunPrepPhase,
  onError,
}: {
  pipeline: ConveyorPipeline;
  onUpdated: (p: ConveyorPipeline) => void;
  onRunPrepPhase: (phase: "prd" | "arch" | "ux" | "epics") => void;
  onOpenAgentTask?: (taskId: string) => void;
  onError: (msg: string) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [openDrawer, setOpenDrawer] = useState<"none" | "prep" | "prs" | "history" | "reject">(
    "none",
  );
  const [rejectReason, setRejectReason] = useState("");
  const [prUrl, setPrUrl] = useState("");
  const [prKind, setPrKind] = useState<"release" | "fix">("release");

  const segments = lineSegments(pipeline);
  const enabled = enabledStageSet(pipeline);
  const enabledCount = ALL_STAGE_KEYS.filter((st) => enabled.has(st.key)).length;
  const nextStage = nextForwardStage(pipeline.stage, pipeline);
  const projectChatId = pipeline.orchestrator_task_id || pipeline.active_task_id || "";

  const toggleDrawer = (name: "prep" | "prs" | "history" | "reject") => {
    setOpenDrawer((cur) => (cur === name ? "none" : name));
  };

  const handleToggleStage = async (key: string) => {
    const next = new Set(enabled);
    if (next.has(key)) next.delete(key);
    else next.add(key);
    setBusy(true);
    try {
      const res = await updatePipelineOptions(pipeline.component_blago_id, {
        enabled_stages: ALL_STAGE_KEYS.map((st) => st.key).filter((k) => next.has(k)),
      });
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось обновить этапы конвейера");
    } finally {
      setBusy(false);
    }
  };

  const handleTogglePrepDone = async (key: "prep_prd" | "prep_arch" | "prep_ux" | "prep_epics") => {
    setBusy(true);
    try {
      const nextVal = pipeline[key] === "done" ? "none" : "done";
      const res = await updatePipelineOptions(pipeline.component_blago_id, { [key]: nextVal });
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось обновить этап проектирования");
    } finally {
      setBusy(false);
    }
  };

  const isStageDoneUI = (key: string): boolean => {
    const prepItem = PREP_ITEMS.find((i) => i.phase === key);
    if (prepItem) return pipeline[prepItem.key] === "done" || pipeline.stage_done?.[key] === true;
    if (pipeline.stage_done?.[key] !== undefined) return pipeline.stage_done[key];
    return MAIN_ORDER.indexOf(key as PipelineStage) < MAIN_ORDER.indexOf(pipeline.stage);
  };

  const handleToggleStageDone = async (key: string) => {
    const prepItem = PREP_ITEMS.find((i) => i.phase === key);
    if (prepItem) {
      await handleTogglePrepDone(prepItem.key);
      return;
    }
    const marking = !isStageDoneUI(key);
    setBusy(true);
    try {
      const res = await updatePipelineOptions(pipeline.component_blago_id, {
        stage_done: { [key]: marking },
      });
      onUpdated(res.pipeline);
      // Marking the current stage done skips the line forward (manual move,
      // same session, nothing sent to the agent).
      if (marking && key === pipeline.stage) {
        const nxt = nextForwardStage(pipeline.stage, res.pipeline);
        if (nxt !== pipeline.stage) {
          const moved = await transitionPipeline(pipeline.component_blago_id, {
            target_stage: nxt,
            run_automation: false,
            note: `Этап «${stageLabel(key)}» отмечен готовым`,
          });
          onUpdated(moved.pipeline);
        }
      }
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось отметить этап готовым");
    } finally {
      setBusy(false);
    }
  };

  const handleSendStagePrompt = async () => {
    setBusy(true);
    try {
      const res = await sendStagePrompt(pipeline.component_blago_id, {});
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось отправить промпт этапа");
    } finally {
      setBusy(false);
    }
  };

  const handleTransition = async (target: PipelineStage, note = "") => {
    setBusy(true);
    try {
      // Manual Master move: stage only, no agent switch and no message.
      // run_automation stays false; the agent learns the stage from the
      // first-message prefix (or the «Промпт этапа» button on demand).
      const res = await transitionPipeline(pipeline.component_blago_id, {
        target_stage: target,
        run_automation: false,
        note,
      });
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось перевести конвейер");
    } finally {
      setBusy(false);
    }
  };

  const handleApprove = async () => {
    setBusy(true);
    try {
      const res = await approvePipeline(pipeline.component_blago_id, "Одобрено Мастером");
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось одобрить переход");
    } finally {
      setBusy(false);
    }
  };

  const handleReject = async (returnTo: PipelineStage) => {
    setBusy(true);
    try {
      const res = await rejectPipeline(
        pipeline.component_blago_id,
        returnTo,
        rejectReason.trim() || "Требуется доработка",
      );
      setOpenDrawer("none");
      setRejectReason("");
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось вернуть конвейер");
    } finally {
      setBusy(false);
    }
  };

  const handleAttachPR = async () => {
    if (!prUrl.trim()) return;
    setBusy(true);
    try {
      const res = await attachPipelinePR(pipeline.component_blago_id, {
        url: prUrl.trim(),
        kind: prKind,
      });
      setPrUrl("");
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось привязать PR");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="w-full border-b border-border bg-card/40 px-5 py-3">
      {/* Main single-row progress bar + compact tools + primary CTA */}
      <div className="flex flex-wrap items-center gap-4">
        {/* Stage line: every segment is a stage; click a main stage to move
            there manually (same agent session, nothing is sent). */}
        <div className="min-w-[320px] flex-1">
          <div className="relative h-1.5 w-full overflow-hidden rounded-full bg-muted">
            <div
              className={`h-full rounded-full transition-all duration-300 ${
                pipeline.gate_status === "waiting_approval" ? "bg-amber-500" : "bg-emerald-500"
              }`}
              style={{
                width: `${Math.max(
                  Math.round(
                    (segments.filter((sg) => sg.state === "done").length /
                      Math.max(1, segments.length - 1)) *
                      100,
                  ),
                  4,
                )}%`,
              }}
            />
          </div>
          <div className="mt-1.5 flex flex-wrap items-center gap-x-1 gap-y-1">
            {segments.map((sg) => {
              const isMain = MAIN_ORDER.includes(sg.id as PipelineStage);
              const clickable = isMain && sg.state !== "current" && sg.id !== pipeline.stage;
              return (
                <button
                  key={sg.id}
                  type="button"
                  disabled={busy || !clickable}
                  onClick={() =>
                    clickable &&
                    void handleTransition(
                      sg.id as PipelineStage,
                      `Этап «${sg.title}» выбран Мастером`,
                    )
                  }
                  title={
                    clickable
                      ? `Перейти на этап «${sg.title}» (агент и сессия не меняются)`
                      : sg.title
                  }
                  className={`flex items-center gap-1 text-[11px] ${
                    clickable ? "cursor-pointer hover:text-foreground" : "cursor-default"
                  } ${
                    sg.state === "off"
                      ? "text-muted-foreground/40 line-through"
                      : sg.state === "current"
                        ? pipeline.gate_status === "waiting_approval"
                          ? "font-semibold text-amber-500"
                          : "font-semibold text-primary"
                        : sg.state === "done"
                          ? "text-emerald-600 dark:text-emerald-400"
                          : "text-muted-foreground"
                  }`}
                >
                  <span
                    className={`inline-block h-1.5 w-1.5 rounded-full ${
                      sg.state === "off"
                        ? "bg-muted-foreground/30"
                        : sg.state === "current"
                          ? pipeline.gate_status === "waiting_approval"
                            ? "bg-amber-500"
                            : "bg-primary"
                          : sg.state === "done"
                            ? "bg-emerald-500"
                            : "bg-border"
                    }`}
                  />
                  <span className="truncate">{sg.short}</span>
                </button>
              );
            })}
          </div>
        </div>

        {/* Compact utility pills + Primary stage action */}
        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => toggleDrawer("prep")}
            className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-xs transition-colors ${
              openDrawer === "prep"
                ? "border-primary bg-primary/10 text-primary"
                : "border-border bg-background text-muted-foreground hover:text-foreground"
            }`}
            title="Галочки включённых этапов конвейера (все этапы опциональны)"
          >
            <IconChecklist className="h-3.5 w-3.5" />
            <span>
              Этапы ({enabledCount}/{ALL_STAGE_KEYS.length})
            </span>
          </button>

          <button
            type="button"
            onClick={() => toggleDrawer("prs")}
            className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-xs transition-colors ${
              openDrawer === "prs"
                ? "border-primary bg-primary/10 text-primary"
                : "border-border bg-background text-muted-foreground hover:text-foreground"
            }`}
            title="Привязанные PR релиза и фиксов"
          >
            <IconGitPullRequest className="h-3.5 w-3.5" />
            <span>PR ({pipeline.prs?.length ?? 0})</span>
          </button>

          <button
            type="button"
            onClick={() => toggleDrawer("history")}
            className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-xs transition-colors ${
              openDrawer === "history"
                ? "border-primary bg-primary/10 text-primary"
                : "border-border bg-background text-muted-foreground hover:text-foreground"
            }`}
            title="Журнал переходов конвейера"
          >
            <IconHistory className="h-3.5 w-3.5" />
          </button>

          {projectChatId && (
            <>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleSendStagePrompt()}
                title="Отправить агенту проекта промпт текущего этапа в ту же сессию"
                className="inline-flex items-center gap-1 rounded-md border border-primary/40 bg-primary/10 px-2 py-1 text-xs font-medium text-primary hover:bg-primary/20 disabled:opacity-50"
              >
                <IconSend className="h-3.5 w-3.5" />
                <span>Промпт этапа</span>
              </button>
            </>
          )}

          {/* Primary stage transition action */}
          {pipeline.gate_status === "waiting_approval" && (
            <>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleApprove()}
                className="inline-flex items-center gap-1 rounded-md bg-emerald-600 px-2.5 py-1 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50"
              >
                <IconCheck className="h-3.5 w-3.5" />
                <span>Одобрить → {stageLabel(pipeline.pending_target_stage || "prod")}</span>
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => toggleDrawer("reject")}
                className="inline-flex items-center gap-1 rounded-md border border-destructive/40 bg-destructive/10 px-2 py-1 text-xs font-medium text-destructive hover:bg-destructive/20"
              >
                <IconArrowBackUp className="h-3.5 w-3.5" />
                <span>Вернуть</span>
              </button>
            </>
          )}

          {pipeline.stage !== "done" && pipeline.gate_status !== "waiting_approval" && (
            <>
              {pipeline.stage !== "prep" && pipeline.stage !== "dev" && (
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void handleTransition("dev", "Возврат в Дев Мастером")}
                  className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50"
                >
                  <IconArrowBackUp className="h-3.5 w-3.5" />
                  <span>В Дев</span>
                </button>
              )}
              {pipeline.stage === "prep" && (
                <button
                  type="button"
                  disabled={busy}
                  onClick={() =>
                    void handleTransition(
                      "done",
                      "Конвейер закрыт Мастером на этапе проектирования",
                    )
                  }
                  title="Закрыть конвейер в «Готово» без перехода в работу"
                  className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs text-muted-foreground hover:bg-muted disabled:opacity-50"
                >
                  <span>Закрыть конвейер</span>
                </button>
              )}
              <button
                type="button"
                disabled={busy}
                onClick={() =>
                  void handleTransition(
                    nextStage,
                    nextStage === "done"
                      ? "Компонент завершён"
                      : `Переход на этап «${stageLabel(nextStage)}»`,
                  )
                }
                className={`inline-flex items-center gap-1 rounded-md px-2.5 py-1 text-xs font-medium hover:opacity-90 disabled:opacity-50 ${
                  nextStage === "approval"
                    ? "bg-amber-600 text-white"
                    : nextStage === "done"
                      ? "bg-emerald-600 text-white"
                      : "bg-primary text-primary-foreground"
                }`}
              >
                {nextStage === "approval" ? (
                  <IconShieldCheck className="h-3.5 w-3.5" />
                ) : (
                  <IconArrowRight className="h-3.5 w-3.5" />
                )}
                <span>{nextStage === "done" ? "Завершить компонент" : stageLabel(nextStage)}</span>
              </button>
            </>
          )}

          {pipeline.stage === "done" && (
            <span className="inline-flex items-center gap-1 rounded-md border border-emerald-500/40 bg-emerald-500/10 px-2.5 py-1 text-xs font-medium text-emerald-600 dark:text-emerald-400">
              <IconCheck className="h-3.5 w-3.5" />
              <span>Завершён</span>
            </span>
          )}
        </div>
      </div>

      {/* Waiting approval banner (only shown when actually blocked on Master) */}
      {pipeline.gate_status === "waiting_approval" && pipeline.pending_summary && (
        <div className="mt-2.5 flex items-center gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-1.5 text-xs text-amber-500">
          <IconAlertTriangle className="h-3.5 w-3.5 shrink-0" />
          <span>{pipeline.pending_summary}</span>
        </div>
      )}

      {/* Expandable drawer: unified optional-stage checkboxes for the whole line */}
      {openDrawer === "prep" && (
        <div className="mt-2.5 rounded-md border border-border bg-background px-3 py-2 text-xs">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
            <span className="text-muted-foreground">
              Этапы конвейера ({enabledCount}/{ALL_STAGE_KEYS.length} включены; выключенные
              пропускаются):
            </span>
            {ALL_STAGE_KEYS.map((st) => {
              const prepItem = PREP_ITEMS.find((i) => i.phase === st.key);
              const done = isStageDoneUI(st.key);
              return (
                <span key={st.key} className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={enabled.has(st.key)}
                    disabled={busy}
                    title={`Этап «${st.label}» включён в процесс`}
                    onChange={() => void handleToggleStage(st.key)}
                  />
                  <button
                    type="button"
                    disabled={busy}
                    aria-pressed={done}
                    onClick={() => void handleToggleStageDone(st.key)}
                    title={
                      done
                        ? `Снять готовность этапа «${st.label}»`
                        : `Отметить этап «${st.label}» готовым`
                    }
                    className={`inline-flex h-4 w-4 items-center justify-center rounded border ${
                      done
                        ? "border-emerald-500 bg-emerald-500 text-white"
                        : "border-border text-transparent hover:text-muted-foreground"
                    }`}
                  >
                    <IconCheck className="h-3 w-3" />
                  </button>
                  <span>{st.label}</span>
                  {prepItem && (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => onRunPrepPhase(prepItem.phase)}
                      title={`Отправить агенту проекта промпт фазы «${prepItem.label}» (та же сессия)`}
                      className="rounded p-0.5 text-muted-foreground hover:text-primary"
                    >
                      <IconPlayerPlay className="h-3 w-3" />
                    </button>
                  )}
                </span>
              );
            })}
            <button
              type="button"
              onClick={() => setOpenDrawer("none")}
              className="text-muted-foreground hover:text-foreground"
            >
              <IconX className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      )}

      {/* Expandable drawer: PRs */}
      {openDrawer === "prs" && (
        <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2 rounded-md border border-border bg-background px-3 py-2 text-xs">
          <div className="flex flex-wrap items-center gap-1.5">
            {(pipeline.prs ?? []).length === 0 && (
              <span className="text-muted-foreground">PR пока не привязаны.</span>
            )}
            {(pipeline.prs ?? []).map((pr, i) => (
              <a
                key={i}
                href={pr.url}
                target="_blank"
                rel="noreferrer"
                className={`inline-flex items-center gap-1 rounded border px-2 py-0.5 text-[11px] hover:opacity-80 ${
                  pr.kind === "fix"
                    ? "border-amber-500/40 bg-amber-500/10 text-amber-500"
                    : "border-primary/40 bg-primary/10 text-primary"
                }`}
              >
                <span className="text-[9px] font-semibold uppercase">{pr.kind}</span>
                <span className="max-w-[220px] truncate">
                  {pr.title || pr.url.replace(/^https?:\/\//, "")}
                </span>
              </a>
            ))}
          </div>
          <div className="flex items-center gap-1.5">
            <select
              value={prKind}
              onChange={(e) => setPrKind(e.target.value as "release" | "fix")}
              className="rounded border border-border bg-background px-1.5 py-0.5 text-[11px]"
            >
              <option value="release">release</option>
              <option value="fix">fix</option>
            </select>
            <input
              type="url"
              value={prUrl}
              onChange={(e) => setPrUrl(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && prUrl.trim()) void handleAttachPR();
              }}
              placeholder="https://github.com/.../pull/123"
              className="w-60 rounded border border-border bg-background px-2 py-0.5 text-[11px]"
            />
            <button
              type="button"
              disabled={busy || !prUrl.trim()}
              onClick={() => void handleAttachPR()}
              className="inline-flex items-center gap-0.5 rounded bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground disabled:opacity-50"
            >
              <IconPlus className="h-3 w-3" />
              <span>Привязать</span>
            </button>
            <button
              type="button"
              onClick={() => setOpenDrawer("none")}
              className="text-muted-foreground hover:text-foreground"
            >
              <IconX className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      )}

      {/* Expandable drawer: History */}
      {openDrawer === "history" && (
        <div className="mt-2.5 rounded-md border border-border bg-background p-2.5 text-xs">
          <div className="mb-1.5 flex items-center justify-between text-[11px] font-medium text-muted-foreground">
            <span>Журнал переходов ({pipeline.history?.length ?? 0})</span>
            <button
              type="button"
              onClick={() => setOpenDrawer("none")}
              className="hover:text-foreground"
            >
              <IconX className="h-3.5 w-3.5" />
            </button>
          </div>
          <div className="flex max-h-36 flex-col gap-1 overflow-y-auto font-mono text-[10px] text-muted-foreground">
            {[...(pipeline.history ?? [])].reverse().map((h, i) => (
              <div key={i} className="flex flex-wrap items-center gap-2">
                <span className="opacity-60">{new Date(h.timestamp).toLocaleString()}</span>
                <span className="font-semibold text-foreground">{h.actor}</span>
                <span>
                  {h.from_stage ? `${stageLabel(h.from_stage)} → ` : ""}
                  {stageLabel(h.to_stage || "")}
                </span>
                {h.note && <span>- {h.note}</span>}
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Expandable drawer: Reject reason */}
      {openDrawer === "reject" && (
        <div className="mt-2.5 flex flex-wrap items-center gap-2 rounded-md border border-destructive/30 bg-destructive/5 p-2 text-xs">
          <input
            type="text"
            value={rejectReason}
            onChange={(e) => setRejectReason(e.target.value)}
            placeholder="Причина возврата (необязательно)..."
            className="min-w-[200px] flex-1 rounded border border-border bg-background px-2.5 py-1 text-xs"
          />
          <button
            type="button"
            disabled={busy}
            onClick={() => void handleReject("dev")}
            className="rounded bg-destructive px-2.5 py-1 text-xs font-medium text-white"
          >
            В Производство
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={() => void handleReject("audit")}
            className="rounded border border-border bg-background px-2.5 py-1 text-xs"
          >
            На повторный Аудит
          </button>
          <button
            type="button"
            onClick={() => setOpenDrawer("none")}
            className="text-muted-foreground hover:text-foreground"
          >
            <IconX className="h-3.5 w-3.5" />
          </button>
        </div>
      )}
    </div>
  );
}
