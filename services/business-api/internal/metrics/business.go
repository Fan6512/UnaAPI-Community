package metrics

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

// BusinessSnapshot 只包含可用于值守的聚合状态，不包含用户、订单或请求标识。
type BusinessSnapshot struct {
	UnbilledRequests                   int64
	OldestUnbilledAgeSeconds           int64
	IngestHolds                        int64
	IngestDeadLetters                  int64
	PaidUncreditedOrders               int64
	OldestPaidUncreditedAgeSeconds     int64
	OutboxPending                      int64
	OldestOutboxPendingAgeSeconds      int64
	OutboxDeadLetters                  int64
	ChannelMirrorDrift                 int64
	OldestChannelMirrorDriftAgeSeconds int64
	IngestLastSuccessAgeSeconds        int64
	ReferralIncomplete                 int64
	OldestReferralIncompleteAgeSeconds int64
	PreviousDayIncompleteAfter0030     int64
	ReferralRetryBacklog               int64
	OldestReferralRetryAgeSeconds      int64
	ReferralManualReview               int64
	ReferralManualReviewTotal          int64
	WalletInvariantFailures            int64
}

// BusinessSnapshotProvider 返回最近一次后台刷新成功的只读聚合状态。
type BusinessSnapshotProvider func(context.Context) (BusinessSnapshot, error)

const businessSnapshotSQL = `WITH
eligible_referral AS (
  SELECT t.user_id AS invited_user_id,t.rebate_business_date AS business_date
  FROM transactions t
  JOIN referral_links l ON l.invited_user_id=t.user_id AND l.status='active'
    AND l.bound_at<CONVERT_TZ(DATE_ADD(t.rebate_business_date,INTERVAL 1 DAY),'+08:00','+00:00')
  WHERE t.rebate_business_date<DATE(CONVERT_TZ(UTC_TIMESTAMP(6),'+00:00','+08:00'))
  GROUP BY t.user_id,t.rebate_business_date
  UNION
  SELECT invited_user_id,business_date FROM referral_daily_settlements
  WHERE business_date<DATE(CONVERT_TZ(UTC_TIMESTAMP(6),'+00:00','+08:00'))
),
incomplete_referral AS (
  SELECT e.invited_user_id,e.business_date
  FROM eligible_referral e
  LEFT JOIN referral_daily_settlements d
    ON d.invited_user_id=e.invited_user_id AND d.business_date=e.business_date
  WHERE d.id IS NULL OR d.status IN ('pending','applying','retryable_failed')
)
SELECT
  (SELECT COUNT(*) FROM request_logs WHERE is_billed=FALSE),
  COALESCE((SELECT GREATEST(TIMESTAMPDIFF(SECOND,MIN(created_at),UTC_TIMESTAMP(6)),0) FROM request_logs WHERE is_billed=FALSE),0),
  (SELECT COUNT(*) FROM billing_ingest_hold WHERE resolved_at IS NULL AND dead_lettered_at IS NULL),
  (SELECT COUNT(*) FROM billing_ingest_hold WHERE dead_lettered_at IS NOT NULL),
  (SELECT COUNT(*) FROM payment_orders WHERE status='paid'),
  COALESCE((SELECT GREATEST(TIMESTAMPDIFF(SECOND,MIN(paid_at),UTC_TIMESTAMP(6)),0) FROM payment_orders WHERE status='paid'),0),
  (SELECT COUNT(*) FROM outbox_events WHERE status IN ('pending','processing','retry')),
  COALESCE((SELECT GREATEST(TIMESTAMPDIFF(SECOND,MIN(created_at),UTC_TIMESTAMP(6)),0) FROM outbox_events WHERE status IN ('pending','processing','retry')),0),
  (SELECT COUNT(*) FROM outbox_events WHERE status='dead_letter'),
  (SELECT COUNT(*) FROM channel_mappings WHERE status='active' AND (synced_version IS NULL OR synced_version<desired_version)),
  COALESCE((SELECT GREATEST(TIMESTAMPDIFF(SECOND,MIN(updated_at),UTC_TIMESTAMP(6)),0) FROM channel_mappings WHERE status='active' AND (synced_version IS NULL OR synced_version<desired_version)),0),
  COALESCE((SELECT GREATEST(TIMESTAMPDIFF(SECOND,last_success_at,UTC_TIMESTAMP(6)),0) FROM billing_ingest_state WHERE source='newapi' LIMIT 1),-1),
  (SELECT COUNT(*) FROM incomplete_referral),
  COALESCE((SELECT GREATEST(TIMESTAMPDIFF(SECOND,CONVERT_TZ(DATE_ADD(MIN(business_date),INTERVAL 1 DAY),'+08:00','+00:00'),UTC_TIMESTAMP(6)),0) FROM incomplete_referral),0),
  CASE WHEN TIME(CONVERT_TZ(UTC_TIMESTAMP(6),'+00:00','+08:00'))>='00:30:00'
    THEN (SELECT COUNT(*) FROM incomplete_referral WHERE business_date=DATE(CONVERT_TZ(UTC_TIMESTAMP(6),'+00:00','+08:00'))-INTERVAL 1 DAY)
    ELSE 0 END,
  (SELECT COUNT(*) FROM referral_daily_settlements WHERE status='retryable_failed'),
  COALESCE((SELECT GREATEST(TIMESTAMPDIFF(SECOND,MIN(updated_at),UTC_TIMESTAMP(6)),0) FROM referral_daily_settlements WHERE status='retryable_failed'),0),
  (SELECT COUNT(*) FROM referral_daily_settlements WHERE status='manual_review'),
  (SELECT COUNT(DISTINCT target_id) FROM referral_risk_events WHERE target_type='daily_settlement'),
  (SELECT COUNT(*) FROM wallets w WHERE w.balance<0 OR w.freeze_balance<0 OR w.promo_balance<0
      OR w.rebate_eligible_balance<0 OR w.rebate_eligible_balance>w.balance
      OR w.recharge_frozen_balance<0 OR w.promo_frozen_balance<0
      OR w.recharge_frozen_balance+w.promo_frozen_balance>w.freeze_balance
      OR w.rebate_eligible_balance<>(SELECT COALESCE(SUM(f.available_amount),0) FROM payment_order_funds f WHERE f.user_id=w.user_id)
      OR w.recharge_frozen_balance<>(SELECT COALESCE(SUM(f.reserved_amount),0) FROM payment_order_funds f WHERE f.user_id=w.user_id))
    +
    (SELECT COUNT(*) FROM payment_order_funds f WHERE f.credited_amount<0 OR f.available_amount<0 OR f.reserved_amount<0
      OR f.consumed_amount<0 OR f.withdrawn_amount<0 OR f.refunded_amount<0
      OR f.credited_amount<>f.available_amount+f.reserved_amount+f.consumed_amount+f.withdrawn_amount+f.refunded_amount)
    +
    (SELECT COUNT(*) FROM payment_orders p WHERE p.status='credited' AND (
      (p.business_type='recharge_code' AND EXISTS(SELECT 1 FROM payment_order_funds f WHERE f.order_id=p.id))
      OR (p.business_type='recharge' AND NOT EXISTS(SELECT 1 FROM payment_order_funds f WHERE f.order_id=p.id AND f.user_id=p.user_id AND f.credited_amount=p.amount/100))
      OR NOT EXISTS(SELECT 1 FROM transactions t WHERE t.transaction_no=CONCAT('payment:',p.order_no) AND t.related_order_id=p.id
        AND t.user_id=p.user_id AND t.type='recharge' AND t.amount=p.amount/100
        AND t.funding_source=IF(p.business_type='recharge_code','redemption_code','payment')
        AND CAST(JSON_UNQUOTE(JSON_EXTRACT(t.sources,'$.activity')) AS DECIMAL(12,4))=IF(p.business_type='recharge_code',t.amount,0)
        AND CAST(JSON_UNQUOTE(JSON_EXTRACT(t.sources,'$.recharge')) AS DECIMAL(12,4))=IF(p.business_type='recharge',t.amount,0))
    ))`

// NewBusinessSnapshotProvider 使用当前 schema 的固定只读查询，并限制每次后台刷新占用数据库的时间。
func NewBusinessSnapshotProvider(db *sql.DB, timeout time.Duration) BusinessSnapshotProvider {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return func(parent context.Context) (BusinessSnapshot, error) {
		if db == nil {
			return BusinessSnapshot{}, errors.New("business metrics database is unavailable")
		}
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		var snapshot BusinessSnapshot
		err := db.QueryRowContext(ctx, businessSnapshotSQL).Scan(
			&snapshot.UnbilledRequests,
			&snapshot.OldestUnbilledAgeSeconds,
			&snapshot.IngestHolds,
			&snapshot.IngestDeadLetters,
			&snapshot.PaidUncreditedOrders,
			&snapshot.OldestPaidUncreditedAgeSeconds,
			&snapshot.OutboxPending,
			&snapshot.OldestOutboxPendingAgeSeconds,
			&snapshot.OutboxDeadLetters,
			&snapshot.ChannelMirrorDrift,
			&snapshot.OldestChannelMirrorDriftAgeSeconds,
			&snapshot.IngestLastSuccessAgeSeconds,
			&snapshot.ReferralIncomplete,
			&snapshot.OldestReferralIncompleteAgeSeconds,
			&snapshot.PreviousDayIncompleteAfter0030,
			&snapshot.ReferralRetryBacklog,
			&snapshot.OldestReferralRetryAgeSeconds,
			&snapshot.ReferralManualReview,
			&snapshot.ReferralManualReviewTotal,
			&snapshot.WalletInvariantFailures,
		)
		return snapshot, err
	}
}

// BusinessSnapshotCache 让 15 秒 scrape 只读内存；固定后台刷新失败时立即使快照失效。
type BusinessSnapshotCache struct {
	source   BusinessSnapshotProvider
	maxAge   time.Duration
	now      func() time.Time
	mu       sync.RWMutex
	snapshot BusinessSnapshot
	updated  time.Time
	err      error
}

func NewBusinessSnapshotCache(source BusinessSnapshotProvider, maxAge time.Duration) *BusinessSnapshotCache {
	if maxAge <= 0 {
		maxAge = 2 * time.Minute
	}
	return &BusinessSnapshotCache{source: source, maxAge: maxAge, now: time.Now, err: errors.New("business metrics snapshot is not initialized")}
}

func (c *BusinessSnapshotCache) Refresh(ctx context.Context) {
	snapshot, err := c.source(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = err
	if err != nil {
		c.updated = time.Time{}
		return
	}
	c.snapshot = snapshot
	c.updated = c.now()
}

func (c *BusinessSnapshotCache) Snapshot(context.Context) (BusinessSnapshot, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.err != nil {
		return BusinessSnapshot{}, c.err
	}
	if c.updated.IsZero() || c.now().Sub(c.updated) > c.maxAge {
		return BusinessSnapshot{}, errors.New("business metrics snapshot is stale")
	}
	return c.snapshot, nil
}

func (c *BusinessSnapshotCache) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	c.Refresh(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.Refresh(ctx)
		}
	}
}
