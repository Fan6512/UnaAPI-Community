-- UnaAPI API Key 异步签发与一次性交付状态模型（MySQL 8+）
-- MySQL 只保存业务状态、哈希和外部 ID，不保存 raw key 或可恢复密文。

ALTER TABLE api_keys
  ADD COLUMN provision_operation_id CHAR(32) NULL AFTER name,
  ADD COLUMN delivery_status ENUM('not_ready','ready','consumed','expired') NOT NULL DEFAULT 'not_ready' AFTER status,
  ADD COLUMN delivery_expires_at TIMESTAMP NULL AFTER delivery_status,
  ADD COLUMN delivery_consumed_at TIMESTAMP NULL AFTER delivery_expires_at,
  ADD COLUMN last_error_code VARCHAR(64) NULL AFTER delivery_consumed_at,
  ADD COLUMN last_error VARCHAR(255) NULL AFTER last_error_code,
  MODIFY COLUMN key_prefix VARCHAR(20) NULL,
  MODIFY COLUMN key_suffix VARCHAR(12) NULL,
  MODIFY COLUMN key_hash_secure VARCHAR(255) NULL,
  MODIFY COLUMN key_hash_lookup CHAR(64) NULL,
  MODIFY COLUMN hmac_version VARCHAR(16) NULL,
  MODIFY COLUMN newapi_token_id VARCHAR(64) NULL,
  MODIFY COLUMN status ENUM('pending','active','revocation_pending','revoked') NOT NULL DEFAULT 'pending';

-- 历史 Key 已经完成原同步展示，不生成新的可领取 secret。
UPDATE api_keys SET provision_operation_id = id,
  delivery_status = 'consumed',
  last_error = sync_error;

ALTER TABLE api_keys
  MODIFY COLUMN provision_operation_id CHAR(32) NOT NULL,
  ADD UNIQUE KEY uk_api_keys_provision_operation (provision_operation_id),
  ADD UNIQUE KEY uk_api_keys_newapi_token (newapi_token_id),
  ADD KEY idx_api_keys_delivery_status (delivery_status, delivery_expires_at),
  DROP INDEX idx_api_keys_sync_status,
  DROP COLUMN sync_status,
  DROP COLUMN sync_error;
