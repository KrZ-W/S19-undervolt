package main

import (
	"testing"
	"time"
)

func samplesAt(t0 time.Time, n int, step time.Duration, f func(i int) settleSample) []settleSample {
	out := make([]settleSample, n)
	for i := range out {
		s := f(i)
		s.at = t0.Add(time.Duration(i) * step)
		out[i] = s
	}
	return out
}

func TestVoltsSettled(t *testing.T) {
	t0 := time.Now()
	steady := func(i int) settleSample {
		v := 11.8166 // read-back jitters by up to two ADC steps at trim 0 (seen at 900 W)
		switch i % 3 {
		case 0:
			v = 11.7921
		case 1:
			v = 11.7676
		}
		return settleSample{stage: 4, target: 865, volts: map[string]float64{"1": v, "2": 11.8166, "3": 11.7921}}
	}
	n := int(settleWindow/(15*time.Second)) + 2
	s := samplesAt(t0, n, 15*time.Second, steady)
	if !voltsSettled(s, 865, s[len(s)-1].at, settleWindow) {
		t.Error("steady stage-4 round at trim 0: want settled")
	}
	if voltsSettled(s[:len(s)-10], 865, s[len(s)-11].at, settleWindow) {
		t.Error("shorter than a round: want not settled")
	}
	if voltsSettled(s, 610, s[len(s)-1].at, settleWindow) {
		t.Error("other target: want not settled")
	}
	moved := samplesAt(t0, n, 15*time.Second, func(i int) settleSample {
		x := steady(i)
		if i > n/2 { // Braiins steps the PSU by 0.07 V (its smallest settling step) half way through
			x.volts = map[string]float64{"1": 11.70, "2": 11.75, "3": 11.72}
		}
		return x
	})
	if voltsSettled(moved, 865, moved[len(moved)-1].at, settleWindow) {
		t.Error("PSU step inside the window: want not settled")
	}
	trimmed := samplesAt(t0, n, 15*time.Second, func(i int) settleSample { x := steady(i); x.trim = 58; return x })
	if voltsSettled(trimmed, 865, trimmed[len(trimmed)-1].at, settleWindow) {
		t.Error("trim on: want not settled (read-back not usable)")
	}
	stage3 := samplesAt(t0, n, 15*time.Second, func(i int) settleSample { x := steady(i); x.stage = 3; return x })
	if voltsSettled(stage3, 865, stage3[len(stage3)-1].at, settleWindow) {
		t.Error("stage 3: want not settled")
	}
}

// A settle one watcher saw serves a later wait for the same target since an earlier time, and nothing else.
func TestLastSettleShared(t *testing.T) {
	now := time.Now()
	lastSettle.Lock()
	lastSettle.w, lastSettle.at = 1440, now
	lastSettle.Unlock()
	defer func() { lastSettle.Lock(); lastSettle.w, lastSettle.at = 0, time.Time{}; lastSettle.Unlock() }()
	var a, b, c settleWatch
	if !a.check(1440, now.Add(-time.Minute)) {
		t.Fatal("same target, settle after since: should count")
	}
	if b.check(1605, now.Add(-time.Minute)) {
		t.Fatal("other target must not count")
	}
	if c.check(1440, now.Add(time.Minute)) {
		t.Fatal("a settle before since must not count")
	}
}

func TestSavedTuneSettlesInTwoMinutes(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	var s []settleSample
	for i := 0; i <= 9; i++ { // 2.25 min of steady samples
		s = append(s, settleSample{at: t0.Add(time.Duration(i) * 15 * time.Second), stage: 4, target: 1440, volts: map[string]float64{"1": 11.8, "2": 11.81, "3": 11.79}})
	}
	if voltsSettled(s, 1440, s[len(s)-1].at, settleWindow) {
		t.Fatal("2 min must not pass the full-round window")
	}
	if !voltsSettled(s, 1440, s[len(s)-1].at, savedSettle) {
		t.Fatal("2 min steady after a saved tune must settle")
	}
}

func TestSavefileLineSeen(t *testing.T) {
	if !savefileRe.MatchString("2026-12-03T15:38:19.775267Z  INFO bosminer_plus_tuner::tune: Tune/all: Found matching savefile for stage 4 created on 2026-12-01 09:44:45") {
		t.Fatal("savefile line not matched")
	}
}
