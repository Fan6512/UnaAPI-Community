package mysqlrepo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

func TestAdminWalletAdjustmentMySQLAtomicity(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(8)
	if err = db.PingContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	adminID := "ad" + randomTestHex(30)
	userID := "us" + randomTestHex(30)
	walletID := "wa" + randomTestHex(30)
	if _, err = db.Exec(`INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'admin','active','ready'),(?,?,?,'user','active','ready')`, adminID, fmt.Sprintf("%s@una.test", adminID), "integration-only", userID, fmt.Sprintf("%s@una.test", userID), "integration-only"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO wallets(id,user_id,balance,freeze_balance,version) VALUES(?,?,10.0000,0.0000,1)`, walletID, userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM outbox_events WHERE aggregate_id=?`, walletID)
		_, _ = db.Exec(`DELETE FROM audit_logs WHERE actor_user_id=?`, adminID)
		_, _ = db.Exec(`DELETE FROM transactions WHERE user_id=?`, userID)
		_, _ = db.Exec(`DELETE FROM wallets WHERE user_id=?`, userID)
		_, _ = db.Exec(`DELETE FROM users WHERE id IN (?,?)`, adminID, userID)
		_ = db.Close()
	})
	service, _ := wallet.NewService(New(db))
	admin := &wallet.AdminMutationContext{ActorUserID: adminID, ActorRole: "admin", Reason: "集成测试调整", RequestID: "integration", IP: "127.0.0.1", PreventNegative: true}
	first, err := service.Apply(context.Background(), wallet.WriteCommand{UserID: userID, TransactionNo: "admin-adjust:" + randomTestHex(48), Type: wallet.TransactionAdjust, Amount: wallet.Amount(10000), Admin: admin})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := service.Apply(context.Background(), wallet.WriteCommand{UserID: userID, TransactionNo: first.Transaction.TransactionNo, Type: wallet.TransactionAdjust, Amount: wallet.Amount(10000), Admin: admin})
	if err != nil || !replay.Idempotent {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := service.Apply(context.Background(), wallet.WriteCommand{UserID: userID, TransactionNo: "admin-adjust:" + randomTestHex(48), Type: wallet.TransactionAdjust, Amount: wallet.Amount(-70000), Admin: admin})
			results <- e
		}()
	}
	wg.Wait()
	close(results)
	success, insufficient := 0, 0
	for e := range results {
		if e == nil {
			success++
		} else if errors.Is(e, wallet.ErrInsufficientBalance) {
			insufficient++
		} else {
			t.Fatalf("unexpected concurrent error: %v", e)
		}
	}
	if success != 1 || insufficient != 1 {
		t.Fatalf("success=%d insufficient=%d", success, insufficient)
	}
	current, err := service.Get(context.Background(), userID)
	if err != nil || current.Balance.String() != "4.0000" {
		t.Fatalf("wallet=%+v err=%v", current, err)
	}
	var transactions, audits, outbox int
	if err = db.QueryRow(`SELECT COUNT(*) FROM transactions WHERE user_id=?`, userID).Scan(&transactions); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE actor_user_id=? AND resource_type='wallet'`, adminID).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=?`, walletID).Scan(&outbox); err != nil {
		t.Fatal(err)
	}
	if transactions != 2 || audits != 2 || outbox != 2 {
		t.Fatalf("transactions=%d audits=%d outbox=%d", transactions, audits, outbox)
	}
}
func randomTestHex(n int) string {
	b := make([]byte, (n+1)/2)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)[:n]
}
