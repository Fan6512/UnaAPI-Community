import { z } from "zod";
export const adminUserID = z.string().regex(/^[a-f0-9]{32}$/);
export const userStatusMutationSchema = z.object({
  expected_token_version: z.number().int().positive(),
  status: z.enum(["active", "suspended", "closed"]),
  reason: z.string().trim().min(2).max(500),
});
export const userRoleMutationSchema = z.object({
  expected_token_version: z.number().int().positive(),
  role: z.literal("user"),
  reason: z.string().trim().min(2).max(500),
});
export const userLogoutSchema = z.object({
  expected_token_version: z.number().int().positive(),
  reason: z.string().trim().min(2).max(500),
});
export const walletAdjustSchema = z.object({
  amount: z.string().regex(/^-?(?:0|[1-9]\d{0,7})(?:\.\d{1,4})?$/),
  reason: z.string().trim().min(2).max(500),
});
