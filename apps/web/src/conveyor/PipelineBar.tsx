import { useState } from "react";
import {
  IconAlertTriangle,
  IconArrowBackUp,
  IconArrowRight,
  IconCheck,
  IconExternalLink,
  IconGitPullRequest,
  IconHistory,
  IconPlayerPlay,
  IconPlus,
  IconRefresh,
  IconShieldCheck,
} from "@tabler/icons-react";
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

const STRICT_STAGES: { id: PipelineStage; label: string; autoHint?: string }[] = [
  { id: "dev", label: "Производство (Дев)" },
  { id: "audit", label: "Аудит и правки", autoHint: "Аудитор" },
  { id: "docs", label: "Документация", autoHint: "Агент док." },
  { id: "testnet", label: "Тестнет", autoHint: "Релиз-инженер" },
  { id: "approval", label: "Одобрение Мастера" },
  { id: "prod", label: "Продакшн", autoHint: "Релиз-инженер" },
  { id: "done", label: "Завершён" },
];

const PREP_ITEMS: { key: "prep_prd" | "prep_arch" | "prep_ux" | "prep_epics"; phase: "prd" | "arch" | "ux" | "epics"; label: string }[] = [
  { key: "prep_prd", phase: "prd", label: "PRD" },
  { key: "prep_arch", phase: "arch", label: "Архитектура" },
  { key: "prep_ux", phase: "ux", label: "UX-дизайн" },
  { key: "prep_epics", phase: "epics", label: "Эпики" },
];

export function stageLabel(stage: string): string {
  if (stage === "prep") return "Проектирование";
  return STRICT_STAGES.find((s) => s.id === stage)?.label ?? stage;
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
  onError: (msg: string) => void;
}) {
  const router = useRouter();
  const [busy, setBusy] = useState(false);
  const [rejectReason, setRejectReason] = useState("");
  const [showRejectBox, setShowRejectBox] = useState(false);
  const [showPRForm, setShowPRForm] = useState(false);
  const [prUrl, setPrUrl] = useState("");
  const [prKind, setPrKind] = useState<"release" | "fix">("release");

  const currentIdx = STRICT_STAGES.findIndex((s) => s.id === pipeline.stage);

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

  const handleTransition = async (target: PipelineStage, runAutomation = true, note = "") => {
    setBusy(true);
    try {
      const res = await transitionPipeline(pipeline.component_blago_id, {
        target_stage: target,
        run_automation: runAutomation,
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
      const res = await rejectPipeline(pipeline.component_blago_id, returnTo, rejectReason.trim() || "Требуется доработка");
      setShowRejectBox(false);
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
      setShowPRForm(false);
      onUpdated(res.pipeline);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось привязать PR");
    } finally {
      setBusy(false);
    }
  };

  const nextStageAfterAudit: PipelineStage = pipeline.docs_required ? "docs" : "testnet";

  return (
    <div className="w-full border-b border-border bg-card/50 px-6 py-4">
      {/* Row 1: Optional Prep Checkboxes + Docs toggle */}
      <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
            Проектирование (опционально):
          </span>
          {PREP_ITEMS.map((item) => {
            const done = pipeline[item.key] === "done";
            return (
              <div
                key={item.key}
                className={`inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-xs ${
                  done
                    ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-500"
                    : "border-border bg-background text-muted-foreground"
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
                  title={`Запустить агента на ${item.label}`}
                  className="ml-0.5 rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-primary"
                >
                  <IconPlayerPlay className="h-3 w-3" />
                </button>
              </div>
            );
          })}
        </div>

        <label className="flex cursor-pointer items-center gap-2 rounded-md border border-border bg-background px-2.5 py-1 text-xs">
          <input
            type="checkbox"
            checked={pipeline.docs_required}
            disabled={busy}
            onChange={() => void handleToggleDocs()}
          />
          <span>Документация обязательна</span>
        </label>
      </div>

      {/* Row 2: Continuous Strict Horizontal Pipeline Progress Bar */}
      <div className="flex w-full items-center gap-1 overflow-x-auto pb-1">
        {STRICT_STAGES.map((st, idx) => {
          const isSkipped = st.id === "docs" && !pipeline.docs_required;
          const isCurrent = pipeline.stage === st.id;
          const isPassed = currentIdx > idx && !isSkipped;
          const isWaiting = isCurrent && pipeline.gate_status === "waiting_approval";

          return (
            <div key={st.id} className="flex min-w-0 flex-1 items-center gap-1">
              <div
                className={`flex w-full min-w-[110px] flex-col justify-center rounded-md border px-2.5 py-2 text-xs transition-colors ${
                  isSkipped
                    ? "border-dashed border-border/60 bg-muted/20 text-muted-foreground/50 line-through"
                    : isWaiting
                      ? "border-amber-500 bg-amber-500/15 font-semibold text-amber-500"
                      : isCurrent
                        ? "border-primary bg-primary/15 font-semibold text-primary"
                        : isPassed
                          ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-500"
                          : "border-border bg-background text-muted-foreground"
                }`}
              >
                <div className="flex items-center justify-between gap-1">
                  <span className="truncate">{st.label}</span>
                  {isPassed && <IconCheck className="h-3.5 w-3.5 shrink-0" />}
                  {isWaiting && <IconAlertTriangle className="h-3.5 w-3.5 shrink-0" />}
                </div>
                <div className="mt-0.5 flex items-center justify-between text-[10px] opacity-80">
                  <span>
                    {st.id === "audit" && pipeline.audit_round > 0
                      ? `Раунд ${pipeline.audit_round}`
                      : isSkipped
                        ? "Пропущено"
                        : st.autoHint
                          ? `Авто: ${st.autoHint}`
                          : st.id === "approval"
                            ? "Ручной гейт"
                            : "\u00A0"}
                  </span>
                </div>
              </div>
              {idx < STRICT_STAGES.length - 1 && (
                <IconArrowRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground/40" />
              )}
            </div>
          );
        })}
      </div>

      {/* Row 3: Active Gate / Stage Action Bar */}
      <div className="mt-3 flex flex-wrap items-center justify-between gap-3 rounded-md border border-border bg-background px-3.5 py-2.5 text-xs">
        <div className="flex flex-wrap items-center gap-2.5">
          {pipeline.gate_status === "waiting_approval" ? (
            <div className="flex items-center gap-2 text-amber-500">
              <IconShieldCheck className="h-4 w-4 shrink-0" />
              <span className="font-medium">
                Ждёт одобрения Мастера → {stageLabel(pipeline.pending_target_stage || "prod")}
                {pipeline.pending_summary ? `: ${pipeline.pending_summary}` : ""}
              </span>
            </div>
          ) : (
            <span className="text-muted-foreground">
              Текущий этап: <strong className="text-foreground">{stageLabel(pipeline.stage)}</strong>
            </span>
          )}

          {pipeline.active_task_id && (
            <button
              type="button"
              onClick={() => router.push(`/tasks/${pipeline.active_task_id}`)}
              className="inline-flex items-center gap-1 rounded border border-emerald-500/40 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-500 hover:bg-emerald-500/20"
            >
              <IconExternalLink className="h-3 w-3" />
              <span>Открыть активную автоматизацию</span>
            </button>
          )}
        </div>

        {/* Contextual transition buttons */}
        <div className="flex flex-wrap items-center gap-2">
          {pipeline.gate_status === "waiting_approval" && (
            <>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleApprove()}
                className="inline-flex items-center gap-1 rounded-md bg-emerald-600 px-3 py-1 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50"
              >
                <IconCheck className="h-3.5 w-3.5" />
                <span>Одобрить → {stageLabel(pipeline.pending_target_stage || "prod")}</span>
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => setShowRejectBox((v) => !v)}
                className="inline-flex items-center gap-1 rounded-md border border-destructive/40 bg-destructive/10 px-2.5 py-1 text-xs font-medium text-destructive hover:bg-destructive/20 disabled:opacity-50"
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
              onClick={() => void handleTransition("dev", false, "Переход в Производство")}
              className="inline-flex items-center gap-1 rounded-md bg-primary px-3 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              <IconArrowRight className="h-3.5 w-3.5" />
              <span>Войти в Производство (Дев)</span>
            </button>
          )}

          {pipeline.stage === "dev" && (
            <button
              type="button"
              disabled={busy}
              onClick={() => void handleTransition("audit", true, "Отправлено на аудит")}
              className="inline-flex items-center gap-1 rounded-md bg-primary px-3 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              <IconArrowRight className="h-3.5 w-3.5" />
              <span>На Аудит (автозапуск Аудитора)</span>
            </button>
          )}

          {pipeline.stage === "audit" && (
            <>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleTransition("audit", true, "Повторный аудит")}
                className="inline-flex items-center gap-1 rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50"
              >
                <IconRefresh className="h-3.5 w-3.5" />
                <span>Повторный аудит</span>
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleTransition("dev", false, "Возврат на правки после аудита")}
                className="inline-flex items-center gap-1 rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50"
              >
                <IconArrowBackUp className="h-3.5 w-3.5" />
                <span>На правки в Дев</span>
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleTransition(nextStageAfterAudit, true, "Аудит пройден")}
                className="inline-flex items-center gap-1 rounded-md bg-primary px-3 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                <IconArrowRight className="h-3.5 w-3.5" />
                <span>Далее → {stageLabel(nextStageAfterAudit)}</span>
              </button>
            </>
          )}

          {pipeline.stage === "docs" && (
            <button
              type="button"
              disabled={busy}
              onClick={() => void handleTransition("testnet", true, "Документация готова")}
              className="inline-flex items-center gap-1 rounded-md bg-primary px-3 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              <IconArrowRight className="h-3.5 w-3.5" />
              <span>Далее → Тестнет (автозапуск)</span>
            </button>
          )}

          {pipeline.stage === "testnet" && pipeline.gate_status !== "waiting_approval" && (
            <>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleTransition("dev", false, "Найдены ошибки на тестнете")}
                className="inline-flex items-center gap-1 rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50"
              >
                <IconArrowBackUp className="h-3.5 w-3.5" />
                <span>Вернуть в Дев</span>
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => void handleTransition("approval", false, "Тестнет проверен, ждёт одобрения на Прод")}
                className="inline-flex items-center gap-1 rounded-md bg-amber-600 px-3 py-1 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50"
              >
                <IconShieldCheck className="h-3.5 w-3.5" />
                <span>Запросить одобрение на Прод</span>
              </button>
            </>
          )}

          {pipeline.stage === "prod" && (
            <button
              type="button"
              disabled={busy}
              onClick={() => void handleTransition("done", false, "Релиз подтверждён на проде")}
              className="inline-flex items-center gap-1 rounded-md bg-emerald-600 px-3 py-1 text-xs font-medium text-white hover:opacity-90 disabled:opacity-50"
            >
              <IconCheck className="h-3.5 w-3.5" />
              <span>Завершить релиз</span>
            </button>
          )}

          {pipeline.stage === "done" && (
            <button
              type="button"
              disabled={busy}
              onClick={() => void handleTransition("prep", false, "Новый цикл поставки")}
              className="inline-flex items-center gap-1 rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50"
            >
              <IconRefresh className="h-3.5 w-3.5" />
              <span>Начать новый цикл</span>
            </button>
          )}
        </div>
      </div>

      {/* Reject reason input */}
      {showRejectBox && (
        <div className="mt-2 flex flex-wrap items-center gap-2 rounded-md border border-destructive/30 bg-destructive/5 p-2.5 text-xs">
          <input
            type="text"
            value={rejectReason}
            onChange={(e) => setRejectReason(e.target.value)}
            placeholder="Причина возврата (необязательно)..."
            className="min-w-[220px] flex-1 rounded border border-border bg-background px-2.5 py-1 text-xs"
          />
          <button
            type="button"
            disabled={busy}
            onClick={() => void handleReject("dev")}
            className="rounded bg-destructive px-2.5 py-1 text-xs font-medium text-white"
          >
            Вернуть в Производство
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={() => void handleReject("audit")}
            className="rounded border border-border bg-background px-2.5 py-1 text-xs"
          >
            На повторный Аудит
          </button>
        </div>
      )}

      {/* PRs row (release PRs & fix PRs) */}
      <div className="mt-2 flex flex-wrap items-center gap-2 text-xs">
        <span className="inline-flex items-center gap-1 text-[11px] font-medium text-muted-foreground">
          <IconGitPullRequest className="h-3.5 w-3.5" />
          <span>PR релиза ({pipeline.prs?.length ?? 0}):</span>
        </span>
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
            <span className="uppercase text-[9px] font-semibold">{pr.kind}</span>
            <span className="max-w-[200px] truncate">{pr.title || pr.url.replace(/^https?:\/\//, "")}</span>
          </a>
        ))}
        <button
          type="button"
          onClick={() => setShowPRForm((v) => !v)}
          className="inline-flex items-center gap-0.5 rounded border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:border-primary hover:text-primary"
        >
          <IconPlus className="h-3 w-3" />
          <span>PR</span>
        </button>

        {showPRForm && (
          <div className="flex flex-wrap items-center gap-1.5">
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
              className="w-64 rounded border border-border bg-background px-2 py-0.5 text-[11px]"
            />
            <button
              type="button"
              disabled={busy || !prUrl.trim()}
              onClick={() => void handleAttachPR()}
              className="rounded bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground disabled:opacity-50"
            >
              Привязать
            </button>
          </div>
        )}
      </div>

      {/* Collapsible history */}
      {pipeline.history && pipeline.history.length > 0 && (
        <details className="mt-2 text-[11px] text-muted-foreground">
          <summary className="inline-flex cursor-pointer select-none items-center gap-1 hover:text-foreground">
            <IconHistory className="h-3.5 w-3.5" />
            <span>Журнал переходов ({pipeline.history.length})</span>
          </summary>
          <div className="mt-1.5 flex max-h-36 flex-col gap-1 overflow-y-auto rounded border border-border bg-background p-2 font-mono text-[10px]">
            {[...pipeline.history].reverse().map((h, i) => (
              <div key={i} className="flex flex-wrap items-center gap-2">
                <span className="opacity-60">{new Date(h.timestamp).toLocaleString()}</span>
                <span className="font-semibold text-foreground">{h.actor}</span>
                <span>
                  {h.from_stage ? `${stageLabel(h.from_stage)} → ` : ""}
                  {stageLabel(h.to_stage || "")}
                </span>
                {h.note && <span className="text-muted-foreground">— {h.note}</span>}
              </div>
            ))}
          </div>
        </details>
      )}
    </div>
  );
}
