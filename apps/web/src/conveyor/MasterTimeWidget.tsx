import { useCallback, useEffect, useState } from "react";
import { IconClock, IconPlayerPlay, IconPlayerStop, IconPlus } from "@tabler/icons-react";
import {
  type GlobalActiveMasterTimer,
  type MasterTimeSummary,
  getGlobalActiveMasterTimer,
  getMasterTime,
  logManualMasterTime,
  startMasterTime,
  stopMasterTime,
} from "./api";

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

export function GlobalMasterTimerPill({
  excludeComponentId,
  onSelectComponent,
  onError,
}: {
  excludeComponentId?: string;
  onSelectComponent: (componentId: string) => void;
  onError: (msg: string) => void;
}) {
  const [globalTimer, setGlobalTimer] = useState<GlobalActiveMasterTimer | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const data = await getGlobalActiveMasterTimer();
      setGlobalTimer(data);
    } catch {
      // ignore transient error
    }
  }, []);

  useEffect(() => {
    void load();
    const onChanged = () => void load();
    window.addEventListener("master-timer-changed", onChanged);
    return () => window.removeEventListener("master-timer-changed", onChanged);
  }, [load]);

  useEffect(() => {
    if (!globalTimer?.active_log) return;
    const id = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [globalTimer?.active_log]);

  const active = globalTimer?.active_log;
  if (!active) return null;
  if (excludeComponentId && active.component_blago_id === excludeComponentId) return null;

  const handleQuickStop = async () => {
    const prev = globalTimer;
    setGlobalTimer({ active_log: null });
    setBusy(true);
    try {
      await stopMasterTime(active.component_blago_id, "", 0);
      window.dispatchEvent(new Event("master-timer-changed"));
    } catch (err) {
      setGlobalTimer(prev);
      onError(err instanceof Error ? err.message : "Не удалось остановить таймер");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="inline-flex items-center gap-1.5 rounded-md border border-amber-500/40 bg-amber-500/10 px-2.5 py-1 text-xs text-amber-600 dark:text-amber-400">
      <IconClock className="h-3.5 w-3.5 shrink-0 animate-pulse" />
      <button
        type="button"
        onClick={() => onSelectComponent(active.component_blago_id)}
        className="max-w-[180px] truncate font-medium hover:underline"
        title={`Открыть компонент #${active.component_blago_id} «${globalTimer?.component_title || ""}»`}
      >
        #{active.component_blago_id} {globalTimer?.component_title || ""}
      </button>
      <span className="font-mono font-semibold">{formatElapsed(active.started_at, nowMs)}</span>
      <button
        type="button"
        disabled={busy}
        onClick={() => void handleQuickStop()}
        className="ml-0.5 rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px] font-medium hover:bg-amber-500/30 disabled:opacity-50"
        title="Остановить и зафиксировать время в Благорост"
      >
        Стоп
      </button>
    </div>
  );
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
  const [showManualPrompt, setShowManualPrompt] = useState(false);
  const [note, setNote] = useState("");
  const [manualHours, setManualHours] = useState("1");
  const [manualMinutes, setManualMinutes] = useState("0");
  const [manualNote, setManualNote] = useState("");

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
    const onChanged = () => void load();
    window.addEventListener("master-timer-changed", onChanged);
    return () => window.removeEventListener("master-timer-changed", onChanged);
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
      window.dispatchEvent(new Event("master-timer-changed"));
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
      window.dispatchEvent(new Event("master-timer-changed"));
    } catch (err) {
      setSummary(prevSummary);
      onError(err instanceof Error ? err.message : "Не удалось зафиксировать время в Благоросте");
    } finally {
      setBusy(false);
    }
  };

  const handleManualAdd = async () => {
    const h = Math.max(0, Number.parseInt(manualHours || "0", 10) || 0);
    const m = Math.max(0, Number.parseInt(manualMinutes || "0", 10) || 0);
    const totalMin = h * 60 + m;
    if (totalMin <= 0) return;

    const prevSummary = summary;
    const savedNote = manualNote.trim();
    setShowManualPrompt(false);
    setManualNote("");
    if (prevSummary) {
      setSummary({
        ...prevSummary,
        total_minutes: (prevSummary.total_minutes ?? 0) + totalMin,
      });
    }

    setBusy(true);
    try {
      const res = await logManualMasterTime(componentId, totalMin, savedNote);
      setSummary(res);
      window.dispatchEvent(new Event("master-timer-changed"));
    } catch (err) {
      setSummary(prevSummary);
      onError(err instanceof Error ? err.message : "Не удалось добавить время Мастера");
    } finally {
      setBusy(false);
    }
  };

  const isRunning = Boolean(summary?.active_log);

  return (
    <div className="relative flex items-center gap-1.5">
      <div
        className={`flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs ${
          isRunning
            ? "border-amber-500/40 bg-amber-500/10 text-amber-500"
            : "border-border bg-background text-muted-foreground"
        }`}
        title={
          summary?.master_time_issue_id
            ? `Задача учёта времени Мастера: ${summary.master_time_issue_id}`
            : "Учёт времени Мастера"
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
          onClick={() => {
            setShowManualPrompt(false);
            setShowStopPrompt((v) => !v);
          }}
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

      <button
        type="button"
        disabled={busy}
        onClick={() => {
          setShowStopPrompt(false);
          setShowManualPrompt((v) => !v);
        }}
        className="inline-flex items-center gap-0.5 rounded-md border border-border bg-background px-2 py-1 text-xs font-medium text-muted-foreground hover:border-primary hover:text-foreground disabled:opacity-50"
        title="Добавить отработанное время Мастера вручную"
      >
        <IconPlus className="h-3.5 w-3.5" />
        <span>Время</span>
      </button>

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

      {showManualPrompt && (
        <div className="absolute top-full right-0 z-40 mt-2 w-72 rounded-lg border border-border bg-card p-3 shadow-lg">
          <div className="mb-2 text-xs font-semibold">Добавить время Мастера вручную</div>
          <div className="mb-2 grid grid-cols-2 gap-2">
            <div>
              <label className="mb-0.5 block text-[11px] text-muted-foreground">Часы</label>
              <input
                type="number"
                min={0}
                max={240}
                autoFocus
                value={manualHours}
                onChange={(e) => setManualHours(e.target.value)}
                className="w-full rounded border border-border bg-background px-2 py-1 text-xs focus:border-primary focus:outline-none"
              />
            </div>
            <div>
              <label className="mb-0.5 block text-[11px] text-muted-foreground">Минуты</label>
              <input
                type="number"
                min={0}
                max={59}
                value={manualMinutes}
                onChange={(e) => setManualMinutes(e.target.value)}
                className="w-full rounded border border-border bg-background px-2 py-1 text-xs focus:border-primary focus:outline-none"
              />
            </div>
          </div>
          <input
            type="text"
            value={manualNote}
            onChange={(e) => setManualNote(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") void handleManualAdd();
            }}
            placeholder="Что сделано (опционально)..."
            className="mb-2.5 w-full rounded border border-border bg-background px-2 py-1 text-xs focus:border-primary focus:outline-none"
          />
          <div className="flex justify-end gap-1.5">
            <button
              type="button"
              onClick={() => setShowManualPrompt(false)}
              className="rounded border border-border px-2 py-1 text-xs hover:bg-muted"
            >
              Отмена
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => void handleManualAdd()}
              className="rounded bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground disabled:opacity-50"
            >
              {busy ? "Сохранение..." : "Записать"}
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
