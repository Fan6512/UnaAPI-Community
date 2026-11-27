package useradmin

import (
	"context"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type serviceRepo struct {
	user     User
	mutation Mutation
}

func (r *serviceRepo) ListUsers(context.Context, Query) (Page, error) {
	return Page{Items: []User{r.user}, Page: 1, PageSize: 20, Total: 1}, nil
}
func (r *serviceRepo) GetUser(context.Context, string) (User, error) { return r.user, nil }
func (r *serviceRepo) ApplyUserMutation(_ context.Context, m Mutation) (User, error) {
	r.mutation = m
	r.user.TokenVersion++
	r.user.GatewayStateVersion++
	if m.Status != "" {
		r.user.Status = m.Status
	}
	if m.Role != "" {
		r.user.Role = m.Role
	}
	return r.user, nil
}
func (r *serviceRepo) ListSecurityEvents(context.Context, string, int) ([]SecurityEvent, error) {
	return nil, nil
}

type walletService struct{}

func (walletService) Get(context.Context, string) (wallet.Wallet, error) { return wallet.Wallet{}, nil }
func (walletService) Apply(_ context.Context, c wallet.WriteCommand) (wallet.ApplyResult, error) {
	return wallet.ApplyResult{Transaction: wallet.Transaction{TransactionNo: c.TransactionNo, Amount: c.Amount}}, nil
}
func (walletService) ListTransactions(context.Context, string, string, int) (wallet.Page, error) {
	return wallet.Page{}, nil
}

type keyService struct{}

func (keyService) List(context.Context, string) ([]apikey.APIKey, error) {
	return []apikey.APIKey{{ID: "11111111111111111111111111111111", Name: "safe", KeyPrefix: "una_abc", KeySuffix: "xyz"}}, nil
}
func (keyService) Revoke(context.Context, string, string) (apikey.Operation, error) {
	return apikey.Operation{}, nil
}
func TestStatusAndLogoutAuthorization(t *testing.T) {
	repo := &serviceRepo{user: User{ID: "22222222222222222222222222222222", Role: "user", Status: "active", TokenVersion: 3, GatewayStateVersion: 7}}
	s, _ := NewService(repo, keyService{}, walletService{})
	s.now = func() time.Time { return time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC) }
	operator := Actor{UserID: "33333333333333333333333333333333", Role: "operator"}
	if _, err := s.ChangeStatus(context.Background(), operator, repo.user.ID, 3, "suspended", "风控暂停"); err != nil {
		t.Fatal(err)
	}
	if repo.mutation.Action != "user.status.update" {
		t.Fatalf("action=%s", repo.mutation.Action)
	}
	if _, err := s.ForceLogout(context.Background(), operator, repo.user.ID, 4, "安全处置"); err != ErrForbidden {
		t.Fatalf("expected forbidden, got %v", err)
	}
	admin := Actor{UserID: "44444444444444444444444444444444", Role: "admin", Assurance: "step_up"}
	if _, err := s.ForceLogout(context.Background(), admin, repo.user.ID, 4, "安全处置"); err != nil {
		t.Fatal(err)
	}
	if repo.mutation.Action != "user.sessions.revoke_all" {
		t.Fatalf("action=%s", repo.mutation.Action)
	}
}
func TestRoleChangeRejectsSelfAndAdminPromotion(t *testing.T) {
	repo := &serviceRepo{user: User{ID: "22222222222222222222222222222222", TokenVersion: 1}}
	s, _ := NewService(repo, keyService{}, walletService{})
	self := Actor{UserID: repo.user.ID, Role: "admin", Assurance: "step_up"}
	if _, err := s.ChangeRole(context.Background(), self, repo.user.ID, 1, "operator", "角色调整"); err != ErrForbidden {
		t.Fatalf("self=%v", err)
	}
	other := Actor{UserID: "44444444444444444444444444444444", Role: "admin", Assurance: "step_up"}
	if _, err := s.ChangeRole(context.Background(), other, repo.user.ID, 1, "admin", "角色调整"); err != ErrValidation {
		t.Fatalf("admin promotion=%v", err)
	}
}

func TestAdjustWalletRequiresStepUpAndUsesStableLedgerKey(t *testing.T) {
	repo := &serviceRepo{}
	s, _ := NewService(repo, keyService{}, walletService{})
	userID := "22222222222222222222222222222222"
	if _, err := s.AdjustWallet(context.Background(), Actor{Role: "operator"}, userID, "1.0000", "人工补偿", "1234567890abcdef"); err != ErrForbidden {
		t.Fatalf("operator=%v", err)
	}
	result, err := s.AdjustWallet(context.Background(), Actor{UserID: "44444444444444444444444444444444", Role: "admin", Assurance: "step_up"}, userID, "-1.0000", "人工扣减", "1234567890abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Transaction.TransactionNo) != 61 {
		t.Fatalf("transaction no=%s", result.Transaction.TransactionNo)
	}
}
