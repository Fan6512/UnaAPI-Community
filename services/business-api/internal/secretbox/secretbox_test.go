package secretbox

import (
	"bytes"
	"errors"
	"testing"
)

func TestSealOpenUsesAADAndUniqueNonce(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	ring, err := NewKeyring("v1", map[string][]byte{"v1": key})
	if err != nil {
		t.Fatal(err)
	}
	first, err := ring.Seal([]byte("secret"), []byte("domain:a"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := ring.Seal([]byte("secret"), []byte("domain:a"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first.Nonce, second.Nonce) {
		t.Fatal("nonce reused")
	}
	opened, err := ring.Open(first, []byte("domain:a"))
	if err != nil || string(opened) != "secret" {
		t.Fatalf("open = %q, %v", opened, err)
	}
	if _, err := ring.Open(first, []byte("domain:b")); !errors.Is(err, ErrCorruptEnvelope) {
		t.Fatalf("tampered AAD: %v", err)
	}
}
