# Daily operation

How `s19volt` runs the miner once the level table exists: the heater page, the loop modes, level changes, the trim,
the fan rule, the temperature cap and pausing. The HTTP calls are in [API.md](API.md), the settings in
[CONFIG.md](CONFIG.md).

## The core in one paragraph

A thermostat (or you) only says **which level**: `POST /api/level {"watts": N}`. `s19volt` runs the highest table
level at or below both the request and the temperature cap, changes levels without voltage bursts, holds the trim,
drives the fans and steps the level down when chips run hot. Pausing goes through `s19volt` too, so the boards never
restart on a trimmed voltage.

## Loop modes

Each loop has a mode in `core.json`, changeable at run time with `POST /api/core` (saved with `"save": true`):

| Loop | Key | Modes |
|---|---|---|
| power changes (from `/api/level`, the mode and the cap) | `power` | `off` (requests are logged and skipped) or `live` |
| trim | `trim` | `off` (no trim), `shadow` (computes and logs the level's drive; never moves the trim), `live` |
| fan rule | `fan` | `off`, `shadow` (computes and logs), `live` (sets the fans) |
| temperature cap | `cap` | `off`, `shadow` (computes and logs), `live` (changes the level) |

### Turning it on

A fresh install starts with power and trim off ([INSTALL.md, Safe start](INSTALL.md#safe-start)). The wizard writes
the level table but does not change these modes. Once the table is there, turn them on (add
`-H 'X-Auth: <password>'` if you set a controls password):

```
curl -X POST http://<miner-ip>:8090/api/core -H 'Content-Type: application/json' \
  -d '{"power": "live", "trim": "live", "cap": "live", "save": true}'
```

Fan control is already live if you chose live fan control at install. Then request a level (below).

## Mining modes

Set on the heater page (**Mode**) or with `POST /api/core {"mode": ..., "save": true}`:

- **Manual** (default): the level comes from `POST /api/level` (a thermostat) — never above the cap.
- **Maximum efficiency** (`efficiency`): the level with the lowest estimated J/TH under the cap.
- **Maximum power the cooling allows** (`max`): the highest table level under the cap.

## Requesting a level

```
curl -X POST http://<miner-ip>:8090/api/level -H 'Content-Type: application/json' -d '{"watts": 800}'
```

- N from 300 to 3000. It is rounded **down** to a table level, never above the cap. Below the lowest level, the
  lowest level runs (more than asked). The reply carries `effective_target`.
- The request is saved in `core.json` (`requested`) and re-applied after an `s19volt` restart, through a full change.
- `{"watts": 0}` pauses mining (see [Pausing](#pausing)).
- Each table level runs Braiins at its own power target (`t`), which can differ from the level's name: the level is
  the estimated wall power, the target is what Braiins is asked for.

### A level change

One change at a time, the newest request wins:

1. trim to 0 (glide, 5 % per 2 s);
2. pause Braiins;
3. switch boards if the level uses other boards (bosminer restarts, ~1 min), then read back and verify the enabled
   boards;
4. set the power target (retried up to 3 min until Braiins accepts it);
5. cool: wait until the hottest chip is at or below 44 °C (at most 8 min) - just under Braiins' 45 °C start-up
   cooldown line, so Braiins does not run the fans at full speed on resume;
6. fans: never below the current fan, the level's fan or the power-matched fan;
7. resume, then wait until Braiins has settled in stage 4 at the new target (at most 30 min): every board's voltage
   steady for one stage-4 round (8.5 min) after a fresh tune, or for 2 minutes when Braiins loaded a saved tune for
   the target in normal operation (the setup wizard always waits the whole round; with a saved tune Braiins goes
   straight to the saved clocks and does not move its PSU voltage; the wait runs at stock
   voltage, 17-36 % more power for the same work, so it is kept short);
8. hashing gate: every board above 2.4 TH/s per 1000 W of target within 5 min, else the level stays at stock voltage
   and an alert is sent;
9. trim glide to the level's drive (stopped, back to stock, if a board falls below 60 % of the gate on the way);
10. the level's fan from the setup run.

**Live changes** (`live_change: true` in `core.json`, testing since December 2026): when the new level uses the same
boards and the miner is hashing, the trim glides to 0, the new power target is set while hashing (Braiins loads its
saved tune and ramps the clocks live), then the same settle -> hashing gate -> trim ramp as after a resume. No pause,
no cooldown: the heat never stops. A change of board set, and the setup wizard, always use the pause sequence.

**Latch check** (live changes only): a chip can only latch while undervolted, and a live change does not reset the
boards. So after a live change away from a trimmed level, once Braiins has settled at stock voltage, the core measures
each chip's work for 5 minutes. Chips that are weak (work per MHz below 60 % of their board's median) and not known to
be weak at stock on this level count as latched: one soft reset (pause -> cool to 44 °C -> resume -> settle), then a
second measurement. Chips still weak after the reset are weak at stock, not latched: they are remembered for the level
(`stock_weak` in `core.json`) and never trigger a reset again. After a stock-voltage level (1900 W and up, or any
change from stock) nothing can have latched, so there is no check. The check costs 5 minutes at stock voltage, so it runs at most every
`latch_every_h` hours (default 6; -1 = on every such change); the first such change after a restart always checks.

A level whose voltage is below `watts ÷ max_amps` runs at stock voltage.

## The trim in daily use

- **Trim loop** (every 20 s): holds the level's table drive. It does not chase the board voltage. A board that falls
  below 60 % of its expected rate sends the trim to stock (and an alert); a voltage below the current limit backs the
  trim off.
- **Trim watchdog** (every 2 s): when Braiins leaves stage 4, retunes or restarts, or the miner is paused from
  outside, the trim goes to 0 at once. A Braiins retune under the trim is stopped: soft reset with the level's
  known-good saved tune put back. The trim comes back at the level's drive once Braiins is back in stage 4 at the
  target and every board hashes.
- When `s19volt` stops, the pin goes LOW (stock voltage) before it exits.

## Fan rule

One rule, used in daily operation and (with faster timings) by the setup wizard. It needs Braiins' fan mode on
manual ([INSTALL.md, Live fan control](INSTALL.md#live-fan-control)). Every minute:

- hottest chip at 74 °C, or 73 °C and rising by 1 °C or more → up 5 % (at most every 2 min, up to `fan_max`);
- three readings at or below 70 °C, not rising, cap not holding the level → down 2 % (at least 3 min after any move,
  10 min after a power jump; not below `fan_min`);
- mining stopped for 10 min → `fan_min`; mining again, or a power raise of 300 W or more → the power-matched fan
  (10 % at 1000 W target and below, +15 % per 1000 W above, within `fan_min`..`fan_max`);
- the real fan is read back every minute and set again if it drifted more than 2 %.

The thresholds (74 / 73 / 70 °C) are fixed in the code. The wizard's chip-temperature input does not change them.
Low levels can run quieter: with `low_fan_w` set (for example 700), levels at or below it use `low_fan` (10 %) as
the floor instead of `fan_min`. On the test miner, 300-700 W at 10 % ran 1.5-1.8 °C warmer with no chip dropping or
latching; at 800-1000 W chips started to drop, so those keep 15 %.

`fan_min` / `fan_max` come from `core.json` (the wizard sets them to 15 % and its maximum fan). During a soft reset
or any bosminer restart, `s19volt` holds the fans at their speed while bosminer is down.

## Temperature cap

Every minute, while mining:

- hottest chip at the cap line (`cap_hot_c`, default 82 °C), or 1.5 °C below it and rising by 1 °C or more → the
  cap goes 100 W below the running target (not below the lowest level; at most every 7 min);
- the last 5 readings all at least ~3.3 °C below the line and not rising, 15 min after any move → the cap goes up
  100 W (up to `cap_max`);
- mining stopped for 10 min → the cap resets to `cap_max`.

The running level is the highest table level at or below both the request and the cap. `GET /api/heater` shows it as
`cap_level`. The line is settable: `POST /api/core {"cap_hot_c": 80, "save": true}` (70–90 °C). The installer sets
Braiins' `hot_temp` to 85 °C, above the default line: at `hot_temp` Braiins forces the fans to 100 %.

## Pausing

- `POST /api/level {"watts": 0}`: the trim glides to 0, then Braiins pauses. The pause is saved (`paused` in
  `core.json`) and holds across an `s19volt` restart. Any level request resumes through a normal change.
- Pause and resume through this API, not through Braiins: if something else pauses the miner, the watchdog drops the
  trim at once, and it comes back only after Braiins is back in stage 4.

## The heater page

`http://<miner-ip>:8090/` shows the state, 24 h history (30-s samples, in memory), hashboards, fans, efficiency chart
and events. A banner shows who controls the level: *Setup running*, *API (last request N min ago, from <address>)*
or *Manual*.

Controls (unlock with the controls password if one is set):

| Control | What it does |
|---|---|
| **Mode** | the mining mode, saved |
| **Power** | sets Braiins' power target directly (360–2200 W) — **no** pause, no trim change, no level table: a test control. Use `/api/level` for level changes. |
| **Boards** | enables the chosen boards (bosminer restarts, ~1 min) |
| **Fan** | sets the fan, 15–100 % (the fan rule moves it again at its next tick when live) |
| **Trim** | sets the trim drive, 0..`trim_cap` % |
| **Pause / Resume** | Braiins' own pause and resume (the watchdog drops the trim on a pause) |
| **Trim calibration** | a manual sweep at the running level: records board voltage per drive % between a start and stop %, stops when a board falls below 60 % of its starting rate, glides back to 0 %. Saved runs in `/etc/s19volt/calib/`. |

All controls answer `409 setup running` while the wizard or a calibration runs.

## Alerts

Started with `-alert <url>` (the installer passes the webhook URL you gave it), `s19volt` POSTs
`{"event": ..., "detail": ...}` for:

- `boot` (with the miner's uptime);
- `no_pool` (no live pool for 3 minutes while not paused) and `wallet` (a pool user without your payout wallet, with
  `-wallet`); repeated every 6 h while it lasts, then `<event>_cleared`;
- `boards_not_hashing`, `power_change_failed`, `pause_failed`, `board_dropped`, `setup_panic`.

With `-webhook <url>` it also POSTs `{"event": ..., "line": ...}` for bosminer log lines that touch the voltage or the
tuning state (voltage setting, start, halt, pause/resume, stage change, retune). The installer passes the same URL to
both. The Home Assistant side is in [HA-THERMOSTAT.md](HA-THERMOSTAT.md).
