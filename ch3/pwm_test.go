package ch3

import (
	"math/rand"
	"os"
	"sync"
	"testing"
	"time"
)

// TestPWMPaysBackStalls: with random edge stalls of up to 8 ms at 300 Hz, the duty the pin really had (from the
// recorded transitions) stays at the set duty over every 1 s window, the timescale the drive filter averages over.
func TestPWMPaysBackStalls(t *testing.T) {
	if testing.Short() {
		t.Skip("real-time test")
	}
	f, _ := os.CreateTemp(t.TempDir(), "pin")
	var mu sync.Mutex
	type ev struct {
		t  time.Time
		on bool
	}
	var evs []ev
	rng := rand.New(rand.NewSource(1))
	writeHook = func(on bool) {
		if rng.Intn(60) == 0 { // ~5 stalls per second at 300 Hz
			time.Sleep(time.Duration(1+rng.Intn(8)) * time.Millisecond)
		}
		mu.Lock()
		evs = append(evs, ev{time.Now(), on})
		mu.Unlock()
	}
	defer func() { writeHook = nil }()
	d := &PWM{Hz: 300, GlideRate: 1000, f: f, stop: make(chan struct{}), done: make(chan struct{})}
	d.target = 58
	go d.loop()
	time.Sleep(6 * time.Second)
	close(d.stop)
	<-d.done
	mu.Lock()
	defer mu.Unlock()
	// true duty per 1 s window, skipping the first second
	start := evs[0].t.Add(time.Second)
	for w := 0; w < 4; w++ {
		ws, we := start.Add(time.Duration(w)*time.Second), start.Add(time.Duration(w+1)*time.Second)
		var high time.Duration
		for i := 0; i+1 < len(evs); i++ {
			if !evs[i].on {
				continue
			}
			a, b := evs[i].t, evs[i+1].t
			if b.Before(ws) || a.After(we) {
				continue
			}
			if a.Before(ws) {
				a = ws
			}
			if b.After(we) {
				b = we
			}
			high += b.Sub(a)
		}
		duty := 100 * high.Seconds()
		t.Logf("window %d: true duty %.2f %%", w, duty)
		if duty < 57.5 || duty > 58.5 {
			t.Errorf("window %d: true duty %.2f %%, want 58 +- 0.5", w, duty)
		}
	}
}
