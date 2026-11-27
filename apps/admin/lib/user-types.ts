export type ManagedUser = {
  id: string;
  email: string;
  role: "user" | "operator" | "viewer" | "admin";
  status: "active" | "suspended" | "closed";
  provisioning_status: string;
  token_version: number;
  gateway_state_version: number;
  created_at: string;
  email_verified_at?: string;
};
export type ManagedUserPage = {
  items: ManagedUser[];
  page: number;
  page_size: number;
  total: number;
};
export type ManagedAPIKey = {
  id: string;
  name: string;
  key_prefix?: string;
  key_suffix?: string;
  status: string;
  delivery_status: string;
  last_error_code?: string;
  last_used_at?: string;
  revoked_at?: string;
  created_at: string;
  updated_at: string;
};
export type ManagedWallet = {
  id: string;
  balance: string;
  freeze_balance: string;
  version: number;
  updated_at: string;
};
export type WalletTransaction = {
  id: string;
  type: string;
  balance_scope: string;
  amount: string;
  balance_after: string;
  freeze_balance_after: string;
  transaction_no: string;
  created_at: string;
};
export type WalletPage = {
  transactions: WalletTransaction[];
  next_cursor?: string;
};
export type SecurityEvent = {
  id: number;
  action: string;
  outcome: string;
  reason?: string;
  actor_user_id?: string;
  created_at: string;
};
