// 使用整数比较百万 Token 成本，避免浮点近似把不同采购口径合并。
export function exactCostRatio(baseInput: string | null, baseOutput: string | null, input: string, output: string): string {
  const micros = (value: string | null) => {
    if (value === null || !/^\d{1,4}(?:\.\d{1,6})?$/.test(value)) throw new Error("需要明确的输入与输出成本");
    const [whole, fraction = ""] = value.split(".");
    return BigInt(whole) * BigInt(1000000) + BigInt(fraction.padEnd(6, "0"));
  };
  const pairs = [[micros(baseInput), micros(input)], [micros(baseOutput), micros(output)]];
  let ratio: bigint | undefined;
  for (const [base, actual] of pairs) {
    if (base === BigInt(0)) {
      if (actual !== BigInt(0)) throw new Error("采购成本无法使用同一精确倍率表达，请使用独立公开模型身份");
      continue;
    }
    if (actual * BigInt(10000) % base !== BigInt(0)) throw new Error("采购成本无法使用同一精确倍率表达，请使用独立公开模型身份");
    const value = actual * BigInt(10000) / base;
    if (value <= BigInt(0) || value > BigInt(999999) || (ratio !== undefined && value !== ratio)) throw new Error("采购成本无法使用同一精确倍率表达，请使用独立公开模型身份");
    ratio = value;
  }
  const value = ratio ?? BigInt(10000);
  return `${value / BigInt(10000)}.${String(value % BigInt(10000)).padStart(4, "0")}`;
}
