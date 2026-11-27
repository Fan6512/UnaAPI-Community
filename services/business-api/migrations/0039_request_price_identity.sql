-- 仅扩展既有 owner，保留旧快照；隔离验收不代表生产 DDL 授权。
ALTER TABLE model_pricing ADD COLUMN sales_policy JSON NULL;
ALTER TABLE model_pricing ADD COLUMN active_price_operation_id CHAR(32) NULL;
ALTER TABLE admin_command_receipts ADD COLUMN operation_context JSON NULL;
ALTER TABLE channel_mirror_operations ADD COLUMN execution_snapshot JSON NULL;
ALTER TABLE request_logs ADD COLUMN request_price_snapshot JSON NULL;
ALTER TABLE model_pricing ADD CONSTRAINT fk_pricing_active_operation FOREIGN KEY(active_price_operation_id) REFERENCES admin_command_receipts(id) ON DELETE RESTRICT;
