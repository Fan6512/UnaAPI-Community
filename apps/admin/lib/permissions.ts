import type { AdminRole } from "@/lib/admin-types";

export type AdminNavKey = "dashboard" | "models" | "channels" | "logs" | "users" | "risk" | "tasks" | "audit" | "agents" | "withdrawals" | "settings";

export type AdminNavItem = {
  key: AdminNavKey;
  label: string;
  href: string;
  description: string;
  minimumRole: AdminRole;
};

export const adminNavigation: AdminNavItem[] = [
  { key: "dashboard", label: "总览", href: "/dashboard", description: "运行状态与待处理事项", minimumRole: "viewer" },
  { key: "models", label: "模型与价格", href: "/models", description: "模型目录、成本与售价修订", minimumRole: "viewer" },
  { key: "channels", label: "渠道", href: "/channels", description: "上游凭据、映射与同步状态", minimumRole: "viewer" },
  { key: "logs", label: "请求日志", href: "/logs", description: "请求、异常与费用解释", minimumRole: "viewer" },
  { key: "users", label: "用户与钱包", href: "/users", description: "账户、密钥、会话与账本", minimumRole: "viewer" },
  { key: "risk", label: "风控", href: "/risk", description: "风险事件与规则处置", minimumRole: "viewer" },
  { key: "tasks", label: "任务", href: "/tasks", description: "异步任务与失败重试", minimumRole: "viewer" },
  { key: "audit", label: "审计", href: "/audit", description: "管理写操作的不可变记录", minimumRole: "viewer" },
  { key: "agents", label: "代理管理", href: "/agents", description: "代理资料与状态查询", minimumRole: "admin" },
  { key: "withdrawals", label: "提现历史", href: "/withdrawals", description: "旧佣金提现记录查询", minimumRole: "admin" },
  { key: "settings", label: "设置", href: "/settings", description: "管理员、MFA 与系统安全", minimumRole: "admin" },
];

export function isRoleAllowed(role: AdminRole, minimum: AdminRole) {
  const rank: Record<AdminRole, number> = { viewer: 1, admin: 2 };
  return rank[role] >= rank[minimum];
}

export function navigationForRole(role: AdminRole) {
  return adminNavigation.filter((item) => isRoleAllowed(role, item.minimumRole));
}
