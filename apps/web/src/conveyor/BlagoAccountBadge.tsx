import { useCallback, useEffect, useState } from "react";
import { IconAlertTriangle, IconLogout, IconUserCheck, IconX } from "@tabler/icons-react";
import {
  type UserBlagoStatus,
  getMyBlagoAccount,
  linkMyBlagoAccount,
  logoutMyBlagoAccount,
} from "./api";

export function BlagoAccountBadge({ onError }: { onError: (msg: string) => void }) {
  const [account, setAccount] = useState<UserBlagoStatus | null>(null);
  const [open, setOpen] = useState(false);
  const [username, setUsername] = useState("");
  const [coopname, setCoopname] = useState("voskhod");
  const [env, setEnv] = useState("production");
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const data = await getMyBlagoAccount();
      setAccount(data);
      if (data.blago_username) setUsername(data.blago_username);
      if (data.blago_coopname) setCoopname(data.blago_coopname);
      if (data.blago_env) setEnv(data.blago_env);
    } catch {
      // ignore initial load error
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const handleLink = async () => {
    if (!username.trim()) return;
    setBusy(true);
    try {
      const res = await linkMyBlagoAccount({
        blago_username: username.trim(),
        blago_coopname: coopname.trim() || "voskhod",
        blago_env: env.trim() || "production",
      });
      setAccount(res);
      setOpen(false);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось привязать профиль Благороста");
    } finally {
      setBusy(false);
    }
  };

  const handleLogout = async () => {
    setBusy(true);
    try {
      const res = await logoutMyBlagoAccount();
      setAccount(res);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Не удалось отключить сессию Благороста");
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
        onClick={() => setOpen(true)}
        className={`inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium transition-colors ${
          isExpired
            ? "border-destructive/50 bg-destructive/10 text-destructive hover:bg-destructive/20"
            : isLinked
              ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 hover:bg-emerald-500/20"
              : "border-amber-500/40 bg-amber-500/10 text-amber-600 dark:text-amber-400 hover:bg-amber-500/20"
        }`}
        title="Привязка аккаунта BLAGODEV к профилю Благороста"
      >
        {isExpired ? <IconAlertTriangle className="h-3.5 w-3.5" /> : <IconUserCheck className="h-3.5 w-3.5" />}
        <span>
          {isExpired
            ? "Благорост: истёк"
            : isLinked
              ? `@${account.blago_username}`
              : "Привязать Благорост"}
        </span>
      </button>

      {open && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={() => setOpen(false)}
        >
          <div
            className="w-full max-w-md rounded-lg border border-border bg-card p-5 shadow-lg"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="mb-3 flex items-center justify-between">
              <h3 className="text-sm font-semibold">Профиль Благороста</h3>
              <button
                type="button"
                onClick={() => setOpen(false)}
                className="rounded p-1 text-muted-foreground hover:bg-muted"
              >
                <IconX className="h-4 w-4" />
              </button>
            </div>

            <p className="mb-3 text-xs text-muted-foreground">
              Привяжи свой логин Благороста, чтобы все создаваемые задачи, коммиты и учёт времени Мастера жёстко
              записывались на тебя.
            </p>

            <div className="flex flex-col gap-3">
              <div>
                <label className="mb-1 block text-xs font-medium text-muted-foreground">
                  Логин в Благоросте (username)
                </label>
                <input
                  type="text"
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                  placeholder="Например: ant"
                  className="w-full rounded-md border border-border bg-background px-3 py-1.5 text-xs focus:border-primary focus:outline-none"
                />
              </div>

              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="mb-1 block text-xs font-medium text-muted-foreground">Кооператив</label>
                  <input
                    type="text"
                    value={coopname}
                    onChange={(e) => setCoopname(e.target.value)}
                    className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-xs font-medium text-muted-foreground">Среда</label>
                  <select
                    value={env}
                    onChange={(e) => setEnv(e.target.value)}
                    className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs"
                  >
                    <option value="production">production</option>
                    <option value="testnet">testnet</option>
                    <option value="dev">dev</option>
                  </select>
                </div>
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
                    <span>Отвязать</span>
                  </button>
                ) : (
                  <span />
                )}

                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => setOpen(false)}
                    className="rounded-md border border-border px-3 py-1.5 text-xs hover:bg-muted"
                  >
                    Отмена
                  </button>
                  <button
                    type="button"
                    disabled={busy || !username.trim()}
                    onClick={() => void handleLink()}
                    className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                  >
                    {busy ? "Сохранение..." : "Привязать"}
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>
      )}
    </>
  );
}
