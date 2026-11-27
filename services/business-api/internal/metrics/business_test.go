package metrics

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestBusinessSnapshotProviderReturnsOnlyAggregates(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	columns := []string{
		"unbilled", "unbilled_age", "holds", "hold_dead_letters", "paid_uncredited", "paid_age",
		"outbox_pending", "outbox_age", "outbox_dead_letters", "mirror_drift", "mirror_age", "ingest_age",
		"referral_incomplete", "referral_age", "previous_incomplete", "retry_backlog", "retry_age", "manual_review", "manual_review_total", "wallet_invariants",
	}
	mock.ExpectQuery(regexp.QuoteMeta(businessSnapshotSQL)).WillReturnRows(
		sqlmock.NewRows(columns).AddRow(3, 601, 2, 1, 4, 302, 5, 122, 1, 2, 61, 45, 6, 1801, 2, 3, 301, 4, 9, 1),
	)

	snapshot, err := NewBusinessSnapshotProvider(db, time.Second)(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.UnbilledRequests != 3 || snapshot.OldestUnbilledAgeSeconds != 601 || snapshot.PaidUncreditedOrders != 4 {
		t.Fatalf("unexpected queue snapshot: %+v", snapshot)
	}
	if snapshot.IngestDeadLetters != 1 || snapshot.OutboxDeadLetters != 1 || snapshot.ChannelMirrorDrift != 2 {
		t.Fatalf("unexpected failure snapshot: %+v", snapshot)
	}
	if snapshot.ReferralIncomplete != 6 || snapshot.PreviousDayIncompleteAfter0030 != 2 || snapshot.ReferralManualReview != 4 || snapshot.ReferralManualReviewTotal != 9 || snapshot.WalletInvariantFailures != 1 {
		t.Fatalf("unexpected referral/wallet snapshot: %+v", snapshot)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBusinessSnapshotProviderFailsClosedWithoutDatabase(t *testing.T) {
	if _, err := NewBusinessSnapshotProvider(nil, time.Second)(context.Background()); err == nil {
		t.Fatal("nil database must not produce a successful business snapshot")
	}
}

func TestBusinessSnapshotCacheRefreshAndFailureAreFailClosed(t *testing.T) {
	now := time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC)
	want := BusinessSnapshot{ReferralIncomplete: 2}
	fail := false
	calls := 0
	cache := NewBusinessSnapshotCache(func(context.Context) (BusinessSnapshot, error) {
		calls++
		if fail {
			return BusinessSnapshot{}, context.DeadlineExceeded
		}
		return want, nil
	}, 2*time.Minute)
	cache.now = func() time.Time { return now }
	if _, err := cache.Snapshot(context.Background()); err == nil {
		t.Fatal("uninitialized cache must fail closed")
	}
	cache.Refresh(context.Background())
	got, err := cache.Snapshot(context.Background())
	if err != nil || got != want || calls != 1 {
		t.Fatalf("fresh cache: got=%+v err=%v calls=%d", got, err, calls)
	}
	now = now.Add(2*time.Minute + time.Nanosecond)
	if _, err := cache.Snapshot(context.Background()); err == nil {
		t.Fatal("stale cache must fail closed")
	}
	fail = true
	cache.Refresh(context.Background())
	if _, err := cache.Snapshot(context.Background()); err == nil {
		t.Fatal("failed refresh must invalidate the previous snapshot")
	}
}
