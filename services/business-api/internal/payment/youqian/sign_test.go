package youqian

import (
	"errors"
	"strings"
	"testing"
)

func TestSignMD5DocumentedScalarRules(t *testing.T) {
	params := map[string]string{"mchNo": "test-merchant", "amount": "100", "agentNo": "test-agent", "empty": "", "sign": "ignored"}
	got, err := SignMD5(params, "test-secret")
	// 独立使用 .NET MD5 校验过的固定合成向量，不含真实商户或密钥。
	const want = "4AE0C1A5E988B7A5743005C40F856D7A"
	if err != nil || got != want {
		t.Fatalf("signature=%s err=%v", got, err)
	}
	params["sign"] = want
	if err := VerifyMD5(params, "test-secret"); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(map[string]string){
		func(p map[string]string) { p["amount"] = "101" },
		func(p map[string]string) { p["sign"] = "" },
		func(p map[string]string) { p["sign"] = strings.ToLower(want) },
	} {
		copy := make(map[string]string, len(params))
		for k, v := range params {
			copy[k] = v
		}
		mutate(copy)
		if !errors.Is(VerifyMD5(copy, "test-secret"), ErrSignature) {
			t.Fatal("invalid signature accepted")
		}
	}
}

func TestSignMD5RejectsAmbiguousKeysAndEmptySecret(t *testing.T) {
	for _, params := range []map[string]string{
		{"amount": "100", "Amount": "100"}, {"a=b": "1"}, {"a&b": "1"}, {"": "1"},
	} {
		if _, err := SignMD5(params, "test-secret"); !errors.Is(err, ErrSignature) {
			t.Fatal("ambiguous signing input accepted")
		}
	}
	if _, err := SignMD5(map[string]string{"amount": "100"}, ""); !errors.Is(err, ErrSignature) {
		t.Fatal("empty secret accepted")
	}
}

func TestSignMD5SortsCompleteEntriesAsDocumented(t *testing.T) {
	// 文档 Java 示例排序 key=value& 完整字符串，前缀键的顺序区别于单独排序键名。
	got, err := SignMD5(map[string]string{"a": "first", "a0": "second"}, "test-secret")
	if err != nil || got != "132FBCE8C38DEEB33AAAAF0DDE3D323D" {
		t.Fatalf("signature=%s err=%v", got, err)
	}
}
