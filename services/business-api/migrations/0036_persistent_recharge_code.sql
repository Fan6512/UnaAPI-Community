CREATE TABLE recharge_codes (
  id CHAR(32) NOT NULL PRIMARY KEY,
  user_id CHAR(32) NOT NULL,
  code CHAR(12) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  status ENUM('active','disabled') NOT NULL DEFAULT 'active',
  active_user_id CHAR(32) GENERATED ALWAYS AS (CASE WHEN status='active' THEN user_id ELSE NULL END) STORED,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  disabled_at DATETIME(6) NULL,
  UNIQUE KEY uk_recharge_codes_code(code),
  UNIQUE KEY uk_recharge_codes_active_user(active_user_id),
  KEY idx_recharge_codes_user(user_id,created_at),
  CONSTRAINT fk_recharge_codes_user FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_recharge_codes_status CHECK ((status='active' AND disabled_at IS NULL) OR (status='disabled' AND disabled_at IS NOT NULL))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

ALTER TABLE payment_orders
  ADD COLUMN business_type ENUM('recharge','recharge_code') NOT NULL DEFAULT 'recharge',
  ADD COLUMN recharge_code_id CHAR(32) NULL,
  ADD COLUMN public_token_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NULL,
  ADD KEY idx_payment_orders_code(recharge_code_id,status,created_at),
  ADD CONSTRAINT fk_payment_orders_code FOREIGN KEY(recharge_code_id) REFERENCES recharge_codes(id) ON DELETE RESTRICT,
  ADD CONSTRAINT chk_payment_orders_business CHECK (
    (business_type='recharge' AND recharge_code_id IS NULL AND public_token_hash IS NULL) OR
    (business_type='recharge_code' AND recharge_code_id IS NOT NULL AND public_token_hash IS NOT NULL));
