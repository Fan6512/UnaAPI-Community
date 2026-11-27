import { z } from "zod";

export const codeInputSchema = z.string().min(1).max(64);
const methodSchema = z.enum(["alipay", "wechat", "scan"]);
export const publicRechargeInputs = {
  resolve: z.object({ code: codeInputSchema }).strict(),
  orders: z.object({ code: codeInputSchema, amount: z.number().int().min(100).max(9_999_999_999), payment_method: methodSchema.optional() }).strict(),
  status: z.object({ order_no: z.string().regex(/^M\d{19}$/), status_token: z.string().regex(/^[a-f0-9]{64}$/) }).strict(),
};
export const publicOrderSchema = z.object({
  order_no: z.string().regex(/^M\d{19}$/), amount: z.number().int().min(100).max(9_999_999_999),
  status: z.enum(["pending", "paid", "credited", "failed", "cancelled", "expired"]),
  payment_url: z.string().min(1).max(8192), payment_method: z.enum(["", "alipay", "wechat"]),
});
export const publicRechargeOutputs = {
  resolve: z.object({ recipient: z.string().max(16), methods: z.array(methodSchema), min_amount: z.number().int(), max_amount: z.number().int() }),
  orders: z.object({ order: publicOrderSchema, status_token: z.string().regex(/^[a-f0-9]{64}$/) }),
  status: z.object({ order: publicOrderSchema }),
};
export const ownerCodeSchema = z.object({ code: z.object({ code: z.string().regex(/^[0-9A-HJKMNP-TV-Z]{12}$/), status: z.literal("active"), created_at: z.string() }).nullable() });
export const codeRecordsSchema = z.object({ records: z.array(z.object({ amount: z.number().int().positive(), credited_at: z.string(), reference: z.string().max(4), status: z.literal("credited") })) });
export type OwnerCode = z.infer<typeof ownerCodeSchema>["code"];
