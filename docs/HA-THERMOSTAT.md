# Home Assistant thermostat

An S19 run by s19volt can heat a room under a normal Home Assistant thermostat. The split is strict:

- **s19volt (on the miner)** owns the level table, the trim, the fans, the chip-temperature cap, the boards and every
  pause and power change. Pausing goes through s19volt too, so the boards never restart on a trimmed voltage.
- **Home Assistant** only decides how much heat the room needs, and asks s19volt for a level (or a pause). It keeps no
  copy of the level table: it reads it from s19volt.

Files in [`homeassistant/`](../homeassistant):

| File | What |
|---|---|
| `custom_components/s19_heater/` | The thermostat entity (target, heat / off, room temperature, heating at what wall power). |
| `configuration.example.yaml` | The s19volt sensor (`/api/heater`), the level request (`/api/level`) and the climate entity. |
| `regulate.yaml` | The regulate automation (a template: `install.py` fills in your entities). |
| `install.py` | Creates the helpers, the level script, the regulate automation and the health alerts through HA's API. |
| `settings.example.json` | Your entities and tuning for `install.py`. |

## Install

1. Copy `homeassistant/custom_components/s19_heater/` to your HA `custom_components/`.
2. Add `configuration.example.yaml` to `configuration.yaml` (your miner's IP, your room sensor), restart HA.
   `sensor.s19volt` should now show the running level and carry the level table as an attribute.
3. Copy `settings.example.json`, fill in your entities, and run (a long-lived token of an admin user):

   ```
   pip install pyyaml websockets
   HA_URL=http://homeassistant.local:8123 HA_TOKEN=... python3 homeassistant/install.py my-settings.json
   ```

   It is safe to run again after an update. Everything it creates stays editable in the HA UI.
4. The health alerts read the miner's per-board sensors from the
   [hass-miner](https://github.com/Schnitzel/hass-miner) integration (`sensor.<prefix>_hashrate`,
   `sensor.<prefix>_board_<0..2>_board_hashrate`, `..._chip_temperature`, `switch.<prefix>_active`,
   `number.<prefix>_power_limit`). The thermostat itself does not need it.
5. Optional: set s19volt's alert webhook to `http://<ha>:8123/api/webhook/s19_alert` so its own events (reboots, log
   signatures, pool problems) reach the same notifications.

## How it regulates

Every 10 minutes and on every new room reading:

- **Band:** target ±0.5 °C.
- **Warm-up:** room 0.5 °C or more under target → the top level, held until the room is 0.2 °C under, then the learned
  need.
- **Overshoot:** room 0.5 °C or more over → pause until it is back at target, then resume at the learned need.
- **Inside the band:** at most one change per 30 minutes. Wanted wall watts = the running level's wall draw
  + `gain` × error of the last 30 minutes − `trend_gain` × trend (°C per hour over the last hour), mapped to the level
  whose measured wall draw is nearest.
- **Learned need:** UA × (target − outside, at least 3 °C). UA learns from flat hours (in band, nothing changed for an
  hour), drops 10 % on an overshoot pause and rises 10 % on entering warm-up.
- **Off mode:** pause, 5 minutes of fans, then the plug off. With heat wanted and the plug off, the plug comes on and the
  level is requested once s19volt answers.
- **Cap:** never above the highest level s19volt's chip-temperature cap allows.
- `input_number.s19_thermostat_min_power` / `_max_power` limit the levels the thermostat may use.

`gain` and `trend_gain` depend on the room. The defaults (1130 and 565 W) were fitted on a basement that gains about
2260 W per °C/h: `gain` ≈ half of what your room needs per °C/h of warming, `trend_gain` ≈ half of `gain`.

## API

See [INSTALL.md](INSTALL.md#thermostat-and-automation-api): `GET /api/heater`, `POST /api/level {"watts": N}`
(0 = pause).
