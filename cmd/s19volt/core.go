// core.go — the miner core: HOW the miner runs at a power level, independent of any thermostat.
//
//   - burst-free power change: trim to 0 -> pause -> boards -> power target -> cool -> resume -> settle -> hashing gate
//     -> trim ramp to the level's drive
//   - trim loop (20 s): holds the level's table drive (no voltage chasing); trim to stock when a board drops
//     below 60 %, backs off below the current limit
//   - trim watchdog (2 s): trim to 0 at once when Braiins leaves stage 4, retunes or restarts
//   - fan rule (1 min): chip-temperature steps + jump to the power-matched level on a power raise
//   - chip-temperature cap (1 min): lowers the effective level when chips run hot, raises it back when cool
//
// A thermostat (HA today) only says WHICH level: POST /api/level {"watts": N}. The core runs
// effective = highest table level <= min(requested, cap).
// Each loop has a mode in /etc/s19volt/core.json: "off" | "shadow" (compute + log, no action) | "live".
//
//	GET  /api/core   modes, requested / cap / effective level, change phase, fan + cap state, last decisions
//	POST /api/level  {"watts": N}   (X-Auth) request a level; the core changes when its loops allow
//	POST /api/core   {"fan": "live", ...} (X-Auth) change modes at run time (not persisted unless "save": true)
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type levelEntry struct {
	V  float64 `json:"v"`  // board voltage to hold (0 = stock, no trim)
	D  float64 `json:"d"`  // expected trim drive % for that voltage (ramp target)
	B  string  `json:"b"`  // boards on, e.g. "13"; empty = "123"
	T  int     `json:"t"`  // bosminer power target that gives this level's wall watts when trimmed (0 = the level itself)
	E  float64 `json:"e"`  // estimated J/TH at V (setup wizard; 0 = unknown)
	W  float64 `json:"w"`  // estimated wall watts at V
	S  float64 `json:"s"`  // estimated J/TH at stock voltage (same boards, target T) — the efficiency curve's other line
	SW float64 `json:"sw"` // estimated wall watts at stock voltage
	F  float64 `json:"f"`  // clock factor applied to Braiins' saved tune for T (0/1 = as tuned)
	// level fan (setup wizard): the live fan rule's fan when the level finished; the level's starting fan
	Fan int `json:"fan,omitempty"`
}

// ---- wall-power model (no meter on the miner) ----
// Fitted on a metered S19 (461 steady minutes, trimmed, 3 boards): mean error 8.6 W, 95 % within 24 W.
// bosminer's own figure is wrong when trimmed: it models chip power at the voltage it requested (11.96 V).
// defaultCapHotC: the chip-temperature cap's line when core.json sets none (cap_hot_c). The cap steps the level down
// at this hottest-chip reading (or 1.5 °C below it while rising) and back up once the chips stay 2.5 °C below it.
// Raised from 80 to 82.
const defaultCapHotC = 82.0

// lowFanPct: the low-power fan floor (core.json low_fan, default 10, never above fan_min).
func lowFanPct() int {
	f := ccfg.LowFan
	if f <= 0 {
		f = 10
	}
	if f > ccfg.FanMin {
		f = ccfg.FanMin
	}
	return f
}

// coreFanMin: the fan rule's floor at level w (the table level in watts, not Braiins' target: fewer-board levels
// ask for a higher target): low_fan at or below low_fan_w, else fan_min.
func coreFanMin(w int) int {
	if ccfg.LowFanW > 0 && w > 0 && w <= ccfg.LowFanW {
		return lowFanPct()
	}
	return ccfg.FanMin
}

// coolToC / coolWait: a level change holds the miner paused until the hottest chip is at coolToC (just under Braiins'
// 45 °C start-up cooldown line, so Braiins does not run the fans at full speed on resume), at most coolWait.
const (
	coolToC  = 44.0
	coolWait = 8 * time.Minute
)

// capHot: the cap's line in force (core.json cap_hot_c, else the default).
func capHot() float64 {
	if ccfg.CapHotC > 0 {
		return ccfg.CapHotC
	}
	return defaultCapHotC
}

const (
	powOverhead = 74.7  // W: fans, control board, PSU losses
	powGain     = 0.988 // per W of bosminer target at the reference voltage
	powExp      = 1.7   // voltage exponent (fitted; less than the textbook 2)
	powRefV     = 11.82 // board voltage at stock
)

// boardShare: the share of a bosminer target that reaches the chips with nb of the 3 boards enabled. Braiins 25.01
// spreads its power target as if all 3 boards ran: measured at a 359 W target, 3 boards drew 339 W at the wall,
// 2 boards 240 W, 1 board 178 W (each board at the same ~80 MHz). nb <= 0 = all 3.
func boardShare(nb int) float64 {
	if nb <= 0 || nb >= 3 {
		return 1
	}
	return float64(nb) / 3
}

// estWall: estimated wall power for bosminer target t at board voltage v (v <= 0 = stock) with nb boards enabled.
func estWall(t int, v float64, nb int) float64 { return estWallF(t, v, 1, nb) }

// estWallF: same, with the target's clocks scaled by f (chip power ~ clock).
func estWallF(t int, v, f float64, nb int) float64 {
	if v <= 0 {
		v = powRefV
	}
	return powOverhead + powGain*float64(t)*f*boardShare(nb)*math.Pow(v/powRefV, powExp)
}

// targetFor: bosminer target that should give wall watts w at board voltage v with nb boards enabled (rounded to
// 5 W). With fewer boards the target is raised by 3/nb, so Braiins tunes those boards to clocks that reach w.
func targetFor(w, v float64, nb int) int {
	if v <= 0 {
		v = powRefV
	}
	t := (w - powOverhead) / (powGain * boardShare(nb) * math.Pow(v/powRefV, powExp))
	return int(math.Round(t/5) * 5)
}

// refVolts: best board voltage per wall watts on the reference miner — the setup wizard's first guess.
var refVolts = [][2]float64{{270, 9.70}, {420, 9.60}, {499, 9.64}, {557, 9.63}, {640, 9.72}, {722, 9.86},
	{834, 10.10}, {912, 10.23}, {1142, 10.61}, {1410, 10.99}, {1757, 11.41}, {1969, 11.54}, {2250, 11.82}}

func refVolt(w float64) float64 {
	if w <= refVolts[0][0] {
		return refVolts[0][1]
	}
	for i := 1; i < len(refVolts); i++ {
		if w <= refVolts[i][0] {
			a, b := refVolts[i-1], refVolts[i]
			return a[1] + (w-a[0])/(b[0]-a[0])*(b[1]-a[1])
		}
	}
	return refVolts[len(refVolts)-1][1]
}

type coreConfig struct {
	Fan     string  `json:"fan"`   // off | shadow | live
	Cap     string  `json:"cap"`   // off | shadow | live
	Trim    string  `json:"trim"`  // off | shadow | live (trim loop)
	Power   string  `json:"power"` // off | live (power changes from /api/level and the cap)
	Mode    string  `json:"mode"`  // manual (the API / this page sets the level; never the voltage) | efficiency (lowest J/TH level) | max (highest level the cooling allows)
	FanMin  int     `json:"fan_min"`
	FanMax  int     `json:"fan_max"`
	CapMax  int     `json:"cap_max"`
	CapHotC float64 `json:"cap_hot_c,omitempty"` // chip °C where the cap steps the level down (0 = 82)
	// LowFanW / LowFan: levels at or below low_fan_w watts may run the fan down to low_fan % (default 10) instead
	// of fan_min (0 = off). Tested 2026-12-02: 300-700 W at 10 % ran +1.5-1.8 °C, no chip dropped, none latched;
	// 800-1000 W dropped chips at 10 %.
	LowFanW int `json:"low_fan_w,omitempty"`
	// LiveChange: a level change on the same boards sets the new power target while hashing (trim to 0 first,
	// Braiins loads its saved tune and ramps live) instead of pause -> cool -> resume: no 3-4 min without heat.
	// Board-set changes and the setup always pause. Test since 2026-12-03.
	LiveChange bool `json:"live_change,omitempty"`
	// StockWeak: per table level, chips weak at stock voltage (not latched: still weak after a soft reset), e.g.
	// {"900": ["2/32", "2/33"]}. The latch check ignores them.
	StockWeak map[string][]string `json:"stock_weak,omitempty"`
	// LatchEveryH: hours between latch checks on live changes (0 = default 6, -1 = every change).
	LatchEveryH int                   `json:"latch_every_h,omitempty"`
	LowFan      int                   `json:"low_fan,omitempty"`
	Levels      map[string]levelEntry `json:"levels"`
	TrimCap     float64               `json:"trim_cap"`
	MaxAmps     float64               `json:"max_amps"` // never trim below watts / max_amps volts (APW12 ~250 A rating; default 200)
	// Requested: the last /api/level request, kept across s19volt restarts (a restart used to forget it, and the
	// miner then ran at stock voltage with the trim off until someone asked again)
	Requested int `json:"requested,omitempty"`
	// Paused: mining paused through POST /api/level {"watts": 0} (a thermostat with no heat to ask for), kept across
	// restarts. Any level request resumes through the normal change (the trim comes back after Braiins' stage 4).
	Paused bool `json:"paused,omitempty"`
}

var (
	ccfg     coreConfig
	ccfgPath string

	coreMu     sync.Mutex
	requested  int
	capW       int
	effective  int
	phase      = "idle"
	phaseSince = time.Now()
	targetV    float64
	decisions  []string

	changeReq = make(chan int, 1)

	// trim watchdog (trimWatch): trimOnAt = when the trim last came on for a level (zero = off); trimHeldAt = when
	// it was taken off because Braiins left stage 4 (zero = not held). A held trim comes back (trimLoop) after a
	// stage-4 round after trimHeldAt with every board hashing. Guarded by coreMu.
	trimOnAt, trimHeldAt time.Time
	fanStart             int // a level's base fan for the fan rule to start from (changeLevel -> fanLoop); guarded by coreMu

	fanSt = fanRule{pct: -1} // the fan rule's state (fanLoop only)
	capSt = struct {
		recent        []float64
		off, up, down time.Time
	}{}
)

func loadCoreConfig(path string) {
	ccfgPath = path
	ccfg = coreConfig{Fan: "shadow", Cap: "shadow", Trim: "shadow", Power: "live", Mode: "manual", FanMin: 15, FanMax: 30, CapMax: 2200, TrimCap: 100, MaxAmps: 200}
	if b, err := os.ReadFile(path); err == nil {
		if err = json.Unmarshal(b, &ccfg); err != nil {
			log.Printf("core: bad %s: %v", path, err)
		}
	} else {
		log.Printf("core: no %s (%v) — defaults, no level table", path, err)
	}
	capW = ccfg.CapMax
}

func note(format string, a ...interface{}) {
	msg := fmt.Sprintf(format, a...)
	s := time.Now().Format("15:04:05 ") + msg
	log.Print("core: " + s)
	coreMu.Lock()
	decisions = append(decisions, s)
	if len(decisions) > 100 {
		decisions = decisions[len(decisions)-100:]
	}
	coreMu.Unlock()
	wizEvent("note", "%s", strings.TrimPrefix(msg, "wizard: ")) // the setup monitor's event list (wizard runs only)
}

// minVolts: lowest board voltage allowed at w watts (PSU current limit). Guards against e.g. 3000 W at 7 V.
func minVolts(w int) float64 {
	if ccfg.MaxAmps <= 0 {
		return 0
	}
	return float64(w) / ccfg.MaxAmps
}

func setPhase(p string) {
	coreMu.Lock()
	phase, phaseSince = p, time.Now()
	coreMu.Unlock()
	if p != "idle" && p != "wizard" && p != "change" { // a level change's phases (the wizard's own are stages)
		wizEvent("phase", "level change: %s", p)
	}
}

// ---- table ----

func tableLevels() []int {
	out := []int{}
	for k := range ccfg.Levels {
		if n, err := strconv.Atoi(k); err == nil {
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out
}

func entryFor(w int) levelEntry {
	e := ccfg.Levels[strconv.Itoa(w)]
	if e.B == "" {
		e.B = "123"
	}
	return e
}

// highest table level <= w (lowest level if none)
func floorLevel(w int) int {
	lv := tableLevels()
	if len(lv) == 0 {
		return w
	}
	best := lv[0]
	for _, l := range lv {
		if l <= w {
			best = l
		}
	}
	return best
}

// ---- readings ----

type reading struct {
	ok      bool
	chip    float64            // hottest chip on enabled boards
	rates   map[string]float64 // TH/s (1 min) per enabled board
	enabled string             // e.g. "13"
	target  int                // bosminer current power target
	mining  bool
	paused  bool
	volts   float64            // mean of enabled boards (> 1 V)
	bvolts  map[string]float64 // per enabled board (> 1 V)
	minRate float64
}

func read() reading {
	r := reading{rates: map[string]float64{}, bvolts: map[string]float64{}}
	raw, err := bos("GET", "/miner/hw/hashboards", nil)
	if err != nil {
		return r
	}
	var hb struct {
		Hashboards []map[string]interface{} `json:"hashboards"`
	}
	if json.Unmarshal(raw, &hb) != nil {
		return r
	}
	r.minRate = math.Inf(1)
	sum := 0.0
	for _, b := range hb.Hashboards {
		id, _ := b["id"].(string)
		if en, _ := b["enabled"].(bool); !en {
			continue
		}
		r.enabled += id
		ths := num(b, "stats", "real_hashrate", "last_1m", "gigahash_per_second") / 1000
		r.rates[id] = ths
		sum += ths
		if ths < r.minRate {
			r.minRate = ths
		}
		if c := num(b, "highest_chip_temp", "temperature", "degree_c"); c > r.chip {
			r.chip = c
		}
	}
	if len(r.rates) == 0 {
		r.minRate = 0
	}
	r.mining = sum > 1
	// The CONFIGURED target (what PUT /performance/power-target sets) comes from /performance/mode. The tuner state's
	// current_target lags: it is null while Braiins tunes from scratch and keeps the OLD target while paused until the
	// new tune starts (found on the first wizard runs), so it is only a fallback.
	if raw, err = bos("GET", "/performance/mode", nil); err == nil {
		r.target = parseModeTarget(raw)
	}
	if r.target == 0 {
		if raw, err = bos("GET", "/performance/tuner-state", nil); err == nil {
			r.target = int(num(raw, "mode_state", "powertargetmodestate", "current_target", "watt"))
		}
	}
	if v, ok := voltsMap()["boards"].(map[string]float64); ok {
		s, n := 0.0, 0
		for b, x := range v {
			if x > 1 { // a disabled board reads 0 V
				r.bvolts[b] = x
				s += x
				n++
			}
		}
		if n > 0 {
			r.volts = s / float64(n)
		}
	}
	stMu.Lock()
	r.paused = paused
	stMu.Unlock()
	r.ok = true
	return r
}

func trimNow() float64 {
	if drv == nil {
		return 0
	}
	v, _ := drv.Target()
	return v
}

func setTrim(p float64) error {
	if drv == nil {
		return errors.New("no trim driver")
	}
	return drv.Set(p)
}

// trimOffNow drops the drive to 0 at once (no glide): only right before bosminer stops or restarts, so the PWM is
// quiet before bosminer drives the boards' reset lines (they share the GPIO register with the trim pin).
func trimOffNow() {
	if drv != nil {
		drv.SetNow(0)
	}
}

// setup trim pace: every wizard / calibration / level-change move glides 5 % per 2 s, both directions (was 10 s;
// the 470 uF capacitor already turns any drive step into a ~2 s voltage glide, and the glide keeps its 60 % board check)
const (
	paceStep  = 5.0
	paceDelay = 2 * time.Second
)

var errAborted = errors.New("aborted")

func plainSleep(d time.Duration) bool { time.Sleep(d); return true }

// rampTrimS: the one trim glide. sleep returning false (a stop request) ends it with wizStopped.
func rampTrimS(p, step float64, delay time.Duration, abort func() bool, sleep func(time.Duration) bool) error {
	for i := 0; i < 200; i++ {
		c := trimNow()
		if math.Abs(c-p) < 0.01 {
			return nil
		}
		if abort != nil && abort() {
			return errAborted
		}
		if err := setTrim(nextTrim(c, p, step)); err != nil {
			return err
		}
		if !sleep(delay) {
			return wizStopped{}
		}
	}
	return errors.New("ramp did not converge")
}

// glide: a setup trim move at the setup pace. Moves DOWN are never interrupted by a stop request (they end at a
// safer voltage); moves up stop when sleep says so. abort (optional) ends the move early.
func glide(p float64, sleep func(time.Duration) bool, abort func() bool) error {
	p = math.Max(0, math.Min(ccfg.TrimCap, p))
	from := trimNow()
	if p < from {
		sleep = plainSleep
	}
	logIt, v0 := math.Abs(from-p) >= 0.01 && wizRunning(), 0.0 // the setup monitor's event list
	if logIt {
		v0 = read().volts
	}
	err := rampTrimS(p, paceStep, paceDelay, abort, sleep)
	if logIt {
		wizEvent("glide", "%s", glideText(from, trimNow(), v0, read().volts, err))
	}
	return err
}

// glideText: one trim glide for the event list, e.g. "trim 0 → 50 %, 11.82 → 11.21 V".
func glideText(from, to, v0, v1 float64, err error) string {
	s := fmt.Sprintf("trim %.0f → %.0f %%, %.2f → %.2f V", from, to, v0, v1)
	if err != nil {
		s += " (ended early: " + err.Error() + ")"
	}
	return s
}

// glideZero: back to stock voltage at the setup pace, whatever happens.
func glideZero() {
	if err := glide(0, plainSleep, nil); err != nil {
		note("glide to 0 %%: %v", err)
	}
}

// ---- power change (one at a time, from the worker) ----

// While a setup run is stopping (stopping()), it returns false within a second: a stop is never held up by a wait
// (a stop during a 30-min Braiins wait kept the run going for over 10 min once). waitUp is the same without the
// stop check, for the short waits a safe exit needs (bosminer back up after a restart).
func waitFor(timeout, every time.Duration, cond func() bool) bool {
	return waitLoop(timeout, every, cond, func() bool { return stopping() || preemptFlag.Load() })
}

func waitUp(timeout, every time.Duration, cond func() bool) bool {
	return waitLoop(timeout, every, cond, func() bool { return false })
}

// waitLoop: cond every `every` until timeout; abort is checked at least every waitSlice (then false).
func waitLoop(timeout, every time.Duration, cond, abort func() bool) bool {
	t0 := time.Now()
	for time.Since(t0) < timeout {
		if abort() {
			return false
		}
		if cond() {
			return true
		}
		for end := time.Now().Add(every); time.Now().Before(end); {
			if abort() {
				return false
			}
			time.Sleep(min(waitSlice, time.Until(end)))
		}
	}
	return false
}

// waitSlice: how often a wait checks for a stop.
const waitSlice = time.Second

// errNotHashing: the hashing gate failed after a change (a board below the expected rate): the miner is at the new
// target at stock voltage. The level table keeps running it; the wizard must recover the boards first.
var errNotHashing = errors.New("a board is not hashing after the change")

func changeLevel(w int) error {
	e := entryFor(w)
	t := e.T
	if t == 0 {
		t = w
	}
	// fans before resume: never below the current fan, the level's base fan or the power-matched fan; the base
	// fan alone only once the level's voltage is reached
	set := -1
	before := func() {
		if ccfg.Fan != "live" {
			return
		}
		cur, _ := fanPct().(int)
		if f := preResumeFan(cur, e.Fan, matchFan(t, coreFanMin(w), ccfg.FanMax)); f > cur {
			out, err := fanSet(f)
			note("%d W: fan %d -> %d %% before resume: %v %s", w, cur, f, err, out)
			set = f
		} else {
			set = cur
		}
	}
	reached, err := changeTo(t, e, before)
	if err != nil && !errors.Is(err, errNotHashing) {
		return err
	}
	if reached && e.Fan >= minFan && ccfg.Fan == "live" { // at the level's voltage: its base fan from the setup run
		out, ferr := fanSet(e.Fan)
		note("%d W: base fan %d %%: %v %s", w, e.Fan, ferr, out)
		set = e.Fan
	}
	coreMu.Lock()
	effective = w
	if set > 0 {
		fanStart = set // the fan rule starts from what is set now
	} else if reached && e.Fan >= minFan {
		fanStart = e.Fan // fan mode not live: the rule's own (shadow) state starts from the base fan
	}
	coreMu.Unlock()
	return nil
}

// preResumeFan: the fan to set before resuming after a level change: max(current, base fan, power-matched).
func preResumeFan(cur, base, match int) int {
	f := cur
	if base > f {
		f = base
	}
	if match > f {
		f = match
	}
	return f
}

// matchFan: the power-matched fan for bosminer target w (the fan rule's jump level).
func matchFan(w, min, max int) int {
	return int(math.Min(float64(max), math.Max(float64(min), math.Round(10+15*(math.Max(float64(w), 1000)-1000)/1000))))
}

// changeTo: the burst-free change to power target w with entry e (boards e.B, then trim to e.V; e.V = 0 = stock).
// Used by the level table (changeLevel) and by the setup wizard (any boards, stock voltage). beforeResume (optional)
// runs while paused, right before the resume. Returns whether the entry's voltage was reached (stock entries:
// once hashing), errNotHashing when the hashing gate fails (miner left hashing at stock), or another error.
// An error after our own pause resumes the miner (never left paused by a failed change).
func changeTo(w int, e levelEntry, beforeResume func()) (reached bool, err error) {
	changeStart := time.Now()
	if e.B == "" {
		e.B = "123"
	}
	note("change -> %d W (boards %s, %.2f V)", w, e.B, e.V)
	setPhase("trim to 0")
	coreMu.Lock()
	trimOnAt, trimHeldAt = time.Time{}, time.Time{}
	coreMu.Unlock()
	coreMu.Lock()
	targetV = 0
	coreMu.Unlock()
	wasTrimmed := drv != nil && trimNow() > 0.5
	if drv != nil {
		glideZero()
	}
	if liveChangeOK(e.B) {
		return changeLive(w, e, changeStart, beforeResume, wasTrimmed)
	}
	setPhase("pause")
	if _, err := bos("PUT", "/actions/pause", nil); err != nil {
		return false, fmt.Errorf("pause: %w", err)
	}
	resumed := false
	defer func() {
		if err != nil && !resumed && !errors.Is(err, errNotHashing) {
			if _, rerr := bos("PUT", "/actions/resume", nil); rerr != nil {
				note("%d W: resume after a failed change: %v", w, rerr)
			}
		}
	}()
	waitFor(60*time.Second, 3*time.Second, func() bool { stMu.Lock(); defer stMu.Unlock(); return paused })
	if preemptFlag.Load() {
		return false, errPreempted
	}

	// the board set: read until the API answers (right after a pause a read can fail; previously a failed read
	// skipped this step silently and a "2-board" level ran on 3 boards), switch if needed, then verify it took
	var r reading
	if !waitUp(time.Minute, 3*time.Second, func() bool { r = read(); return r.ok }) {
		return false, fmt.Errorf("boards: hashboards not readable while paused")
	}
	if r.enabled != e.B {
		setPhase("boards " + r.enabled + " -> " + e.B)
		on, off := []string{}, []string{}
		for _, b := range []string{"1", "2", "3"} {
			if strings.Contains(e.B, b) {
				on = append(on, b)
			} else {
				off = append(off, b)
			}
		}
		if _, err := bos("PATCH", "/miner/hw/hashboards", map[string]interface{}{"enable": true, "hashboard_ids": on}); err != nil {
			return false, fmt.Errorf("boards on: %w", err)
		}
		if len(off) > 0 {
			time.Sleep(5 * time.Second)
			if _, err := bos("PATCH", "/miner/hw/hashboards", map[string]interface{}{"enable": false, "hashboard_ids": off}); err != nil {
				return false, fmt.Errorf("boards off: %w", err)
			}
		}
		waitFor(20*time.Second, 20*time.Second, func() bool { return false }) // bosminer restarts (a setup stop ends it)
		var got string
		if !waitUp(2*time.Minute, 5*time.Second, func() bool { x := read(); got = x.enabled; return x.ok && x.enabled == e.B }) {
			return false, fmt.Errorf("boards: asked for %s, Braiins reports %q enabled", e.B, got)
		}
		note("%d W: boards %s enabled (verified)", w, e.B)
	}
	setPhase("power target")
	doneWait := waitingOnBraiins(w, "the power target to be accepted")
	ok := waitFor(3*time.Minute, 10*time.Second, func() bool { // refused for ~1 min after a board restart
		_, err := bos("PUT", "/performance/power-target", map[string]int{"watt": w})
		return err == nil && read().target == w
	})
	doneWait()
	if !ok {
		return false, fmt.Errorf("power target %d not accepted", w)
	}
	setPhase("cool")
	// Braiins will not start hashing above its cooldown line (45 °C): on resume it runs the fans at full speed until
	// the chips are there (~40 s at 5000 rpm on every level change, 2026-12-03). Cooling to just under it here, at the
	// quiet fan, makes Braiins skip that burst.
	waitFor(coolWait, 10*time.Second, func() bool { r := read(); return r.ok && r.chip > 0 && r.chip <= coolToC })
	if preemptFlag.Load() {
		return false, errPreempted
	}
	if beforeResume != nil {
		beforeResume()
	}
	setPhase("resume")
	if _, err := bos("PUT", "/actions/resume", nil); err != nil {
		return false, fmt.Errorf("resume: %w", err)
	}
	resumed = true
	waitFor(3*time.Minute, 5*time.Second, func() bool { stMu.Lock(); defer stMu.Unlock(); return !paused })
	return settleAndTrim(w, e, changeStart, false)
}

// liveChangeOK: the change can be made live (live_change on, not during a setup run, the miner hashing on exactly
// the level's boards).
func liveChangeOK(boards string) bool {
	if !ccfg.LiveChange || setupRunning() {
		return false
	}
	stMu.Lock()
	p := paused
	stMu.Unlock()
	r := read()
	return !p && r.ok && r.mining && r.enabled == boards
}

// changeLive: the new power target while hashing (trim already at 0): Braiins loads its saved tune for the target and
// ramps the clocks live; then the same settle -> hashing gate -> trim ramp as after a resume.
func changeLive(w int, e levelEntry, changeStart time.Time, beforeTarget func(), wasTrimmed bool) (bool, error) {
	if beforeTarget != nil { // fans up first when the new level needs more
		beforeTarget()
	}
	setPhase("power target (live)")
	doneWait := waitingOnBraiins(w, "the power target to be accepted")
	ok := waitFor(3*time.Minute, 10*time.Second, func() bool {
		_, err := bos("PUT", "/performance/power-target", map[string]int{"watt": w})
		return err == nil && read().target == w
	})
	doneWait()
	if !ok {
		return false, fmt.Errorf("power target %d not accepted", w)
	}
	note("%d W: power target set live (no pause)", w)
	return settleAndTrim(w, e, changeStart, wasTrimmed)
}

// settleAndTrim: after the new target is running (resumed, or set live): Braiins settled in stage 4, every board
// hashing, then the trim ramp to the level's drive. Returns whether the level's voltage was reached.
// checkLatch: a live change away from a trimmed level - check for latched chips at stock voltage before trimming.
func settleAndTrim(w int, e levelEntry, changeStart time.Time, checkLatch bool) (bool, error) {
	setPhase("settle")
	// Braiins must have FINISHED its tune for this target before any trim: a stage-4 round logged after this change
	// started, or (25.01) settled in stage 4 at this target (waitStage4). A fresh tune takes ~12 min, more at high
	// power; a saved one loads straight into stage 4, then the settle window (8.5 min) passes.
	if !waitStage4(w, changeStart, 30*time.Minute) {
		if preemptFlag.Load() {
			return false, errPreempted
		}
		if stopping() { // a setup run was stopped while Braiins tuned: leave now
			return false, wizStopped{}
		}
		note("%d W: not settled in stage 4 within 30 min (continuing)", w)
	}
	setPhase("hashing gate")
	gate := float64(w) / 1000 * 2.4
	if !waitFor(5*time.Minute, 10*time.Second, func() bool { r := read(); return r.ok && r.minRate > gate }) {
		note("%d W: a board is below %.1f TH/s after 5 min - staying at stock voltage", w, gate)
		go alert("boards_not_hashing", fmt.Sprintf("at %d W a board is below the expected rate - stock voltage", w))
		return false, errNotHashing
	}
	if checkLatch {
		latchCheck(w, w) // stock-weak lists are kept per Braiins target (one per level)
	}
	if e.V > 0 && e.V < minVolts(w) {
		note("%d W: table voltage %.2f V is below the current limit (%.2f V at %.0f A) - staying at stock", w, e.V, minVolts(w), ccfg.MaxAmps)
		return false, nil
	}
	if e.V <= 0 {
		note("at %d W", w)
		return true, nil
	}
	if drv == nil || ccfg.Trim != "live" { // shadow computes and logs, it never moves the trim
		note("%d W: trim %s - the level's %.2f V (drive %.1f %%) is not applied", w, ccfg.Trim, e.V, e.D)
		return false, nil
	}
	if preemptFlag.Load() {
		return false, errPreempted
	}
	setPhase("trim ramp")
	coreMu.Lock()
	targetV = e.V
	coreMu.Unlock()
	if err := glide(e.D, plainSleep, func() bool { r := read(); return r.ok && r.minRate < gate*0.6 }); err != nil {
		note("%d W: trim ramp stopped (%v) - back to stock", w, err)
		coreMu.Lock()
		targetV = 0
		coreMu.Unlock()
		glideZero()
		return false, nil
	}
	coreMu.Lock()
	trimOnAt = time.Now()
	coreMu.Unlock()
	note("at %d W", w)
	return true, nil
}

func powerWorker() {
	for w := range changeReq {
		if ccfg.Power != "live" {
			note("power change to %d W skipped (power mode %s)", w, ccfg.Power)
			continue
		}
		if !claimChange() { // under coreMu, same lock as setupBegin: never both
			note("power change to %d W dropped (setup running or core busy)", w)
			continue
		}
		if w == 0 {
			if err := pauseMining(); err != nil {
				note("pause failed: %v", err)
				go alert("pause_failed", err.Error())
			}
			setPhase("idle")
			continue
		}
		if err := changeLevel(w); errors.Is(err, errPreempted) {
			note("change to %d W given up: a setup run takes the miner", w)
		} else if err != nil {
			note("change to %d W failed: %v", w, err)
			go alert("power_change_failed", err.Error())
		}
		setPhase("idle")
	}
}

// ask for a change unless one is queued (the newest request wins when the worker frees up)
func requestChange(w int) {
	select {
	case changeReq <- w:
	default:
		select {
		case <-changeReq:
		default:
		}
		changeReq <- w
	}
}

func reconcile() {
	coreMu.Lock()
	req, cp, eff, ph := requested, capW, effective, phase
	coreMu.Unlock()
	if ph != "idle" || setupRunning() || ccfg.Paused || (req == 0 && (ccfg.Mode == "" || ccfg.Mode == "manual")) {
		return
	}
	want := modeLevel(req, cp)
	if want != 0 && want != eff {
		requestChange(want)
	}
}

// modeLevel: the level the current mode wants, never above the cap (0 = nothing to do).
func modeLevel(req, cp int) int {
	lv := tableLevels()
	switch ccfg.Mode {
	case "efficiency":
		best, bestE := 0, math.Inf(1)
		for _, l := range lv {
			if e := ccfg.Levels[strconv.Itoa(l)].E; l <= cp && e > 0 && e < bestE {
				best, bestE = l, e
			}
		}
		if best != 0 {
			return best
		}
	case "max":
		return floorLevel(cp)
	}
	if req == 0 {
		return 0
	}
	return floorLevel(int(math.Min(float64(req), float64(cp))))
}

// ---- loops ----

func idle() bool { coreMu.Lock(); defer coreMu.Unlock(); return phase == "idle" }

func trimLoop() {
	for {
		time.Sleep(20 * time.Second)
		trimBack()
		coreMu.Lock()
		tv := targetV
		coreMu.Unlock()
		if ccfg.Trim == "off" || tv <= 0 || !idle() || drv == nil || setupRunning() {
			continue
		}
		r := read()
		if !r.ok || !r.mining || r.volts <= 0 {
			continue
		}
		cur := trimNow()
		gate := float64(r.target) / 1000 * 2.4 * 0.6
		if cur > 0 && r.minRate < gate {
			note("trim: a board fell below 60%% (%.1f TH/s) - trim to stock", r.minRate)
			if ccfg.Trim == "live" {
				coreMu.Lock()
				targetV = 0
				coreMu.Unlock()
				glideZero()
				go alert("board_dropped", "a board fell below 60 % while trimmed - back to stock")
			}
			continue
		}
		if r.volts < minVolts(r.target) && cur > 0 { // over the PSU current limit: back off regardless of the target
			note("trim: %.2f V at %d W is below the current limit %.2f V - backing off", r.volts, r.target, minVolts(r.target))
			if ccfg.Trim == "live" {
				_ = setTrim(math.Max(0, cur-2))
			}
			continue
		}
		// No voltage chasing: the level's trim LEVEL (drive) from the table is held as it is. A loop
		// that chased the table voltage fought Braiins whenever it moved the PSU, and once it pushed the
		// trim from 36.8 % to 50 % on boards that had stopped hashing (9.03 V read).
	}
}

// trimBack: a trim the watchdog took off comes back at the level's table drive once Braiins has logged a
// stage-4 round after it was taken off and every board hashes (trimLoop calls it every 20 s).
func trimBack() {
	coreMu.Lock()
	held, eff := trimHeldAt, effective
	coreMu.Unlock()
	if held.IsZero() || eff <= 0 || ccfg.Trim != "live" || drv == nil || !idle() || setupRunning() {
		return
	}
	e, ok := ccfg.Levels[strconv.Itoa(eff)]
	if !ok || e.V <= 0 || e.D <= 0 {
		return
	}
	r := read()
	if !r.ok || !r.mining {
		return
	}
	stMu.Lock()
	back := tune.stage4Since(r.target, held)
	stMu.Unlock()
	if !back || r.minRate <= float64(r.target)/1000*2.4 {
		return
	}
	note("trim watchdog: Braiins back in stage 4 at %d W - trim back to the level's %.1f %%", r.target, e.D)
	coreMu.Lock()
	targetV, trimHeldAt = e.V, time.Time{}
	coreMu.Unlock()
	gate := float64(r.target) / 1000 * 2.4
	if err := glide(e.D, plainSleep, func() bool { x := read(); return x.ok && x.minRate < gate*0.6 }); err != nil {
		note("trim watchdog: trim back stopped (%v) - stock voltage", err)
		coreMu.Lock()
		targetV, trimHeldAt = 0, time.Now()
		coreMu.Unlock()
		glideZero()
		return
	}
	coreMu.Lock()
	trimOnAt = time.Now()
	coreMu.Unlock()
}

// trimWatch is the trim watchdog: while the trim is on (outside a setup run) and Braiins leaves stage 4 — a
// retune ("profile failed, retuning"), any stage other than 4 (preheat, threshold voltage, per-chip tuning,
// baseline), or a bosminer restart — the trim goes to 0 AT ONCE. A retune is then stopped: soft reset with the
// level's known-good tune put back while bosminer is off, logged. The trim comes back
// at the next stage-4 round (trimBack). Braiins can only tune well at the voltage it believes it sets; with our trim on, its
// bootstrap fails (seen: 12 failed bootstraps in one morning, 3 more in the evening) and it saves a
// degraded tune. A voltage jump up to stock is harmless; the 470 uF capacitor smooths it over ~2 s.
func trimWatch() {
	for {
		time.Sleep(2 * time.Second)
		if drv == nil || ccfg.Trim != "live" || setupRunning() || !idle() {
			continue
		}
		cur := trimNow()
		coreMu.Lock()
		on := trimOnAt
		coreMu.Unlock()
		if cur <= 0 || on.IsZero() {
			continue
		}
		stMu.Lock()
		pz := paused
		stMu.Unlock()
		if pz { // paused from outside (Braiins UI, another tool): never resume onto a trimmed voltage
			trimOffNow()
			coreMu.Lock()
			targetV, trimOnAt, trimHeldAt = 0, time.Time{}, time.Now()
			coreMu.Unlock()
			note("trim watchdog: mining paused from outside - trim %.1f %% -> 0 at once (back after the next stage-4 round)", cur)
			continue
		}
		stMu.Lock()
		why := watchReason(tune.stage, tune.lastRetune, tune.restartAt, tune.retuneLine, on)
		retune := tune.lastRetune.After(on)
		stMu.Unlock()
		if why == "" {
			continue
		}
		trimOffNow()
		coreMu.Lock()
		targetV, trimOnAt, trimHeldAt = 0, time.Time{}, time.Now()
		eff := effective
		coreMu.Unlock()
		note("trim watchdog: %s - trim %.1f %% -> 0 at once", why, cur)
		if !retune {
			continue // a restart / preheat: the trim comes back at the next stage-4 round (trimBack)
		}
		// Braiins is retuning under our trim: stop it, put the known-good tune back, restart bosminer (log only).
		t := eff
		if e, ok := ccfg.Levels[strconv.Itoa(eff)]; ok && e.T > 0 {
			t = e.T
		}
		if !claimChange() {
			note("trim watchdog: core busy - Braiins' retune not stopped")
			continue
		}
		restored := 0
		err := cleanApply(0, t, cleanOff, func() error {
			n, err := restoreGoodTune(t)
			restored = n
			return err
		})
		setPhase("idle")
		switch {
		case err != nil:
			note("trim watchdog: restoring the %d W tune failed: %v", t, err)
		case restored == 0:
			note("trim watchdog: no known-good tune for %d W - Braiins' new tune kept (trim back once it is in stage 4)", t)
		default:
			note("trim watchdog: Braiins' retune at %d W stopped, saved tune restored, bosminer restarted", t)
		}
		coreMu.Lock()
		trimHeldAt = time.Now()
		coreMu.Unlock()
	}
}

// fanRule is THE fan rule (one implementation): fanLoop runs it in production and, live, while the setup wizard
// runs (chips run at production-like temperature during the tune, bounded by the
// wizard's maximum fan). pct < 0 = unknown (re-read from the fan).
type fanRule struct {
	pct, lastW        int
	recent            []float64
	off, up, down, pw time.Time
}

// fanLim: the bounds and timings the rule works with. capW < 0 = no cap condition (the wizard: the cap loop
// stands down). up / down = least time between moves up / down (down also waits that long after a move up);
// pwHold = no move down this long after a power jump.
type fanLim struct {
	min, max, capW   int
	up, down, pwHold time.Duration
}

// fan rule timings: production (unchanged) and the setup wizard's faster set (the fan must
// settle within a level). Thresholds (74 / 73 rising / 70 °C) are the same for both.
var (
	fanTimesCore = fanLim{up: 2 * time.Minute, down: 3 * time.Minute, pwHold: 10 * time.Minute}
	fanTimesWiz  = fanLim{up: time.Minute, down: time.Minute, pwHold: 3 * time.Minute}
)

// step: one minute of the rule — chips at 74 °C (or 73 and rising) -> +5 % (lim.up apart, up to max); three cool
// readings (<= 70 °C, not rising, cap not binding) -> -2 % (lim.down after any move, lim.pwHold after a power jump);
// off for 10 min -> min; back on or a +300 W jump -> the power-matched fan. Returns the new fan %.
func (f *fanRule) step(mining bool, chip float64, target int, lim fanLim, t time.Time) int {
	match := matchFan(target, lim.min, lim.max)
	jump := f.lastW > 0 && target-f.lastW >= 300
	if f.lastW == 0 {
		f.lastW = target
	}
	p, np := f.pct, f.pct
	if mining {
		f.recent = append(f.recent, chip)
		if len(f.recent) > 3 {
			f.recent = f.recent[len(f.recent)-3:]
		}
	} else {
		f.recent = nil
	}
	wasOff := !f.off.IsZero()
	rec := f.recent
	capOK := lim.capW < 0 || lim.capW >= target
	switch {
	case !mining:
		if f.off.IsZero() {
			f.off = t
		}
		if t.Sub(f.off) >= 10*time.Minute {
			np = lim.min
		}
	case wasOff || (jump && p < match):
		np = match
	case (chip >= 74 || (chip >= 73 && len(rec) >= 2 && rec[len(rec)-1]-rec[len(rec)-2] >= 1)) && p < lim.max && t.Sub(f.up) >= lim.up:
		np = int(math.Min(float64(lim.max), float64(p+5)))
	case len(rec) == 3 && maxf(rec) <= 70 && rec[2] <= rec[0] && capOK && p > lim.min &&
		t.Sub(f.down) >= lim.down && t.Sub(f.up) >= lim.down && t.Sub(f.pw) >= lim.pwHold:
		np = int(math.Max(float64(lim.min), float64(p-2)))
	}
	if mining {
		f.off = time.Time{}
	}
	if jump {
		f.pw = t
	}
	f.lastW = target
	if np > p {
		f.up = t
	} else if np < p {
		f.down = t
	}
	f.pct = np
	return np
}

// fanRulePct: the fan the rule last set or read (-1 = unknown); read by the wizard to re-apply after restarts.
var fanRulePct atomic.Int32

func init() { fanRulePct.Store(-1) }

// fanNow: the rule's current fan, else def.
func fanNow(def int) int {
	if p := int(fanRulePct.Load()); p > 0 {
		return p
	}
	return def
}

// fanOwner: who the rule works for now. The setup wizard: live, minFan..its maximum fan, no cap condition. A
// calibration (setup without the wizard): the rule stands down. Otherwise core.json (fan off = stands down).
func fanOwner() (who string, lim fanLim, act, live bool) {
	if wizRunning() {
		l := fanTimesWiz
		l.min, l.max, l.capW = minFan, wizMaxFan(), -1
		return "wizard", l, true, true
	}
	if setupRunning() {
		return "setup", fanLim{}, false, false
	}
	if ccfg.Fan == "off" {
		return "off", fanLim{}, false, false
	}
	l := fanTimesCore
	coreMu.Lock()
	lvl := effective
	if requested > lvl { // changing up: the floor of the level being changed to (a raise from 500 to 800 W is not a low level)
		lvl = requested
	}
	coreMu.Unlock()
	l.min, l.max, l.capW = coreFanMin(lvl), ccfg.FanMax, capW
	return "core", l, true, ccfg.Fan == "live"
}

func fanLoop() {
	owner := ""
	for {
		time.Sleep(time.Minute)
		who, lim, act, live := fanOwner()
		if who != owner { // new owner: re-read the fan, start fresh
			fanSt.pct, fanSt.recent, owner = -1, nil, who
		}
		if !act {
			continue
		}
		r := read()
		if !r.ok {
			continue
		}
		coreMu.Lock()
		if fanStart > 0 && r.mining { // a level change (or the wizard) set a fan: start from it (no
			fanSt.pct, fanSt.up, fanStart = fanStart, time.Now(), 0 // power-matched jump, no "was off" reset)
			fanSt.off, fanSt.lastW = time.Time{}, 0
		}
		coreMu.Unlock()
		if fanSt.pct < 0 {
			if p, ok := fanPct().(int); ok {
				fanSt.pct = p
			} else {
				fanSt.pct = 20
			}
		}
		p := fanSt.pct
		np := fanSt.step(r.mining, r.chip, r.target, lim, time.Now())
		fanRulePct.Store(int32(np))
		// the real fan is read back every tick: bosminer can move it behind the rule's back (a restart starts at its
		// configured/minimum speed; a write during start-up is not confirmed) - once it sat at 25 % while the
		// rule believed 15 % for a whole level.
		drift := false
		if live && r.mining && np == p {
			if a := fanPWM(); a >= 0 && fanDrifted(a, np) {
				drift = true
				note("fan (%s): fan at %d %%, rule says %d %% - setting it again", who, a, np)
			}
		}
		if np != p || drift {
			if live && r.mining {
				out, err := fanSet(np)
				note("fan (%s) %d -> %d %% (chip %.1f, %d W): %v %s", who, p, np, r.chip, r.target, err, out)
			} else {
				note("fan (%s, %s) %d -> %d %% (chip %.1f, %d W)", who, ccfg.Fan, p, np, r.chip, r.target)
			}
		}
	}
}

// fanDrifted: the real fan is more than 2 % away from the rule's (bosminer's own 2-s bursts at 80 °C are
// shorter than a tick and rarely seen; a re-set then is harmless).
func fanDrifted(actual, rule int) bool { return actual > rule+2 || actual < rule-2 }

// fanRuleStart: the rule continues from fan p (set by the caller) at its next tick.
func fanRuleStart(p int) {
	coreMu.Lock()
	fanStart = p
	coreMu.Unlock()
	fanRulePct.Store(int32(p))
}

func capLoop() {
	for {
		time.Sleep(time.Minute)
		if ccfg.Cap == "off" || setupRunning() {
			continue
		}
		r := read()
		if !r.ok {
			continue
		}
		t := time.Now()
		coreMu.Lock()
		c := capW
		coreMu.Unlock()
		minL := 360
		if lv := tableLevels(); len(lv) > 0 {
			minL = lv[0]
		}
		if r.mining {
			capSt.recent = append(capSt.recent, r.chip)
			if len(capSt.recent) > 5 {
				capSt.recent = capSt.recent[len(capSt.recent)-5:]
			}
			capSt.off = time.Time{}
		} else {
			capSt.recent = nil
			if capSt.off.IsZero() {
				capSt.off = t
			}
		}
		rec := capSt.recent
		nc := c
		switch {
		case !r.mining:
			if t.Sub(capSt.off) >= 10*time.Minute {
				nc = ccfg.CapMax
			}
		case (r.chip >= capHot() || (r.chip >= capHot()-1.5 && len(rec) >= 2 && rec[len(rec)-1]-rec[len(rec)-2] >= 1)) && t.Sub(capSt.down) >= 7*time.Minute:
			nc = int(math.Max(float64(minL), math.Min(float64(c), float64(r.target))-100))
		case len(rec) == 5 && maxf(rec) <= capHot()-2.5 && rec[4] <= rec[0] && maxf(rec)+2.32 <= capHot()-1 && c < ccfg.CapMax &&
			t.Sub(capSt.up) >= 15*time.Minute && t.Sub(capSt.down) >= 15*time.Minute:
			nc = c + 100
		}
		if nc < c {
			capSt.down = t
		} else if nc > c {
			capSt.up = t
		}
		if nc != c {
			note("cap (%s) %d -> %d W (chip %.1f, running %d W)", ccfg.Cap, c, nc, r.chip, r.target)
			if ccfg.Cap == "live" {
				coreMu.Lock()
				capW = nc
				coreMu.Unlock()
				reconcile()
			}
		}
	}
}

func maxf(a []float64) float64 {
	m := math.Inf(-1)
	for _, x := range a {
		m = math.Max(m, x)
	}
	return m
}

// ---- HTTP ----

func authOK(r *http.Request) bool {
	return wcfg.UIPassword == "" || r.Header.Get("X-Auth") == wcfg.UIPassword // no password set = open
}

func handleCore(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if !authOK(r) {
			w.WriteHeader(401)
			jsonOut(w, map[string]interface{}{"ok": false, "error": "wrong or missing password"})
			return
		}
		var req map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if m, ok := req["mode"].(string); ok && (m == "manual" || m == "efficiency" || m == "max") {
			ccfg.Mode = m
			note("mining mode = %s", m)
			go reconcile()
		}
		for k, p := range map[string]*string{"fan": &ccfg.Fan, "cap": &ccfg.Cap, "trim": &ccfg.Trim, "power": &ccfg.Power} {
			if v, ok := req[k].(string); ok && (v == "off" || v == "shadow" || v == "live") {
				*p = v
				note("mode %s = %s", k, v)
			}
		}
		if v, ok := req["latch_every_h"].(float64); ok && v >= -1 && v <= 168 {
			ccfg.LatchEveryH = int(v)
			note("latch check every %d h on live changes", ccfg.LatchEveryH)
		}
		if v, ok := req["live_change"].(bool); ok {
			ccfg.LiveChange = v
			note("live level changes: %v", v)
		}
		if v, ok := req["low_fan_w"].(float64); ok && v >= 0 && v <= 2200 {
			ccfg.LowFanW = int(v)
			note("low fan floor up to %d W", ccfg.LowFanW)
		}
		if v, ok := req["low_fan"].(float64); ok && v >= 5 && v <= 100 {
			ccfg.LowFan = int(v)
			note("low fan floor = %d %% (never above fan_min)", lowFanPct())
		}
		if v, ok := req["cap_hot_c"].(float64); ok && v >= 70 && v <= 90 {
			ccfg.CapHotC = v
			note("cap line = %.1f °C", v)
		}
		if s, _ := req["save"].(bool); s {
			_ = saveCoreConfig("")
		}
	}
	coreMu.Lock()
	defer coreMu.Unlock()
	jsonOut(w, map[string]interface{}{"mode": ccfg.Mode, "modes": map[string]string{"fan": ccfg.Fan, "cap": ccfg.Cap, "trim": ccfg.Trim, "power": ccfg.Power},
		"requested": requested, "cap_w": capW, "cap_hot_c": capHot(), "live_change": ccfg.LiveChange, "latch_every_h": ccfg.LatchEveryH, "low_fan_w": ccfg.LowFanW, "low_fan": lowFanPct(), "effective": effective, "phase": phase,
		"phase_s": int(time.Since(phaseSince).Seconds()), "target_v": targetV, "fan_pct": fanSt.pct,
		"levels": tableLevels(), "table": ccfg.Levels, "decisions": decisions})
}

func handleLevel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !authOK(r) {
		w.WriteHeader(401)
		jsonOut(w, map[string]interface{}{"ok": false, "error": "POST with X-Auth"})
		return
	}
	noteAPICall(r)
	if refuseDuringSetup(w) {
		return
	}
	var req struct {
		Watts int `json:"watts"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || (req.Watts != 0 && (req.Watts < 300 || req.Watts > 3000)) {
		w.WriteHeader(400)
		jsonOut(w, map[string]interface{}{"ok": false, "error": "watts 0 (pause) or 300..3000"})
		return
	}
	if req.Watts == 0 {
		coreMu.Lock()
		ccfg.Paused = true
		coreMu.Unlock()
		if err := saveCoreConfig(""); err != nil {
			note("pause requested (not saved for a restart: %v)", err)
		}
		note("pause requested")
		requestChange(0)
		jsonOut(w, map[string]interface{}{"ok": true, "paused": true})
		return
	}
	coreMu.Lock()
	requested = req.Watts
	ccfg.Requested = req.Watts
	ccfg.Paused = false
	coreMu.Unlock()
	if err := saveCoreConfig(""); err != nil {
		note("requested %d W (not saved for a restart: %v)", req.Watts, err)
	}
	note("requested %d W", req.Watts)
	reconcile()
	jsonOut(w, map[string]interface{}{"ok": true, "effective_target": floorLevel(int(math.Min(float64(req.Watts), float64(capW))))})
}

// saveCoreConfig writes the core config (caller holds no lock); backup = also keep a timestamped copy first.
func saveCoreConfig(backup string) error {
	if backup != "" {
		if old, err := os.ReadFile(ccfgPath); err == nil {
			_ = os.WriteFile(fmt.Sprintf("%s.%s-%d", ccfgPath, backup, time.Now().Unix()), old, 0600)
		}
	}
	coreMu.Lock()
	b, err := json.MarshalIndent(ccfg, "", " ")
	coreMu.Unlock()
	if err != nil {
		return err
	}
	return os.WriteFile(ccfgPath, b, 0600)
}

func setupCore(path string) {
	loadCoreConfig(path)
	wizLoad()
	go restoreAfterRestart() // stopped during the fixed test profile: Braiins' tuner back
	go fanGuard()            // fans held at their speed through every bosminer stop/start (fanhold.go)
	loadChips()
	// Nothing counts as applied after a restart: the trim loop only runs after the core's own change, so a saved
	// request goes through the normal apply (pause, cool, change, resume) and the trim comes back on. Previously
	// effective was bosminer's current target, so a request for the same target changed nothing and
	// the trim stayed off.
	effective = 0
	coreMu.Lock()
	requested = ccfg.Requested
	coreMu.Unlock()
	http.HandleFunc("/api/core", handleCore)
	http.HandleFunc("/api/level", handleLevel)
	http.HandleFunc("/api/heater", handleHeater)
	http.HandleFunc("/api/calibrate", handleCalibrate)
	http.HandleFunc("/api/wizard", handleWizard)
	http.HandleFunc("/api/wizard/chips", handleWizardChips)
	go powerWorker()
	go trimLoop()
	initGoodTunes() // the known-good tune copies the watchdog restores from (profile.go)
	go trimWatch()  // trim to 0 at once whenever Braiins leaves stage 4; a retune is stopped and the tune restored
	go fanLoop()
	go capLoop()
	bt := 0
	if r := read(); r.ok {
		bt = r.target
	}
	note("core up: fan %s, cap %s, trim %s, power %s, %d levels, bosminer at %d W, requested %d W", ccfg.Fan, ccfg.Cap, ccfg.Trim, ccfg.Power, len(ccfg.Levels), bt, requested)
	switch {
	case ccfg.Paused:
		go func() { time.Sleep(20 * time.Second); requestChange(0) }() // a saved pause holds after a restart
	case requested > 0:
		go func() { time.Sleep(20 * time.Second); reconcile() }() // the saved request, once the loops run
	}
}

// parseModeTarget: the configured power target from GET /performance/mode
// ({"tunermode":{"target":{"powertarget":{"power_target":{"watt":2200}}}}}, verified on BOS+ 26.11).
func parseModeTarget(raw json.RawMessage) int {
	return int(num(raw, "tunermode", "target", "powertarget", "power_target", "watt"))
}

// watchReason: why the trim (on since on) must come off now, "" = it may stay. stage = Braiins' current tuner
// stage (0 = unknown / just restarted), retune / restart = its last retune line and bosminer start.
func watchReason(stage int, retune, restart time.Time, retuneLine string, on time.Time) string {
	switch {
	case restart.After(on):
		return "bosminer restarted"
	case retune.After(on):
		return "Braiins is retuning (" + retuneLine + ")"
	case stage != 0 && stage != 4:
		return fmt.Sprintf("Braiins left stage 4 (now stage %d)", stage)
	}
	return ""
}
