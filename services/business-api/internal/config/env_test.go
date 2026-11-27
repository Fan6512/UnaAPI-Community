package config

import "testing"

func TestEnvironmentReaders(t *testing.T) {
	t.Setenv("UNA_TEST_INT", "12")
	if value, err := Int("UNA_TEST_INT", 1); err != nil || value != 12 {
		t.Fatalf("int=%d err=%v", value, err)
	}
	t.Setenv("UNA_TEST_BOOL", "true")
	if value, err := Bool("UNA_TEST_BOOL", false); err != nil || !value {
		t.Fatalf("bool=%v err=%v", value, err)
	}
}
