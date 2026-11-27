package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWechatStateIsSingleUseAndExpires(t *testing.T) {
	s := NewMemoryWeChatStateRepository()
	now := time.Now().UTC()
	if err := s.SaveWeChatState(context.Background(), "state", "/console", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if path, err := s.ConsumeWeChatState(context.Background(), "state", now); err != nil || path != "/console" {
		t.Fatalf("expected valid state, got %q %v", path, err)
	}
	if _, err := s.ConsumeWeChatState(context.Background(), "state", now); !errors.Is(err, ErrNotFound) {
		t.Fatal("state replay accepted")
	}
	if _, err := s.ConsumeWeChatState(context.Background(), "expired", now); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired state accepted")
	}
}

func TestMemoryIdentityAllowsOnlyOneUser(t *testing.T) {
	r := NewMemoryIdentityRepository()
	if err := r.Bind(nil, "wechat", "unionid", "user-a", nowUTC()); err != nil {
		t.Fatal(err)
	}
	if err := r.Bind(nil, "wechat", "unionid", "user-b", nowUTC()); err != ErrIdentityConflict {
		t.Fatalf("expected conflict, got %v", err)
	}
}

func nowUTC() time.Time { return time.Now().UTC() }
