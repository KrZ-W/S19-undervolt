package main

// Settled-round detection for Braiins OS 25.01. Its bosminer logs neither stage-4 rounds nor PSU voltage changes
// (debug logging is compiled out), so the log-based check in guard.go never fires there. This one works from the
// metrics instead: Braiins is in stage 4 at the level's target, and with the trim at 0 (the read-back is steady to
// one ADC step there; the trim's PWM is what makes it move) every board's measured voltage stays within
// settleTolV for one whole round. A change of Braiins' own PSU voltage shows as a larger step and restarts the window.

import (
	"regexp"
	"strconv"
	"sync"
	"time"
)

const (
	settleWindow = 510 * time.Second // one stage-4 round (~8.5 min)
	// savedSettle: the window when Braiins loaded a saved tune for the target: it goes straight to the saved clocks and
	// voltage and (seen on every live change, 2026-12-03) does not move its PSU voltage afterwards, so a full round
	// at stock voltage (17-36 % more power for the same work) is only waiting. Normal operation only: the setup
	// wizard always waits a whole round.
	savedSettle = 2 * time.Minute
	settleTolV  = 0.055 // two read-back steps (2 x 0.0245 V: seen at trim 0 while the fans move); < the smallest PSU step Braiins makes (~0.07 V)
)

var (
	tunerStageRe = regexp.MustCompile(`(?m)^tuner_stage (\S+)`)
	ptCurRe      = regexp.MustCompile(`(?m)^miner_power_target_w\{active="1",type="current"\} (\S+)`)
)

type settleSample struct {
	at     time.Time
	stage  int
	target int
	trim   float64
	volts  map[string]float64
}

// takeSettleSample: one reading of Braiins' stage, current power target and the board voltages.
func takeSettleSample() (settleSample, bool) {
	m, err := fetchMetrics()
	if err != nil {
		return settleSample{}, false
	}
	s := settleSample{at: time.Now(), trim: trimNow(), volts: boardVolts(m)}
	if x := tunerStageRe.FindStringSubmatch(m); x != nil {
		f, _ := strconv.ParseFloat(x[1], 64)
		s.stage = int(f)
	}
	if x := ptCurRe.FindStringSubmatch(m); x != nil {
		f, _ := strconv.ParseFloat(x[1], 64)
		s.target = int(f + 0.5)
	}
	return s, len(s.volts) > 0
}

// voltsSettled: the samples (oldest first) show a settled round for target w at time now: the latest is stage 4 at
// w with trim 0, and the unbroken run of such samples reaching back at least settleWindow keeps every board within
// settleTolV.
func voltsSettled(samples []settleSample, w int, now time.Time, window time.Duration) bool {
	if len(samples) == 0 {
		return false
	}
	ok := func(s settleSample) bool { return s.stage == 4 && s.target == w && s.trim == 0 && len(s.volts) > 0 }
	lo, hi := map[string]float64{}, map[string]float64{}
	for i := len(samples) - 1; i >= 0; i-- {
		s := samples[i]
		if !ok(s) {
			return false
		}
		for b, v := range s.volts {
			if _, seen := lo[b]; !seen {
				lo[b], hi[b] = v, v
			}
			if v < lo[b] {
				lo[b] = v
			}
			if v > hi[b] {
				hi[b] = v
			}
			if hi[b]-lo[b] > settleTolV {
				return false
			}
		}
		if now.Sub(s.at) >= window {
			return true
		}
	}
	return false
}

// settleWatch: the one "has Braiins settled?" check for every wait in the wizard (waitSettled and the level-start
// baseline). Settled = the log shows a settled stage-4 round (26.x) or the metrics do (voltsSettled, 25.01).
type settleWatch struct{ samples []settleSample }

// check takes one metrics sample per call (callers poll every 15 s) and reports whether Braiins at target w has
// settled since `since`.
// lastSettle: the last settle any watcher saw (target, when). A later wait for the same target since an earlier time
// takes it at once, so a level change's settle (changeTo) also serves the wizard's baseline wait right after it.
var lastSettle struct {
	sync.Mutex
	w  int
	at time.Time
}

func (sw *settleWatch) check(w int, since time.Time) bool {
	stMu.Lock()
	ok := tune.settledSince(w, since)
	stMu.Unlock()
	if ok {
		return true
	}
	lastSettle.Lock()
	seen := lastSettle.w == w && lastSettle.at.After(since)
	lastSettle.Unlock()
	if seen {
		return true
	}
	s, good := takeSettleSample()
	if !good || !s.at.After(since) {
		return false
	}
	sw.samples = append(sw.samples, s)
	if len(sw.samples) > 200 {
		sw.samples = sw.samples[len(sw.samples)-200:]
	}
	window := settleWindow
	stMu.Lock()
	saved := tune.savedAt.After(since)
	stMu.Unlock()
	saved = saved && !setupRunning() // the setup wizard always waits a whole round: its measurements need it
	if saved {
		window = savedSettle
	}
	if voltsSettled(sw.samples, w, s.at, window) {
		note("Braiins settled at %d W: stage 4, board voltages within %.3f V for %.1f min at trim 0%s", w, settleTolV, window.Minutes(), map[bool]string{true: " (saved tune)", false: ""}[saved])
		lastSettle.Lock()
		lastSettle.w, lastSettle.at = w, s.at
		lastSettle.Unlock()
		return true
	}
	return false
}
