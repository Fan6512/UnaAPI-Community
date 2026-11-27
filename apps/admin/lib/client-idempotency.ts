export function clientIdempotencyKey(): string {
  const cryptoAPI = globalThis.crypto;
  if (cryptoAPI?.getRandomValues) {
    const bytes = new Uint8Array(16);
    cryptoAPI.getRandomValues(bytes);
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, (value) => value.toString(16).padStart(2, "0")).join("");
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
  }

  // 幂等键只要求请求唯一性；该 fallback 不参与密码、Token、签名或密钥生成。
  return `fallback-${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}-${Math.random().toString(36).slice(2)}`;
}
