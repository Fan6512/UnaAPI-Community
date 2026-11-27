-- UnaAPI API Key authority and gateway lookup metadata (MySQL 8+)
-- Full API keys are never stored. Creation only persists bcrypt + versioned HMAC hashes.

CREATE TABLE IF NOT EXISTS api_keys (
  id CHAR(32) PRIMARY KEY,
  user_id CHAR(32) NOT NULL,
  name VARCHAR(100) NOT NULL,
  key_prefix VARCHAR(20) NOT NULL,
  key_suffix VARCHAR(12) NOT NULL,
  key_hash_secure VARCHAR(255) NOT NULL,
  key_hash_lookup CHAR(64) NOT NULL,
  hmac_version VARCHAR(16) NOT NULL,
  newapi_token_id VARCHAR(64) NOT NULL,
  newapi_token_name VARCHAR(100) NULL,
  status ENUM('active','revoked') NOT NULL DEFAULT 'active',
  sync_status ENUM('pending','synced','revocation_pending','sync_failed') NOT NULL DEFAULT 'pending',
  sync_error VARCHAR(255) NULL,
  last_used_at TIMESTAMP NULL,
  revoked_at TIMESTAMP NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  CONSTRAINT fk_api_keys_user FOREIGN KEY (user_id) REFERENCES users(id),
  UNIQUE KEY uk_api_keys_lookup (key_hash_lookup),
  KEY idx_api_keys_user_status (user_id, status),
  KEY idx_api_keys_sync_status (sync_status, updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
