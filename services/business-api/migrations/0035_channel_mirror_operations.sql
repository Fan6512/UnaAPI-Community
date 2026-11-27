-- 仅结构扩展；历史渠道保持隔离，不从旧 ID/版本猜测远端事实。
CREATE TABLE channel_mirror_state (
 channel_id CHAR(32) PRIMARY KEY,
 classification ENUM('ready','legacy_blocked') NOT NULL,
 remote_channel_id BIGINT UNSIGNED NULL,
 inflight_operation_id CHAR(32) NULL,
 bootstrap_operation_id CHAR(32) NULL,
 CONSTRAINT fk_cm_state_channel FOREIGN KEY(channel_id) REFERENCES upstream_channels(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
INSERT INTO channel_mirror_state(channel_id,classification) SELECT id,'legacy_blocked' FROM upstream_channels;
CREATE TABLE channel_mirror_operations (
 id CHAR(32) PRIMARY KEY,
 channel_id CHAR(32) NOT NULL,
 mapping_id CHAR(32) NOT NULL,
 mapping_version BIGINT UNSIGNED NOT NULL,
 channel_version BIGINT UNSIGNED NOT NULL,
 request_fingerprint CHAR(64) NOT NULL,
 request_envelope JSON NOT NULL,
 status ENUM('pending','applied') NOT NULL DEFAULT 'pending',
 remote_channel_id BIGINT UNSIGNED NULL,
 created_at TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
 confirmed_at TIMESTAMP(6) NULL,
 UNIQUE KEY uk_cm_mapping_version(mapping_id,mapping_version),
 CONSTRAINT fk_cm_op_state FOREIGN KEY(channel_id) REFERENCES channel_mirror_state(channel_id) ON DELETE RESTRICT,
 CONSTRAINT fk_cm_op_mapping FOREIGN KEY(mapping_id) REFERENCES channel_mappings(id) ON DELETE RESTRICT,
 CONSTRAINT chk_cm_op_version CHECK(mapping_version>0 AND channel_version>0),
 CONSTRAINT chk_cm_op_result CHECK((status='pending' AND remote_channel_id IS NULL AND confirmed_at IS NULL) OR (status='applied' AND remote_channel_id>0 AND confirmed_at IS NOT NULL))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
ALTER TABLE channel_mirror_state
 ADD UNIQUE KEY uk_cm_inflight(inflight_operation_id),
 ADD CONSTRAINT fk_cm_inflight FOREIGN KEY(inflight_operation_id) REFERENCES channel_mirror_operations(id) ON DELETE RESTRICT,
 ADD CONSTRAINT fk_cm_bootstrap FOREIGN KEY(bootstrap_operation_id) REFERENCES channel_mirror_operations(id) ON DELETE RESTRICT;
ALTER TABLE channel_mappings
 ADD COLUMN confirmed_mirror_operation_id CHAR(32) NULL,
 ADD CONSTRAINT fk_cm_mapping_confirmation FOREIGN KEY(confirmed_mirror_operation_id) REFERENCES channel_mirror_operations(id) ON DELETE RESTRICT;
