import { z } from "zod";

export const agentUserID = z
  .string()
  .trim()
  .min(1)
  .max(64)
  .regex(/^[A-Za-z0-9_-]+$/);

export const agentStatusMutationSchema = z.object({
  agent_status: z.enum(["active", "suspended"]),
  reason: z.string().trim().min(1).max(240),
});

export const withdrawalID = z
  .string()
  .trim()
  .min(1)
  .max(64)
  .regex(/^[A-Za-z0-9_-]+$/);

export const withdrawalActionSchema = z.object({
  action: z.enum(["approve", "reject", "mark_paid"]),
  reason: z.string().trim().min(1).max(240),
  payment_summary: z.string().trim().max(240).optional(),
});
