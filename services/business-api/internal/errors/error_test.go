package errors

import (
	"errors"
	"strings"
	"testing"
)

func TestUnaErrorMasksCredentialsAndPreservesChain(t *testing.T) {
	base := errors.New("upstream api_key=sk-1234567890 secret=abc")
	wrapped := New(base, ErrorCodeUpstream, 502)
	if wrapped.MaskSensitiveError() == base.Error() || len(wrapped.MaskSensitiveError()) == 0 {
		t.Fatal("credential was not masked")
	}
	if !errors.Is(wrapped, base) {
		t.Fatal("error chain was not preserved")
	}
	if wrapped.ToOpenAIError().Code != ErrorCodeUpstream {
		t.Fatal("business code missing")
	}
}

func TestMaskSensitiveURLCredentials(t *testing.T) {
	value := MaskSensitive("request failed: https://alice:password@example.com/path")
	if strings.Contains(value, "alice:password") || !strings.Contains(value, "https://[REDACTED]@example.com/path") {
		t.Fatalf("URL credentials were not masked: %q", value)
	}
}
