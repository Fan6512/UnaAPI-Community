package rechargecode

import "testing"

func TestCodeNormalizationAndGeneration(t *testing.T) {
	for _, raw := range []string{"una-7k2m-9q4x-b3td", "7K2M 9Q4X B3TD", "7k2m_9q4x_b3td"} {
		got, err := Normalize(raw)
		if err != nil || got != "7K2M9Q4XB3TD" {
			t.Fatalf("normalize %q = %q %v", raw, got, err)
		}
	}
	for _, raw := range []string{"7K2M9Q4XB3T", "7K2M9Q4XB3TDI", "7K2M9Q4XB3TI", "7K2M9Q4XB3TO", "7K2M9Q4XB3TU", "7K2M9Q4XB3TL", "充值码"} {
		if _, err := Normalize(raw); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		code, err := newCode()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Normalize(code); err != nil || seen[code] {
			t.Fatalf("generated invalid/duplicate code %q", code)
		}
		seen[code] = true
	}
}
