-- UnaAPI 管理员认证安全状态（MySQL 8+）
-- 仅增加首次改密状态；管理员 challenge 与 refresh session 继续存放在独立 Redis 命名空间。

ALTER TABLE users
  ADD COLUMN must_change_password BOOLEAN NOT NULL DEFAULT FALSE AFTER token_version,
  ADD COLUMN password_changed_at TIMESTAMP NULL AFTER must_change_password,
  ADD KEY idx_users_admin_security (role, status, must_change_password, created_at);
