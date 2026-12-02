# Troubleshooting

**The service does not answer.** `ssh root@<miner-ip> logread -e s19volt`. Check the free space on the overlay
(`df -h /etc`) and that the boot script is enabled (`/etc/init.d/s19volt enabled && echo yes`).

**The installer stops with "Unsupported firmware".** Only Braiins OS+ 25.01 SD with its stock bosminer is supported
([INSTALL.md, Firmware](INSTALL.md#firmware)). Flash that image; do not upgrade afterwards.

**"per-chip metrics did not appear within 5 min".** The per-chip patch did not take. The installer has undone it.
Check that `/rom/usr/bin/bosminer` has the pinned md5 and that bosminer starts (`logread -e bosminer`).

**Where is the setup page?** On the heater page, **Setup / calibration →** next to the mode selector, or
`http://<miner-ip>:8090/setup.html`.

**Level requests do nothing.** Check `GET /api/core`: `modes.power` must be `live` and the level table must not be
empty ([OPERATION.md, Turning it on](OPERATION.md#turning-it-on)). While a setup runs, requests answer
`409 setup running`.

**The level runs at stock voltage.** `GET /api/core` → `decisions` says why: `trim` not `live`, a board below the
hashing gate after the change, the table voltage below the current limit, or the trim watchdog took the trim off
(Braiins left stage 4, retuned or restarted; the trim comes back after the next settled stage-4 round).

**Fans do not follow the fan rule or the wizard.** Braiins must be in manual fan mode: `[temp_control]` in
`/etc/bosminer.toml` must say `mode = "manual"`, and `fan` must be `live` in `core.json`. Re-run the installer and
answer yes to live fan control. After a bosminer restart the fans start at the configured speed (15 %) until
`s19volt` sets its own again (within a minute).

**The trim sweep fails with "the mod is not acting on the voltage"** (no 0.15 V drop by 60 %). Check the wiring:
run `ch3test toggle` (service stopped) and measure the output pin, check the PC817 orientation on both sides, the
LED resistor and capacitor, and the leads on R200. See [HARDWARE.md, Verifying](HARDWARE.md#verifying).

**`ch3test detect` says "not the tested layout".** The control board or firmware does not match what the software
checks for. It refuses to drive anything, so the miner stays at stock voltage. See
[control board compatibility](HARDWARE.md#control-board-compatibility).

**A power target is not accepted.** Braiins has a minimum power target (~360 W on the reference miner); the software
reads it from bosminer's constraints and never asks for less. A level change retries the power target for 3 min.
If it never takes, check the Braiins login in `/etc/s19volt/web.json` and the bosminer log
(`logread -e bosminer`).

**The wizard waits a long time for Braiins.** A fresh tune takes ~20 min, more at high power; the baseline waits for
Braiins to settle in stage 4 with steady board voltages. The live line on the setup page says what Braiins is doing.

**A level shows "unsafe" or "too hot".** *Unsafe*: chips stayed latched after 4 raises, or there was no per-chip
data for the latch check; the level runs at stock voltage. *Too hot*: at stock voltage the chips ran above the
too-hot line with the fans at your maximum; raise the maximum fan or lower the range.

**Chip data is missing (chip map, latch check, board ranking).** The per-chip patch must be active:
`wget -qO- http://127.0.0.1:8081/metrics | zcat | grep -c chip_hashrate` on the miner should print more than 0.

**bosminer's power figure looks wrong.** It assumes stock voltage and is wrong while trimmed. Measure at the wall;
the wizard's figures are estimates from a fitted model.

**The miner was paused by something else.** The trim watchdog took the trim to 0 at once. Resume through
`POST /api/level` so the trim comes back in order ([OPERATION.md, Pausing](OPERATION.md#pausing)).
