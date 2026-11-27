-- 聚合扫码订单在成功回调前没有实际支付方式；历史订单保持原值。
ALTER TABLE payment_orders
  MODIFY COLUMN payment_method ENUM('alipay','wechat') NULL,
  ADD CONSTRAINT chk_payment_actual_method CHECK (
    payment_method IS NOT NULL
    OR (payment_channel='youqian_main' AND status IN ('pending','failed','cancelled','expired'))
  );
