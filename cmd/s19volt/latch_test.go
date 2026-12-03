package main

import (
	"testing"
	"time"
)

func TestStockWeakListAndSuspects(t *testing.T) {
	old := ccfg
	defer func() { ccfg = old }()
	ccfg.StockWeak = map[string][]string{"1070": {"2/32", "2/33"}}
	known := knownStockWeak(1070)
	weak := map[string]bool{"2/32": true, "2/33": true, "1/36": true}
	s := newWeakList(weak, known)
	if len(s) != 1 || s[0] != "1/36" {
		t.Fatalf("suspects %v, want [1/36]", s)
	}
	if len(knownStockWeak(970)) != 0 {
		t.Fatal("other level must have no list")
	}
	if got := intersect([]string{"1/36", "2/5"}, []string{"2/5"}); len(got) != 1 || got[0] != "2/5" {
		t.Fatalf("intersect %v", got)
	}
}

func TestLatchDue(t *testing.T) {
	old, oldLast := ccfg, lastLatchCheck
	defer func() { ccfg, lastLatchCheck = old, oldLast }()
	now := lastLatchCheck
	ccfg.LatchEveryH = 0
	lastLatchCheck = time.Time{}
	if !latchDue(now) {
		t.Fatal("never checked: due")
	}
	now = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	lastLatchCheck = now.Add(-5 * time.Hour)
	if latchDue(now) {
		t.Fatal("5 h ago with default 6: not due")
	}
	lastLatchCheck = now.Add(-6 * time.Hour)
	if !latchDue(now) {
		t.Fatal("6 h ago: due")
	}
	ccfg.LatchEveryH = -1
	lastLatchCheck = now
	if !latchDue(now) {
		t.Fatal("-1: every change")
	}
}
