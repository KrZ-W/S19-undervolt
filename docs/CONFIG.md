# Configuration files

Both files live in `/etc/s19volt/` on the miner (mode 600). Paths can be changed with `-corecfg` and `-webcfg`.
`s19volt` reads them at start; `core.json` is also written by `s19volt` itself (level requests, pause, mode changes
with `"save": true`, the setup wizard). Edit it by hand only with the service stopped
(`/etc/init.d/s19volt stop`), or your edit is overwritten.

## core.json

The loop modes, limits and the level table. A reinstall keeps it. [`core.example.json`](../core.example.json) shows
the format with a fresh install's modes.

| Field | Default | Meaning |
|---|---|---|
| `mode` | `manual` | mining mode: `manual` (the level comes from `/api/level`), `efficiency` (lowest-J/TH level under the cap), `max` (highest level under the cap) — see [OPERATION.md](OPERATION.md#mining-modes) |
| `power` | installer: `off` | `off` \| `live`: level changes from `/api/level`, the mode and the cap |
| `trim` | installer: `off` | `off` \| `shadow` \| `live`: trim ramp after a change, trim loop, trim watchdog |
| `fan` | installer: `live` with live fan control, else `shadow` | `off` \| `shadow` \| `live`: the fan rule |
| `cap` | installer: `shadow` | `off` \| `shadow` \| `live`: the chip-temperature cap |
| `fan_min` | 15 | lowest fan % for the fan rule (the wizard sets 15) |
| `live_change` | false | level changes on the same boards set the new target while hashing, no pause (see OPERATION) |
| `latch_every_h` | 6 | hours between latch checks on live changes (-1 = every change) |
| `low_fan_w` | 0 (off) | levels at or below this many watts may run the fan down to `low_fan` instead of `fan_min` |
| `low_fan` | 10 | the fan floor for those levels (never above `fan_min`) |
| `fan_max` | 30 | highest fan % for the fan rule (the wizard sets its maximum fan) |
| `cap_max` | 2200 | highest level the cap allows when chips are cool (W) |
| `cap_hot_c` | 82 | the cap's line in °C (0 or missing = 82; `POST /api/core` accepts 70–90) |
| `trim_cap` | 100 | highest trim drive % any control may set |
| `max_amps` | 200 | current limit: never trim below `watts ÷ max_amps` volts (the APW12 is rated ~250 A). Do not raise it. |
| `requested` | — | the last `/api/level` request (W), written by `s19volt`, re-applied after a restart |
| `paused` | — | `true` after `/api/level {"watts": 0}`, written by `s19volt`, holds across restarts |
| `levels` | `{}` | the level table, keyed by level watts (see below) |

When `core.json` is missing, `s19volt` starts with: `fan` / `cap` / `trim` shadow, `power` live, `mode` manual and
no level table. The installer always writes one with the safe-start modes.

### Level entries

The setup wizard writes these. The key is the level: estimated wall watts.

| Field | Meaning |
|---|---|
| `v` | board voltage at this level's drive (0 or missing = stock voltage, no trim) |
| `d` | trim drive % the level runs at (the ramp target; held as is) |
| `b` | boards on, e.g. `"13"`; missing = `"123"` |
| `t` | Braiins power target for this level (0 or missing = the level's watts). Braiins spreads its target over all 3 boards, so a 1- or 2-board level needs about target × 3 / boards; the wizard sets it. |
| `e` | estimated J/TH at `v` (used by the `efficiency` mode; 0 = unknown) |
| `w` | estimated wall watts at `v` |
| `s` | estimated J/TH at stock voltage (same boards and target) |
| `sw` | estimated wall watts at stock voltage |
| `f` | clock factor the wizard applied to Braiins' saved tune for `t` (information; the clocks live in the tune) |
| `fan` | the level's starting fan % (the fan rule's fan when the wizard finished the level) |

`core.example.json` holds only 3-board rows. Fewer-board rows need a matching `t` and Braiins tunes from the setup
wizard; let the wizard create them ([WIZARD.md](WIZARD.md)).

## web.json

Logins for the web side. The installer rewrites it from your answers on every run.

| Field | Meaning |
|---|---|
| `bos_user` | Braiins API user (default `root`) |
| `bos_pass` | Braiins API password |
| `ui_password` | controls password, sent as `X-Auth` (empty = controls open on the LAN) |
| `levels` | the power list of the heater page's **Power** test control (the installer writes `[]`; applying a wizard table fills it until the next restart) |

## Command-line flags

Set in `/etc/init.d/s19volt` by the installer.

| Flag | Default | Meaning |
|---|---|---|
| `-port` | 8090 | HTTP port |
| `-corecfg` | `/etc/s19volt/core.json` | core config |
| `-webcfg` | `/etc/s19volt/web.json` | web config |
| `-alert` | empty | URL for health alerts ([OPERATION.md](OPERATION.md#alerts)) |
| `-webhook` | empty | URL for bosminer log events |
| `-wallet` | empty | payout wallet/account every pool user must contain |
| `-log` | `/var/log/bosminer/bosminer.log` | bosminer log to follow |
| `-nobus` | false | do not open the PSU I2C bus (UI development off the miner) |

## Other files s19volt writes

| Path | What |
|---|---|
| `/etc/s19volt/wizard.json`, `wizard-chips.json` | the saved setup run and its chip data |
| `/etc/s19volt/backup/` | Braiins' saved tunes moved aside by the wizard |
| `/etc/s19volt/calib/` | calibration sweep results |
