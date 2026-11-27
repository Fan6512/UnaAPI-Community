package main

import (
	"strings"
	"testing"
)

func TestEnableCLIIsFrozen(t *testing.T) {
	if err := run([]string{"enable"}); err == nil || !strings.Contains(err.Error(), "已冻结") {
		t.Fatalf("expected enable CLI freeze, got %v", err)
	}
}
