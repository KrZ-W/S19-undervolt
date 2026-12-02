package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHeaterLevels(t *testing.T) {
	got := heaterLevels(map[string]levelEntry{
		"1500": {T: 1605, W: 1495}, "500": {T: 610, W: 497}, "2000": {}, "x": {T: 1},
	})
	want := []heaterLevel{{500, 497, 610}, {1500, 1495, 1605}, {2000, 2000, 2000}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("level %d: got %+v want %+v", i, got[i], want[i])
		}
	}
}

// watts 0 is a pause; 1..299 and > 3000 are refused before anything changes.
func TestLevelRefusesBadWatts(t *testing.T) {
	for _, body := range []string{`{"watts": 100}`, `{"watts": 3500}`, `{"watts": -1}`, `nope`} {
		rec := httptest.NewRecorder()
		handleLevel(rec, httptest.NewRequest("POST", "/api/level", strings.NewReader(body)))
		if rec.Code != 400 {
			t.Fatalf("%s: code %d", body, rec.Code)
		}
	}
}

// The drop guard compares with the stock rates at the clocks in force: after clocks x0.855 a healthy board at
// 0.855 x stock must not read as a drop, and a board at 56 % of stock still must.
func TestDropRefFollowsClocks(t *testing.T) {
	r := &levelRun{base: map[string]float64{"3": 3.9}, scale: 0.855}
	ref := r.dropRef()
	if ref["3"] < 3.33 || ref["3"] > 3.34 {
		t.Fatalf("ref %.3f, want 3.9 x 0.855", ref["3"])
	}
	if r.base["3"] != 3.9 {
		t.Fatal("dropRef must not change the stock rates")
	}
	if b := boardDropped(map[string]float64{"3": 3.3}, ref, dropFr); b != "" {
		t.Fatal("healthy board at the scaled clocks read as a drop")
	}
	if b := boardDropped(map[string]float64{"3": 1.9}, ref, dropFr); b == "" {
		t.Fatal("a real drop was missed")
	}
	if (&levelRun{base: r.base, scale: 1}).dropRef()["3"] != 3.9 {
		t.Fatal("scale 1 must keep the stock rates")
	}
}

// After a soft reset at a new power target the old rates are no reference (they can never be reached).
func TestCatchUpRefNewTarget(t *testing.T) {
	r := reading{ok: true, target: 610, rates: map[string]float64{"1": 6.9}}
	if pre, re := catchUpRef(r, 359); pre != nil || !re {
		t.Fatalf("new target: want no reference, got %v %v", pre, re)
	}
	if pre, re := catchUpRef(r, 610); re || pre["1"] != 6.9 {
		t.Fatalf("same target: want the rates before, got %v %v", pre, re)
	}
	if pre, re := catchUpRef(reading{ok: false}, 610); re || pre != nil {
		t.Fatalf("no reading: want no reference and no retarget, got %v %v", pre, re)
	}
}

// A setup run's preempt request ends a level change's waits within about a second.
func TestPreemptEndsWaits(t *testing.T) {
	preemptFlag.Store(true)
	defer preemptFlag.Store(false)
	t0 := time.Now()
	if waitFor(time.Minute, 10*time.Second, func() bool { return false }) {
		t.Fatal("wait reported its condition")
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("preempted wait took %s", d)
	}
}
