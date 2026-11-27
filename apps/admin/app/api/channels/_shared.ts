export function validAdminID(value: string) {
  const trimmed = value.trim();
  return /^[a-f0-9]{32}$/.test(trimmed) ? trimmed : null;
}
