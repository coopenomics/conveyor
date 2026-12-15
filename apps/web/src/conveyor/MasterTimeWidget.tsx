import { useCallback, useEffect, useState } from "react";
import { IconClock, IconPlayerPlay, IconPlayerStop } from "@tabler/icons-react";
import { type MasterTimeSummary, getMasterTime, startMasterTime, stopMasterTime } from "./api";

function formatElapsed(startedAtIso: string, nowMs: number): string {
  const start = Date.parse(startedAtIso);
  if (Number.isNaN(start)) return "00:00:00";
  const sec = Math.max(0, Math.floor((nowMs - start) / 1000));
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  return [h, m, s].map((v) => String(v).padStart(2, "0")).join(":");
}

function formatTotal(minutes: number): string {
  if (!minutes) return "0 мин";
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  if (h === 0) return `${m} мин`;
  if (m === 0) return `${h} ч`;
  return `${h} ч ${m} мин`;
}

export function MasterTimeWidget({
  componentId,
  onError,
}: {
  componentId: string;
  onError: (msg: string) => void;
}) {
  const [summary, setSummary] = useState<MasterTimeSummary | null>(null);
  const [busy, setBusy] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [showStopPrompt, setShowStopPrompt] = useState(false);
  const [note, setNote] = useState("");

  const load = useCallback(async () => {
    try {
      const data = await getMasterTime(componentId);
      setSummary(data);
    } catch {
      // keep silent on initial widget load
    }
  }, [componentId]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (!summary?.active_log) return;
    const id = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [summary?.active_log]);

  const handleStart = async () => {
    setBusy(true);
    try {
      const res = await startMasterTime(componentId);
      setSummary(res.summary);
      setNowMs(Date.now());
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось запустить таймер Мастера");
    } finally {
      setBusy(false);
    }
  };

  const handleStop = async () => {
    const prevSummary = summary;
    const savedNote = note.trim();
    const elapsedMin = prevSummary?.active_log
      ? Math.max(1, Math.ceil((Date.now() - Date.parse(prevSummary.active_log.started_at)) / 60000))
      : 1;

    // Optimistic UI update: close popover and stop timer immediately
    setShowStopPrompt(false);
    setNote("");
    if (prevSummary) {
      setSummary({
        ...prevSummary,
        active_log: null,
        total_minutes: (prevSummary.total_minutes ?? 0) + elapsedMin,
      });
    }

    setBusy(true);
    try {
      const res = await stopMasterTime(componentId, savedNote, 0);
      setSummary(res);
    } catch (err) {
      // Roll back optimistic state on error
      setSummary(prevSummary);
      onError(err instanceof Error ? err.message : "Не удалось зафиксировать время в Благоросте");
    } finally {
      setBusy(false);
    }
  };

  const isRunning = Boolean(summary?.active_log);

  return (
    <div className="relative flex items-center gap-2">
      <div
        className={`flex items-center gap-2 rounded-md border px-2.5 py-1 text-xs ${
          isRunning
            ? "border-amber-500/40 bg-amber-500/10 text-amber-500"
            : "border-border bg-background text-muted-foreground"
        }`}
        title={
          summary?.master_time_issue_id
            ? `Техзадача учёта времени Мастера: ${summary.master_time_issue_id}`
            : "Учёт времени Мастера (координатора)"
        }
      >
        <IconClock className="h-3.5 w-3.5 shrink-0" />
        {isRunning && summary?.active_log ? (
          <span className="font-mono font-semibold">{formatElapsed(summary.active_log.started_at, nowMs)}</span>
        ) : (
          <span>Мастер: {formatTotal(summary?.total_minutes ?? 0)}</span>
        )}
        {summary?.master_time_issue_id && (
          <span className="hidden font-mono text-[10px] opacity-75 sm:inline">
            ({summary.master_time_issue_id})
          </span>
        )}
      </div>

      {isRunning ? (
        <button
          type="button"
          disabled={busy}
          onClick={() => setShowStopPrompt((v) => !v)}
          className="inline-flex items-center gap-1 rounded-md border border-amber-500/40 bg-amber-500/15 px-2.5 py-1 text-xs font-medium text-amber-500 hover:bg-amber-500/25 disabled:opacity-50"
        >
          <IconPlayerStop className="h-3.5 w-3.5" />
          <span>Зафиксировать</span>
        </button>
      ) : (
        <button
          type="button"
          disabled={busy}
          onClick={() => void handleStart()}
          className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:border-primary hover:text-primary disabled:opacity-50"
        >
          <IconPlayerPlay className="h-3.5 w-3.5" />
          <span>Старт</span>
        </button>
      )}

      {showStopPrompt && (
        <div className="absolute top-full right-0 z-40 mt-2 w-72 rounded-lg border border-border bg-card p-3 shadow-lg">
          <div className="mb-1.5 text-xs font-semibold">Зафиксировать время в Благорост</div>
          <input
            type="text"
            autoFocus
            value={note}
            onChange={(e) => setNote(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") void handleStop();
            }}
            placeholder="Краткая заметка (опционально)..."
            className="mb-2 w-full rounded border border-border bg-background px-2 py-1 text-xs focus:border-primary focus:outline-none"
          />
          <div className="flex justify-end gap-1.5">
            <button
              type="button"
              onClick={() => setShowStopPrompt(false)}
              className="rounded border border-border px-2 py-1 text-xs hover:bg-muted"
            >
              Отмена
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => void handleStop()}
              className="rounded bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50"
            >
              {busy ? "Сохранение..." : "В Благорост"}
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
