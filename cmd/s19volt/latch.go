package main

// latch.go — the latch check after a live level change.
//
// A chip can only latch while it runs undervolted: it fails at the low voltage and stays dead after the voltage comes
// back. A live change (no pause) does not reset the boards, so after leaving a trimmed level the core checks the chips
// at stock voltage before trimming again: chips weak now (work per MHz < weakFr x their board's median) that are not
// known to be weak at stock on this level are latched -> one soft reset (pause -> cool -> resume -> settle). Chips still
// weak after that reset are weak at stock, not latched: they are remembered for the level (core.json stock_weak) so
// they never trigger a reset again. After a stock-voltage level (no trim) nothing can have latched: no check.

import (
	"fmt"
	"sort"
	"strconv"
	"time"
)

const latchWindow = 5 * time.Minute // per-chip work window at stock voltage

// latch check pacing: the check costs latchWindow at stock voltage (17-36 % more power for the same work), so it runs
// on a live change only when the last one is latch_every_h hours old (default 6; 0 = every change).
const defaultLatchEveryH = 6

var lastLatchCheck time.Time // in memory: after a restart the first live change from a trimmed level checks

func latchDue(now time.Time) bool {
	h := ccfg.LatchEveryH
	if h == 0 {
		h = defaultLatchEveryH
	}
	if h < 0 {
		return true
	}
	return lastLatchCheck.IsZero() || now.Sub(lastLatchCheck) >= time.Duration(h)*time.Hour
}

// weakAtStockNow: chips weak over latchWindow at the current (stock) voltage, as "board/chip". ok = measured.
func weakAtStockNow() (map[string]bool, bool) {
	m0, err := fetchMetrics()
	if err != nil {
		return nil, false
	}
	a := parseChipMetrics(m0)
	if !waitFor(latchWindow, latchWindow, func() bool { return false }) && (stopping() || preemptFlag.Load()) {
		return nil, false
	}
	m1, err := fetchMetrics()
	if err != nil {
		return nil, false
	}
	b := parseChipMetrics(m1)
	rates, _ := chipRates(a, b, latchWindow.Minutes(), nil)
	if len(rates) == 0 {
		return nil, false
	}
	return weakChips(rates, b.freqs, weakFr), true
}

// knownStockWeak: chips remembered as weak at stock voltage on level w.
func knownStockWeak(w int) map[string]bool {
	out := map[string]bool{}
	for _, c := range ccfg.StockWeak[strconv.Itoa(w)] {
		out[c] = true
	}
	return out
}

// rememberStockWeak: add chips to level w's stock-weak list and save.
func rememberStockWeak(w int, chips []string) {
	if len(chips) == 0 {
		return
	}
	coreMu.Lock()
	if ccfg.StockWeak == nil {
		ccfg.StockWeak = map[string][]string{}
	}
	set := knownStockWeak(w)
	for _, c := range chips {
		set[c] = true
	}
	l := make([]string, 0, len(set))
	for c := range set {
		l = append(l, c)
	}
	sort.Strings(l)
	ccfg.StockWeak[strconv.Itoa(w)] = l
	coreMu.Unlock()
	if err := saveCoreConfig(""); err != nil {
		note("stock-weak chips for %d W not saved: %v", w, err)
	}
}

// softReset: pause -> cool -> resume -> settle at target w (trim already 0). Resets latched chips.
func softReset(w int) error {
	setPhase("latch reset: pause")
	if _, err := bos("PUT", "/actions/pause", nil); err != nil {
		return fmt.Errorf("pause: %w", err)
	}
	waitFor(60*time.Second, 3*time.Second, func() bool { stMu.Lock(); defer stMu.Unlock(); return paused })
	setPhase("latch reset: cool")
	waitFor(coolWait, 10*time.Second, func() bool { r := read(); return r.ok && r.chip > 0 && r.chip <= coolToC })
	setPhase("latch reset: resume")
	if _, err := bos("PUT", "/actions/resume", nil); err != nil {
		return fmt.Errorf("resume: %w", err)
	}
	waitFor(3*time.Minute, 5*time.Second, func() bool { stMu.Lock(); defer stMu.Unlock(); return !paused })
	setPhase("latch reset: settle")
	if !waitStage4(w, time.Now(), 30*time.Minute) {
		note("%d W: not settled in stage 4 within 30 min after the latch reset (continuing)", w)
	}
	return nil
}

// latchCheck: after a live change away from a trimmed level, at stock voltage: chips weak now that are not known to
// be weak at stock on this level -> one soft reset; chips still weak after it are remembered as weak at stock.
// level = the key for the stock-weak list (the Braiins target: one per level), target = Braiins' power target.
func latchCheck(level, target int) {
	if !latchDue(time.Now()) {
		return
	}
	lastLatchCheck = time.Now()
	setPhase("latch check")
	weak, ok := weakAtStockNow()
	if !ok {
		note("%d W: latch check skipped (no per-chip data)", level)
		return
	}
	known := knownStockWeak(level)
	suspect := newWeakList(weak, known)
	if len(suspect) == 0 {
		note("%d W: latch check at stock voltage: no latched chip (%d weak, all known)", level, len(weak))
		return
	}
	note("%d W: latch check at stock voltage: %d chips weak that are not known weak at stock (%v) - soft reset", level, len(suspect), suspect)
	if err := softReset(target); err != nil {
		note("%d W: latch reset failed: %v", level, err)
		go alert("latch_reset_failed", err.Error())
		return
	}
	weak2, ok := weakAtStockNow()
	if !ok {
		return
	}
	still := newWeakList(weak2, known)
	cleared := len(suspect) - len(intersect(suspect, still))
	note("%d W: after the latch reset: %d of %d cleared (latched); still weak at stock, remembered: %v", level, cleared, len(suspect), still)
	rememberStockWeak(level, still)
}

func intersect(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	out := []string{}
	for _, x := range a {
		if in[x] {
			out = append(out, x)
		}
	}
	return out
}
