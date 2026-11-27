-- UnaAPI registration email-domain risk rules.
INSERT IGNORE INTO risk_rules
(rule_key,version,name,scope,condition_json,action,priority,status,effective_at)
VALUES
('register_domain_ip_captcha_1h',1,'同邮箱域名和 IP 1 小时已有 5 个账号时要求验证码','register',JSON_OBJECT('dimension','domain_ip','stage','pre','window_seconds',3600,'trigger_count',5),'captcha',120,'active','1970-01-01 00:00:01'),
('register_domain_device_captcha_1h',1,'同邮箱域名和设备 1 小时已有 5 个账号时要求验证码','register',JSON_OBJECT('dimension','domain_device','stage','pre','window_seconds',3600,'trigger_count',5),'captcha',130,'active','1970-01-01 00:00:01');
