-- UnaAPI 支付订单：支付宝与微信均通过 GoPay 接入，金额单位固定为分。
CREATE TABLE IF NOT EXISTS payment_orders (
  id CHAR(32) PRIMARY KEY,
  user_id CHAR(32) NOT NULL,
  order_no VARCHAR(64) NOT NULL,
  payment_method ENUM('alipay','wechat') NOT NULL,
  amount BIGINT UNSIGNED NOT NULL,
  status ENUM('pending','failed','paid','credited','cancelled','expired') NOT NULL DEFAULT 'pending',
  payment_url VARCHAR(2048) NULL,
  transaction_id VARCHAR(128) NULL,
  paid_at DATETIME(6) NULL,
  credited_at DATETIME(6) NULL,
  expire_at DATETIME(6) NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  callback_data MEDIUMTEXT NULL,
  failure_message VARCHAR(500) NULL,
  UNIQUE KEY uk_payment_orders_no (order_no),
  UNIQUE KEY uk_payment_gateway_transaction (payment_method, transaction_id),
  KEY idx_payment_orders_user_created (user_id, created_at, id),
  KEY idx_payment_orders_status_expire (status, expire_at),
  CONSTRAINT fk_payment_orders_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT chk_payment_orders_amount CHECK (amount BETWEEN 100 AND 9999999999)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
