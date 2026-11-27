-- Make dual-balance mutations fully auditable and replay-safe.
-- balance_scope distinguishes available debits, frozen settlement, and transfers
-- between available/frozen balances. Both post-state balances are snapshotted.
ALTER TABLE transactions
  ADD COLUMN balance_scope ENUM('available','frozen','transfer') NOT NULL DEFAULT 'available' AFTER type,
  ADD COLUMN freeze_balance_after DECIMAL(12,4) NOT NULL DEFAULT 0.0000 AFTER balance_after;
