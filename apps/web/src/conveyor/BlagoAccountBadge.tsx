import { useCallback, useEffect, useState } from "react";
import {
  IconAlertTriangle,
  IconKey,
  IconLoader2,
  IconLogout,
  IconShieldCheck,
  IconUserCheck,
  IconX,
} from "@tabler/icons-react";
import {
  type UserBlagoStatus,
  getMyBlagoAccount,
  loginMyBlagoAccount,
  logoutMyBlagoAccount,
  submitMyBlagoLogin2FA,
} from "./api";

export function BlagoAccountBadge({
  onError,
  onAuthChanged,
}: {
  onError: (msg: string) => void;
  onAuthChanged?: () => void;
}) {
  const [account, setAccount] = useState<UserBlagoStatus | null>(null);
  const [open, setOpen] = useState(false);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [challengeId, setChallengeId] = useState("");
  const [challengePrompt, setChallengePrompt] = useState("");
  const [code2fa, setCode2fa] = useState("");
  const [localErr, setLocalErr] = useState("");
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const data = await getMyBlagoAccount();
      setAccount(data);
    } catch {
      // ignore initial load error
    }
  }, []);

  useEffect(() => {
    void load();
    const onSyncStarted = () => {
      setAccount((prev) => (prev ? { ...prev, syncing: true } : prev));
      void load();
    };
    window.addEventListener("blago-sync-started", onSyncStarted);
    return () => window.removeEventListener("blago-sync-started", onSyncStarted);
  }, [load]);

  // Poll /me/blago every 3s while background sync is running, then refresh projects once finished.
  useEffect(() => {
    if (!account?.syncing) return;
    const timer = window.setInterval(async () => {
      try {
        const next = await getMyBlagoAccount();
        setAccount(next);
        if (!next.syncing) {
          onAuthChanged?.();
        }
      } catch {
        // ignore transient poll error
      }
    }, 3000);
    return () => window.clearInterval(timer);
  }, [account?.syncing, onAuthChanged]);

  const resetForm = () => {
    setPassword("");
    setChallengeId("");
    setChallengePrompt("");
    setCode2fa("");
    setLocalErr("");
  };

  const handleLogin = async () => {
    if (!email.trim() || !password) return;
    setBusy(true);
    setLocalErr("");
    try {
      const res = await loginMyBlagoAccount(email.trim(), password);
      if (res.requires_2fa && res.challenge_id) {
        setChallengeId(res.challenge_id);
        setChallengePrompt(res.prompt || "Введите код подтверждения 2FA");
        setPassword("");
        return;
      }
      resetForm();
      await load();
      setOpen(false);
      onAuthChanged?.();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Не удалось войти в Благорост";
      setLocalErr(msg);
      onError(msg);
    } finally {
      setBusy(false);
    }
  };

  const handle2FA = async () => {
    if (!challengeId || !code2fa.trim()) return;
    setBusy(true);
    setLocalErr("");
    try {
      await submitMyBlagoLogin2FA(challengeId, code2fa.trim());
      resetForm();
      await load();
      setOpen(false);
      onAuthChanged?.();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Неверный код 2FA";
      setLocalErr(msg);
      onError(msg);
    } finally {
      setBusy(false);
    }
  };

  const handleLogout = async () => {
    setBusy(true);
    setLocalErr("");
    try {
      const res = await logoutMyBlagoAccount();
      setAccount(res);
      resetForm();
      onAuthChanged?.();
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось завершить сессию Благороста");
    } finally {
      setBusy(false);
    }
  };

  const isExpired = account?.session_status === "expired";
  const isLinked = account?.linked === true;

  return (
    <>
      <button
        type="button"
        onClick={() => {
          setLocalErr("");
          setOpen(true);
        }}
        className={`inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium transition-colors ${
          isExpired
            ? "border-destructive/50 bg-destructive/10 text-destructive hover:bg-destructive/20"
            : isLinked
              ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 hover:bg-emerald-500/20"
              : "border-amber-500/40 bg-amber-500/10 text-amber-600 dark:text-amber-400 hover:bg-amber-500/20"
        }`}
        title={
          isLinked
            ? `Личная сессия Благороста (@${account?.blago_username}). Доступно проектов: ${account?.projects_count ?? 0}.`
            : "Войдите в Благорост по email и паролю"
        }
      >
        {isExpired ? (
          <IconAlertTriangle className="h-3.5 w-3.5" />
        ) : account?.syncing ? (
          <IconLoader2 className="h-3.5 w-3.5 animate-spin" />
        ) : isLinked ? (
          <IconShieldCheck className="h-3.5 w-3.5" />
        ) : (
          <IconUserCheck className="h-3.5 w-3.5" />
        )}
        <span>
          {isExpired
            ? "Благорост: истёк"
            : isLinked && account?.syncing
              ? `@${account.blago_username} · синхронизация...`
              : isLinked
                ? `@${account.blago_username}`
                : "Войти в Благорост"}
        </span>
      </button>

      {open && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={() => !busy && setOpen(false)}
        >
          <div
            className="w-full max-w-md rounded-lg border border-border bg-card p-5 shadow-lg"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="mb-3 flex items-center justify-between">
              <div className="flex items-center gap-2">
                <IconKey className="h-4 w-4 text-primary" />
                <h3 className="text-sm font-semibold">Вход в Благорост</h3>
              </div>
              <button
                type="button"
                disabled={busy}
                onClick={() => setOpen(false)}
                className="rounded p-1 text-muted-foreground hover:bg-muted"
              >
                <IconX className="h-4 w-4" />
              </button>
            </div>

            {isLinked && !challengeId && (
              <div className="mb-3 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300">
                <div>
                  Активна личная сессия <strong>@{account?.blago_username}</strong> (
                  {account?.blago_coopname || "voskhod"}).
                </div>
                <div className="mt-0.5 text-[11px] opacity-85">
                  Проектов по правам: {account?.projects_count ?? 0} · Компонентов:{" "}
                  {account?.components_count ?? 0}
                </div>
              </div>
            )}

            <p className="mb-3 text-xs text-muted-foreground">
              Введите email и пароль от кооператива (или WIF-ключ). Пароль не сохраняется: токен
              сессии хранится в вашей изолированной папке.
            </p>

            {localErr && (
              <div className="mb-3 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                {localErr}
              </div>
            )}

            {challengeId ? (
              <div className="flex flex-col gap-3">
                <div className="rounded-md border border-primary/30 bg-primary/5 px-3 py-2 text-xs">
                  {challengePrompt}
                </div>
                <div>
                  <label className="mb-1 block text-xs font-medium text-muted-foreground">
                    Код 2FA
                  </label>
                  <input
                    type="text"
                    autoFocus
                    value={code2fa}
                    onChange={(e) => setCode2fa(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" && code2fa.trim() && !busy) void handle2FA();
                    }}
                    placeholder="123456"
                    className="w-full rounded-md border border-border bg-background px-3 py-1.5 text-sm tracking-widest focus:border-primary focus:outline-none"
                  />
                </div>
                <div className="mt-2 flex items-center justify-end gap-2">
                  <button
                    type="button"
                    disabled={busy}
                    onClick={resetForm}
                    className="rounded-md border border-border px-3 py-1.5 text-xs hover:bg-muted"
                  >
                    Назад
                  </button>
                  <button
                    type="button"
                    disabled={busy || !code2fa.trim()}
                    onClick={() => void handle2FA()}
                    className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                  >
                    {busy ? "Проверка..." : "Подтвердить 2FA"}
                  </button>
                </div>
              </div>
            ) : (
              <div className="flex flex-col gap-3">
                <div>
                  <label className="mb-1 block text-xs font-medium text-muted-foreground">
                    Email в кооперативе
                  </label>
                  <input
                    type="email"
                    autoFocus
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                    placeholder="name@example.com"
                    className="w-full rounded-md border border-border bg-background px-3 py-1.5 text-xs focus:border-primary focus:outline-none"
                  />
                </div>

                <div>
                  <label className="mb-1 block text-xs font-medium text-muted-foreground">
                    Пароль (или ключ WIF)
                  </label>
                  <input
                    type="password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" && email.trim() && password && !busy)
                        void handleLogin();
                    }}
                    placeholder="••••••••"
                    className="w-full rounded-md border border-border bg-background px-3 py-1.5 text-xs focus:border-primary focus:outline-none"
                  />
                </div>

                <div className="mt-2 flex items-center justify-between gap-2">
                  {isLinked ? (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => void handleLogout()}
                      className="inline-flex items-center gap-1 rounded-md border border-destructive/40 px-2.5 py-1.5 text-xs text-destructive hover:bg-destructive/10 disabled:opacity-50"
                    >
                      <IconLogout className="h-3.5 w-3.5" />
                      <span>Выйти</span>
                    </button>
                  ) : (
                    <span />
                  )}

                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => setOpen(false)}
                      className="rounded-md border border-border px-3 py-1.5 text-xs hover:bg-muted"
                    >
                      Отмена
                    </button>
                    <button
                      type="button"
                      disabled={busy || !email.trim() || !password}
                      onClick={() => void handleLogin()}
                      className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                    >
                      {busy ? "Вход и синхронизация..." : "Войти"}
                    </button>
                  </div>
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </>
  );
}
