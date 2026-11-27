-- v2.1 Phase 2：模型准入兼容组检查记录。
-- 生产模型仍默认可见；此表只保存受控 canary、证据和熔断状态，不替代 model_pricing。
CREATE TABLE IF NOT EXISTS model_compatibility_checks (
  id CHAR(32) PRIMARY KEY,
  model VARCHAR(100) NOT NULL,
  channel_id VARCHAR(64) NOT NULL,
  adapter_protocol VARCHAR(64) NOT NULL,
  request_type ENUM('chat','image','video','embedding','audio_speech','audio_transcription','rerank','moderation','other') NOT NULL,
  billing_unit ENUM('per_token','per_image','per_second','per_request') NOT NULL,
  log_schema_version VARCHAR(64) NOT NULL,
  state ENUM('candidate','canary','enabled','failed') NOT NULL DEFAULT 'candidate',
  evidence_ref VARCHAR(500) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  last_checked_at TIMESTAMP NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_model_compatibility_key (model,channel_id,adapter_protocol,request_type,billing_unit,log_schema_version),
  KEY idx_model_compatibility_state (state,updated_at),
  CONSTRAINT chk_model_compatibility_evidence CHECK (CHAR_LENGTH(TRIM(evidence_ref)) > 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
