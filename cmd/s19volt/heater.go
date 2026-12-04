package main

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"time"
)

// Thermostat side of the core: pause through the level API, and one small read for a thermostat (Home Assistant
// polls it). The level table lives here only; a thermostat reads it instead of keeping a copy.

// pauseMining: trim to 0 (gliding), then Braiins paused. effective = 0, so the next level request goes through the
// full change and resumes. Caller holds the change claim.
func pauseMining() error {
	setPhase("trim to 0")
	coreMu.Lock()
	targetV, trimOnAt, trimHeldAt = 0, time.Time{}, time.Time{}
	coreMu.Unlock()
	if drv != nil {
		glideZero()
	}
	setPhase("pause")
	// right after a power-on bosminer's API is not up yet (gRPC "No such file or directory"): retry until it answers,
	// and skip the call when bosminer already reports itself paused (it keeps a pause across its own restart)
	var perr error
	if !waitFor(3*time.Minute, 10*time.Second, func() bool {
		stMu.Lock()
		p := paused
		stMu.Unlock()
		if p {
			return true
		}
		_, perr = bos("PUT", "/actions/pause", nil)
		return perr == nil
	}) {
		if perr == nil {
			perr = errors.New("bosminer did not answer within 3 min")
		}
		return fmt.Errorf("pause: %w", perr)
	}
	waitFor(60*time.Second, 3*time.Second, func() bool { stMu.Lock(); defer stMu.Unlock(); return paused })
	coreMu.Lock()
	effective = 0
	coreMu.Unlock()
	note("paused (trim 0)")
	return nil
}

type heaterLevel struct {
	Level  int `json:"level"`  // what to request
	Wall   int `json:"wall"`   // estimated wall watts at this level (setup run)
	Target int `json:"target"` // Braiins power target behind it
}

// heaterLevels: the table as a thermostat needs it, lowest first.
func heaterLevels(t map[string]levelEntry) []heaterLevel {
	out := []heaterLevel{}
	for k, e := range t {
		l, err := strconv.Atoi(k)
		if err != nil || l <= 0 {
			continue
		}
		h := heaterLevel{Level: l, Wall: int(math.Round(e.W)), Target: e.T}
		if h.Wall <= 0 {
			h.Wall = l
		}
		if h.Target <= 0 {
			h.Target = l
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Level < out[j].Level })
	return out
}

// GET /api/heater: levels, the level running (0 = none / paused / changing), the request, the temperature cap
// (as the highest level it allows), pause state, phase, whether Braiins is hashing and which boards are enabled.
func handleHeater(w http.ResponseWriter, r *http.Request) {
	rd := read()
	coreMu.Lock()
	lv := heaterLevels(ccfg.Levels)
	eff, req, cp, pz, ph := effective, requested, capW, ccfg.Paused, phase
	coreMu.Unlock()
	capLevel := 0 // the highest level the cap allows (no cap yet: the top level)
	if len(lv) > 0 {
		capLevel = lv[len(lv)-1].Level
		if cp > 0 {
			capLevel = floorLevel(cp)
		}
	}
	jsonOut(w, map[string]interface{}{
		"levels": lv, "effective": eff, "requested": req, "cap_w": cp, "cap_level": capLevel,
		"paused": pz, "phase": ph, "mining": rd.ok && rd.mining, "ok": rd.ok,
		"boards": rd.enabled, // enabled hashboards, e.g. "123" (per-board alerts look only at these)
	})
}
