package mysqlrepo

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
)

type Source struct{ db *sql.DB }

func New(db *sql.DB) *Source { return &Source{db: db} }

func (s *Source) WithWalletSnapshot(ctx context.Context, userID string, apply func(context.Context, walletcache.Snapshot) error) error {
	if s.db == nil || userID == "" || len(userID) > 32 || apply == nil {
		return fmt.Errorf("wallet snapshot database, user and callback are required")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin wallet snapshot: %w", err)
	}
	defer tx.Rollback()
	var item walletcache.Snapshot
	// Wallet mutations take FOR UPDATE; retain this shared lock through Redis CAS.
	err = tx.QueryRowContext(ctx, `SELECT id,user_id,CAST(balance+promo_balance AS CHAR),CAST(freeze_balance AS CHAR),version FROM wallets WHERE user_id=? FOR SHARE`, userID).Scan(&item.WalletID, &item.UserID, &item.Balance, &item.FreezeBalance, &item.Version)
	if err != nil {
		return fmt.Errorf("lock wallet snapshot: %w", err)
	}
	if err = apply(ctx, item); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit wallet snapshot: %w", err)
	}
	return nil
}

func (s *Source) ListWalletSnapshots(ctx context.Context, afterID string, limit int) ([]walletcache.Snapshot, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("wallet snapshot limit must be positive")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,user_id,CAST(balance+promo_balance AS CHAR),CAST(freeze_balance AS CHAR),version FROM wallets WHERE id>? ORDER BY id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("query wallet snapshots: %w", err)
	}
	defer rows.Close()
	result := make([]walletcache.Snapshot, 0)
	for rows.Next() {
		var item walletcache.Snapshot
		if err := rows.Scan(&item.WalletID, &item.UserID, &item.Balance, &item.FreezeBalance, &item.Version); err != nil {
			return nil, fmt.Errorf("scan wallet snapshot: %w", err)
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate wallet snapshots: %w", err)
	}
	return result, nil
}
