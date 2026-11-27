"use client";
import * as Dialog from "@radix-ui/react-dialog";
import { useEffect, useRef, useState } from "react";
import {
  Ban,
  KeyRound,
  LoaderCircle,
  LogOut,
  ShieldCheck,
  WalletCards,
  X,
} from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import { StepUpDialog } from "@/components/step-up-dialog";
import type { AdminRole } from "@/lib/admin-types";
import { clientIdempotencyKey } from "@/lib/client-idempotency";
import type {
  ManagedAPIKey,
  ManagedUser,
  ManagedWallet,
  SecurityEvent,
  WalletPage,
} from "@/lib/user-types";
import { adminPath } from "@/lib/paths";
type Tab = "account" | "wallet" | "keys" | "security";
export function UserDetail({
  target,
  role,
  onClose,
  onChanged,
}: {
  target: ManagedUser | null;
  role: AdminRole;
  onClose: () => void;
  onChanged: () => void;
}) {
  const [user, setUser] = useState<ManagedUser | null>(null),
    [wallet, setWallet] = useState<ManagedWallet | null>(null),
    [keys, setKeys] = useState<ManagedAPIKey[]>([]),
    [events, setEvents] = useState<SecurityEvent[]>([]),
    [transactions, setTransactions] = useState<WalletPage>({
      transactions: [],
    }),
    [tab, setTab] = useState<Tab>("account"),
    [verified, setVerified] = useState(false),
    [pending, setPending] = useState(false),
    [error, setError] = useState<string | null>(null),
    [status, setStatus] = useState(""),
    [userRole, setUserRole] = useState(""),
    [reason, setReason] = useState(""),
    [amount, setAmount] = useState("");
  const requestVersion = useRef(0);
  const activeTarget = useRef<string | null>(null);
  useEffect(() => {
    activeTarget.current = target?.id || null;
    if (!target) return;
    setTab("account");
    setVerified(false);
    setReason("");
    setAmount("");
    setError(null);
    setUser(null);
    setWallet(null);
    setKeys([]);
    setEvents([]);
    setTransactions({ transactions: [] });
    void load(target.id, "account");
    return () => { requestVersion.current++; activeTarget.current = null; };
  }, [target]);
  async function load(id: string, section: Tab = tab) {
    if (activeTarget.current !== id) return;
    const version = ++requestVersion.current;
    if (section === "wallet") { setWallet(null); setTransactions({ transactions: [] }); }
    setPending(true);
    setError(null);
    try {
      const paths = section === "wallet"
        ? [`/api/users/${id}/wallet`, `/api/users/${id}/wallet/transactions?limit=30`]
        : section === "keys" ? [`/api/users/${id}/keys`]
        : section === "security" ? [`/api/users/${id}/security-events?limit=30`] : [];
      const response = await fetch(adminPath(`/api/users/${id}`), { cache: "no-store" });
      const value = await response.json();
      if (requestVersion.current !== version) return;
      if (!response.ok) throw new Error(value.message || "账户读取失败");
      setUser(value.data);
      setStatus(value.data.status);
      setUserRole(value.data.role);
      const responses = await Promise.all(paths.map(path => fetch(adminPath(path), { cache: "no-store" })));
      const values = await Promise.all(responses.map(response => response.json()));
      if (requestVersion.current !== version) return;
      const failed = responses.findIndex(response => !response.ok);
      if (failed >= 0) throw new Error(values[failed]?.message || "详情读取失败");
      if (section === "wallet") { setWallet(values[0].data); setTransactions(values[1].data); }
      if (section === "keys") setKeys(values[0].data || []);
      if (section === "security") setEvents(values[0].data || []);
    } catch (e) {
      if (requestVersion.current !== version) return;
      setError(e instanceof SyntaxError ? "管理服务暂时不可用，请稍后重试" : e instanceof Error ? e.message : "用户详情加载失败");
    } finally {
      if (requestVersion.current === version) setPending(false);
    }
  }
  async function action(path: string, method: "POST" | "PATCH", body: unknown) {
    const targetID = activeTarget.current;
    const version = ++requestVersion.current;
    setPending(true);
    setError(null);
    try {
      const r = await fetch(adminPath(path), {
        method,
        headers: {
          "content-type": "application/json",
          "x-idempotency-key": clientIdempotencyKey(),
        },
        body: JSON.stringify(body),
      });
      const p = await r.json();
      if (activeTarget.current !== targetID || requestVersion.current !== version) return;
      if (!r.ok) throw new Error(p.message || "操作失败");
      if (target) await load(target.id);
    } catch (e) {
      if (activeTarget.current !== targetID || requestVersion.current !== version) return;
      setError(e instanceof Error ? e.message : "操作失败");
    } finally {
      if (activeTarget.current === targetID && requestVersion.current === version) setPending(false);
    }
  }
  function requireReason() {
    if (reason.trim().length < 2) {
      setError("请输入至少 2 个字的变更原因");
      return false;
    }
    return true;
  }
  const sensitive = status !== "suspended";
  return (
    <Dialog.Root
      open={target !== null}
      onOpenChange={(o) => {
        if (!o) onClose();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content className="dialog-content user-detail">
          <div className="dialog-heading">
            <div>
              <p className="kicker">IDENTITY CONTROL PLANE</p>
              <Dialog.Title>
                {user?.id === target?.id ? user?.email : target?.email || "用户详情"}
              </Dialog.Title>
              <Dialog.Description>
                用户状态、会话、API Key 与钱包账本均由 Business API 权威 owner
                管理。
              </Dialog.Description>
            </div>
            <Dialog.Close className="icon-button" aria-label="关闭用户详情">
              <X />
            </Dialog.Close>
          </div>
          <div className="user-detail-tabs">
            {(["account", "wallet", "keys", "security"] as Tab[]).map((v) => (
              <button
                key={v}
                className={tab === v ? "is-active" : ""}
                disabled={pending}
                onClick={() => { setTab(v); if (target) void load(target.id, v); }}
              >
                {
                  (
                    {
                      account: "账户",
                      wallet: "钱包",
                      keys: "API Key",
                      security: "安全事件",
                    } as Record<Tab, string>
                  )[v]
                }
              </button>
            ))}
          </div>
          <ErrorSummary message={error} />
          {pending && !user ? (
            <div className="table-message">
              <LoaderCircle className="spin" />
              读取用户
            </div>
          ) : (
            user && user.id === target?.id && (
              <>
                {tab === "account" && (
                  <div className="user-panel">
                    <div className="identity-grid">
                      <div><span>账户状态</span><strong>{user.status}</strong></div>
                      <div><span>业务角色</span><strong>{user.role}</strong></div>
                      <div>
                        <span>用户 ID</span>
                        <code>{user.id}</code>
                      </div>
                      <div>
                        <span>Token / Gateway</span>
                        <strong>
                          {user.token_version} / {user.gateway_state_version}
                        </strong>
                      </div>
                      <div>
                        <span>邮箱验证</span>
                        <strong>
                          {user.email_verified_at ? "已验证" : "未验证"}
                        </strong>
                      </div>
                      <div>
                        <span>创建时间</span>
                        <strong>
                          {new Date(user.created_at).toLocaleString("zh-CN")}
                        </strong>
                      </div>
                    </div>
                    {role === "admin" && <label className="field">
                      <span>账户状态</span>
                      <select
                        value={status}
                        onChange={(e) => setStatus(e.target.value)}
                      >
                        <option value="active">正常</option>
                        <option value="suspended">暂停</option>
                        <option value="closed">关闭</option>
                      </select>
                    </label>}
                    {role === "admin" && (
                      <label className="field">
                        <span>业务角色</span>
                        <select
                          value={userRole}
                          onChange={(e) => setUserRole(e.target.value)}
                        >
                          <option value="user">用户</option>
                          {user.role !== "user" && <option value={user.role} disabled>{user.role}（请在管理员设置管理）</option>}
                        </select>
                      </label>
                    )}
                    {role === "admin" && <label className="field field--wide">
                      <span>变更原因</span>
                      <input
                        value={reason}
                        onChange={(e) => setReason(e.target.value)}
                        maxLength={500}
                      />
                    </label>}
                    {role === "admin" && (
                      <div className="editor-security">
                        <div>
                          <ShieldCheck />
                          <span>
                            {verified
                              ? "动态口令验证已完成"
                              : "敏感操作需要近期动态口令"}
                          </span>
                        </div>
                        <StepUpDialog
                          triggerLabel={verified ? "重新验证" : "验证敏感操作"}
                          onVerified={() => setVerified(true)}
                        />
                      </div>
                    )}
                    {role === "admin" && <div className="button-row">
                      <button
                        className="button button--quiet"
                        disabled={
                          pending ||
                          status === user.status ||
                          (sensitive && !verified)
                        }
                        onClick={() => {
                          if (requireReason())
                            void action(
                              `/api/users/${user.id}/status`,
                              "PATCH",
                              {
                                expected_token_version: user.token_version,
                                status,
                                reason,
                              },
                            );
                        }}
                      >
                        <Ban />
                        保存状态
                      </button>
                      {role === "admin" && (
                        <button
                          className="button button--quiet"
                          disabled={
                            pending || userRole === user.role || !verified
                          }
                          onClick={() => {
                            if (requireReason())
                              void action(
                                `/api/users/${user.id}/role`,
                                "PATCH",
                                {
                                  expected_token_version: user.token_version,
                                  role: userRole,
                                  reason,
                                },
                              );
                          }}
                        >
                          保存角色
                        </button>
                      )}{" "}
                      {role === "admin" && (
                        <button
                          className="button button--danger"
                          disabled={pending || !verified}
                          onClick={() => {
                            if (requireReason())
                              void action(
                                `/api/users/${user.id}/logout`,
                                "POST",
                                {
                                  expected_token_version: user.token_version,
                                  reason,
                                },
                              );
                          }}
                        >
                          <LogOut />
                          强制全部登出
                        </button>
                      )}
                    </div>}
                  </div>
                )}
                {tab === "wallet" && wallet && (
                  <div className="user-panel">
                    <div className="wallet-summary">
                      <div>
                        <span>可用余额</span>
                        <strong>¥ {wallet?.balance || "0.0000"}</strong>
                      </div>
                      <div>
                        <span>冻结余额</span>
                        <strong>¥ {wallet?.freeze_balance || "0.0000"}</strong>
                      </div>
                      <div>
                        <span>账本版本</span>
                        <strong>{wallet?.version || "—"}</strong>
                      </div>
                    </div>
                    {role === "admin" && (
                      <div className="wallet-adjust">
                        <label className="field">
                          <span>调整金额（负数为扣减）</span>
                          <input
                            value={amount}
                            onChange={(e) => setAmount(e.target.value)}
                            placeholder="10.0000 或 -10.0000"
                          />
                        </label>
                        <label className="field">
                          <span>调整原因</span>
                          <input
                            value={reason}
                            onChange={(e) => setReason(e.target.value)}
                            maxLength={500}
                          />
                        </label>
                        <button
                          className="button button--primary"
                          disabled={pending || !verified}
                          onClick={() => {
                            if (requireReason())
                              void action(
                                `/api/users/${user.id}/wallet/adjust`,
                                "POST",
                                { amount, reason },
                              );
                          }}
                        >
                          <WalletCards />
                          写入账本
                        </button>
                      </div>
                    )}
                    <div className="transaction-list">
                      {transactions.transactions.map((v) => (
                        <article key={v.id}>
                          <div>
                            <strong>
                              {v.type} · {v.amount}
                            </strong>
                            <code>{v.transaction_no}</code>
                          </div>
                          <div>
                            <span>余额 {v.balance_after}</span>
                            <small>
                              {new Date(v.created_at).toLocaleString("zh-CN")}
                            </small>
                          </div>
                        </article>
                      ))}
                    </div>
                  </div>
                )}
                {tab === "keys" && (
                  <div className="key-list">
                    {keys.length === 0 ? (
                      <p>暂无 API Key</p>
                    ) : (
                      keys.map((v) => (
                        <article key={v.id}>
                          <div>
                            <KeyRound />
                            <div>
                              <strong>{v.name}</strong>
                              <code>
                                {v.key_prefix || "una"}••••{v.key_suffix || ""}
                              </code>
                              <small>
                                {v.status} · {v.delivery_status}
                              </small>
                            </div>
                          </div>
                          {role === "admin" && v.status !== "revoked" && (
                            <button
                              className="button button--danger"
                              disabled={pending}
                              onClick={() =>
                                void action(
                                  `/api/users/${user.id}/keys/${v.id}/revoke`,
                                  "POST",
                                  {},
                                )
                              }
                            >
                              禁用 Key
                            </button>
                          )}
                        </article>
                      ))
                    )}
                  </div>
                )}
                {tab === "security" && (
                  <div className="security-event-list">
                    {events.length === 0 ? (
                      <p>暂无管理安全事件</p>
                    ) : (
                      events.map((v) => (
                        <article key={v.id}>
                          <div>
                            <strong>{v.action}</strong>
                            <small>{v.reason || "无附加原因"}</small>
                          </div>
                          <div>
                            <span
                              className={`status-badge status-badge--${v.outcome}`}
                            >
                              {v.outcome}
                            </span>
                            <time>
                              {new Date(v.created_at).toLocaleString("zh-CN")}
                            </time>
                          </div>
                        </article>
                      ))
                    )}
                  </div>
                )}
              </>
            )
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
