package adminops

import (
	"context"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

type testRepo struct {
	page RequestPage
	got  RequestQuery
}

func (r *testRepo) ListAdminRequests(_ context.Context, q RequestQuery) (RequestPage, error) {
	r.got = q
	return r.page, nil
}
func (r *testRepo) GetAdminRequest(context.Context, string) (billing.RequestLog, error) {
	return billing.RequestLog{}, ErrNotFound
}
func (r *testRepo) ListAdminOperations(context.Context, OperationQuery) ([]Operation, error) {
	return nil, nil
}

func TestListRequestsBoundsWindowAndProjectsSnapshots(t *testing.T) {
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	revenue, _ := billing.ParsePrice("1.250000", billing.MaxCost)
	upstream, _ := billing.ParsePrice("0.500000", billing.MaxCost)
	repo := &testRepo{page: RequestPage{Items: []billing.RequestLog{{ID: "r1", NewAPILogID: "n1", UserID: "u", APIKeyID: "k", Model: "gpt", RequestType: billing.RequestChat, Cost: revenue, UpstreamCost: &upstream, Status: billing.RequestSuccess, CreatedAt: now}}}}
	service, _ := NewService(repo)
	service.now = func() time.Time { return now }
	page, err := service.ListRequests(context.Background(), RequestQuery{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := page.Items[0].Revenue; got != "1.250000" {
		t.Fatalf("revenue=%s", got)
	}
	if repo.got.To.Sub(repo.got.From) != 24*time.Hour {
		t.Fatalf("window=%s", repo.got.To.Sub(repo.got.From))
	}
	if _, err := service.ListRequests(context.Background(), RequestQuery{From: now.Add(-32 * 24 * time.Hour), To: now}, ""); err != ErrValidation {
		t.Fatalf("expected validation, got %v", err)
	}
}

func TestListRequestsRejectsInvalidFilters(t *testing.T) {
	repo := &testRepo{}
	service, _ := NewService(repo)
	if _, err := service.ListRequests(context.Background(), RequestQuery{Status: "unknown"}, ""); err != ErrValidation {
		t.Fatalf("status: %v", err)
	}
	if _, err := service.ListOperations(context.Background(), OperationQuery{Kind: "raw_logs"}); err != ErrValidation {
		t.Fatalf("kind: %v", err)
	}
}
