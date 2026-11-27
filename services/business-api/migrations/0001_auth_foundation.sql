-- UnaAPI authentication foundation (MySQL 8+)
-- Registration must create the user and outbox event in one transaction.
-- Refresh sessions intentionally live in Redis; MySQL remains the user/outbox authority.

CREATE TABLE IF NOT EXISTS users (
  id CHAR(32) PRIMARY KEY,
  email VARCHAR(254) NOT NULL,
  password_hash VARCHAR(100) NOT NULL,
  role ENUM('user','operator','admin') NOT NULL DEFAULT 'user',
  status ENUM('active','suspended','closed') NOT NULL DEFAULT 'active',
  provisioning_status ENUM('token_pending','ready','failed') NOT NULL DEFAULT 'token_pending',
  token_version BIGINT NOT NULL DEFAULT 1,
  email_verified_at TIMESTAMP NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_users_email (email),
  KEY idx_users_status_created (status, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS outbox_events (
  id CHAR(32) PRIMARY KEY,
  aggregate_type VARCHAR(50) NOT NULL,
  aggregate_id CHAR(32) NOT NULL,
  event_type VARCHAR(100) NOT NULL,
  payload JSON NOT NULL,
  status ENUM('pending','processing','retry','completed','dead_letter') NOT NULL DEFAULT 'pending',
  attempts INT UNSIGNED NOT NULL DEFAULT 0,
  available_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  locked_at TIMESTAMP NULL,
  locked_by VARCHAR(100) NULL,
  processed_at TIMESTAMP NULL,
  last_error VARCHAR(1000) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  KEY idx_outbox_dispatch (status, available_at, created_at),
  KEY idx_outbox_lock (status, locked_at),
  KEY idx_outbox_aggregate (aggregate_type, aggregate_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
