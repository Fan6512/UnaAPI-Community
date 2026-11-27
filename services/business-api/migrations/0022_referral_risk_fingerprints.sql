ALTER TABLE referral_links
  ADD COLUMN registration_ip_hash CHAR(64) NULL,
  ADD COLUMN registration_device_hash CHAR(64) NULL,
  ADD KEY idx_referral_links_registration_ip (registration_ip_hash),
  ADD KEY idx_referral_links_registration_device (registration_device_hash);

ALTER TABLE agent_withdrawal_requests
  ADD COLUMN payee_account_hash CHAR(64) NULL,
  ADD COLUMN risk_status ENUM('clear','review_required','held','rejected') NOT NULL DEFAULT 'clear',
  ADD COLUMN risk_event_id CHAR(32) NULL,
  ADD KEY idx_agent_withdrawal_risk_status (risk_status, created_at),
  ADD KEY idx_agent_withdrawal_payee_hash (payee_account_hash);

ALTER TABLE rebate_accruals
  ADD COLUMN risk_status ENUM('clear','held','rejected') NOT NULL DEFAULT 'clear',
  ADD COLUMN risk_event_id CHAR(32) NULL,
  ADD KEY idx_rebate_accruals_risk_status (risk_status, created_at);
