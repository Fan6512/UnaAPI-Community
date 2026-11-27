package useradmin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type APIKeyService interface {
	List(context.Context, string) ([]apikey.APIKey, error)
	Revoke(context.Context, string, string) (apikey.Operation, error)
}

type WalletService interface {
	Get(context.Context, string) (wallet.Wallet, error)
	Apply(context.Context, wallet.WriteCommand) (wallet.ApplyResult, error)
	ListTransactions(context.Context, string, string, int) (wallet.Page, error)
}

type Service struct {
	repo   Repository
	keys   APIKeyService
	wallet WalletService
	now    func() time.Time
}

func NewService(repo Repository, keys APIKeyService, walletService WalletService) (*Service, error) {
	if repo == nil || keys == nil || walletService == nil {
		return nil, fmt.Errorf("user admin repositories are required")
	}
	return &Service{repo: repo, keys: keys, wallet: walletService, now: func() time.Time { return time.Now().UTC() }}, nil
}
func (s *Service) List(ctx context.Context, q Query) (Page, error) {
	q.Search = strings.TrimSpace(q.Search)
	if q.Page <= 0 {
		q.Page = 1
	}
	if q.PageSize <= 0 {
		q.PageSize = 20
	}
	if q.PageSize > 100 || len(q.Search) > 254 || !validStatus(q.Status, true) || !validRole(q.Role, true) {
		return Page{}, ErrValidation
	}
	return s.repo.ListUsers(ctx, q)
}
func (s *Service) Get(ctx context.Context, id string) (User, error) {
	id = strings.TrimSpace(id)
	if !validID(id) {
		return User{}, ErrValidation
	}
	return s.repo.GetUser(ctx, id)
}
func (s *Service) ChangeStatus(ctx context.Context, actor Actor, id string, expected int64, status, reason string) (User, error) {
	id, status, reason = strings.TrimSpace(id), strings.TrimSpace(status), strings.TrimSpace(reason)
	if !validID(id) || expected <= 0 || !validStatus(status, false) || !validReason(reason) {
		return User{}, ErrValidation
	}
	if status != "suspended" && !adminStepUp(actor) {
		return User{}, ErrForbidden
	}
	if actor.Role != "operator" && actor.Role != "admin" || actor.UserID == id {
		return User{}, ErrForbidden
	}
	target, err := s.repo.GetUser(ctx, id)
	if err != nil {
		return User{}, err
	}
	if actor.Role == "operator" && target.Role != "user" {
		return User{}, ErrForbidden
	}
	return s.repo.ApplyUserMutation(ctx, Mutation{UserID: id, ExpectedTokenVersion: expected, Status: status, Reason: reason, Action: "user.status.update", Actor: actor, At: s.now()})
}
func (s *Service) ChangeRole(ctx context.Context, actor Actor, id string, expected int64, role, reason string) (User, error) {
	id, role, reason = strings.TrimSpace(id), strings.TrimSpace(role), strings.TrimSpace(reason)
	if !validID(id) || expected <= 0 || (role != "user" && role != "operator") || !validReason(reason) {
		return User{}, ErrValidation
	}
	if !adminStepUp(actor) || actor.UserID == id {
		return User{}, ErrForbidden
	}
	return s.repo.ApplyUserMutation(ctx, Mutation{UserID: id, ExpectedTokenVersion: expected, Role: role, Reason: reason, Action: "user.role.update", Actor: actor, At: s.now()})
}
func (s *Service) ForceLogout(ctx context.Context, actor Actor, id string, expected int64, reason string) (User, error) {
	id, reason = strings.TrimSpace(id), strings.TrimSpace(reason)
	if !validID(id) || expected <= 0 || !validReason(reason) {
		return User{}, ErrValidation
	}
	if !adminStepUp(actor) {
		return User{}, ErrForbidden
	}
	return s.repo.ApplyUserMutation(ctx, Mutation{UserID: id, ExpectedTokenVersion: expected, Reason: reason, Action: "user.sessions.revoke_all", Actor: actor, At: s.now()})
}
func (s *Service) SecurityEvents(ctx context.Context, id string, limit int) ([]SecurityEvent, error) {
	if !validID(strings.TrimSpace(id)) {
		return nil, ErrValidation
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		return nil, ErrValidation
	}
	return s.repo.ListSecurityEvents(ctx, id, limit)
}
func (s *Service) ListKeys(ctx context.Context, id string) ([]apikey.APIKey, error) {
	id = strings.TrimSpace(id)
	if !validID(id) {
		return nil, ErrValidation
	}
	return s.keys.List(ctx, id)
}
func (s *Service) RevokeKey(ctx context.Context, actor Actor, userID, keyID string) (apikey.Operation, error) {
	userID, keyID = strings.TrimSpace(userID), strings.TrimSpace(keyID)
	if !validID(userID) || !validID(keyID) || (actor.Role != "operator" && actor.Role != "admin") || actor.UserID == userID {
		return apikey.Operation{}, ErrForbidden
	}
	target, err := s.repo.GetUser(ctx, userID)
	if err != nil {
		return apikey.Operation{}, err
	}
	if actor.Role == "operator" && target.Role != "user" {
		return apikey.Operation{}, ErrForbidden
	}
	return s.keys.Revoke(ctx, userID, keyID)
}
func adminStepUp(a Actor) bool  { return a.Role == "admin" && a.Assurance == "step_up" }
func validID(v string) bool     { return len(v) == 32 }
func validReason(v string) bool { return len([]rune(v)) >= 2 && len([]rune(v)) <= 500 }
func validStatus(v string, empty bool) bool {
	return empty && v == "" || v == "active" || v == "suspended" || v == "closed"
}
func validRole(v string, empty bool) bool {
	return empty && v == "" || v == "user" || v == "operator" || v == "admin"
}

func (s *Service) Wallet(ctx context.Context, id string) (wallet.Wallet, error) {
	id = strings.TrimSpace(id)
	if !validID(id) {
		return wallet.Wallet{}, ErrValidation
	}
	return s.wallet.Get(ctx, id)
}
func (s *Service) WalletTransactions(ctx context.Context, id, cursor string, limit int) (wallet.Page, error) {
	id = strings.TrimSpace(id)
	if !validID(id) {
		return wallet.Page{}, ErrValidation
	}
	return s.wallet.ListTransactions(ctx, id, strings.TrimSpace(cursor), limit)
}
func (s *Service) AdjustWallet(ctx context.Context, actor Actor, id, amountText, reason, idempotencyKey string) (wallet.ApplyResult, error) {
	id, amountText, reason, idempotencyKey = strings.TrimSpace(id), strings.TrimSpace(amountText), strings.TrimSpace(reason), strings.TrimSpace(idempotencyKey)
	if !adminStepUp(actor) || !validID(id) {
		return wallet.ApplyResult{}, ErrForbidden
	}
	if !validReason(reason) || len(idempotencyKey) < 16 || len(idempotencyKey) > 128 {
		return wallet.ApplyResult{}, ErrValidation
	}
	amount, err := wallet.ParseAmount(amountText)
	if err != nil || amount == 0 {
		return wallet.ApplyResult{}, ErrValidation
	}
	hash := sha256.Sum256([]byte(idempotencyKey))
	transactionNo := "admin-adjust:" + hex.EncodeToString(hash[:])[:48]
	return s.wallet.Apply(ctx, wallet.WriteCommand{UserID: id, TransactionNo: transactionNo, Type: wallet.TransactionAdjust, Amount: amount, Admin: &wallet.AdminMutationContext{ActorUserID: actor.UserID, ActorRole: actor.Role, Reason: reason, RequestID: actor.RequestID, IP: actor.IP, PreventNegative: true}})
}
