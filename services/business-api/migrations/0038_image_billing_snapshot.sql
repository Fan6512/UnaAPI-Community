-- 只增加隔离合同绑定与历史账务快照；不回填、不解除旧 Hold。
CREATE TABLE image_request_bindings (
  request_id VARCHAR(100) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  newapi_token_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  public_model VARCHAR(100) COLLATE utf8mb4_bin NOT NULL,
  upstream_model VARCHAR(100) COLLATE utf8mb4_bin NOT NULL,
  channel_id BIGINT UNSIGNED NOT NULL,
  accepted_at DATETIME(6) NOT NULL,
  binding JSON NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
ALTER TABLE request_logs ADD COLUMN image_billing_snapshot JSON NULL;
