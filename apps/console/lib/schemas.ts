import { z } from "zod";

const emailSchema = z.string().trim().email().max(254);
const captchaTokenSchema = z.string().trim().max(4096).optional().default("");
const passwordSchema = z.string().min(8).max(128)
  .refine((value) => /\p{L}/u.test(value) && /\p{N}/u.test(value), "密码必须同时包含字母和数字");

export const referralCodeSchema = z.string().trim().toLowerCase()
  .regex(/^[a-f0-9]{16,32}$/, "邀请码应为 16–32 位字母或数字");

export const registrationCodeSchema = z.object({
  email: emailSchema,
  captcha_token: captchaTokenSchema,
}).strict();

export const registerSchema = z.object({
  email: emailSchema,
  password: passwordSchema,
  verification_code: z.string().trim().regex(/^\d{6}$/).optional(),
  referral_code: referralCodeSchema.optional(),
  captcha_token: captchaTokenSchema,
}).strict();

export const loginSchema = z.object({
  email: emailSchema,
  // 登录不在 BFF 重复密码策略，避免把合法旧密码误判为格式错误。
  password: z.string().min(1).max(1024),
  captcha_token: captchaTokenSchema,
}).strict();

export const forgotPasswordSchema = z.object({
  email: emailSchema,
  captcha_token: captchaTokenSchema,
}).strict();

export const resetPasswordSchema = z.object({
  token: z.string().regex(/^pr_[a-f0-9]{64}$/),
  new_password: passwordSchema,
}).strict();

export const changePasswordSchema = z.object({
  current_password: z.string().min(1).max(1024),
  new_password: passwordSchema,
}).strict();

export const createAPIKeySchema = z.object({
  name: z.string().trim().min(1).max(100)
    .refine((value) => !/[\u0000-\u001f\u007f]/.test(value), "密钥名称包含不可见字符"),
}).strict();

const oauthReturnSchema = z.string().trim().max(512).optional().default("");

export const wechatStartQuerySchema = z.object({
  return: oauthReturnSchema,
}).strict();

export const wechatCallbackQuerySchema = z.object({
  code: z.string().trim().min(1).max(512),
  state: z.string().trim().min(1).max(512),
  return: oauthReturnSchema,
}).strict();

const publicIDSchema = z.string().min(1);
const moneySchema = z.string().regex(/^\d{1,8}\.\d{4}$/);
const signedMoneySchema = z.string().regex(/^-?\d{1,8}\.\d{4}$/);
const timestampPattern = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d{1,9})?(?:Z|[+-](\d{2}):(\d{2}))$/;
const businessDatePattern = /^(\d{4})-(\d{2})-(\d{2})$/;
const timestampSchema = z.string().refine(isTimestamp, "必须是有效的 RFC3339/RFC3339Nano 时间");
const businessDateSchema = z.string().refine((value) => {
  const match = businessDatePattern.exec(value);
  return match !== null && isCalendarDate(Number(match[1]), Number(match[2]), Number(match[3]));
}, "必须是有效的 YYYY-MM-DD 日期");
const cursorSchema = z.string().min(1).max(512).regex(/^[A-Za-z0-9_-]+$/);

export const cursorPageQuerySchema = z.object({
  limit: z.string().regex(/^\d{1,3}$/).refine((value) => Number(value) >= 1 && Number(value) <= 100).optional(),
  cursor: cursorSchema.optional(),
}).strict();

export const walletResponseSchema = z.object({
  wallet: z.object({
    id: publicIDSchema,
    balance: moneySchema,
    freeze_balance: moneySchema,
    promo_balance: moneySchema,
    version: z.number().int().nonnegative(),
    updated_at: timestampSchema,
  }).strict(),
}).strict();

const transactionSchema = z.object({
  id: publicIDSchema,
  type: z.enum(["recharge", "consume", "freeze", "unfreeze", "freeze_refund", "refund", "adjust", "promo_credit", "promo_convert", "rebate_reverse", "outflow"]),
  balance_scope: z.enum(["available", "frozen", "transfer"]),
  amount: signedMoneySchema,
  balance_after: moneySchema,
  freeze_balance_after: moneySchema,
  promo_balance_after: moneySchema,
  transaction_no: z.string(),
  related_order_id: z.string().optional(),
  related_log_id: z.string().optional(),
  created_at: timestampSchema,
}).strict();

export const walletTransactionsResponseSchema = z.object({
  transactions: z.array(transactionSchema),
  next_cursor: cursorSchema.optional(),
}).strict();

const referralRuleSchema = z.object({
  version: z.string(),
  user_rebate_rate_bps: z.number().int().min(0).max(10_000),
  agent_rebate_rate_bps: z.number().int().min(0).max(10_000),
  withdraw_min_amount: moneySchema,
  default_payout_method: z.enum(["alipay_manual", "wechat_manual", "bank_manual"]),
  manual_review_threshold: moneySchema,
  effective_from: timestampSchema,
}).strict();

export const referralOverviewResponseSchema = z.object({
  profile: z.object({
    referral_code: z.string(),
    role: z.enum(["user", "agent"]),
    agent_status: z.enum(["none", "active", "paused", "revoked"]),
  }).strict(),
  invite_count: z.number().int().nonnegative(),
  commission_account: z.object({
    pending_amount: moneySchema,
    available_amount: moneySchema,
    frozen_amount: moneySchema,
    paid_amount: moneySchema,
  }).strict(),
  current_rule: referralRuleSchema.optional(),
}).strict();

const dailySettlementSchema = z.object({
  id: publicIDSchema,
  business_date: businessDateSchema,
  basis_amount: moneySchema,
  rate_bps: z.number().int().min(0).max(10_000),
  target_amount: moneySchema,
  applied_amount: moneySchema,
  status: z.enum(["pending", "applying", "settled", "retryable_failed", "manual_review"]),
  updated_at: timestampSchema,
}).strict();

export const dailySettlementsResponseSchema = z.object({
  settlements: z.array(dailySettlementSchema),
  next_cursor: cursorSchema.optional(),
}).strict();

const rechargeRecordSchema = z.object({
  // 旧 API 只返回普通充值，支持先发布 Console 再切换 API。
  source: z.enum(["recharge", "recharge_code"]).default("recharge"),
  credited_at: timestampSchema,
  amount: moneySchema,
}).strict();

export const rechargeRecordsResponseSchema = z.object({
  records: z.array(rechargeRecordSchema),
  next_cursor: cursorSchema.optional(),
}).strict();

export type WalletResponse = z.infer<typeof walletResponseSchema>;
export type WalletTransactionsResponse = z.infer<typeof walletTransactionsResponseSchema>;
export type ReferralOverviewResponse = z.infer<typeof referralOverviewResponseSchema>;
export type DailySettlementsResponse = z.infer<typeof dailySettlementsResponseSchema>;
export type RechargeRecordsResponse = z.infer<typeof rechargeRecordsResponseSchema>;

function isTimestamp(value: string) {
  const match = timestampPattern.exec(value);
  if (!match) return false;
  const [, year, month, day, hour, minute, second, offsetHour, offsetMinute] = match;
  return isCalendarDate(Number(year), Number(month), Number(day))
    && Number(hour) <= 23
    && Number(minute) <= 59
    && Number(second) <= 59
    && (offsetHour === undefined || (Number(offsetHour) <= 23 && Number(offsetMinute) <= 59));
}

function isCalendarDate(year: number, month: number, day: number) {
  if (month < 1 || month > 12 || day < 1) return false;
  const leap = year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0);
  const days = [31, leap ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];
  return day <= days[month - 1];
}


export const walletUsageResponseSchema = z.object({
  usage: z.array(z.object({
    id: z.string().regex(/^[a-f0-9]{16}$/),
    request_id_display: z.string().min(1).max(80),
    model: z.string().min(1).max(100),
    created_at: timestampSchema,
    prompt_tokens: z.number().int().nonnegative().nullable(),
    completion_tokens: z.number().int().nonnegative().nullable(),
    cached_prompt_tokens: z.number().int().nonnegative().nullable(),
    cost: z.string().regex(/^\d{1,8}\.\d{6}$/),
    is_billed: z.boolean(),
    charged_amount: moneySchema.nullable(),
    status: z.enum(["success", "failed", "timeout"]),
  }).strict()),
  next_cursor: cursorSchema.optional(),
}).strict();
export type WalletUsageResponse = z.infer<typeof walletUsageResponseSchema>;

export const modelStatusResponseSchema = z.object({data:z.array(z.object({
  model:z.string().min(1).max(100),
  configuration_status:z.enum(["ready","paused","unavailable"]),
  reason:z.enum(["CONFIGURED","PAUSED","PRICING_MISSING","NO_SYNCED_CHANNEL"]),
  runtime_status:z.literal("unverified"),
}).strict())}).strict();
