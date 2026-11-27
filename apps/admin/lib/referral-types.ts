export type AgentStatus = "none" | "active" | "paused" | "revoked";
export type AgentRecord = { user_id: string; referral_code: string; role: "user" | "agent"; agent_status: AgentStatus; created_at: string; updated_at: string };
export type WithdrawalStatus = "pending_review" | "approved" | "rejected" | "paid";
export type WithdrawalRecord = { id: string; user_id: string; amount: string; payout_method: string; payee_account_masked: string; status: WithdrawalStatus; created_at: string };
