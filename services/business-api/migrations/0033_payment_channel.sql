-- No historical routing may be guessed. Abort before DDL if orders exist.
CREATE TEMPORARY TABLE payment_channel_empty_guard (
  order_count BIGINT NOT NULL CHECK (order_count = 0)
);
INSERT INTO payment_channel_empty_guard SELECT COUNT(*) FROM payment_orders;
INSERT INTO payment_channel_empty_guard SELECT COUNT(*) FROM payment_outflows;
DROP TEMPORARY TABLE payment_channel_empty_guard;

ALTER TABLE payment_orders
  ADD COLUMN payment_channel VARCHAR(64) NOT NULL AFTER payment_method,
  ADD CONSTRAINT chk_payment_channel CHECK (CHAR_LENGTH(TRIM(payment_channel)) > 0),
  DROP INDEX uk_payment_gateway_transaction,
  ADD UNIQUE KEY uk_payment_gateway_transaction (payment_channel, transaction_id);

ALTER TABLE payment_outflows
  ADD COLUMN payment_channel VARCHAR(64) NULL AFTER payment_method,
  ADD CONSTRAINT chk_outflow_payment_channel CHECK (
    (kind='refund' AND payment_channel IS NOT NULL AND CHAR_LENGTH(TRIM(payment_channel)) > 0)
    OR (kind='withdrawal' AND payment_channel IS NULL)
  );
