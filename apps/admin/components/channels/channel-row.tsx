"use client";

import {
  Cable,
  CircleAlert,
  KeyRound,
  LoaderCircle,
  PencilLine,
  Route,
  TestTube2,
} from "lucide-react";
import type { AdminRole } from "@/lib/admin-types";
import type { AdminChannel, OutboxSummary } from "@/lib/channel-types";
export function ChannelRow({
  item,
  role,
  check,
  testing,
  onTest,
  onEdit,
  onCredential,
  onMappings,
}: {
  item: AdminChannel;
  role: AdminRole;
  check?: { passed: boolean; label: string; at: string };
  testing: boolean;
  onTest: () => void;
  onEdit: () => void;
  onCredential: () => void;
  onMappings: () => void;
}) {
  const drift = item.synced_version !== item.desired_version;
  const syncFailed = item.outbox?.dead_lettered || item.outbox?.status === "dead_letter" || item.outbox?.status === "retry";

  return (
    <tr>
      <td>
        <div className="model-identity">
          <strong>{item.name}</strong>
          <code>
            {item.provider} · {item.adapter_type === "openai-compatible" ? "OpenAI 兼容" : item.adapter_type}
          </code>
          <span>{item.credential ? "已配置 API Key" : "未配置 API Key"}</span>
        </div>
      </td>
      <td>
        <div className="model-identity">
          {check ? <>
            <span className={check.passed ? "test-result" : undefined}>{check.label}</span>
            <time dateTime={check.at}>{new Date(check.at).toLocaleString("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" })}</time>
          </> : <span>尚未检查</span>}
        </div>
      </td>
      <td>
        <small>{item.mapping_count} 个模型</small>
      </td>
      <td>
        <div className="model-identity">
          <span className={`status-badge status-badge--${item.status}`}>
            {item.status === "active" ? "已启用" : "已停用"}
          </span>
          {syncFailed ? <span className="outbox-state--dead_letter">同步失败</span> : drift && <span>待同步</span>}
        </div>
      </td>
      <td>
        <div className="row-actions">
          {role === "admin" && (
            <button
              className="button button--text"
              type="button"
              onClick={onTest}
              disabled={testing}
            >
              {testing ? (
                <>
                  <LoaderCircle className="spin" />
                  检查中
                </>
              ) : (
                <>
                  <TestTube2 />
                  检查连接
                </>
              )}
            </button>
          )}
          <button
            className="button button--text"
            type="button"
            onClick={onMappings}
          >
            <Route />
            管理模型
          </button>
          <details>
            <summary>更多</summary>
            {role === "admin" && <div className="row-actions">
              <button
                className="button button--text"
                type="button"
                onClick={onEdit}
              >
                <PencilLine />
                编辑渠道
              </button>
              <button
                className="button button--text"
                type="button"
                onClick={onCredential}
              >
                <KeyRound />
                更换 API Key
              </button>
            </div>}
            <details>
              <summary>高级技术详情</summary>
              <dl className="model-readonly">
                <dt>API 地址</dt><dd>{compactURL(item.base_url)}</dd>
                <dt>区域</dt><dd>{item.region || "未设置"}</dd>
                <dt>默认优先级 / 权重</dt><dd>{item.default_priority} / {item.default_weight}</dd>
                <dt>配置版本 / 已同步版本</dt><dd>{item.desired_version} / {item.synced_version ?? "待确认"}</dd>
                {item.credential && <>
                  <dt>Key 指纹</dt><dd>{item.credential.secret_fingerprint}</dd>
                  <dt>凭据版本</dt><dd>{item.credential.version}</dd>
                </>}
              </dl>
              {item.outbox && <OutboxState value={item.outbox} converged={!drift} />}
            </details>
          </details>
        </div>
      </td>
    </tr>
  );
}

export function OutboxState({ value, converged = false }: { value: OutboxSummary; converged?: boolean }) {
  const label =
    value.status === "dead_letter"
      ? "失败"
      : value.status === "retry"
        ? "同步重试中"
        : value.status === "completed"
          ? converged ? "已同步" : "事件已完成，版本待同步"
          : value.status === "pending" || value.status === "processing" ? "待同步" : "尚未排队";
  return (
    <div className={`outbox-state outbox-state--${value.status || "idle"}`}>
      {value.dead_lettered ? <CircleAlert /> : <Cable />}
      <span>{label}</span>
      {value.attempts > 0 && <small>{value.attempts} 次</small>}
    </div>
  );
}
function compactURL(value: string) {
  try {
    const parsed = new URL(value);
    return parsed.host + parsed.pathname.replace(/\/$/, "");
  } catch {
    return value;
  }
}
