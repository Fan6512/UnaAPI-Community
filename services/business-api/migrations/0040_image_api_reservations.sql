CREATE TABLE image_api_reservations (
  request_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL PRIMARY KEY,
  user_id CHAR(32) NOT NULL,
  api_key_id CHAR(32) NOT NULL,
  token_id VARCHAR(64) NOT NULL,
  fork_request_id VARCHAR(100) CHARACTER SET ascii COLLATE ascii_bin NULL,
  frozen_pricing JSON NULL,
  body_digest CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  model VARCHAR(100) NOT NULL DEFAULT 'sensenova-u1.5-lite',
  price_version VARCHAR(64) NOT NULL DEFAULT 'fixture:image-api-v1',
  sale_amount DECIMAL(12,4) NOT NULL DEFAULT 0.5000,
  procurement_amount DECIMAL(12,4) NOT NULL DEFAULT 0.1000,
  state ENUM('reserved','hold','charged','released') NOT NULL DEFAULT 'reserved',
  freeze_id CHAR(32) NULL,
  sources JSON NULL,
  provider_request_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NULL,
  result_json JSON NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  KEY idx_image_reservation_user(user_id,state),
  UNIQUE KEY uk_image_reservation_fork(fork_request_id),
  FOREIGN KEY(user_id) REFERENCES users(id),
  FOREIGN KEY(api_key_id) REFERENCES api_keys(id),
  FOREIGN KEY(freeze_id) REFERENCES transactions(id),
  CHECK(sale_amount=0.5000 AND procurement_amount=0.1000)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE image_api_key_owners (
  api_key_id CHAR(32) NOT NULL PRIMARY KEY,
  FOREIGN KEY(api_key_id) REFERENCES api_keys(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
