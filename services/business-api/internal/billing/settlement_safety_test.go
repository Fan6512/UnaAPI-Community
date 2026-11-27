package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

func TestSettlementRotatesPastPoisonedHeadsWithoutReorderingUser(t *testing.T) {
	s, logs, w := newSettlementFixture(t)
	ctx := context.Background()
	fund(t, w, "user-a", "seed", 10000)
	// 坏事实仍在原表，后续同用户零费用也不得越过它。
	for i := 0; i < 5; i++ {
		log := validLog(strings.Repeat("x", 61) + fmt.Sprint(i))
		log.ID = fmt.Sprintf("bad-%d", i)
		log.UserID = fmt.Sprintf("blocked-%d", i)
		log.CreatedAt = time.Unix(int64(i+1), 0)
		logs.logs[log.ID] = log
		later := validLog(fmt.Sprintf("later-%d", i))
		later.ID, later.UserID, later.CreatedAt = "later-"+log.ID, log.UserID, time.Unix(100, 0)
		logs.logs[later.ID] = later
	}
	good := validLog("good")
	good.ID, good.CreatedAt, good.Cost = "good", time.Unix(50, 0), 100000
	logs.logs[good.ID] = good
	for i := 0; i < 3; i++ {
		n, _, err := s.SettleUnbilled(ctx, 2)
		if i < 2 && (n != 0 || !errors.Is(err, ErrSettlementInvalidFact)) {
			t.Fatalf("poison page %d: n=%d err=%v", i, n, err)
		}
		if i == 2 && (n != 1 || !errors.Is(err, ErrSettlementInvalidFact)) {
			t.Fatalf("healthy tail starved: n=%d err=%v", n, err)
		}
	}
	if balance(t, w, "user-a") != 9000 {
		t.Fatal("healthy usage not charged exactly once")
	}
	for id, log := range logs.logs {
		if id != "good" && log.IsBilled {
			t.Fatalf("blocked user advanced: %s", id)
		}
	}
	// 回绕重新观察坏事实，不能把它们当作已处理而遗失。
	if n, _, err := s.SettleUnbilled(ctx, 2); n != 0 || !errors.Is(err, ErrSettlementInvalidFact) {
		t.Fatalf("no retry after wrap: %d %v", n, err)
	}
}

type failingConsumer struct {
	WalletConsumer
	err error
}

func (w failingConsumer) Consume(context.Context, wallet.WriteCommand) (wallet.ApplyResult, error) {
	return wallet.ApplyResult{}, w.err
}

func TestSettlementUnknownWalletAndMarkFailureDoNotAdvanceScan(t *testing.T) {
	for _, markFailure := range []bool{false, true} {
		t.Run(fmt.Sprint(markFailure), func(t *testing.T) {
			s, logs, w := newSettlementFixture(t)
			ctx := context.Background()
			fund(t, w, "user-a", "seed", 10000)
			log := validLog("retry")
			log.Cost = 100000
			if _, _, err := logs.InsertIdempotent(ctx, log); err != nil {
				t.Fatal(err)
			}
			if markFailure {
				s.logs = &failMarkBilled{RequestLogRepository: logs, fail: true}
			} else {
				// 即使错误携带 Validation，也不能把钱包层未知结果当事实错误跳过。
				s.wallet = failingConsumer{err: ErrValidation}
			}
			if _, _, err := s.SettleUnbilled(ctx, 1); err == nil || len(s.scanAfter) != 0 {
				t.Fatalf("advanced unknown result: %v", err)
			}
			s.wallet = w
			if n, _, err := s.SettleUnbilled(ctx, 1); err != nil || n != 1 {
				t.Fatalf("retry: n=%d err=%v", n, err)
			}
			if balance(t, w, "user-a") != 9000 {
				t.Fatal("retry duplicated debit")
			}
		})
	}
}

func TestSettlementInsufficientHeadBlocksSmallerLaterUsage(t *testing.T) {
	s, logs, w := newSettlementFixture(t)
	ctx := context.Background()
	fund(t, w, "user-a", "seed", 1000)
	for i, cost := range []Price{200000, 10000} {
		log := validLog(fmt.Sprint(i))
		log.ID, log.CreatedAt, log.Cost = fmt.Sprint(i), time.Unix(int64(i+1), 0), cost
		logs.logs[log.ID] = log
	}
	for i := 0; i < 3; i++ {
		if n, skip, err := s.SettleUnbilled(ctx, 1); n != 0 || skip != 1 || err != nil {
			t.Fatalf("out of order: %d %d %v", n, skip, err)
		}
	}
	if balance(t, w, "user-a") != 1000 {
		t.Fatal("later log consumed ahead of head")
	}
}

func TestSettlementActiveUserCannotStarveEarlierNextHead(t *testing.T) {
	s, logs, w := newSettlementFixture(t)
	ctx := context.Background()
	fund(t, w, "user-a", "a-seed", 10000)
	fund(t, w, "user-b", "b-seed", 10000)
	add := func(id, user string, at int64) {
		log := validLog(id)
		log.ID, log.UserID, log.CreatedAt, log.Cost = id, user, time.Unix(at, 0), 10000
		logs.logs[id] = log
	}
	add("a1", "user-a", 1)
	add("a2", "user-a", 2)
	add("b1", "user-b", 3)
	if n, _, err := s.SettleUnbilled(ctx, 2); err != nil || n != 2 {
		t.Fatalf("first pass: %d %v", n, err)
	}
	for i := 0; i < 3; i++ {
		add(fmt.Sprintf("b%d", i+2), "user-b", int64(i+4))
		if _, _, err := s.SettleUnbilled(ctx, 2); err != nil {
			t.Fatal(err)
		}
	}
	if !logs.logs["a2"].IsBilled || balance(t, w, "user-a") != 9800 {
		t.Fatal("active user starved earlier next head")
	}
}

func TestSettlementConfirmedLedgerConflictBlocksOnlyItsOwner(t *testing.T) {
	s, logs, w := newSettlementFixture(t)
	ctx := context.Background()
	// 已有的不同语义流水不得覆盖、删除或冲正，也不得伪造为本次扣款成功。
	fund(t, w, "user-a", "bill:collision", 10000)
	fund(t, w, "user-b", "good-seed", 10000)
	for i, user := range []string{"user-a", "user-a", "user-b"} {
		log := validLog([]string{"collision", "later", "good"}[i])
		log.ID = log.NewAPILogID
		log.UserID = user
		log.CreatedAt = time.Unix(int64(i+1), 0)
		log.Cost = 100000
		logs.logs[log.ID] = log
	}
	n, _, err := s.SettleUnbilled(ctx, 10)
	if n != 1 || !errors.Is(err, wallet.ErrIdempotencyConflict) || logs.logs["collision"].IsBilled || logs.logs["later"].IsBilled || !logs.logs["good"].IsBilled {
		t.Fatalf("conflict affected other user or old log: %d %v", n, err)
	}
	if balance(t, w, "user-a") != 10000 || balance(t, w, "user-b") != 9000 {
		t.Fatal("conflict mutated historical balance")
	}
}
