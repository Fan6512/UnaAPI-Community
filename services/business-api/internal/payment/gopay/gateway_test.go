package gopay

import "testing"

func TestParseCentsAvoidsFloatRounding(t *testing.T) {
	got, err := parseCents("0.29")
	if err != nil {
		t.Fatal(err)
	}
	if got != 29 {
		t.Fatalf("got %d, want 29", got)
	}
}
func TestFormatCents(t *testing.T) {
	if got := formatCents(29); got != "0.29" {
		t.Fatalf("got %q", got)
	}
}
