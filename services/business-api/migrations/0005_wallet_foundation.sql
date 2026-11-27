-- UnaAPI authoritative RMB wallet foundation (MySQL 8+)
-- Amounts are yuan DECIMAL(12,4); Redis is cache/gate only, never authority.
CREATE TABLE IF NOT EXISTS wallets (
  id CHAR(32) PRIMARY KEY,
  user_id CHAR(32) NOT NULL,
  balance DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  freeze_balance DECIMAL(12,4) NOT NULL DEFAULT 0.0000,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_wallets_user (user_id),
  CONSTRAINT fk_wallets_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_wallets_freeze_nonnegative CHECK (freeze_balance >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

INSERT INTO wallets (id,user_id,balance,freeze_balance,version,updated_at)
SELECT LOWER(REPLACE(UUID(),'-','')),u.id,0.0000,0.0000,1,u.created_at FROM users u
LEFT JOIN wallets w ON w.user_id=u.id WHERE w.user_id IS NULL;

CREATE TABLE IF NOT EXISTS transactions (
  id CHAR(32) PRIMARY KEY,
  user_id CHAR(32) NOT NULL,
  wallet_id CHAR(32) NOT NULL,
  transaction_no VARCHAR(64) NOT NULL,
  type ENUM('recharge','consume','freeze','unfreeze','freeze_refund','refund','adjust') NOT NULL,
  amount DECIMAL(12,4) NOT NULL,
  balance_after DECIMAL(12,4) NOT NULL,
  related_order_id CHAR(32) NULL,
  related_log_id CHAR(32) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE KEY uk_transactions_no (transaction_no),
  KEY idx_transactions_user_created (user_id,created_at,id),
  KEY idx_transactions_wallet_created (wallet_id,created_at,id),
  CONSTRAINT fk_transactions_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_transactions_wallet FOREIGN KEY (wallet_id) REFERENCES wallets(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
