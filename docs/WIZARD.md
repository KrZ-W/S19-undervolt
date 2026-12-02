# The setup wizard

The wizard measures your miner, your PSU and your mod, and writes the level table the heater uses: for each power
level, the board count, the Braiins power target, the trim drive, the board voltage and the fan.

Open it from the heater page (**Setup / calibration →**) or at `http://<miner-ip>:8090/setup.html`. Install the
software first ([INSTALL.md](INSTALL.md)) and check the wiring once ([HARDWARE.md](HARDWARE.md#verifying)).

## Inputs ("What you want")

| Input | Meaning |
|---|---|
| **Wattage range** + **step** | The power levels your heating uses, in estimated watts at the wall: one level per step from the minimum to the maximum (the maximum is always a level). 300–3000 W, step at least 50 W. Defaults 500–2200 W, step 100 W. |
| **Maximum fan** + **Listen 30 s** | The loudest the miner may get, 15–100 % (default 25 %). *Listen* runs the fans at that speed for 30 s so you can hear it from where you sit. The minimum is fixed at 15 %. |
| **Chip temperature** | Target, 55–80 °C (default 74 °C). A step fails when the hottest chip goes more than 6 °C above it. The S19 reports an estimate (board sensor + 15 °C), not a real chip reading. |
| **Try fewer hashboards** | Adds 2-board levels below 600 W and 1-board levels below 400 W, also below your range down to 300 W, using the strongest boards. The best board count per wattage is kept. |
| **Saved tunes acknowledgement** (required) | Your saved Braiins tunes are moved to a backup before the efficiency search, so every level is tuned fresh. |

The API also takes `margin_v` (0–0.2 V, default 0): volts added to each level's answer, as less drive at the local
slope. The page has no field for it.

The page shows a time estimate before you start. A full run takes many hours. A stopped or interrupted run can be
resumed ([below](#stop-resume-extend-clear)).

### Fans during the run

The core's fan rule drives the fans **live** during the whole run, between 15 % and your maximum, so chips are
measured at the temperature they will run at. Its thresholds are fixed: up 5 % when the hottest chip reaches 74 °C
(or 73 °C and rising by 1 °C or more since the last reading), down 2 % after three readings at or below 70 °C that are
not rising, at most one move a minute. The chip temperature you set does not move these thresholds; it is used for
the step rule and the too-hot check. A level's fan in the table is the fan the rule had when the level finished.

### While the wizard runs

Outside commands are refused with `409 {"error": "setup running"}`: `POST /api/level`, `POST /api/control` (every
heater page control) and the listen test. The core's own loops (temperature cap, trim loop, mode changes, power
worker) stand down. The Home Assistant thermostat waits while `/api/heater` reports a phase other than `idle`
([HA-THERMOSTAT.md](HA-THERMOSTAT.md)). A start or resume takes the miner from a level change in progress, and
resumes a paused miner before its checks.

## Stages

A run has six stages. Each has a **?** button with help on the page.

1. **Check the miner.** The Braiins API, the boards, the trim output, the voltage readings and the fan setting.
   Reads Braiins' minimum power target from bosminer's constraints (360 W if they cannot be read). About 3 min.
2. **Fixed test profile.** Switches Braiins to manual mode: tuner off, one conservative clock (~250 MHz) on every
   chip, at Braiins' minimum PSU voltage (read from bosminer's constraints, else 11.96 V). The low clock is on
   purpose: high clocks at low voltage can latch boards. Waits until every board hashes, the chips are within 3 % of
   the profile clock and the PSU has stopped stepping. If manual mode is refused, the wizard lets Braiins tune the
   bottom of your range instead (about 30 min). The miner is always put back in tuner mode at its previous power
   target, even if the run stops or fails.
3. **Trim sweep 0–100 %** (mod check, drive chart, lowest voltage). Steps the trim from 0 to 100 % in 2 % steps:
   8 s settle, then 9 board-voltage reads over 12 s, averaged (about 20 s per point). It is also the trim test: as
   soon as the voltage is 0.15 V below the 0 % reading, the page shows e.g. "✓ the mod works: 11.96 → 11.79 V at
   34 %". No such drop by 60 % fails the stage ("check the wiring"). The 100 % point is the floor your series
   resistor sets (about 8.8 V with 33 kΩ). Boards that stop hashing do not end the sweep; at the test clock that says
   nothing about your low-power levels, so they are only flagged. The sweep is measured from Braiins' minimum
   voltage, the same setpoint the tuned levels trim from. At the end the trim goes to 0 at once (bosminer restarts
   next).
4. **Load droop.** The PSU's output moves with load, so the same drive gives a different voltage at low and high
   power. Manual mode at your lowest and highest wattage, three drive points each, averaged board voltage. The low
   load never goes below the sweep's 9.6 V point; the high load only to drives where the sweep still read 11.3 V or
   more. The six points go into the drive model before the first level. Skipped when manual mode was refused; a
   failure here does not stop the run. About 8 min.
5. **Back to Braiins' tuner.** Tuner mode at your previous power target (bosminer restarts, which clears any chip the
   deep end of the sweep latched), then your saved Braiins tunes are moved to a backup. About 6 min.
6. **Efficiency search.** One job per level and board set, from low to high power. The first job is always
   3 boards at the bottom of your range: it also ranks the boards (from per-chip data: the fewest chips below 85 %
   of their own stock work over the level's trimmed holds; from board rates without per-chip data).

Each finished level is written to the heater's level table (`/etc/s19volt/core.json`) at once; there is no separate
table stage and no Apply button. Rows the run has not produced are kept. A short final pass then re-picks the board
count per wattage and checks that the voltage rises with power; its notes go on the affected rows.

### One level

1. **Clean start.** A soft reset: trim to 0, pause, cool, bosminer off for 20 s and on, resume. It clears latched
   chips. With the same board set, the level's target is written into `bosminer.toml` while bosminer is stopped, so
   it starts directly at it. A board switch goes through the API and is verified (the enabled boards are read back).
2. **Braiins target.** From the power model: the target that should give the level's watts at the reference
   miner's best voltage, never below Braiins' minimum. Braiins spreads its target over all 3 boards, so a 1- or
   2-board level asks for that target × 3 / boards.
3. **Fresh tune and stock baseline.** Braiins tunes the target from scratch. The 5-min stock baseline is measured
   while waiting for Braiins to settle in stage 4 at this target: a sliding window that any Braiins voltage change
   restarts (settled = every board's measured voltage steady within 0.055 V for a whole round, trim at 0). The saved
   tune's stored hashrate is then set to 90 % (one more soft reset), so Braiins' own stage-4 check stays out of the
   trim's way. A level whose chips run too hot at stock with the fans at maximum is marked *too hot*.
4. **First step.** The predicted voltage from this miner's finished levels: a straight line (never sloping down)
   through the 4 finished levels nearest in stock TH/s per board, at this level's stock TH/s per board, plus 0.05 V.
   This needs at least 3 finished levels, of any board count. Before that: the last finished level of the same board
   set plus the reference miner's step between the two wattages, or the reference miner's voltage.
5. **Steps.** A step is a trim drive %: glide there (5 % per 2 s), hold, judge. No voltage corrections during a
   hold; the step's voltage is the hold's mean board voltage.
   - **Order:** gallop, then bisection, in drive space. A fail → less drive (higher voltage) by the step; a pass →
     more drive by half the step. The step is 0.20 V on the first level of a board set, 0.10 V once a prediction
     exists, converted to drive at the local slope. Bisection ends when pass and fail are 0.10 V apart. At the
     efficiency edge (a pass with more newly weak chips than the one before, or no better J/TH) one small 0.05 V
     step down, else one step up above the best pass, then done. At most 10 steps per level. Never below the
     floor + 0.15 V or `watts ÷ max_amps`.
   - **Hold length:** 5 min, longer on slow boards: × (6.5 TH/s ÷ the boards' stock TH/s per board), between 1× and
     2×. Steps more than 0.2 V above the prediction start as 2-min short checks and extend to a full hold when they
     look off.
   - **Measurements:** TH/s are exact window averages from bosminer's work counters (cgminer API on port 4028,
     "Diff1 Work", else "Total MH"; the 1-min board rates only if that port does not answer). Per-chip data is
     bosminer's chip hashrate averaged every 30 s over the window.
   - **Pass rule:** every enabled board keeps at least 90 % of its stock rate (Braiins' per-chip hashrate against
     the clocks), and the hottest chip stays at or below the chip target + 6 °C. Weak chips do not fail a step; they
     mark the efficiency edge. A board below 60 % of its stock rate aborts the hold. A hold during which Braiins
     changed the voltage or retuned is thrown out and redone.
   - A failing step is followed by a soft reset.
6. **Answer.** The passing step with the best estimated J/TH (equal J/TH: the less drive). It must beat the stock
   baseline by at least 1 %, else the level runs at stock voltage.
7. **Latch check.** Latching only gets worse at lower voltage, so the check tests the answer. If the last step ran
   at or below the answer's voltage: straight back to stock for 3 min and compare the chips with the fresh tune.
   Otherwise 5 min at the answer first (a soft reset before it if a lower step ran since the last one). Chips that
   stay weak = latched: soft reset, 0.05 V more (as less drive), measure and check again, up to 4 times; after that,
   or without per-chip data, the level runs at stock voltage and is marked *unsafe*.
8. **Clock landing.** If the estimated wall power at the answer is more than 25 W away from the level's watts, the
   clocks of the saved tune are scaled to land on it (by at most ±15 %), with a soft reset, and the answer is
   re-confirmed (J/TH at most 3 % worse; one 0.05 V step up if needed). If the scaled clocks do not hold, the
   original clocks are put back. No clock correction at Braiins' minimum target: the level keeps its real power, and
   lower power is the fewer-board levels' job.
9. **Row.** Board count, Braiins target, drive, voltage, clock factor, estimated J/TH and watts (trimmed and stock)
   and the fan go into the level table.

The **Progress** card shows the live step, Braiins' tuner state, a timeline per level, the last events and a
**Stop** button.

## Results

The **Tuned levels** table shows, per level: board count, status, Braiins target, stock and tuned voltage, drive,
TH/s, J/TH stock → trimmed, chip temperature, fan and notes. Wall watts are **estimated** from a power model fitted
on a metered S19 (95 % of readings within 24 W), not measured. The efficiency curve and the drive chart are drawn
from the run.

The **Chip map** shows how much work each chip kept at each step. It needs per-chip data
([INSTALL.md, Per-chip data](INSTALL.md#per-chip-data)).

When the run is done, turn the trim and power changes on: [OPERATION.md](OPERATION.md#turning-it-on).

## Stop, resume, extend, clear

- **Stop** ends the run safely: trim back to 0 % at the setup pace, the miner resumed, then the level the mode or the
  last request wants (power mode live), or the power target from before the run. If the thermostat had paused mining,
  it pauses again. Finished levels are kept.
- **Resume** continues a stopped or interrupted run (stop, reboot, power loss) with its saved settings. The check
  stage always runs. The preparation (fixed profile, sweep, droop, back to the tuner) is skipped when it completed
  on the same miner; **Resume and redo the sweep** runs it again. Finished levels are skipped; the interrupted one
  starts again from its clean reset. Saved tunes are moved aside only once per run.
- **Tune the added levels** (extend) continues a saved run with a new range. Finished levels still in range are kept,
  new ones are added, finished levels outside the range stay in the table. Maximum fan and chip target stay the
  saved run's.
- **Clear** sends chosen finished levels back to waiting (the next resume tunes them again), or wipes the saved run.
  It never touches the heater's level table or Braiins' tunes and backups.

The run's state is kept in `/etc/s19volt/wizard.json` (chip data in `wizard-chips.json`).

## Your saved Braiins tunes

Stage 5 moves Braiins' saved tunes (`/etc/bosminer-autotune.json`) to
`/etc/s19volt/backup/bosminer-autotune-<date>.json`. They are moved, not deleted. The stage detail on the setup page
shows the exact path. During the run, the wizard also edits the new tunes it makes (stored hashrate 90 %, scaled
clocks), always with bosminer stopped. To put the old tunes back:

```
ssh root@<miner-ip>
/etc/init.d/bosminer stop
cp /etc/s19volt/backup/bosminer-autotune-<date>.json /etc/bosminer-autotune.json
/etc/init.d/bosminer start
```

The level table only fits the tunes the run made. After putting old tunes back, run the wizard again.
