-- 邀请返利风控复用统一风险规则中心，仅扩展作用域枚举。
ALTER TABLE risk_rules MODIFY scope ENUM('register','login','api','payment','video','content','referral','withdrawal') NOT NULL;
