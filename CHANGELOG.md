# Changelog

Technical changes by date. No releases are tagged yet.

## 2026-12-01

- Documentation reorganised: README, HARDWARE, INSTALL, WIZARD, OPERATION, API, CONFIG, HA-THERMOSTAT,
  TROUBLESHOOTING. Code comments made neutral; test data uses a placeholder serial number.
- Removed three open HTTP routes left from the first hardware version (one could set the PSU voltage without a
  password). Manual fan and trim settings go through the password-protected `POST /api/control`.
- Installer: Braiins `hot_temp` set to 85 °C, above the temperature cap's line.
- Temperature cap line at 82 °C (was 80), settable as `cap_hot_c` in `core.json` and through `POST /api/core`.
- Fewer-board levels: Braiins spreads its power target over all 3 boards, so the power model scales chip power by
  boards/3 and a 1- or 2-board level asks for target × 3 / boards.
- Wizard: first step predicted from this miner's finished levels by stock TH/s per board (any board count).
- Wizard: step holds scale with board speed (1–2×).
- Wizard: board ranking from per-chip data; board switch retried while paused and verified.
- Wizard: start and resume take the miner from a running level change and resume a paused miner first; a run's
  exit pauses again if the thermostat had paused.
- Wizard: clock landing skipped at Braiins' minimum target; the drop guard follows the clock factor.
- Soft reset: no catch-up wait when the reset changes the power target.
- Level changes wait until Braiins has settled in stage 4 at the new target.
- Home Assistant thermostat: climate entity, regulate automation, level script, health alerts, installer. The
  regulate automation waits while s19volt is busy.

## 2026-11-30

- Thermostat API: pause through `POST /api/level {"watts": 0}`, `GET /api/heater` for thermostats (with the enabled
  boards); the trim drops at once when the miner is paused from outside.
- Settled-round detection for Braiins OS+ 25.01 from the metrics (25.01 logs no stage-4 rounds), one settle check
  for every wizard wait.

## 2026-11-28

- Trim PWM at 300 Hz with error feedback (late edges paid back); measured duty on `/api/trim`.

## 2026-11-27

- One supported firmware: Braiins OS+ 25.01 SD with its stock bosminer. gRPC client (API 1.4.0) behind the
  service's Braiins calls; per-chip metrics patch for that bosminer build (RAM only).
- Installer fixes for a fresh Braiins install (missing power target, settings-only backups, scripted answers).

## 2026-11-26

- Trim watchdog: trim to 0 at once when Braiins leaves stage 4, retunes or restarts; a retune under the trim is
  stopped and the saved tune restored. No voltage chasing in the trim loop.
- The requested level survives an s19volt restart.
- Wizard: step check on Braiins' per-board mcr (90 %); a trimmed answer must beat stock J/TH by 1 %; search goes past
  weak chips while J/TH improves; bisection to 0.1 V; saved tunes get their stored hashrate set to 90 %.
- Window hashrate from bosminer's Diff1 Work counter.
- Trim glide pace 5 % per 2 s. Too-hot line capped below Braiins' `hot_temp`.
- Installer: Braiins start fan speed 15 %.

## 2026-11-25

- Wizard: fixed conservative test profile for the early stages, one 0–100 % trim sweep (also the mod check), load
  droop stage, search in drive space (gallop + bisection), answer = best estimated J/TH, latch check of the answer,
  resume / extend / clear, rows written to the level table as each level finishes, fitted drive model.
- Fan rule drives the fans live during the wizard; fans held through every bosminer stop and start.
- Installer checks and sets the Braiins settings s19volt depends on.

## 2026-11-24

- First version: PSU trim mod V2 (driven by the control board), `s19volt` service with web page, burst-free level
  changes, fan rule, temperature cap, setup wizard, installer.
