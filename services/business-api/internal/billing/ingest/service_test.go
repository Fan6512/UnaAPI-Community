package ingest

import (
	"testing"
	"time"
)

func TestBoundedStartClampsStaleWatermark(t *testing.T) {
	now := time.Date(2026, 8, 10, 14, 5, 27, 0, time.UTC)
	watermark := now.Add(-24*time.Hour - 20*time.Second)
	got := boundedStart(now, watermark, 300*time.Second)
	want := now.Add(-24 * time.Hour)
	if !got.Equal(want) {
		t.Fatalf("boundedStart() = %s, want %s", got, want)
	}
	if now.Sub(got) > 24*time.Hour {
		t.Fatalf("query window exceeds 24 hours: %s", now.Sub(got))
	}
}

func TestBoundedStartKeepsRecentOverlap(t *testing.T) {
	now := time.Date(2026, 8, 10, 14, 5, 27, 0, time.UTC)
	watermark := now.Add(-time.Hour)
	want := watermark.Add(-300 * time.Second)
	if got := boundedStart(now, watermark, 300*time.Second); !got.Equal(want) {
		t.Fatalf("boundedStart() = %s, want %s", got, want)
	}
}
