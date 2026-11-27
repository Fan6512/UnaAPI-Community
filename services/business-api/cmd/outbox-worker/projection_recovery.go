package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
)

type projectionReconciler interface {
	RunOnce(context.Context) (int, error)
}

type projectionReadiness interface {
	MarkNotReady(context.Context) error
	PublishReady(context.Context) (int64, error)
}

// 单一循环负责恢复，全量重建不得覆盖并发派发已完成的 Key 撤销。
type projectionRecovery struct {
	wallet, user, key projectionReconciler
	readiness         projectionReadiness
	ttl               time.Duration
	recovering        bool
	dispatchMu        sync.Mutex
}

func (r *projectionRecovery) rebuild(ctx context.Context) error {
	r.recovering = true
	r.dispatchMu.Lock()
	defer r.dispatchMu.Unlock()
	// 发布 ready 前，最早写入的快照仍须处于 Redis 实际 TTL 内。
	ctx, cancel := context.WithTimeout(ctx, r.ttl)
	defer cancel()
	if err := r.readiness.MarkNotReady(ctx); err != nil {
		return err
	}
	for _, projection := range []struct {
		name string
		run  projectionReconciler
	}{{"钱包", r.wallet}, {"用户网关状态", r.user}, {"API Key 网关", r.key}} {
		count, err := projection.run.RunOnce(ctx)
		if err != nil {
			return fmt.Errorf("%s 投影协调失败: %w", projection.name, err)
		}
		log.Printf("%s 缓存已协调: %d 条快照", projection.name, count)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	epoch, err := r.readiness.PublishReady(ctx)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		// 发布响应丢失或已超时仍可能提交，使用独立限时上下文再次撤销 ready。
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cleanupCancel()
		return errors.Join(err, r.readiness.MarkNotReady(cleanupCtx))
	}
	r.recovering = false
	log.Printf("网关缓存已就绪: epoch=%d", epoch)
	return nil
}

func (r *projectionRecovery) refresh(ctx context.Context, projection projectionReconciler) error {
	if r.recovering {
		return r.rebuild(ctx)
	}
	if _, err := projection.RunOnce(ctx); err != nil {
		r.recovering = true
		return errors.Join(err, r.readiness.MarkNotReady(ctx))
	}
	return nil
}

func runtimeLoop(ctx context.Context, dispatch func(context.Context) (int, error), projections *projectionRecovery, pollInterval, walletInterval, userInterval time.Duration) error {
	if pollInterval <= 0 || walletInterval <= 0 || userInterval <= 0 {
		return errors.New("Worker 运行间隔必须为正数")
	}
	ctx, cancel := context.WithCancel(ctx)
	dispatchDone := make(chan struct{})
	go func() {
		defer close(dispatchDone)
		poll := time.NewTicker(pollInterval)
		defer poll.Stop()
		for {
			if ctx.Err() != nil {
				return
			}
			projections.dispatchMu.Lock()
			count, err := dispatch(ctx)
			projections.dispatchMu.Unlock()
			if err != nil {
				log.Printf("outbox 派发失败: %v", err)
			} else if count > 0 {
				log.Printf("outbox 已派发: %d 个事件", count)
			}
			select {
			case <-ctx.Done():
				return
			case <-poll.C:
			}
		}
	}()
	defer func() { cancel(); <-dispatchDone }()
	wallet := time.NewTicker(walletInterval)
	defer wallet.Stop()
	user := time.NewTicker(userInterval)
	defer user.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wallet.C:
			if err := projections.refresh(ctx, projections.wallet); err != nil {
				log.Printf("钱包投影刷新失败: %v", err)
			}
		case <-user.C:
			if err := projections.refresh(ctx, projections.user); err != nil {
				log.Printf("用户状态投影刷新失败: %v", err)
			}
		}
	}
}
