"use client";
import { useCallback, useEffect, useState } from "react";
import {
  ChevronLeft,
  ChevronRight,
  LoaderCircle,
  RefreshCw,
  Search,
  UserRound,
} from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import { UserDetail } from "@/components/users/user-detail";
import type { AdminRole } from "@/lib/admin-types";
import type { ManagedUser, ManagedUserPage } from "@/lib/user-types";
import { adminPath } from "@/lib/paths";
const empty: ManagedUserPage = { items: [], page: 1, page_size: 20, total: 0 };
export function UsersClient({ role }: { role: AdminRole }) {
  const [data, setData] = useState(empty),
    [page, setPage] = useState(1),
    [search, setSearch] = useState(""),
    [status, setStatus] = useState(""),
    [userRole, setUserRole] = useState(""),
    [selected, setSelected] = useState<ManagedUser | null>(null),
    [loading, setLoading] = useState(true),
    [error, setError] = useState<string | null>(null);
  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    const q = new URLSearchParams({ page: String(page), page_size: "20" });
    if (search.trim()) q.set("search", search.trim());
    if (status) q.set("status", status);
    if (userRole) q.set("role", userRole);
    try {
      const r = await fetch(`${adminPath("/api/users")}?${q}`, {
        cache: "no-store",
      });
      const p = await r.json();
      if (!r.ok || !p.data) throw new Error(p.message || "用户列表加载失败");
      setData(p.data);
    } catch (e) {
      setError(e instanceof Error ? e.message : "用户列表加载失败");
    } finally {
      setLoading(false);
    }
  }, [page, search, status, userRole]);
  useEffect(() => {
    void load();
  }, [load]);
  const pages = Math.max(1, Math.ceil(data.total / data.page_size));
  return (
    <section className="users-console">
      <div className="model-toolbar user-toolbar">
        <label className="search-control">
          <Search />
          <input
            aria-label="搜索用户"
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              setPage(1);
            }}
            placeholder="邮箱或用户 ID"
          />
        </label>
        <select
          aria-label="用户状态"
          value={status}
          onChange={(e) => {
            setStatus(e.target.value);
            setPage(1);
          }}
        >
          <option value="">全部状态</option>
          <option value="active">正常</option>
          <option value="suspended">暂停</option>
          <option value="closed">关闭</option>
        </select>
        <select
          aria-label="用户角色"
          value={userRole}
          onChange={(e) => {
            setUserRole(e.target.value);
            setPage(1);
          }}
        >
          <option value="">全部角色</option>
          <option value="user">用户</option>
          <option value="operator">旧运营账号</option>
          <option value="admin">管理员</option>
        </select>
        <button className="button button--quiet" onClick={() => void load()}>
          <RefreshCw className={loading ? "spin" : ""} />
          刷新
        </button>
      </div>
      <ErrorSummary message={error} />
      {loading ? (
        <div className="table-message">
          <LoaderCircle className="spin" />
          读取用户
        </div>
      ) : (
        <div className="data-table-wrap">
          <table className="data-table user-table">
            <thead>
              <tr>
                <th>用户</th>
                <th>角色 / 状态</th>
                <th>认证</th>
                <th>版本</th>
                <th>创建时间</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {data.items.map((v) => (
                <tr key={v.id}>
                  <td>
                    <strong>{v.email}</strong>
                    <code>{v.id}</code>
                  </td>
                  <td>
                    <span className={`status-badge status-badge--${v.status}`}>
                      {v.status}
                    </span>
                    <small>{v.role}</small>
                  </td>
                  <td>
                    <strong>
                      {v.email_verified_at ? "邮箱已验证" : "邮箱未验证"}
                    </strong>
                    <small>{v.provisioning_status}</small>
                  </td>
                  <td>
                    <code>
                      T{v.token_version} · G{v.gateway_state_version}
                    </code>
                  </td>
                  <td>{new Date(v.created_at).toLocaleString("zh-CN")}</td>
                  <td>
                    <button
                      className="icon-button"
                      aria-label={`管理 ${v.email}`}
                      onClick={() => setSelected(v)}
                    >
                      <UserRound />
                      <ChevronRight />
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <div className="pagination">
        <button
          className="icon-button"
          disabled={page <= 1}
          onClick={() => setPage((v) => v - 1)}
        >
          <ChevronLeft />
        </button>
        <span>
          {page} / {pages} · {data.total} 位用户
        </span>
        <button
          className="icon-button"
          disabled={page >= pages}
          onClick={() => setPage((v) => v + 1)}
        >
          <ChevronRight />
        </button>
      </div>
      <UserDetail
        target={selected}
        role={role}
        onClose={() => setSelected(null)}
        onChanged={() => {
          setSelected(null);
          void load();
        }}
      />
    </section>
  );
}
