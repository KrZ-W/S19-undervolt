# Home Assistant thermostat

An S19 run by s19volt can heat a room under a normal Home Assistant thermostat. The split is strict:

- **s19volt (on the miner)** owns the level table, the trim, the fans, the chip-temperature cap, the boards and every
  pause and power change. Pausing goes through s19volt too, so the boards never restart on a trimmed voltage.
- **Home Assistant** only decides how much heat the room needs, and asks s19volt for a level (or a pause). It keeps no
  copy of the level table: it reads it from s19volt.

The thermostat is optional. Any client of `POST /api/level` can do the same job ([API.md](API.md)).

## Requirements

- s19volt installed, the setup wizard run, and `power` and `trim` live ([OPERATION.md](OPERATION.md#turning-it-on)).
- Home Assistant with:
  - a **room temperature sensor**;
  - a **switch that powers the miner** (smart plug or contactor rated for the miner's load): Off mode cuts it, and
    heat demand turns it back on;
  - a **notify service** for pushes (e.g. `notify.mobile_app_<phone>`);
  - optional: outdoor temperature (`weather.*` or `sensor.*`) for the learned need;
  - optional: the [hass-miner](https://github.com/Schnitzel/hass-miner) integration, for the health alerts only
    (`sensor.<prefix>_hashrate`, `sensor.<prefix>_board_<0..2>_board_hashrate`, `..._chip_temperature`,
    `switch.<prefix>_active`, `number.<prefix>_power_limit`). The thermostat itself does not need it.
- A long-lived access token of an HA admin user, and Python 3 with `pyyaml` and `websockets` on the machine that runs
  `install.py`.

## Files

In [`homeassistant/`](../homeassistant):

| File | What |
|---|---|
| `custom_components/s19_heater/` | The thermostat entity (target, heat / off, room temperature, heating at what wall power). |
| `configuration.example.yaml` | The s19volt sensor (`/api/heater`), the level request (`/api/level`) and the climate entity. |
| `regulate.yaml` | The regulate automation (a template: `install.py` fills in your entities). |
| `install.py` | Creates the helpers, the level script, the regulate automation and the health alerts through HA's API. |
| `settings.example.json` | Your entities and tuning for `install.py`. |

## Install (in this order)

1. **Component.** Copy `homeassistant/custom_components/s19_heater/` to your HA `config/custom_components/`.
2. **Configuration.** Add the contents of `configuration.example.yaml` to `configuration.yaml`: your miner's address,
   your room sensor. If s19volt has a controls password, add `headers: {X-Auth: !secret s19volt_password}` to the
   `rest_command`.
3. **Restart Home Assistant.** `sensor.s19volt` should now show the running level and carry the level table as an
   attribute, and `climate.s19_heater` should exist.
4. **Installer.** Copy `settings.example.json`, fill in your entities (`room_sensor`, `plug` and `notify` are
   required), and run:

   ```
   pip install pyyaml websockets
   HA_URL=http://homeassistant.local:8123 HA_TOKEN=... python3 homeassistant/install.py my-settings.json
   ```

   It warns about entities that do not exist yet. It is safe to run again after an update. Everything it creates
   stays editable in the HA UI.
5. **Alerts from the miner (optional).** Give s19volt's installer `http://<ha>:8123/api/webhook/s19_alert` as the
   alert webhook URL, so its own events (reboots, pool problems, failed changes) reach the same notifications.

What `install.py` creates:

| Entity | What |
|---|---|
| `input_number.s19_thermostat_ua` | learned need, W per °C of inside-outside gap |
| `input_number.s19_thermostat_min_power`, `_max_power` | limits on the levels the thermostat may use |
| `input_number.s19_thermostat_applied_target`, `input_text.s19_thermostat_hist`, `input_boolean.s19_thermostat_warmup` | internal state |
| `input_boolean.s19_test_mode` | test mode: while on, the health alerts stay quiet (except hot chips) and events from the miner only go to the logbook |
| `script.s19_set_level` | the thermostat's only way to change the miner (a level, or 0 = pause); pushes when s19volt refuses |
| `automation.s19_thermostat_regulate` | the regulate automation |
| `automation.s19_alert_*` | health alerts: miner offline, hot chips, low hashrate, board lagging, temperature sensors, events from the miner |

Helpers are created only when missing; the script and automations are written over on every run.

## How it regulates

The automation runs every 10 minutes and when: the thermostat's mode or target changes, the room sensor reports,
s19volt's phase goes back to `idle`, s19volt becomes reachable again, or s19volt's `cap_level` changes.

- **Busy:** while s19volt reports a phase other than `idle` (a level change or a setup run), it does nothing, not
  even Off mode. It runs again when the phase is back to `idle`. No need to pause it during the setup wizard.
- **Band:** target ±0.5 °C.
- **Warm-up:** room 0.5 °C or more under target → the top level, held until the room is 0.2 °C under, then the
  learned need.
- **Overshoot:** room 0.5 °C or more over → pause until it is back at target, then resume at the learned need.
- **Inside the band:** at most one change per 30 minutes. Wanted wall watts = the running level's wall draw
  + `gain` × error of the last 30 minutes − `trend_gain` × trend (°C per hour over the last hour), mapped to the level
  whose estimated wall draw is nearest.
- **Settle:** for `settle_min` (60) minutes after a resume, a warm-up exit or a setpoint change the room's trend is
  ignored (corrections use the error alone) and UA does not learn: the air rebounds toward the walls and furniture,
  which are still at the old temperature, so the slope then says little about the heat balance.
- **Stored heat:** a walls estimate (slow average of the room, `walls_tau_min` 120 min) lowers the learned need by
  `mass_k` (300 W) per °C it is above target, and raises it when below: after a warm morning or a lowered setpoint
  the resume starts lower, after a cold spell higher; the correction fades as the walls estimate follows the room.
- **Hold band:** no level change while the room predicted for the next decision (30-minute average + trend × 0.5 h)
  is within `hold_band` (0.1 °C) of target: steady on target, or off target but already coming back (stored heat
  after a warm-up). A room drifting away is corrected before it leaves the band.
- **Change pace in band:** a move of `small_step_w` (250 W) or more may happen 30 minutes after the last change; a
  smaller one waits 60 minutes and only happens while the room's 30-minute average is `small_err` (0.15 °C) or more off
  target on that side. Every change pauses the miner for 3-4 minutes, so the small back-and-forth moves are skipped,
  while a real error still climbs or falls at the 30-minute pace.
- **Learned need:** UA × (target − outside, at least 3 °C) − stored-heat correction (below). UA learns on every 10-minute tick in band
  (running, not capped, no warm-up, no setpoint change): it moves `ua_alpha` (0.06, about a 3-hour average) toward
  the wall watts the controller wants (running level + its error/trend correction) ÷ (target − outside). It also
  drops 10 % on an overshoot pause and rises 10 % on entering warm-up.
- **Off mode:** pause, 5 minutes of fans, then the plug off. With heat wanted and the plug off, the plug comes on and
  the level is requested once s19volt answers.
- **Cap:** never above the highest level s19volt's chip-temperature cap allows.
- `input_number.s19_thermostat_min_power` / `_max_power` limit the levels the thermostat may use.

`gain` and `trend_gain` depend on the room. The defaults (1130 and 565 W) were fitted on a room that gains about
2260 W per °C/h: `gain` ≈ half of what your room needs per °C/h of warming, `trend_gain` ≈ half of `gain`.

## Uninstall

1. Delete `automation.s19_thermostat_regulate`, the `automation.s19_alert_*` automations and `script.s19_set_level`
   in the HA UI.
2. Delete the helpers listed above.
3. Remove the `rest`, `rest_command` and `climate` parts from `configuration.yaml`, delete
   `custom_components/s19_heater/`, and restart Home Assistant.

The miner keeps running at its last level. Pause it first with `POST /api/level {"watts": 0}` if you want no heat.

## API

See [API.md](API.md#for-a-thermostat): `GET /api/heater`, `POST /api/level {"watts": N}` (0 = pause).
