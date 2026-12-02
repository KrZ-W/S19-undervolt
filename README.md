# S19 undervolt

Run an Antminer S19 efficiently at low power, as a space heater. Braiins OS+ will not ask the APW12 PSU for less
than **11.96 V**. At low power that wastes energy: the chips could run at a much lower voltage. This project adds a
small hardware mod and a service on the control board that **trim the PSU below that minimum, live, while mining**.
The boards go down to ~9.5 V. Result: about **22–24 J/TH between 300 and 1500 W at the wall**, against ~33 J/TH at
stock voltage for the same heat.

- **Hardware:** an optocoupler, resistors and a capacitor (under $2), driven by the miner's own control board.
  No microcontroller, no Wi-Fi.
- **Software:** `s19volt`, a small service that runs on the control board next to Braiins OS+. It changes power
  levels without voltage bursts (including 1- and 2-board levels), holds each level's trim, drives the fans, caps
  chip temperature, and has a web page and a setup wizard. A thermostat only chooses the level.

> [!WARNING]
> **Mains voltage.** The mod is soldered inside the APW12 PSU. Its bulk capacitors hold ~400 V DC for minutes
> after unplugging. Unplug, wait, and check with a meter before touching anything inside. A wrong connection on the
> feedback network can send the PSU to its maximum voltage and kill the hashboards. Everything here is at your own
> risk.

## Results

**Braiins OS+ 25.01, current mod (V2), one setup-wizard run** (December 2026). Each level is the voltage with the
best estimated efficiency that passed the latch check. Wall watts and J/TH are **estimates** from the power model
(fitted on a metered S19, mean error ~9 W on 3 boards); TH/s and voltages are measured.

| Level | Boards | Board V | Est. wall | J/TH | Stock J/TH |
|---|---|---|---|---|---|
| 300 W | 1 | 9.70 | 301 W | 25.9 | 32.0 |
| 400 W | 2 | 9.61 | 399 W | 24.7 | 32.2 |
| 500 W | 2 | 9.76 | 510 W | 24.0 | 30.3 |
| 600 W | 3 | 9.65 | 596 W | **22.5** | 30.3 |
| 700 W | 3 | 9.79 | 695 W | **22.3** | — |
| 800 W | 3 | 9.98 | 793 W | **22.2** | — |
| 900 W | 3 | 10.10 | 884 W | **22.4** | — |
| 1000 W | 3 | 10.39 | 1003 W | 22.8 | — |
| 1200 W | 3 | 10.70 | 1201 W | 23.5 | — |
| 1400 W | 3 | 10.91 | 1385 W | 24.5 | — |
| 1600 W | 3 | 11.25 | 1605 W | 24.8 | 26.8 |
| 1800 W | 3 | 11.59 | 1805 W | 25.8 | 26.4 |
| 1900–2200 W | 3 | stock | 1969–2249 W | 26.4–27.7 | same |

Levels exist every 100 W from 300 to 2200 W; the odd hundreds sit between their neighbours. Below ~600 W fewer boards
win: one or two boards at a higher clock beat three boards at Braiins' minimum clock. From 1900 W up, no trimmed
voltage beat stock by 1 %, so those levels run at stock voltage.

**Earlier measurement, on a previous firmware** (Braiins OS+ 26.11 nightly), at the wall, with the first version of
the mod (V1, optocoupler driven by an ESP32) and hand-made uniform-clock tunes. Each level at its best stable voltage,
checked for latched chips.

| Setup | Wall | TH/s | J/TH | Board V |
|---|---|---|---|---|
| 1 board, 240 MHz | 270 W | 11.1 | **24.4** | 9.70 |
| 2 boards, 200 MHz | 417 W | 18.1 | 23.0 | 9.48 |
| 2 boards, 240 MHz | 496 W | 22.0 | **22.6** | 9.70 |
| 3 boards, 800 W level | 633 W | 28.3 | **22.4** | 9.72 |
| 3 boards, 1000 W level | 831 W | 36.8 | 22.6 | 10.10 |
| 3 boards, 1400 W level | 1222 W | 52.2 | 23.4 | 10.65 |
| 3 boards, 2000 W level | 2038 W | 75.2 | 27.1 | 11.54 |
| *stock reference, 3 boards, 600 W level* | *690 W* | *20.9* | *33.0* | *11.82* |


## What you need

- An Antminer S19 with an **APW121215** PSU (12–15 V family, revisions a–g).
- A **Xilinx Zynq** control board with an empty 4th hashboard connector (tested: AMCB07_4X1_4F_S_VER2.3).
- **Braiins OS+ 25.01**, stable SD image: the only supported firmware ([INSTALL.md](docs/INSTALL.md#firmware)).
- Parts: PC817 optocoupler, 33 kΩ series resistor, LED resistor(s) and a 470–1000 µF capacitor, two Dupont wires
  ([HARDWARE.md](docs/HARDWARE.md#parts)).
- A soldering iron, a multimeter, and a Linux or macOS PC with Go to build the software.
- Optional: Home Assistant with a smart plug for the thermostat ([HA-THERMOSTAT.md](docs/HA-THERMOSTAT.md)).

## Quick start

1. **Build the mod** — [docs/HARDWARE.md](docs/HARDWARE.md): safety, how it works, parts, wiring, checks.
2. **Install the software** — [docs/INSTALL.md](docs/INSTALL.md): firmware, build, install, what changes on the
   miner.
3. **Run the setup wizard** — open `http://<miner>:8090/setup.html` ([docs/WIZARD.md](docs/WIZARD.md)). It proves the
   mod works within minutes, then finds the most efficient voltage for every power level and writes the level table.
4. **Turn it on** — power changes and trim live ([docs/OPERATION.md](docs/OPERATION.md#turning-it-on)).

After that, a thermostat or an automation sets the level with `POST /api/level {"watts": N}`
([API](docs/API.md)). A ready-made Home Assistant thermostat is in `homeassistant/`
([setup](docs/HA-THERMOSTAT.md)).

## Documentation

| Guide | What |
|---|---|
| [HARDWARE.md](docs/HARDWARE.md) | the PSU mod: safety, how it works, parts, building, verifying, limits, compatibility |
| [INSTALL.md](docs/INSTALL.md) | firmware, requirements, build, install, what the installer changes, update, uninstall |
| [WIZARD.md](docs/WIZARD.md) | the setup wizard: inputs, stages, the search, results, resume |
| [OPERATION.md](docs/OPERATION.md) | daily use: heater page, modes, level changes, trim, fan rule, temperature cap, pause, alerts |
| [API.md](docs/API.md) | every HTTP route, and which need the controls password |
| [CONFIG.md](docs/CONFIG.md) | `core.json`, `web.json`, command-line flags |
| [HA-THERMOSTAT.md](docs/HA-THERMOSTAT.md) | the Home Assistant thermostat |
| [TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md) | common problems |
| [CHANGELOG.md](CHANGELOG.md) | changes by date |

## Repository layout

| Path | What |
|---|---|
| `cmd/s19volt/` | the service, web page and setup wizard (`ui/`) |
| `ch3/` | the control-board output: board check by address, sysfs PWM |
| `apw12/` | APW12 PSU I2C protocol |
| `cmd/ch3test/` | meter tests for the wiring (`detect`, `toggle`, `low`, …) |
| `s19regs/` | read-mostly FPGA/chip register tool (used for the fan setting) |
| `installer/` | `build.sh`, `install.sh <miner-ip>`, `uninstall.sh <miner-ip>`, `bospatch.sh`, `bos-settings.sh` |
| `core.example.json` | example `core.json` (3-board level table) |
| `homeassistant/` | Home Assistant thermostat: climate entity, regulate automation, installer, alerts |
| `docs/` | the guides above |

## Compatibility

| Part | Status |
|---|---|
| PSU APW121215 (a–g) | in scope; tested on one unit |
| PSU APW121417 (14–17 V) | untested, different range |
| Control board Xilinx Zynq AMCB07_4X1_4F_S_VER2.3 | tested |
| Control board Xilinx Zynq C87 | should work; verify with `ch3test` |
| Other Zynq boards (C52/C55/C71) | unknown; `ch3test` refuses on a mismatch |
| BeagleBone, Amlogic, CVITEK, BCB100 | not supported |
| Braiins OS+ 25.01 (stable SD, bosminer md5 `10ed4f27…`) | supported (the installer refuses anything else) |
| Any other Braiins OS+ version | not supported |
| Stock Antminer firmware, other firmwares | not supported (the output pin comes from Braiins' FPGA design) |

Details: [PSU compatibility](docs/HARDWARE.md#psu-compatibility) and
[control board compatibility](docs/HARDWARE.md#control-board-compatibility).

## Safety

- Mains voltage inside the PSU: see the warning above and [HARDWARE.md, Safety](docs/HARDWARE.md#safety).
- Every boot, crash or stop of the service lands at stock voltage: the trim pin is LOW by default and the capacitor
  fades the trim out over a few seconds.
- The software never trims below `watts ÷ 200 A`, caps chip temperature, and drops the trim whenever Braiins retunes,
  restarts or is paused.

## Status and roadmap

- **V1 (retired):** the optocoupler's LED was driven by an ESP32's DAC.
- **V2 (current):** the control board drives the optocoupler itself. Hardware in daily use on one miner.
- **V3 (idea, on hold):** rebuild on open firmware instead of on top of Braiins OS+. D-Central's DCENT_OS (GPL-3.0)
  had no released S19 image when checked, and on Zynq S19s it still boots Braiins' boot chain, kernel and FPGA
  design, so for now it would add a layer rather than remove one.

As far as we could find, no feedback-network undervolt of the APW12 has been published before this one.

## License

License: TBD
