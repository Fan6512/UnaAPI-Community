export const ADMIN_BASE_PATH = "/admin";

export function adminPath(path = "/") {
  const normalized = path.startsWith("/") ? path : `/${path}`;
  return normalized === "/" ? ADMIN_BASE_PATH : `${ADMIN_BASE_PATH}${normalized}`;
}

export function safeAdminReturnPath(value: string | null | undefined) {
  if (!value || value.includes("\\") || value.startsWith("//")) return adminPath("/dashboard");
  if (value === ADMIN_BASE_PATH || value.startsWith(`${ADMIN_BASE_PATH}/`)) return value;
  return adminPath("/dashboard");
}
