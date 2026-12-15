import { useState } from "react";
import {
  IconAlertTriangle,
  IconArrowBackUp,
  IconArrowRight,
  IconCheck,
  IconChecklist,
  IconExternalLink,
  IconGitPullRequest,
  IconHistory,
  IconPlayerPlay,
  IconPlus,
  IconRefresh,
  IconShieldCheck,
  IconX,
} from "@tabler/icons-react";
import { linkToTask } from "@/lib/links";
import { useRouter } from "@/lib/routing/client-router";
import {
  type ConveyorPipeline,
  type PipelineStage,
  approvePipeline,
  attachPipelinePR,
  rejectPipeline,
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
}[] = [
  { key: "prep_prd", phase: "prd", label: "PRD" },
  { key: "prep_arch", phase: "arch", label: "Архитектура" },
  { key: "prep_ux", phase: "ux", label: "UX-дизайн" },
  { key: "prep_epics", phase: "epics", label: "Эпики" },
];

export function stageLabel(stage: string): string {
  return PIPELINE_STEPS.find((s) => s.id === stage)?.label ?? stage;
}

function isStageSkipped(stage: PipelineStage, pipeline: ConveyorPipeline): boolean {
  if (stage === "ci") return !(pipeline.blackbox_required ?? true);
  if (stage === "docs") return !pipeline.docs_required;
  if (stage === "testnet") return !(pipeline.testnet_required ?? true);
  if (stage === "approval") return !(pipeline.approval_required ?? true);
  return false;
}

function nextForwardStage(from: PipelineStage, pipeline: ConveyorPipeline): PipelineStage {
  const afterDocs = (): PipelineStage => {
    if (pipeline.testnet_required ?? true) return "testnet";
    if (pipeline.approval_required ?? true) return "approval";
    return "prod";
  };
  switch (from) {
    case "prep":
      return "dev";
    case "dev":
      return (pipeline.blackbox_required ?? true) ? "ci" : "audit";
    case "ci":
      return "audit";
    case "audit":
      return pipeline.docs_required ? "docs" : afterDocs();
    case "docs":
      return afterDocs();
    case "testnet":
      return (pipeline.approval_required ?? true) ? "approval" : "prod";
    case "approval":
      return "prod";
    case "prod":
      return "retro";
    case "retro":
      return "done";
    default:
      return "done";
  }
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
  onOpenAgentTask,
  onError,
}: {
  pipeline: ConveyorPipeline;
  onUpdated: (p: ConveyorPipeline) => void;
  onRunPrepPhase: (phase: "prd" | "arch" | "ux" | "epics") => void;
  onOpenAgentTask?: (taskId: string) => void;
  onError: (msg: string) => void;
}) {
  const router = useRouter();
  const [busy, setBusy] = useState(false);
  const [openDrawer, setOpenDrawer] = useState<"none" | "prep" | "prs" | "history" | "reject">(
    "none",
  );
  const [rejectReason, setRejectReason] = useState("");
  const [prUrl, setPrUrl] = useState("");
  const [prKind, setPrKind] = useState<"release" | "fix">("release");

  const currentIdx = Math.max(
    0,
    PIPELINE_STEPS.findIndex((s) => s.id === pipeline.stage),
  );
  const pct = Math.round((currentIdx / (PIPELINE_STEPS.length - 1)) * 100);
  const nextStageAfterDev = nextForwardStage("dev", pipeline);
  const nextStageAfterAudit = nextForwardStage("audit", pipeline);
  const nextStageAfterDocs = nextForwardStage("docs", pipeline);
  const nextStageAfterTestnet = nextForwardStage("testnet", pipeline);
  const prepDoneCount = PREP_ITEMS.filter((i) => pipeline[i.key] === "done").length;

  const toggleDrawer = (name: "prep" | "prs" | "history" | "reject") => {
    setOpenDrawer((cur) => (cur === name ? "none" : name));
  };

  const handleTogglePrep = async (key: "prep_prd" | "prep_arch" | "prep_ux" | "prep_epics") => {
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

  const handleToggleDocs = async () => {
    setBusy(true);
    try {
      const res = await updatePipelineOptions(pipeline.component_blago_id, {
        docs_required: !pipeline.docs_required,
      });
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось обновить настройку документации");
    } finally {
      setBusy(false);
    }
  };

  const handleToggleBlackbox = async () => {
    setBusy(true);
    try {
      const res = await updatePipelineOptions(pipeline.component_blago_id, {
        blackbox_required: !(pipeline.blackbox_required ?? true),
      });
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось обновить настройку Blackbox CI");
    } finally {
      setBusy(false);
    }
  };

  const handleToggleTestnet = async () => {
    setBusy(true);
    try {
      const res = await updatePipelineOptions(pipeline.component_blago_id, {
        testnet_required: !(pipeline.testnet_required ?? true),
      });
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось обновить настройку Тестнета");
    } finally {
      setBusy(false);
    }
  };

  const handleToggleApproval = async () => {
    setBusy(true);
    try {
      const res = await updatePipelineOptions(pipeline.component_blago_id, {
        approval_required: !(pipeline.approval_required ?? true),
      });
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось обновить настройку Одобрения");
    } finally {
      setBusy(false);
    }
  };

  const handleTransition = async (
    target: PipelineStage,
    runAutomation = true,
    note = "",
    forceNewTask = false,
  ) => {
    setBusy(true);
    try {
      const res = await transitionPipeline(pipeline.component_blago_id, {
        target_stage: target,
        run_automation: runAutomation,
        note,
        force_new_task: forceNewTask,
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
        {/* Clean horizontal track with green fill & ticks */}
        <div className="min-w-[320px] flex-1">
          <div className="relative flex items-center">
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
              <div
                className={`h-full rounded-full transition-all duration-300 ${
                  pipeline.gate_status === "waiting_approval" ? "bg-amber-500" : "bg-emerald-500"
                }`}
                style={{ width: `${Math.max(pct, 4)}%` }}
              />
            </div>
          </div>
          <div className="mt-1.5 flex items-center justify-between gap-1">
            {PIPELINE_STEPS.map((st, idx) => {
              const isSkipped = isStageSkipped(st.id, pipeline);
              const isCurrent = idx === currentIdx;
              const isPassed = idx < currentIdx && !isSkipped;
              return (
                <div
                  key={st.id}
                  className={`flex items-center gap-1 text-[11px] ${
                    isSkipped
                      ? "text-muted-foreground/40 line-through"
                      : isCurrent
                        ? pipeline.gate_status === "waiting_approval"
                          ? "font-semibold text-amber-500"
                          : "font-semibold text-primary"
                        : isPassed
                          ? "text-emerald-600 dark:text-emerald-400"
                          : "text-muted-foreground"
                  }`}
                >
                  <span
                    className={`inline-block h-1.5 w-1.5 rounded-full ${
                      isSkipped
                        ? "bg-muted-foreground/30"
                        : isCurrent
                          ? pipeline.gate_status === "waiting_approval"
                            ? "bg-amber-500"
                            : "bg-primary"
                          : isPassed
                            ? "bg-emerald-500"
                            : "bg-border"
                    }`}
                  />
                  <span className="truncate">
                    {st.short}
                    {st.id === "audit" && pipeline.audit_round > 0
                      ? ` #${pipeline.audit_round}`
                      : ""}
                  </span>
                </div>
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
            title="Галочки проектирования и документации"
          >
            <IconChecklist className="h-3.5 w-3.5" />
            <span>Этапы ({prepDoneCount}/4)</span>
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

          {pipeline.active_task_id && (
            <button
              type="button"
              onClick={() =>
                onOpenAgentTask
                  ? onOpenAgentTask(pipeline.active_task_id)
                  : router.push(linkToTask(pipeline.active_task_id))
              }
              className="inline-flex items-center gap-1 rounded-md border border-emerald-500/40 bg-emerald-500/10 px-2 py-1 text-xs font-medium text-emerald-500 hover:bg-emerald-500/20"
            >
              <IconExternalLink className="h-3.5 w-3.5" />
              <span>Чат этапа</span>
            </button>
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

          {pipeline.stage === "prep" && (
            <button
              type="button"
              disabled={busy}
              onClick={() => void handleTransition("dev", false, "Вход в Производство")}
              className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              <IconArrowRight className="h-3.5 w-3.5" />
              <span>В Производство</span>
            </button>
          )}

          {pipeline.stage === "dev" && (
            <button
              type="button"
              disabled={busy}
              onClick={() =>
                void handleTransition(
                  nextStageAfterDev,
                  true,
                  nextStageAfterDev === "ci" ? "Отправлено на Blackbox" : "Отправлено на аудит",
                )
              }
              className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              <IconArrowRight className="h-3.5 w-3.5" />
              <span>{nextStageAfterDev === "ci" ? "На Blackbox" : "На Аудит"}</span>
            </button>
          )}

          {pipeline.stage === "ci" && (
            <>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleTransition("ci", true, "Повторный запуск Blackbox", true)}
                title="Перезапустить этап Blackbox (новая сессия)"
                className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50"
              >
                <IconRefresh className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleTransition("dev", false, "Возврат с Blackbox в Дев")}
                className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50"
              >
                <IconArrowBackUp className="h-3.5 w-3.5" />
                <span>В Дев</span>
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() =>
                  void handleTransition("audit", true, "Blackbox зелёный — передано на аудит")
                }
                className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                <IconArrowRight className="h-3.5 w-3.5" />
                <span>На Аудит</span>
              </button>
            </>
          )}

          {pipeline.stage === "audit" && (
            <>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleTransition("audit", true, "Повторный аудит", true)}
                title="Запустить новый раунд аудита (новая сессия)"
                className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50"
              >
                <IconRefresh className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleTransition("dev", false, "Возврат на правки")}
                className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50"
              >
                <IconArrowBackUp className="h-3.5 w-3.5" />
                <span>В Дев</span>
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() =>
                  void handleTransition(
                    nextStageAfterAudit,
                    nextStageAfterAudit !== "approval",
                    "Аудит пройден",
                  )
                }
                className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                <IconArrowRight className="h-3.5 w-3.5" />
                <span>{stageLabel(nextStageAfterAudit)}</span>
              </button>
            </>
          )}

          {pipeline.stage === "docs" && (
            <button
              type="button"
              disabled={busy}
              onClick={() =>
                void handleTransition(
                  nextStageAfterDocs,
                  nextStageAfterDocs !== "approval",
                  "Документация готова",
                )
              }
              className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              <IconArrowRight className="h-3.5 w-3.5" />
              <span>{stageLabel(nextStageAfterDocs)}</span>
            </button>
          )}

          {pipeline.stage === "testnet" && pipeline.gate_status !== "waiting_approval" && (
            <>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleTransition("dev", false, "Возврат с тестнета")}
                className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50"
              >
                <IconArrowBackUp className="h-3.5 w-3.5" />
                <span>В Дев</span>
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() =>
                  void handleTransition(
                    nextStageAfterTestnet,
                    nextStageAfterTestnet !== "approval",
                    nextStageAfterTestnet === "approval"
                      ? "Тестнет пройден, ждёт одобрения на Прод"
                      : "Тестнет пройден — выкладка в Продакшн",
                  )
                }
                className={`inline-flex items-center gap-1 rounded-md px-2.5 py-1 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50 ${
                  nextStageAfterTestnet === "approval"
                    ? "bg-amber-600"
                    : "bg-primary text-primary-foreground"
                }`}
              >
                {nextStageAfterTestnet === "approval" ? (
                  <IconShieldCheck className="h-3.5 w-3.5" />
                ) : (
                  <IconArrowRight className="h-3.5 w-3.5" />
                )}
                <span>
                  {nextStageAfterTestnet === "approval"
                    ? "На одобрение"
                    : stageLabel(nextStageAfterTestnet)}
                </span>
              </button>
            </>
          )}

          {pipeline.stage === "prod" && (
            <button
              type="button"
              disabled={busy}
              onClick={() =>
                void handleTransition(
                  "retro",
                  false,
                  "Релиз выкачен в Продакшн — передано на Ретро",
                )
              }
              className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              <IconArrowRight className="h-3.5 w-3.5" />
              <span>На Ретро</span>
            </button>
          )}

          {pipeline.stage === "retro" && pipeline.gate_status !== "waiting_approval" && (
            <>
              <button
                type="button"
                disabled={busy}
                onClick={() =>
                  void handleTransition("dev", false, "Новый релиз / доработка после Ретро")
                }
                className="inline-flex items-center gap-1 rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50"
              >
                <IconArrowBackUp className="h-3.5 w-3.5" />
                <span>Новый релиз (в Дев)</span>
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() =>
                  void handleTransition("done", false, "Компонент завершён и готов к приёмке")
                }
                className="inline-flex items-center gap-1 rounded-md bg-emerald-600 px-2.5 py-1 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50"
              >
                <IconCheck className="h-3.5 w-3.5" />
                <span>Завершить компонент</span>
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

      {/* Expandable drawer: Prep checkboxes & docs option */}
      {openDrawer === "prep" && (
        <div className="mt-2.5 flex flex-wrap items-center justify-between gap-3 rounded-md border border-border bg-background px-3 py-2 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-muted-foreground">Проектирование:</span>
            {PREP_ITEMS.map((item) => {
              const done = pipeline[item.key] === "done";
              return (
                <div
                  key={item.key}
                  className={`inline-flex items-center gap-1.5 rounded border px-2 py-0.5 ${
                    done
                      ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-500"
                      : "border-border"
                  }`}
                >
                  <label className="flex cursor-pointer items-center gap-1.5">
                    <input
                      type="checkbox"
                      checked={done}
                      disabled={busy}
                      onChange={() => void handleTogglePrep(item.key)}
                    />
                    <span>{item.label}</span>
                  </label>
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => onRunPrepPhase(item.phase)}
                    title={`Запустить ${item.label}`}
                    className="rounded p-0.5 text-muted-foreground hover:text-primary"
                  >
                    <IconPlayerPlay className="h-3 w-3" />
                  </button>
                </div>
              );
            })}
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <label
              className="flex cursor-pointer items-center gap-1.5"
              title="Включить отдельный этап внешнего Blackbox workflow после Дев"
            >
              <input
                type="checkbox"
                checked={pipeline.blackbox_required ?? true}
                disabled={busy}
                onChange={() => void handleToggleBlackbox()}
              />
              <span>Blackbox</span>
            </label>
            <label
              className="flex cursor-pointer items-center gap-1.5"
              title="Включить этап Документация после Аудита"
            >
              <input
                type="checkbox"
                checked={pipeline.docs_required}
                disabled={busy}
                onChange={() => void handleToggleDocs()}
              />
              <span>Документация</span>
            </label>
            <label
              className="flex cursor-pointer items-center gap-1.5"
              title="Включить этап выкладки на Тестнет"
            >
              <input
                type="checkbox"
                checked={pipeline.testnet_required ?? true}
                disabled={busy}
                onChange={() => void handleToggleTestnet()}
              />
              <span>Тестнет</span>
            </label>
            <label
              className="flex cursor-pointer items-center gap-1.5"
              title="Требовать ручное одобрение Мастера перед выкладкой в Продакшн"
            >
              <input
                type="checkbox"
                checked={pipeline.approval_required ?? true}
                disabled={busy}
                onChange={() => void handleToggleApproval()}
              />
              <span>Одобрение</span>
            </label>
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
                {h.note && <span>— {h.note}</span>}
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
