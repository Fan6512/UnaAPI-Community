package mysqlrepo

import "testing"

func TestAuditProjectionRedactsSensitiveNestedFields(t *testing.T) {
	value := redactMap(map[string]any{"status": "active", "nested": map[string]any{"password_hash": "hash", "access_token": "token"}, "items": []any{map[string]any{"secret_envelope": "cipher"}}})
	nested := value["nested"].(map[string]any)
	if nested["password_hash"] != "[已脱敏]" || nested["access_token"] != "[已脱敏]" {
		t.Fatalf("nested values not redacted: %#v", value)
	}
	items := value["items"].([]any)
	if items[0].(map[string]any)["secret_envelope"] != "[已脱敏]" {
		t.Fatalf("array value not redacted: %#v", value)
	}
	if value["status"] != "active" {
		t.Fatalf("non-sensitive value changed: %#v", value)
	}
}
