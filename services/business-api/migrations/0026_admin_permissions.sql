-- 管理权限 v2.1：仅追加迁移。迁移窗口保留 operator，回填后统一收敛为 viewer。
ALTER TABLE users MODIFY COLUMN role ENUM('user','operator','viewer','admin') NOT NULL DEFAULT 'user';
UPDATE users SET role='viewer' WHERE role='operator';
ALTER TABLE users MODIFY COLUMN role ENUM('user','viewer','admin') NOT NULL DEFAULT 'user';
ALTER TABLE audit_logs MODIFY COLUMN actor_role ENUM('operator','viewer','admin','system') NULL;

CREATE TABLE IF NOT EXISTS admin_permissions (
  admin_id CHAR(32) NOT NULL,
  permission VARCHAR(64) NOT NULL,
  granted_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  granted_by CHAR(32) NOT NULL,
  PRIMARY KEY (admin_id, permission),
  KEY idx_admin_permissions_permission (permission),
  CONSTRAINT fk_admin_permissions_admin FOREIGN KEY (admin_id) REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT fk_admin_permissions_granted_by FOREIGN KEY (granted_by) REFERENCES users(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
