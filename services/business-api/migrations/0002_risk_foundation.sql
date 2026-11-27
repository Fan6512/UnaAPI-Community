-- UnaAPI risk-control foundation (MySQL 8+)
-- Rules are append-only by (rule_key, version). Administrative updates create a new
-- version and an audit_logs row in the same transaction; active reads select the
-- latest effective version rather than overwriting history.

CREATE TABLE IF NOT EXISTS risk_rules (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  rule_key VARCHAR(100) NOT NULL,
  version INT UNSIGNED NOT NULL,
  supersedes_rule_id BIGINT UNSIGNED NULL,
  name VARCHAR(100) NOT NULL,
  scope ENUM('register','login','api','payment','video','content') NOT NULL,
  condition_json JSON NOT NULL,
  action ENUM('allow','captcha','throttle','require_review','block','suspend') NOT NULL,
  priority INT NOT NULL DEFAULT 0,
  status ENUM('active','disabled') NOT NULL DEFAULT 'active',
  effective_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  created_by CHAR(32) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_risk_rules_key_version (rule_key, version),
  KEY idx_risk_rules_active (scope, status, effective_at, priority),
  KEY idx_risk_rules_supersedes (supersedes_rule_id),
  CONSTRAINT fk_risk_rules_supersedes FOREIGN KEY (supersedes_rule_id) REFERENCES risk_rules(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS risk_events (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  user_id CHAR(32) NULL,
  api_key_id CHAR(32) NULL,
  request_id VARCHAR(64) NULL,
  event_type VARCHAR(64) NOT NULL,
  risk_level ENUM('low','medium','high','critical') NOT NULL,
  rule_id BIGINT UNSIGNED NULL,
  detail JSON NOT NULL,
  action_taken VARCHAR(64) NOT NULL,
  ip VARCHAR(45) NULL,
  user_agent_hash CHAR(64) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  KEY idx_risk_events_user_created (user_id, created_at),
  KEY idx_risk_events_type_created (event_type, created_at),
  KEY idx_risk_events_request (request_id),
  KEY idx_risk_events_rule (rule_id),
  CONSTRAINT fk_risk_events_user FOREIGN KEY (user_id) REFERENCES users(id),
  CONSTRAINT fk_risk_events_rule FOREIGN KEY (rule_id) REFERENCES risk_rules(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS audit_logs (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  actor_user_id CHAR(32) NULL,
  action VARCHAR(100) NOT NULL,
  resource_type VARCHAR(64) NOT NULL,
  resource_id VARCHAR(100) NOT NULL,
  before_json JSON NOT NULL,
  after_json JSON NOT NULL,
  request_id VARCHAR(64) NULL,
  ip VARCHAR(45) NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  KEY idx_audit_actor_created (actor_user_id, created_at),
  KEY idx_audit_resource (resource_type, resource_id, created_at),
  KEY idx_audit_request (request_id),
  CONSTRAINT fk_audit_actor FOREIGN KEY (actor_user_id) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

INSERT IGNORE INTO risk_rules
(rule_key,version,name,scope,condition_json,action,priority,status,effective_at)
VALUES
('register_ip_captcha_1h',1,'同一 IP 已有账号时要求验证码','register',JSON_OBJECT('dimension','ip','stage','pre','window_seconds',3600,'trigger_count',1),'captcha',100,'active','1970-01-01 00:00:01'),
('register_ip_block_1h',1,'同一 IP 1 小时已有 3 个账号时阻止注册','register',JSON_OBJECT('dimension','ip','stage','pre','window_seconds',3600,'trigger_count',3),'block',300,'active','1970-01-01 00:00:01'),
('register_ip_block_24h',1,'同一 IP 24 小时已有 5 个账号时阻止注册','register',JSON_OBJECT('dimension','ip','stage','pre','window_seconds',86400,'trigger_count',5),'block',310,'active','1970-01-01 00:00:01'),
('register_device_captcha_24h',1,'同一设备已有账号时要求验证码','register',JSON_OBJECT('dimension','device','stage','pre','window_seconds',86400,'trigger_count',1),'captcha',110,'active','1970-01-01 00:00:01'),
('register_device_review_24h',1,'同一设备 24 小时已有 3 个账号时转人工审核','register',JSON_OBJECT('dimension','device','stage','pre','window_seconds',86400,'trigger_count',3),'require_review',250,'active','1970-01-01 00:00:01'),
('login_failure_captcha_15m',1,'15 分钟登录失败 5 次时要求验证码','login',JSON_OBJECT('dimension','login_subject','stage','post_failure','window_seconds',900,'trigger_count',5),'captcha',100,'active','1970-01-01 00:00:01'),
('login_failure_freeze_30m',1,'30 分钟登录失败 10 次时冻结 30 分钟','login',JSON_OBJECT('dimension','login_subject','stage','post_failure','window_seconds',1800,'trigger_count',10,'freeze_seconds',1800),'block',300,'active','1970-01-01 00:00:01');
