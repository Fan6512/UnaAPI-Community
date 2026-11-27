CREATE TABLE IF NOT EXISTS external_identities (
  id CHAR(32) PRIMARY KEY,
  provider VARCHAR(32) NOT NULL,
  subject VARCHAR(191) NOT NULL,
  user_id CHAR(32) NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE KEY uk_external_identity_provider_subject (provider, subject),
  UNIQUE KEY uk_external_identity_user_provider (user_id, provider),
  CONSTRAINT fk_external_identity_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
