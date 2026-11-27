const cookieName = "una_device_id";
const storageKey = "una.device-id";
const maxAge = 400 * 24 * 60 * 60;
const validDeviceID = /^[a-f0-9]{32,64}$/;

export function getOrCreateDeviceID(): string {
  if (typeof window === "undefined") return "";
  const cookieValue = readCookie();
  const storageValue = safeStorageGet();
  let value = valid(cookieValue) ? cookieValue : valid(storageValue) ? storageValue : createDeviceID();

  // The cookie is authoritative when both stores contain different valid values.
  if (valid(cookieValue) && valid(storageValue) && cookieValue !== storageValue) value = cookieValue;
  safeStorageSet(value);
  document.cookie = `${cookieName}=${value}; Path=/; Max-Age=${maxAge}; SameSite=Lax${location.protocol === "https:" ? "; Secure" : ""}`;
  return value;
}

export function deviceRequestHeaders(): Record<string, string> {
  const value = getOrCreateDeviceID();
  return value ? { "x-una-device-id": value } : {};
}

function createDeviceID(): string {
  const bytes = new Uint8Array(32);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (value) => value.toString(16).padStart(2, "0")).join("");
}

function readCookie(): string {
  const prefix = `${cookieName}=`;
  const entry = document.cookie.split(";").map((part) => part.trim()).find((part) => part.startsWith(prefix));
  if (!entry) return "";
  try {
    return decodeURIComponent(entry.slice(prefix.length));
  } catch {
    return "";
  }
}

function safeStorageGet(): string {
  try { return localStorage.getItem(storageKey) ?? ""; } catch { return ""; }
}
function safeStorageSet(value: string) {
  try { localStorage.setItem(storageKey, value); } catch { /* cookie remains the fallback */ }
}
function valid(value: string): boolean { return validDeviceID.test(value); }
