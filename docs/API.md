# HTTP API

`s19volt` listens on port **8090** (`-port`) on all interfaces. Answers are JSON.

**Authentication.** Calls marked **X-Auth** need the controls password (`ui_password` in `web.json`) in the
`X-Auth` header. With no password set, they are open to anyone on the LAN. Every other call is read-only and open,
like bosminer's own interfaces. A wrong or missing password answers `401`.

**Setup running.** While the setup wizard or a calibration sweep runs, `POST /api/level`, `POST /api/control` and
the wizard's listen test answer `409 {"ok": false, "error": "setup running"}`.

## For a thermostat

| Call | Auth | What |
|---|---|---|
| `POST /api/level` `{"watts": N}` | X-Auth | Request a level, N from 300 to 3000: rounded **down** to a table level, never above the temperature cap (below the lowest level: the lowest level). Reply: `{"ok": true, "effective_target": L}`. Saved across restarts. A request while paused resumes. Only `POST` (anything else answers 401). |
| `POST /api/level` `{"watts": 0}` | X-Auth | Pause mining: trim to 0 first, then Braiins pauses. Saved across restarts until the next level request. Reply: `{"ok": true, "paused": true}`. |
| `GET /api/heater` | — | `levels` (the table: `level`, estimated `wall` watts, Braiins `target`, lowest first), `effective` (running level, 0 = paused, none or changing), `requested`, `cap_w`, `cap_level` (highest level the cap allows), `paused`, `phase` (`idle` = no change running; `wizard` / `calibrate` during a setup), `mining`, `ok`, `boards` (enabled boards, e.g. `"123"`). Keep no copy of the table in the thermostat: read it here. |

Level changes are queued: one at a time, the newest request wins. With `power` off in `core.json`, requests are
logged and skipped.

## Core

| Call | Auth | What |
|---|---|---|
| `GET /api/core` | — | `mode`, `modes` (`fan`, `cap`, `trim`, `power`), `requested`, `cap_w`, `cap_hot_c`, `effective`, `phase`, `phase_s`, `target_v`, `fan_pct` (the fan rule's), `levels`, `table` (the full level table), `decisions` (last 100 log lines). |
| `POST /api/core` | X-Auth | Any of: `"mode": "manual" \| "efficiency" \| "max"`; `"fan"`, `"cap"`, `"trim"`, `"power"`: `"off" \| "shadow" \| "live"`; `"cap_hot_c": 70..90`; `"save": true` to write `core.json` (else the change lasts until the next restart). Answers like `GET`. |

## Heater page

| Call | Auth | What |
|---|---|---|
| `GET /` | — | the heater page (`index.html`); `GET /setup.html` the setup wizard |
| `GET /api/status` | — | everything the page shows: bosminer stats, hashboards, cooling, tuner state, board voltages, fan, trim, power target and estimated wall watts, controller (`setup` / `api` / `manual`), events. Cached 4 s. |
| `GET /api/history` | — | 30-s samples of the last 24 h (in memory): TH/s, target, hottest chip, mean board volts, trim, paused |
| `GET /api/trim` | — | live trim state: `available`, `target`, `applied`, `cap`, `duty_measured` (what the PWM really produced), `worst_late_us`, `pwm_priority` |
| `POST /api/control` | X-Auth | Manual test controls, `{"action": ...}`: `"power"` + `"watts"` (360–2200: sets Braiins' power target directly, no trim handling); `"boards"` + `"boards": ["1","3"]` (boards to keep on; bosminer restarts); `"fan"` + `"pct"` (15–100); `"trim"` + `"pct"` (0..`trim_cap`); `"pause"`, `"resume"` (Braiins' own). Errors answer 400 or 502. |

The heater page sends `X-S19-Page: 1`, so its calls do not count as an external controller in the banner.

## Setup wizard

| Call | Auth | What |
|---|---|---|
| `GET /api/wizard` | — | run state, tuned-levels table, drive fits, Braiins tuner state, live step, defaults, limits, resume summary. With `?min_w=&max_w=&step_w=&fewer=1&max_fan=` it adds the time estimate (and, for a saved run, what an extend would add; `&chip=` for its chip target). |
| `GET /api/wizard/chips` | — | indexes of the levels with chip data; `?level=<index>` that level's chip snapshots |
| `POST /api/wizard` `{"action": "start", ...}` | X-Auth | Start a run. Inputs: `min_w`, `max_w`, `step_w`, `max_fan`, `chip_target`, `fewer_boards`, `reset_tunes` (must be `true`), `margin_v`. See [WIZARD.md](WIZARD.md#inputs-what-you-want). |
| `POST /api/wizard` `{"action": "resume", "redo_prep": false}` | X-Auth | Resume a stopped or interrupted run (`redo_prep`: run the preparation again). |
| `POST /api/wizard` `{"action": "extend", ...}` | X-Auth | Continue a saved run with a new `min_w` / `max_w` / `step_w` / `fewer_boards`. |
| `POST /api/wizard` `{"action": "stop"}` | X-Auth | Stop the run (or a calibration) safely. |
| `POST /api/wizard` `{"action": "apply"}` | X-Auth | Write the finished rows into the level table now (each level does this itself when it finishes). |
| `POST /api/wizard` `{"action": "clear_levels", "levels": [{"watts": W, "boards": "123"}]}` | X-Auth | Send finished levels of a saved run back to waiting. |
| `POST /api/wizard` `{"action": "clear_all"}` | X-Auth | Wipe the saved run (not the level table, not Braiins' tunes or backups). |
| `POST /api/wizard` `{"action": "listen", "fan": N}` | X-Auth | Fans at N % for 30 s, then back. |

Refusals answer `{"ok": false, "error": "..."}`, e.g. `core busy (...)` when another change or setup runs.

## Calibration sweep

| Call | Auth | What |
|---|---|---|
| `GET /api/calibrate` | — | the current or last run and the list of saved runs; `?file=NAME` one saved run |
| `POST /api/calibrate` `{"action": "start", "start": 30, "stop": 75, "step": 0.25, "settle": 6, "reads": 3, "hash_limit": 0.6}` | X-Auth | Sweep the trim at the running level (values shown are the defaults). The step may not outpace 5 % per 2 s. Results in `/etc/s19volt/calib/`. |
| `POST /api/calibrate` `{"action": "stop"}` | X-Auth | Stop it; the trim glides back to 0. |

## Low-level

| Call | Auth | What |
|---|---|---|
| `GET /status` | — | the PSU setpoint read over I2C (`code`, `volts`), uptime, last events |
| `GET /state` | — | bosminer log tracking: `last_set_age_s`, `last_round_age_s`, `last_round_target_w`, `last_settled_age_s`, `paused` |
| `GET /volts` | — | board stack voltages from bosminer's metrics: `boards`, `mean`, `min` (503 if not available) |

There are no other routes. Manual fan and trim settings go through `POST /api/control`.
