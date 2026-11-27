export type AdminRole = "viewer" | "admin";
export type AdminAssurance = "mfa" | "step_up";
export type AdminChallengeStage = "password_change" | "mfa_enrollment" | "mfa_verification";

export type AdminPrincipal = {
  user_id: string;
  email: string;
  role: AdminRole;
  assurance: AdminAssurance;
  authenticated_at: string;
};

export type AdminChallenge = {
  challenge_token: string;
  stage: AdminChallengeStage;
  expires_in: number;
};

export type AdminTokenPair = {
  access_token: string;
  refresh_token: string;
  expires_in: number;
  token_type: string;
  principal: AdminPrincipal;
};

const roles = new Set<AdminRole>(["viewer", "admin"]);
const assurances = new Set<AdminAssurance>(["mfa", "step_up"]);
const stages = new Set<AdminChallengeStage>(["password_change", "mfa_enrollment", "mfa_verification"]);

export function readChallenge(value: unknown): AdminChallenge | null {
  if (!value || typeof value !== "object") return null;
  const candidate = value as Partial<AdminChallenge>;
  if (typeof candidate.challenge_token !== "string" || !stages.has(candidate.stage as AdminChallengeStage)) return null;
  return {
    challenge_token: candidate.challenge_token,
    stage: candidate.stage as AdminChallengeStage,
    expires_in: typeof candidate.expires_in === "number" && candidate.expires_in > 0 ? candidate.expires_in : 300,
  };
}

export function readPrincipal(value: unknown): AdminPrincipal | null {
  if (!value || typeof value !== "object") return null;
  const candidate = value as Partial<AdminPrincipal>;
  if (
    typeof candidate.user_id !== "string" ||
    typeof candidate.email !== "string" ||
    !roles.has(candidate.role as AdminRole) ||
    !assurances.has(candidate.assurance as AdminAssurance) ||
    typeof candidate.authenticated_at !== "string"
  ) return null;
  return candidate as AdminPrincipal;
}

export function readTokenPair(value: unknown): AdminTokenPair | null {
  if (!value || typeof value !== "object") return null;
  const candidate = value as Partial<AdminTokenPair>;
  const principal = readPrincipal(candidate.principal);
  if (
    typeof candidate.access_token !== "string" ||
    typeof candidate.refresh_token !== "string" ||
    typeof candidate.expires_in !== "number" ||
    candidate.expires_in <= 0 ||
    !principal
  ) return null;
  return {
    access_token: candidate.access_token,
    refresh_token: candidate.refresh_token,
    expires_in: candidate.expires_in,
    token_type: typeof candidate.token_type === "string" ? candidate.token_type : "Bearer",
    principal,
  };
}

export function readTokenEnvelope(value: unknown): { tokens: AdminTokenPair; recoveryCodes: string[] } | null {
  if (!value || typeof value !== "object") return null;
  const candidate = value as { tokens?: unknown; recovery_codes?: unknown };
  const tokens = readTokenPair(candidate.tokens);
  if (!tokens || !Array.isArray(candidate.recovery_codes) || !candidate.recovery_codes.every((code) => typeof code === "string")) return null;
  return { tokens, recoveryCodes: candidate.recovery_codes as string[] };
}
