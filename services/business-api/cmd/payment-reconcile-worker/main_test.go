package main

import (
	"testing"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/payment"
)

func TestCursorResumesAfterDeadlineWithoutStarvingTail(t *testing.T) {
	orders := []payment.Order{{OrderNo: "M1"}, {OrderNo: "M2"}, {OrderNo: "M3"}}
	if got := nextCursor("M0", orders, 0); got != "M0" {
		t.Fatal("cancelled before work must retain cursor")
	}
	if got := nextCursor("M0", orders, 1); got != "M1" {
		t.Fatal("deadline must resume after last attempted order")
	}
	if got := nextCursor("M0", orders, 3); got != "" {
		t.Fatal("completed last page must restart sweep")
	}
	full := make([]payment.Order, 100)
	full[99].OrderNo = "M100"
	if got := nextCursor("", full, 100); got != "M100" {
		t.Fatal("full page must advance")
	}
}
