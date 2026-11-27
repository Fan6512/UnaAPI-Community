package main

import "testing"

func TestRequiredPositiveInt64Env(t *testing.T) {
	t.Setenv("TEST_PROTECTIVE_QUOTA", "123")
	if value, err := requiredPositiveInt64Env("TEST_PROTECTIVE_QUOTA"); err != nil || value != 123 {
		t.Fatalf("value=%d err=%v", value, err)
	}
	for _, value := range []string{"", "0", "-1", "not-a-number"} {
		t.Setenv("TEST_PROTECTIVE_QUOTA", value)
		if _, err := requiredPositiveInt64Env("TEST_PROTECTIVE_QUOTA"); err == nil {
			t.Fatalf("value %q was accepted", value)
		}
	}
}
