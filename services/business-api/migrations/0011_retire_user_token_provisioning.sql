-- 退役用户级 NewAPI Token provisioning；上游凭据现在由每把 API Key 的 Worker 流程独立创建。
UPDATE users
SET provisioning_status = 'ready',
    gateway_state_version = gateway_state_version + 1
WHERE provisioning_status IN ('token_pending', 'failed');

-- 删除从未被消费者处理的遗留事件；已完成的历史记录继续保留用于审计。
DELETE FROM outbox_events
WHERE aggregate_type = 'user'
  AND event_type = 'newapi.token.provision_requested'
  AND status IN ('pending', 'processing', 'retry');
