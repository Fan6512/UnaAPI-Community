-- 邀请返利首版风控规则种子；规则中心仍保持追加版本，不覆盖历史版本。
INSERT IGNORE INTO risk_rules (rule_key, version, name, scope, condition_json, action, priority, status, effective_at)
VALUES
('referral_same_payee_account',1,'同收款账号','withdrawal',JSON_OBJECT('dimension','payee_account_hash','stage','pre','window_seconds',86400,'trigger_count',2),'require_review',300,'active','1970-01-01 00:00:01'),
('referral_same_registration_ip',1,'同 IP 异常邀请','referral',JSON_OBJECT('dimension','registration_ip_hash','stage','post','window_seconds',86400,'trigger_count',3),'require_review',280,'active','1970-01-01 00:00:01'),
('referral_same_registration_device',1,'同设备异常邀请','referral',JSON_OBJECT('dimension','registration_device_hash','stage','post','window_seconds',86400,'trigger_count',3),'require_review',280,'active','1970-01-01 00:00:01'),
('referral_withdrawal_frequency',1,'高频提现','withdrawal',JSON_OBJECT('dimension','user_id','stage','pre','window_seconds',86400,'trigger_count',5),'require_review',260,'active','1970-01-01 00:00:01'),
('referral_split_withdrawal',1,'拆分提现','withdrawal',JSON_OBJECT('dimension','user_id','stage','pre','window_seconds',86400,'trigger_count',3),'require_review',260,'active','1970-01-01 00:00:01'),
('referral_rapid_refund_or_no_consumption',1,'充值后快速退款或无真实消费','referral',JSON_OBJECT('dimension','accrual_id','stage','post','window_seconds',86400,'trigger_count',1),'require_review',320,'active','1970-01-01 00:00:01');
