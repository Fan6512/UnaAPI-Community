package billing

import "testing"

func TestImageMockContractGateRequiresLinuxAndExplicitIsolation(t *testing.T) {
	for _, tc := range []struct {
		os, flag string
		want     bool
	}{{"linux", "1", true}, {"windows", "1", false}, {"linux", "", false}, {"darwin", "1", false}, {"linux", "true", false}} {
		if imageMockAllowed(tc.os, tc.flag) != tc.want {
			t.Fatalf("mock gate %s/%s", tc.os, tc.flag)
		}
	}
}
