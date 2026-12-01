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
		v := 11.8166 // read-back jitters by up to two ADC steps at trim 0 (seen at 900 W, 2026-11-30)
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
	if !voltsSettled(s, 865, s[len(s)-1].at) {
		t.Error("steady stage-4 round at trim 0: want settled")
	}
	if voltsSettled(s[:len(s)-10], 865, s[len(s)-11].at) {
		t.Error("shorter than a round: want not settled")
	}
	if voltsSettled(s, 610, s[len(s)-1].at) {
		t.Error("other target: want not settled")
	}
	moved := samplesAt(t0, n, 15*time.Second, func(i int) settleSample {
		x := steady(i)
		if i > n/2 { // Braiins steps the PSU by 0.07 V (its smallest settling step) half way through
			x.volts = map[string]float64{"1": 11.70, "2": 11.75, "3": 11.72}
		}
		return x
	})
	if voltsSettled(moved, 865, moved[len(moved)-1].at) {
		t.Error("PSU step inside the window: want not settled")
	}
	trimmed := samplesAt(t0, n, 15*time.Second, func(i int) settleSample { x := steady(i); x.trim = 58; return x })
	if voltsSettled(trimmed, 865, trimmed[len(trimmed)-1].at) {
		t.Error("trim on: want not settled (read-back not usable)")
	}
	stage3 := samplesAt(t0, n, 15*time.Second, func(i int) settleSample { x := steady(i); x.stage = 3; return x })
	if voltsSettled(stage3, 865, stage3[len(stage3)-1].at) {
		t.Error("stage 3: want not settled")
	}
}
