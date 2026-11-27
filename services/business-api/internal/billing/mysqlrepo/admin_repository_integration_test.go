package mysqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	_ "github.com/go-sql-driver/mysql"
)

func TestAdminPricingRepositoryMySQLConcurrency(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(8)
	if err := db.PingContext(context.Background()); err != nil {
		t.Fatal(err)
	}

	actorID, _ := billing.NewID()
	modelID, _ := billing.NewID()
	model := "integration-admin-" + modelID[:12]
	email := fmt.Sprintf("admin-pricing-%s@una.test", actorID[:12])
	if _, err := db.Exec(`INSERT INTO users(id,email,password_hash,role,status,provisioning_status) VALUES(?,?,?,'admin','active','ready')`, actorID, email, "integration-only"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM admin_command_receipts WHERE actor_user_id=?`, actorID)
		_, _ = db.Exec(`DELETE FROM audit_logs WHERE actor_user_id=? AND resource_id=?`, actorID, model)
		_, _ = db.Exec(`DELETE FROM model_pricing_revisions WHERE model=?`, model)
		_, _ = db.Exec(`DELETE FROM model_pricing WHERE model=?`, model)
		_, _ = db.Exec(`DELETE FROM users WHERE id=?`, actorID)
		_ = db.Close()
	})

	repo := New(db)
	service, err := billing.NewAdminPricingService(repo)
	if err != nil {
		t.Fatal(err)
	}
	actor := billing.PricingActor{UserID: actorID, Role: "admin", Assurance: "step_up", RequestID: "integration", IP: "127.0.0.1"}
	inputPrice, outputPrice := "1.000000", "2.000000"
	costInput, costOutput := "0.400000", "0.800000"
	input := billing.AdminPricingInput{Model: model, DisplayName: "Integration Model", Provider: "una", Type: billing.TypeText, Unit: billing.PerToken, InputPrice: &inputPrice, OutputPrice: &outputPrice, CacheHitRatio: "1.0000", CostInputPrice: &costInput, CostOutputPrice: &costOutput, Status: billing.PricingActive}

	created, err := service.Create(context.Background(), actor, input, "建立集成测试价格", "idem-integration-create-0001")
	if err != nil {
		t.Fatal(err)
	}
	replay, err := service.Create(context.Background(), actor, input, "建立集成测试价格", "idem-integration-create-0001")
	if err != nil || replay.ID != created.ID || replay.Revision != 1 {
		t.Fatalf("unexpected replay: %+v %v", replay, err)
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	var wait sync.WaitGroup
	for index := 0; index < 2; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			<-start
			changed := input
			changed.DisplayName = fmt.Sprintf("Integration Model %d", index)
			_, updateErr := service.Update(context.Background(), actor, model, 1, changed, "并发集成修订", fmt.Sprintf("idem-integration-update-%04d", index))
			results <- updateErr
		}(index)
	}
	close(start)
	wait.Wait()
	close(results)
	var succeeded, conflicted int
	for result := range results {
		switch {
		case result == nil:
			succeeded++
		case errors.Is(result, billing.ErrPricingRevisionConflict):
			conflicted++
		default:
			t.Fatalf("unexpected update result: %v", result)
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("success=%d conflict=%d", succeeded, conflicted)
	}

	current, err := repo.GetAdminPricing(context.Background(), model)
	if err != nil || current.Revision != 2 {
		t.Fatalf("unexpected current: %+v %v", current, err)
	}
	revisions, err := repo.PricingRevisions(context.Background(), model, 10)
	if err != nil || len(revisions) != 2 || revisions[0].Revision != 2 || revisions[1].Revision != 1 {
		t.Fatalf("unexpected history: %+v %v", revisions, err)
	}
	var auditCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE actor_user_id=? AND resource_id=? AND outcome='succeeded'`, actorID, model).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 2 {
		t.Fatalf("audit count=%d", auditCount)
	}
	var currentRevision uint64
	if err := db.QueryRow(`SELECT revision FROM model_pricing WHERE model=?`, model).Scan(&currentRevision); err != nil {
		t.Fatal(err)
	}
	if currentRevision != revisions[0].Revision {
		t.Fatalf("current revision=%d history=%d", currentRevision, revisions[0].Revision)
	}

	// 清理前等待并发连接归还，避免测试进程退出时仍持有事务。
	deadline := time.Now().Add(2 * time.Second)
	for db.Stats().InUse > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
}
