# Installing the software

This guide covers the firmware, building, installing, updating and uninstalling. Build the hardware mod first:
[HARDWARE.md](HARDWARE.md). Without the mod the software still runs, but only at stock voltage.

After the install, run the setup wizard ([WIZARD.md](WIZARD.md)), then turn the trim on
([OPERATION.md](OPERATION.md#turning-it-on)).

Items marked **untested** are exactly that. Do not rely on them.

## Firmware

**Braiins OS+ 25.01, SD-card image, is the only supported firmware.** The installer refuses anything else.

- Image: `sd-firmware_2025-02-21-0-e05df053-25.01-plus_arm_cortex-a9_neon.tar` from
  `https://feeds.braiins-os.com/am2-s17/` (sha256 `869ffe82000fd1b76fa717bd3090d1a71eef39fd7a6da97d10644c1f8b4b890b`).
  It is the last stable SD release for the S19; newer stable releases ship only for the internal NAND.
- `/etc/bos_version` must read `2025-02-21-0-e05df053-25.01-plus`.
- Its stock `bosminer` (md5 of `/rom/usr/bin/bosminer`: `10ed4f2707b9ad44f043e52b92ed7b54`). `s19volt` uses its gRPC
  API (1.4.0) and patches a RAM copy of it to serve per-chip data (see [Per-chip data](#per-chip-data)).
- Set your pools, then let the miner hash.
- **Never upgrade Braiins afterwards.** The installer turns auto-upgrade off. An upgrade leaves the supported build
  and removes `s19volt` (there is no upgrade keep list, on purpose).

## Requirements

**On the miner**

- Antminer S19 with an APW121215 PSU and the trim mod ([HARDWARE.md](HARDWARE.md)).
- A Xilinx Zynq control board. Tested: AMCB07_4X1_4F_S_VER2.3. See
  [control board compatibility](HARDWARE.md#control-board-compatibility).
- The firmware above.
- Root SSH access to the miner (the Braiins root password).
- The Braiins web/API login (the installer asks for it; `s19volt` uses the local gRPC API).

**On your PC**

- Linux or macOS with `ssh` and `scp`. Windows: WSL or Git Bash should work — **untested**.
- Go (only to build the binaries).
- The miner on the same network.

## Free space on the miner

Braiins OS+ keeps `/etc` on a small writable overlay. On an SD install it is only **~55 MB**, and the `s19volt`
binary alone is about 7 MB. A full overlay breaks an install half-way.

The installer does not check the free space yet. Check it by hand first: `ssh root@<miner-ip> df -h /etc` — keep at
least 25 MB free.

Never keep extra copies of the binaries (rollback copies, old builds) on the miner. Keep them on your PC.

## Building

```
cd installer
./build.sh
```

This cross-compiles three static ARM binaries (`GOOS=linux GOARCH=arm GOARM=7`, `CGO_ENABLED=0`) into
`installer/bin/`:

| Binary | What |
|---|---|
| `s19volt` | the service: trim, level changes, fan rule, temperature cap, web page, setup wizard |
| `ch3test` | meter tests for the wiring (`detect`, `toggle`, `high`, `pwm`, `low`, `hold`) |
| `s19regs` | register tool, used to read and set the fan speed live |

## Installing

The installer is a shell script. It runs on your PC and talks to the miner over SSH.

```
cd installer
./install.sh <miner-ip>
```

It asks for the miner's root password once (one shared SSH connection), then:

1. **Checks the miner.** Stops, changing nothing, unless `/etc/bos_version` and the bosminer md5 match
   [Firmware](#firmware) and `bosminer` is running.
   - **No power target:** a fresh Braiins install has none and runs the miner at full power (~3.2 kW on an S19).
     The installer asks for one (default 1000 W) and sets it in `[autotuning]` of `/etc/bosminer.toml` (original
     kept as `/etc/bosminer.toml.pre-target`).
2. **Backs up an existing install's settings** (`/etc/s19volt/*.json`, not the binaries) to
   `/etc/s19volt.bak-<date>`, removes older backups and stops the old service.
3. **Copies the binaries** to `/etc/s19volt/`.
4. **Checks the trim output** with `ch3test detect`. If the control board is not the tested layout, `s19volt` runs
   **without trim** (stock voltage only).
5. **Asks for logins and options:**
   - Braiins web/API user (default `root`) and password.
   - Password for the `s19volt` controls. Empty = no password: anyone on your LAN can change the level.
   - Payout wallet/account to guard against a pool hijack (empty = off).
   - Live fan control (default yes, see below).
   - Webhook URL for alerts, e.g. a Home Assistant webhook (empty = off).
6. **Turns Braiins' auto-upgrade off** (`uci bos.auto_upgrade.enable=0`, service disabled).
7. **Applies the per-chip patch** and waits up to 5 min until the per-chip metrics are served; if they never
   appear it undoes the patch and stops.
8. **Checks and sets the Braiins settings** `s19volt` depends on (`installer/bos-settings.sh`, see the table below).
   bosminer restarts only if something changes.
9. **Live fan control** (if chosen): sets Braiins' fan mode to manual, restarts bosminer, and checks that `s19regs`
   finds the fan setting. If it does not, the install stops.
10. **Writes the config:** a new `core.json` only if none exists (a reinstall keeps your level table); `web.json`
    always, from your answers. Both mode 600.
11. **Writes the boot script**, enables and starts the service.
12. **Self-test:** checks that `http://127.0.0.1:8090/api/status` answers on the miner.

### What the installer changes

| Where | What |
|---|---|
| `/etc/s19volt/` | binaries, `core.json` (level table + loop settings), `web.json` (logins), `bospatch.sh`, `bos-settings.sh` |
| `/etc/init.d/s19volt` | boot script (procd, start priority 99, respawn) |
| `/etc/init.d/s19volt-bospatch` | boot script (start priority 90, before bosminer): the per-chip patch, RAM only |
| `/etc/bosminer.toml` `[autotuning]` | `power_target` and `mode = "power_target"`, only when no power target was set (copy: `/etc/bosminer.toml.pre-target`) |
| `/etc/bosminer.toml` `[performance_scaling]` | `enabled = false`: Dynamic Performance Scaling would change the power target by itself |
| `/etc/bosminer.toml` `[autotuning]` | `enabled = true`: the wizard and the level table need Braiins' tuner |
| `/etc/bosminer.toml` `[fan_control]` | `speed = 15`: the fan speed bosminer starts at after every restart |
| `/etc/bosminer.toml` `[temp_control]` | `hot_temp = 85.0`: above the cap line (82 °C by default); at `hot_temp` Braiins forces the fans to 100 % |
| `/etc/bosminer.toml` `[temp_control]` | with live fan control only: `mode = "manual"` (a missing section is added with `target_temp = 75.0`, `hot_temp = 85.0`, `dangerous_temp = 95.0`) |
| `/etc/s19volt/bosminer.toml.pre-install` | copy of `bosminer.toml` before these changes |
| `bos.auto_upgrade.enable` (uci) | set to 0, auto-upgrade service stopped and disabled |
| `/lib/upgrade/keep.d/s19volt` | removed if present: no upgrade keep list, on purpose |

`bos-settings.sh check` (run on the miner: `sh /etc/s19volt/bos-settings.sh check`) reports these settings and
changes nothing. It also warns when `hot_temp` is above 90 °C or `dangerous_temp` above 100 °C; it never changes
`dangerous_temp`.

Braiins' hot and dangerous temperature protections stay on. Nothing else in Braiins OS+ is changed by the installer.
The setup wizard changes Braiins' saved tunes later ([WIZARD.md](WIZARD.md#your-saved-braiins-tunes)).

### Per-chip data

`bosminer` 25.01 computes per-chip hashrate, shares and frequency and the measured board voltages, but registers them
in a private metrics registry that its Prometheus page (`:8081`) never serves. The wizard needs them (weak chips,
latch check, chip map, board ranking) and so does the board-voltage readout. `bospatch.sh` copies
`/rom/usr/bin/bosminer` to RAM (`/tmp`), changes 4 instructions (`add r0, sp, #0x60` → `mov r0, fp`: register those
4 metrics in the served registry, file offsets `0x8ac124 0x8ac218 0x8ac24c 0x8ac27c`), and bind-mounts the copy over
`/usr/bin/bosminer`. It runs at every boot before `bosminer` starts, refuses any other bosminer build, and checks each
original instruction before changing it. The flash is never written: removing the boot script and rebooting (or
`uninstall.sh`) gives the stock `bosminer`.

### Live fan control

`s19volt` sets the fan speed itself (fan rule and wizard). For that, Braiins' fan mode must be **manual** (a fixed
speed, which `s19volt` then moves through `s19regs`). The installer sets `mode = "manual"` in `[temp_control]` and
keeps your temperature values. Without live fan control the fan rule runs in shadow mode (it only logs) and the
fans stay under Braiins' control.

### Safe start

After a fresh install:

| Loop | Mode |
|---|---|
| power changes (`power`) | off |
| trim (`trim`) | off |
| fan rule (`fan`) | live with live fan control, else shadow |
| temperature cap (`cap`) | shadow |

The miner keeps running at its Braiins power target at stock voltage. Next: open `http://<miner-ip>:8090/`, check
the wiring once ([HARDWARE.md, Verifying](HARDWARE.md#verifying)), and run the setup wizard
([WIZARD.md](WIZARD.md)). Then turn the loops on ([OPERATION.md](OPERATION.md#turning-it-on)).

## Updating

1. Build the new binaries on your PC (`./build.sh`).
2. Run `./install.sh <miner-ip>` again. It backs up the settings (`*.json`), stops the service, copies the new
   binaries, asks the questions again (`web.json` is rewritten from your answers), keeps `core.json` (your level
   table and modes) and `wizard.json` (the saved setup run), re-checks the Braiins settings and restarts the service.
3. Check the heater page answers.

**Never upgrade Braiins OS+.** The per-chip patch and the gRPC client are made for the one supported build.

## Uninstalling

```
cd installer
./uninstall.sh <miner-ip>
```

It:

- stops the service (the trim pin goes LOW: stock voltage) and forces the pin LOW once more with `ch3test low`;
- disables and removes `/etc/init.d/s19volt` and the keep list file if any;
- disables and removes the per-chip patch boot script; if the patched copy is mounted, stops bosminer, unmounts it
  and starts the stock bosminer;
- turns Braiins' auto-upgrade back on;
- moves `/etc/s19volt` to `/etc/s19volt.removed-<date>`.

**Not undone:**

- the `bosminer.toml` changes (fan mode, performance scaling, autotuning enabled, start fan speed, `hot_temp`, and
  the power target the installer or the wizard set). Copies: `/etc/s19volt.removed-<date>/bosminer.toml.pre-install`
  and `/etc/bosminer.toml.pre-target`. Copy one back with bosminer stopped, or set the values in the Braiins web UI;
- Braiins' saved tunes as the wizard left them: tunes made during the run (stored hashrate set to 90 %, clocks of
  some levels scaled). The tunes from before the first run are in `/etc/s19volt.removed-<date>/backup/`
  ([restore](WIZARD.md#your-saved-braiins-tunes));
- the `/etc/s19volt.bak-<date>` settings backup of the last reinstall.

The hardware mod can stay in place: with the output LOW, the PSU runs at stock voltage.
