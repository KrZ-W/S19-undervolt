package main

import (
	"testing"
	"time"
)

func TestCoreFanMin(t *testing.T) {
	old := ccfg
	defer func() { ccfg = old }()
	ccfg.FanMin = 15
	ccfg.LowFanW, ccfg.LowFan = 0, 0
	if got := coreFanMin(300); got != 15 {
		t.Fatalf("off: %d", got)
	}
	ccfg.LowFanW = 700
	for w, want := range map[int]int{300: 10, 700: 10, 800: 15, 0: 15} {
		if got := coreFanMin(w); got != want {
			t.Fatalf("level %d: floor %d, want %d", w, got, want)
		}
	}
	ccfg.LowFan = 20 // never above fan_min
	if got := coreFanMin(500); got != 15 {
		t.Fatalf("low_fan above fan_min: %d", got)
	}
}

func TestFanRuleStepsDownToLowFloor(t *testing.T) {
	var f fanRule
	f.pct = 15
	lim := fanTimesCore
	lim.min, lim.max, lim.capW = 10, 25, 2200
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	p := 15
	for i := 0; i < 60; i++ {
		p = f.step(true, 50, 960, lim, now)
		now = now.Add(time.Minute)
	}
	if p != 10 {
		t.Fatalf("cool chips at a low level: fan %d, want 10", p)
	}
}
