package main

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

type projectionFunc func(context.Context) (int, error)

func (f projectionFunc) RunOnce(ctx context.Context) (int, error) { return f(ctx) }

type readinessStub struct {
	ready                   bool
	epoch                   int64
	markError, publishError error
	calls                   *[]string
	onPublish               func()
}

func (r *readinessStub) MarkNotReady(context.Context) error {
	*r.calls = append(*r.calls, "close")
	if r.markError != nil {
		return r.markError
	}
	r.ready = false
	return nil
}

func (r *readinessStub) PublishReady(context.Context) (int64, error) {
	*r.calls = append(*r.calls, "publish")
	// 模拟发布已提交，但响应可能丢失或超过调用方期限。
	r.epoch++
	r.ready = true
	if r.onPublish != nil {
		r.onPublish()
	}
	return r.epoch, r.publishError
}

func recoveryFixture(t *testing.T, failing *string) (*projectionRecovery, *readinessStub, *[]string) {
	t.Helper()
	calls := []string{}
	ready := &readinessStub{ready: true, epoch: 7, calls: &calls}
	run := func(name string) projectionFunc {
		return func(context.Context) (int, error) {
			calls = append(calls, name)
			if ready.ready {
				t.Fatalf("%s rebuilt before ready was closed", name)
			}
			if *failing == name {
				return 0, errors.New(name + " unavailable")
			}
			return 1, nil
		}
	}
	return &projectionRecovery{wallet: run("wallet"), user: run("user"), key: run("key"), readiness: ready, ttl: time.Second}, ready, &calls
}

func TestProjectionRecoveryFailuresRetryAllBeforePublishing(t *testing.T) {
	for _, name := range []string{"wallet", "user", "key"} {
		t.Run(name, func(t *testing.T) {
			failing := name
			recovery, ready, calls := recoveryFixture(t, &failing)
			if err := recovery.rebuild(context.Background()); err == nil {
				t.Fatal("expected projection failure")
			}
			if ready.ready || ready.epoch != 7 || !recovery.recovering {
				t.Fatalf("premature ready: %#v", ready)
			}
			for _, call := range *calls {
				if call == "publish" {
					t.Fatal("published incomplete rebuild")
				}
			}
			*calls = nil
			failing = ""
			// 任一到期投影均须触发包括 API Key 在内的完整恢复。
			if err := recovery.refresh(context.Background(), recovery.user); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(*calls, []string{"close", "wallet", "user", "key", "publish"}) {
				t.Fatalf("calls=%v", *calls)
			}
			if !ready.ready || ready.epoch != 8 || recovery.recovering {
				t.Fatalf("recovery did not finish: %#v", ready)
			}
		})
	}
}

func TestProjectionRecoveryRequiresSuccessfulReadyRevocation(t *testing.T) {
	failing := ""
	recovery, ready, calls := recoveryFixture(t, &failing)
	ready.markError = errors.New("redis unavailable")
	if err := recovery.rebuild(context.Background()); err == nil {
		t.Fatal("expected revocation failure")
	}
	if !reflect.DeepEqual(*calls, []string{"close"}) || !recovery.recovering {
		t.Fatalf("performed unsafe rebuild: %v", *calls)
	}
	ready.markError = nil
	*calls = nil
	if err := recovery.refresh(context.Background(), recovery.wallet); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*calls, []string{"close", "wallet", "user", "key", "publish"}) {
		t.Fatalf("retry=%v", *calls)
	}
}

func TestProjectionRecoveryRevokesAmbiguousPublicationThenRetries(t *testing.T) {
	failing := ""
	recovery, ready, calls := recoveryFixture(t, &failing)
	ready.publishError = errors.New("publish response lost")
	if err := recovery.rebuild(context.Background()); err == nil {
		t.Fatal("expected publication failure")
	}
	if ready.ready || !recovery.recovering || !reflect.DeepEqual(*calls, []string{"close", "wallet", "user", "key", "publish", "close"}) {
		t.Fatalf("unsafe publish: %v ready=%v", *calls, ready.ready)
	}
	ready.publishError = nil
	if err := recovery.refresh(context.Background(), recovery.user); err != nil {
		t.Fatal(err)
	}
	if !ready.ready || ready.epoch != 9 || recovery.recovering {
		t.Fatalf("retry state=%#v", ready)
	}
}

func TestHealthyRefreshFailureClosesReadyUntilFullRecovery(t *testing.T) {
	failing := ""
	recovery, ready, calls := recoveryFixture(t, &failing)
	bad := projectionFunc(func(context.Context) (int, error) { return 0, errors.New("wallet unavailable") })
	if err := recovery.refresh(context.Background(), bad); err == nil {
		t.Fatal("expected refresh failure")
	}
	if ready.ready || !recovery.recovering || !reflect.DeepEqual(*calls, []string{"close"}) {
		t.Fatal("refresh did not invalidate ready")
	}
	if err := recovery.refresh(context.Background(), recovery.user); err != nil {
		t.Fatal(err)
	}
	if !ready.ready || ready.epoch != 8 {
		t.Fatal("ready not recovered")
	}
}

func TestProjectionRecoveryCancellationCannotPublish(t *testing.T) {
	failing := ""
	recovery, ready, calls := recoveryFixture(t, &failing)
	ctx, cancel := context.WithCancel(context.Background())
	recovery.key = projectionFunc(func(context.Context) (int, error) { cancel(); return 1, nil })
	if err := recovery.rebuild(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	if ready.ready || ready.epoch != 7 || !recovery.recovering {
		t.Fatalf("cancelled rebuild published: %v", *calls)
	}
}

func TestRuntimeLoopKeepsSeparateProjectionIntervals(t *testing.T) {
	for _, due := range []string{"wallet", "user"} {
		t.Run(due, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			walletInterval, userInterval := time.Hour, time.Hour
			if due == "wallet" {
				walletInterval = time.Millisecond
			} else {
				userInterval = time.Millisecond
			}
			calls := []string{}
			dispatchStarted := make(chan struct{})
			projection := func(name string) projectionFunc {
				return func(context.Context) (int, error) {
					<-dispatchStarted
					calls = append(calls, name)
					cancel()
					return 1, nil
				}
			}
			recovery := &projectionRecovery{wallet: projection("wallet"), user: projection("user")}
			var dispatchExited atomic.Bool
			dispatch := func(ctx context.Context) (int, error) {
				calls = append(calls, "dispatch")
				close(dispatchStarted)
				// 慢上游不得阻塞健康状态下的投影 TTL 刷新。
				<-ctx.Done()
				dispatchExited.Store(true)
				return 0, ctx.Err()
			}
			if err := runtimeLoop(ctx, dispatch, recovery, time.Hour, walletInterval, userInterval); !errors.Is(err, context.Canceled) {
				t.Fatalf("err=%v", err)
			}
			if !reflect.DeepEqual(calls, []string{"dispatch", due}) {
				t.Fatalf("intervals not preserved: %v", calls)
			}
			if !dispatchExited.Load() {
				t.Fatal("runtime exited before dispatch stopped")
			}
		})
	}
}

func TestProjectionRecoveryHoldsDispatchGateDuringKeyReplacement(t *testing.T) {
	failing := ""
	recovery, _, _ := recoveryFixture(t, &failing)
	key := recovery.key
	recovery.key = projectionFunc(func(ctx context.Context) (int, error) {
		if recovery.dispatchMu.TryLock() {
			recovery.dispatchMu.Unlock()
			t.Fatal("API Key replacement did not exclude dispatch")
		}
		return key.RunOnce(ctx)
	})
	if err := recovery.rebuild(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !recovery.dispatchMu.TryLock() {
		t.Fatal("dispatch gate was not released")
	}
	recovery.dispatchMu.Unlock()
}

func TestProjectionRecoveryRevokesSuccessAfterContextExpires(t *testing.T) {
	failing := ""
	recovery, ready, calls := recoveryFixture(t, &failing)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready.onPublish = cancel
	if err := recovery.rebuild(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	if ready.ready || !recovery.recovering || !reflect.DeepEqual(*calls, []string{"close", "wallet", "user", "key", "publish", "close"}) {
		t.Fatalf("late publication was not revoked: calls=%v ready=%v", *calls, ready.ready)
	}
}
