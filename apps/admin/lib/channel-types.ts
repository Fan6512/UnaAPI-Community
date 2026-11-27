export type ChannelStatus = "active" | "disabled";
export type OutboxStatus =
  | ""
  | "pending"
  | "processing"
  | "retry"
  | "completed"
  | "dead_letter";

export type OutboxSummary = {
  status: OutboxStatus;
  attempts: number;
  last_event_at?: string;
  dead_lettered: boolean;
};

export type ChannelCredentialMetadata = {
  channel_id: string;
  secret_kek_version: string;
  secret_fingerprint: string;
  version: number;
  updated_by?: string;
  created_at: string;
  updated_at: string;
};

export type AdminChannel = {
  id: string;
  name: string;
  provider: string;
  adapter_type: string;
  base_url: string;
  region: string;
  settings: Record<string, unknown>;
  default_priority: number;
  default_weight: number;
  status: ChannelStatus;
  desired_version: number;
  synced_version?: number;
  created_by?: string;
  created_at: string;
  updated_at: string;
  credential?: ChannelCredentialMetadata;
  mapping_count: number;
  outbox: OutboxSummary;
};

export type AdminChannelPage = {
  items: AdminChannel[];
  page: number;
  page_size: number;
  total: number;
};

export type ChannelMapping = {
  id: string;
  channel_id: string;
  model: string;
  channel_name: string;
  mirror_channel_id?: number;
  upstream_model: string;
  priority: number;
  weight: number;
  cost_ratio: string;
  status: ChannelStatus;
  desired_version: number;
  synced_version?: number;
  verification_evidence?: Record<string, unknown>;
  model_state?: string;
  serving?: boolean;
  outbox: OutboxSummary;
  created_at: string;
  updated_at: string;
};
