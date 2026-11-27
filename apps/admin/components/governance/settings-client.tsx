"use client";
import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  KeyRound,
  LoaderCircle,
  Plus,
  RefreshCw,
  ShieldAlert,
  UserCog,
} from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import { adminPath } from "@/lib/paths";
import type { AdminAccount } from "@/lib/governance-types";
export function SettingsClient({ principalID }: { principalID: string }) {
  const [items, setItems] = useState<AdminAccount[]>([]),
    [loading, setLoading] = useState(true),
    [pending, setPending] = useState<string | null>(null),
    [error, setError] = useState<string | null>(null),
    [codes, setCodes] = useState<string[] | null>(null);
  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const r = await fetch(adminPath("/api/settings/admins"), {
        credentials: "same-origin",
        cache: "no-store",
      });
      const p = await r.json();
      if (!r.ok) throw new Error(p.message || "管理员列表加载失败");
      setItems(p.data || []);
    } catch (e) {
      setError(e instanceof Error ? e.message : "管理员列表加载失败");
    } finally {
      setLoading(false);
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);
  async function json(url: string, method: string, body: unknown) {
    const r = await fetch(adminPath(url), {
      method,
      credentials: "same-origin",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(body),
    });
    const p = await r.json().catch(() => ({ message: "管理服务返回无效响应" }));
    if (!r.ok) throw new Error(p.message || "操作失败");
    return p;
  }
  async function create(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = e.currentTarget;
    setPending("create");
    setError(null);
    const f = new FormData(form);
    try {
      await json("/api/settings/admins", "POST", {
        email: f.get("email"),
        password: f.get("password"),
        role: f.get("role"),
        reason: f.get("reason"),
      });
      form.reset();
      await load();
    } catch (x) {
      setError(x instanceof Error ? x.message : "创建失败");
    } finally {
      setPending(null);
    }
  }
  async function mutate(item: AdminAccount, body: Record<string, unknown>) {
    setPending(item.id);
    setError(null);
    try {
      await json(`/api/settings/admins/${item.id}`, "PATCH", {
        expected_token_version: item.token_version,
        reason: "管理员安全设置调整",
        ...body,
      });
      await load();
    } catch (x) {
      setError(x instanceof Error ? x.message : "变更失败");
    } finally {
      setPending(null);
    }
  }
  async function resetMFA(item: AdminAccount) {
    setPending(`mfa-${item.id}`);
    setError(null);
    try {
      await json(`/api/settings/admins/${item.id}/mfa/reset`, "POST", {
        expected_token_version: item.token_version,
        expected_mfa_version: item.mfa_version,
        reason: "管理员 MFA 重新绑定",
      });
      await load();
    } catch (x) {
      setError(x instanceof Error ? x.message : "MFA 重置失败");
    } finally {
      setPending(null);
    }
  }
  async function changePassword(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setPending("password");
    setError(null);
    const f = new FormData(e.currentTarget);
    try {
      await json("/api/settings/password", "POST", {
        current_password: f.get("current_password"),
        new_password: f.get("new_password"),
        reason: "管理员主动修改密码",
      });
      location.assign(adminPath("/login"));
    } catch (x) {
      setError(x instanceof Error ? x.message : "改密失败");
      setPending(null);
    }
  }
  async function rotateRecovery() {
    setPending("recovery");
    setError(null);
    try {
      const p = await json("/api/settings/recovery-codes/rotate", "POST", {
        reason: "管理员主动轮换恢复码",
      });
      setCodes(p.recovery_codes || []);
    } catch (x) {
      setError(x instanceof Error ? x.message : "恢复码轮换失败");
    } finally {
      setPending(null);
    }
  }
  return (
    <section className="settings-console">
      <ErrorSummary message={error} />
      <div className="settings-grid">
        <section className="settings-card settings-card--wide">
          <header>
            <div>
              <p className="kicker">ADMIN ROSTER</p>
              <h2>管理员与只读账号</h2>
            </div>
            <button
              className="icon-button"
              onClick={() => void load()}
              aria-label="刷新"
            >
              <RefreshCw />
            </button>
          </header>
          {loading ? (
            <div className="table-message">
              <LoaderCircle className="spin" />
              读取管理员
            </div>
          ) : (
            <div className="admin-roster">
              {items.map((item) => (
                <article key={item.id}>
                  <div>
                    <span className="admin-avatar">
                      <UserCog />
                    </span>
                    <div>
                      <strong>{item.email}</strong>
                      <code>{item.id}</code>
                    </div>
                  </div>
                  <div className="admin-state">
                    <span
                      className={`status-badge status-badge--${item.status === "active" ? "active" : "disabled"}`}
                    >
                      {item.status}
                    </span>
                    <span className="unit-badge">{item.role}</span>
                    <small>
                      MFA {item.mfa_status} · v{item.mfa_version}
                    </small>
                  </div>
                  <div className="button-row">
                    <button
                      className="button button--quiet"
                      disabled={pending === item.id || item.id === principalID}
                      onClick={() =>
                        void mutate(item, {
                          role: item.role === "admin" ? "viewer" : "admin",
                        })
                      }
                    >
                      {item.role === "admin" ? "降为只读账号" : "升为管理员"}
                    </button>
                    <button
                      className="button button--quiet"
                      disabled={pending === item.id || item.id === principalID}
                      onClick={() =>
                        void mutate(item, {
                          status:
                            item.status === "active" ? "suspended" : "active",
                        })
                      }
                    >
                      {item.status === "active" ? "停用" : "恢复"}
                    </button>
                    <button
                      className="button button--quiet"
                      disabled={
                        pending === `mfa-${item.id}` || item.mfa_version === 0
                      }
                      onClick={() => void resetMFA(item)}
                    >
                      重绑 MFA
                    </button>
                  </div>
                </article>
              ))}
            </div>
          )}
        </section>
        <section className="settings-card">
          <header>
            <div>
              <p className="kicker">CREATE PRINCIPAL</p>
              <h2>创建管理员账户</h2>
            </div>
            <Plus />
          </header>
          <form method="post" className="settings-form" onSubmit={create}>
            <label>
              邮箱
              <input name="email" type="email" required />
            </label>
            <label>
              临时密码
              <input name="password" type="password" minLength={12} required />
            </label>
            <label>
              角色
              <select name="role" defaultValue="admin">
                <option value="viewer">只读账号</option>
                <option value="admin">管理员</option>
              </select>
            </label>
            <p>只读账号需另行授权才能读取数据；权限配置尚未开放。</p>
            <label>
              原因
              <input
                name="reason"
                defaultValue="新增管理账号"
                minLength={2}
                required
              />
            </label>
            <button
              className="button button--primary"
              disabled={pending === "create"}
            >
              {pending === "create" ? (
                <LoaderCircle className="spin" />
              ) : (
                <Plus />
              )}
              创建并强制首次改密
            </button>
          </form>
        </section>
        <section className="settings-card">
          <header>
            <div>
              <p className="kicker">PASSWORD CONTROL</p>
              <h2>修改当前密码</h2>
            </div>
            <KeyRound />
          </header>
          <form method="post" className="settings-form" onSubmit={changePassword}>
            <label>
              当前密码
              <input name="current_password" type="password" required />
            </label>
            <label>
              新密码
              <input
                name="new_password"
                type="password"
                minLength={12}
                required
              />
            </label>
            <button
              className="button button--quiet"
              disabled={pending === "password"}
            >
              修改并使旧会话失效
            </button>
          </form>
        </section>
        <section className="settings-card">
          <header>
            <div>
              <p className="kicker">RECOVERY CONTROL</p>
              <h2>恢复码轮换</h2>
            </div>
            <ShieldAlert />
          </header>
          <p>新恢复码只显示一次。轮换后当前管理会话立即失效。</p>
          <button
            className="button button--quiet"
            disabled={pending === "recovery"}
            onClick={() => void rotateRecovery()}
          >
            生成新恢复码
          </button>
        </section>
      </div>
      {codes && (
        <div className="recovery-delivery">
          <p className="kicker">ONE-TIME DELIVERY</p>
          <h2>立即保存恢复码</h2>
          <div>
            {codes.map((code) => (
              <code key={code}>{code}</code>
            ))}
          </div>
          <button
            className="button button--primary"
            onClick={() => location.assign(adminPath("/login"))}
          >
            已安全保存，重新登录
          </button>
        </div>
      )}
    </section>
  );
}
