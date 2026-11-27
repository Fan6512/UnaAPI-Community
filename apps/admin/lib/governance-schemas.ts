import { z } from "zod";
export const hexID = z.string().regex(/^[a-f0-9]{32}$/);
export const riskEventID = z.coerce.number().int().positive();
export const riskActionSchema = z.object({
  expected_version: z.number().int().positive(),
  action: z.enum(["accept", "assign", "resolve", "dismiss"]),
  assignee_id: hexID.optional(),
  reason: z.string().trim().min(2).max(500),
  resolution: z.record(z.string(), z.unknown()).optional(),
});
export const taskRetrySchema = z.object({
  reason: z.string().trim().min(2).max(500),
});
export const adminCreateSchema = z.object({
  email: z.email().max(254),
  password: z
    .string()
    .min(12)
    .max(128)
    .regex(/[A-Za-z]/)
    .regex(/[0-9]/),
  role: z.enum(["viewer", "admin"]),
  reason: z.string().trim().min(2).max(500),
});
export const adminMutateSchema = z
  .object({
    expected_token_version: z.number().int().positive(),
    role: z.enum(["viewer", "admin"]).optional(),
    status: z.enum(["active", "suspended"]).optional(),
    reason: z.string().trim().min(2).max(500),
  })
  .refine((v) => Boolean(v.role || v.status), { message: "至少提供一项变更" });
export const passwordChangeSchema = z.object({
  current_password: z.string().min(1).max(128),
  new_password: z
    .string()
    .min(12)
    .max(128)
    .regex(/[A-Za-z]/)
    .regex(/[0-9]/),
  reason: z.string().trim().min(2).max(500),
});
export const reasonSchema = z.object({
  reason: z.string().trim().min(2).max(500),
});
export const mfaResetSchema = z.object({
  expected_token_version: z.number().int().positive(),
  expected_mfa_version: z.number().int().positive(),
  reason: z.string().trim().min(2).max(500),
});
