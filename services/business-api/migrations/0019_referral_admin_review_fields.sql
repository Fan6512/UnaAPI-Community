-- Batch 7B：保存大额提现人工二次确认留痕。
ALTER TABLE agent_withdrawal_requests
  ADD COLUMN second_confirmation_required TINYINT(1) NOT NULL DEFAULT 0 AFTER payment_proof_summary,
  ADD COLUMN second_confirmation_by CHAR(32) NULL AFTER second_confirmation_required,
  ADD COLUMN second_confirmation_at DATETIME(6) NULL AFTER second_confirmation_by,
  ADD KEY idx_agent_withdrawal_second_confirmation (second_confirmation_required, second_confirmation_at);
