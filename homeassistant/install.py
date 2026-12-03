#!/usr/bin/env python3
"""Install (or update) the S19 heater thermostat in Home Assistant, through HA's config API.

  HA_URL=http://homeassistant.local:8123 HA_TOKEN=<long-lived admin token> python3 install.py settings.json

Creates or updates, all UI-editable afterwards:
  - helpers (learned UA, min/max level, trend history, warm-up flag, test mode), only when missing
  - script.s19_set_level: the thermostat's only way to change the miner (a level, or 0 = pause)
  - automation "S19 thermostat - regulate" (regulate.yaml)
  - health alerts: miner offline, hot, low hashrate, board lagging, temperature sensors, events posted by s19volt
Needs first (see docs/HA-THERMOSTAT.md): the configuration.yaml part (configuration.example.yaml), the s19_heater
custom component, and the hass-miner integration for the miner's sensors (alerts only). Safe to run again.
"""
import asyncio, json, os, re, sys, urllib.request

import yaml

HERE = os.path.dirname(os.path.abspath(__file__))
HA = os.environ.get("HA_URL", "").rstrip("/")
TOKEN = os.environ.get("HA_TOKEN", "")


def api(method, path, body=None):
    r = urllib.request.Request(f"{HA}/api/{path}", method=method, data=None if body is None else json.dumps(body).encode(),
                               headers={"Authorization": f"Bearer {TOKEN}", "Content-Type": "application/json"})
    with urllib.request.urlopen(r, timeout=30) as f:
        return json.loads(f.read().decode() or "null")


async def _ws(msgs):
    import websockets
    url = re.sub(r"^http", "ws", HA) + "/api/websocket"
    async with websockets.connect(url, max_size=None) as w:
        await w.recv()
        await w.send(json.dumps({"type": "auth", "access_token": TOKEN}))
        if json.loads(await w.recv()).get("type") != "auth_ok":
            sys.exit("HA refused the token")
        out = []
        for i, m in enumerate(msgs, 1):
            await w.send(json.dumps({**m, "id": i}))
            out.append(json.loads(await w.recv()))
        return out


def ws(msgs):
    return asyncio.run(_ws(msgs))


# ---------------------------------------------------------------------------------------------------- settings

DEFAULTS = {
    "climate": "climate.s19_heater",       # the s19_heater thermostat entity
    "heater": "sensor.s19volt",            # rest sensor on s19volt's /api/heater
    "room_sensor": None,                   # required: room temperature sensor
    "plug": None,                          # required: switch that powers the miner (smart plug / contactor)
    "notify": None,                        # required: notify service for pushes, e.g. notify.mobile_app_my_phone
    "outdoor": [],                         # weather.* (temperature attribute) or sensor.* entities, first that answers wins
    "outdoor_default": 5,                  # °C when none answers
    "miner_prefix": "s19",                 # hass-miner entity prefix: sensor.<p>_hashrate, sensor.<p>_board_<i>_..., switch.<p>_active
    "gain": 1130,                          # W per °C of error (fit your room: about half the W per °C/h the room gains)
    "trend_gain": 565,                     # W per °C/h of trend
    "ua_default": 72,                      # starting learned need, W per °C of inside-outside gap
    "ua_alpha": 0.06,                      # UA learning rate per 10-min tick (~3 h time constant)
    "small_step_w": 250,                   # in band, a level change smaller than this waits 60 min instead of 30
    "small_err": 0.15,                     # ... and needs the room's 30-min average this far off target on that side
    "settle_min": 60,                      # after a resume, warm-up exit or setpoint change: slope ignored, no UA learning
    "walls_tau_min": 120,                  # time constant of the walls/furniture estimate (slow average of the room)
    "mass_k": 300,                         # W less need per °C the walls estimate is above target (more when below)
    "hold_band": 0.1,                      # no level change while the room predicted at the next decision is this close to target
}


def load_settings(path):
    s = {**DEFAULTS, **json.load(open(path))}
    missing = [k for k, v in s.items() if v is None]
    if missing:
        sys.exit(f"settings: missing {', '.join(missing)}")
    expr = str(s["outdoor_default"])
    for e in reversed(s["outdoor"]):
        cur = f"state_attr('{e}', 'temperature')" if e.startswith("weather.") else f"states('{e}')"
        expr = f"{cur} | float({expr})"
    s["outdoor_expr"] = "{{ " + expr.replace('"', "'") + " }}"
    return s


def render(text, s):
    out = re.sub(r"\$\{(\w+)\}", lambda m: str(s[m.group(1)]), text)
    if "${" in out:
        sys.exit("unfilled placeholder in " + out[out.index("${"):][:40])
    return out


# ---------------------------------------------------------------------------------------------------- helpers

def helpers(s):
    return [  # (entity_id, ws create message)
        ("input_number.s19_thermostat_ua", {"type": "input_number/create", "name": "s19_thermostat_ua", "min": 15, "max": 250,
                                            "step": 0.1, "initial": s["ua_default"], "mode": "box", "unit_of_measurement": "W/°C"}),
        ("input_number.s19_thermostat_min_power", {"type": "input_number/create", "name": "s19_thermostat_min_power", "min": 0,
                                                   "max": 3000, "step": 10, "initial": 0, "mode": "box", "unit_of_measurement": "W"}),
        ("input_number.s19_thermostat_max_power", {"type": "input_number/create", "name": "s19_thermostat_max_power", "min": 0,
                                                   "max": 3000, "step": 10, "initial": 3000, "mode": "box", "unit_of_measurement": "W"}),
        ("input_number.s19_thermostat_applied_target", {"type": "input_number/create", "name": "s19_thermostat_applied_target",
                                                        "min": 0, "max": 40, "step": 0.1, "mode": "box"}),
        ("input_number.s19_thermostat_settle_from", {"type": "input_number/create", "name": "s19_thermostat_settle_from",
                                                     "min": 0, "max": 4000000000, "step": 1, "initial": 0, "mode": "box"}),
        ("input_number.s19_thermostat_walls", {"type": "input_number/create", "name": "s19_thermostat_walls",
                                               "min": 0, "max": 40, "step": 0.01, "initial": 0, "mode": "box", "unit_of_measurement": "°C"}),
        ("input_text.s19_thermostat_hist", {"type": "input_text/create", "name": "s19_thermostat_hist", "max": 255}),
        ("input_boolean.s19_thermostat_warmup", {"type": "input_boolean/create", "name": "s19_thermostat_warmup"}),
        ("input_boolean.s19_test_mode", {"type": "input_boolean/create", "name": "s19_test_mode"}),
    ]


# ---------------------------------------------------------------------------------------------------- script

def level_script(s):
    return {
        "alias": "S19 set level (s19volt)",
        "description": ("Asks s19volt for a level (rounded down to its table; it pauses, cools, changes, resumes and trims) "
                        "or, with watts 0, a pause (trim to 0 first). The thermostat's only way to change the miner."),
        "mode": "queued",
        "fields": {"watts": {"name": "Watts (0 = pause)", "required": True,
                             "selector": {"number": {"min": 0, "max": 3000, "step": 10}}}},
        "sequence": [
            {"action": "rest_command.s19volt_level", "data": {"watts": "{{ watts | int }}"},
             "response_variable": "lv", "continue_on_error": True},
            {"if": [{"condition": "template", "value_template": "{{ lv is not defined or lv.status != 200 }}"}],
             "then": [{"action": s["notify"], "continue_on_error": True,
                       "data": {"title": "S19 thermostat",
                                "message": "s19volt did not take {{ 'the pause' if watts | int == 0 else (watts ~ ' W') }} "
                                           "(HTTP {{ lv.status if lv is defined else 'no answer' }})"}}]},
            {"action": "homeassistant.update_entity", "continue_on_error": True, "target": {"entity_id": s["heater"]}},
        ],
    }


# ---------------------------------------------------------------------------------------------------- alerts

def alerts(s):
    p, heater, push, plug, clim = s["miner_prefix"], s["heater"], s["notify"], s["plug"], s["climate"]
    test = "input_boolean.s19_test_mode"
    age = "(now() - states.{e}.last_changed).total_seconds()"
    be = f"(state_attr('{heater}', 'boards') or '123')"           # enabled boards, e.g. "123", "13"

    def on(i):
        return f"('{i + 1}' in {be})"

    rates = "([" + ", ".join(f"({on(i)}) | iif(states('sensor.{p}_board_{i}_board_hashrate') | float(0), none)" for i in range(3)) + "] | reject('none') | list)"
    chips = "[" + ", ".join(f"states('sensor.{p}_board_{i}_chip_temperature') | float(0)" for i in range(3)) + "]"
    sensors_missing = "(" + " or ".join(f"({on(i)} and states('sensor.{p}_board_{i}_chip_temperature') in ['unknown', 'unavailable'])" for i in range(3)) + ")"
    # planned downtime: test mode, thermostat off, plug off, mining paused, or plug / mining switched < 15 min ago
    planned = (f"(is_state('{test}', 'on') or is_state('{clim}', 'off') or is_state('{plug}', 'off') or is_state('switch.{p}_active', 'off') "
               f"or state_attr('{heater}', 'paused') == true or {age.format(e=plug)} < 900 or {age.format(e=f'switch.{p}_active')} < 900)")
    # hashrate checks only after 20 min of mining, 10 min after a power-target change, never while s19volt changes level
    steady = (f"(not {planned} and {age.format(e=f'switch.{p}_active')} > 1200 and {age.format(e=f'number.{p}_power_limit')} > 600 "
              f"and state_attr('{heater}', 'phase') in ['idle', none])")

    def rule(key, cond, msg):
        return {
            "id": f"s19_alert_{key}", "alias": f"S19 alert: {key}", "mode": "single",
            "description": "S19 health alert: holds 3 min -> push; again every 6 h while it lasts; push when cleared. Installed by homeassistant/install.py.",
            "triggers": [{"trigger": "template", "value_template": "{{ " + cond + " }}", "for": {"minutes": 3}}],
            "actions": [
                {"variables": {"t0": "{{ now() }}"}},
                {"action": push, "continue_on_error": True, "data": {"title": "⚠️ S19", "message": msg}},
                {"repeat": {"until": [{"condition": "template", "value_template": "{{ not (" + cond + ") }}"}],
                            "sequence": [
                                {"wait_template": "{{ not (" + cond + ") }}", "timeout": "06:00:00"},
                                {"if": [{"condition": "template", "value_template": "{{ not wait.completed }}"}],
                                 "then": [{"action": push, "continue_on_error": True,
                                           "data": {"title": "⚠️ S19 STILL", "message": msg + " — for {{ ((now() - t0).total_seconds() / 3600) | round(1) }} h now"}}]}]}},
                {"action": push, "continue_on_error": True,
                 "data": {"title": "✅ S19 cleared", "message": key + " after {{ ((now() - t0).total_seconds() / 60) | round(0) | int }} min"}}]}

    rules = [
        rule("miner_offline", f"is_state('{test}', 'off') and is_state('{clim}', 'heat') and is_state('{plug}', 'on') "
             f"and states('sensor.{p}_hashrate') | float(0) < 1 and {age.format(e=f'sensor.{p}_hashrate')} > 600 "
             f"and not is_state('switch.{p}_active', 'off') and state_attr('{heater}', 'paused') != true",
             f"miner not hashing for 10+ min while heat is wanted and its plug reports ON (unplugged? breaker? PSU?) - room {{{{ states('{s['room_sensor']}') }}}} °C"),
        rule("hot", chips + " | max >= 85", "chip temp {{ " + chips + " | max }} °C (s19volt's cap steps down at 82 by default; Braiins hot_temp 85)"),
        rule("low_hashrate", f"{steady} and states('sensor.{p}_hashrate') | float(0) < states('number.{p}_power_limit') | float(1400) / 45",
             f"hashrate {{{{ states('sensor.{p}_hashrate') }}}} TH/s at {{{{ states('number.{p}_power_limit') }}}} W (alert below target/45)"),
        rule("board_lagging", f"{steady} and {rates} | length >= 2 and ({rates} | min) < ({rates} | sort)[1] * 0.6",
             "a board is lagging/dead: {{ " + rates + " | map('round', 1) | list }} TH/s"),
        rule("temp_sensors", f"not {planned} and {age.format(e=f'switch.{p}_active')} > 300 and {sensors_missing}",
             "board temperature sensor(s) not reporting"),
    ]
    webhook = {  # s19volt posts boot / log signatures / pool events to webhook "s19_alert" (its -alert flag; install.sh asks for the URL)
        "id": "s19_alert_from_miner", "alias": "S19 alert: from the miner (s19volt)", "mode": "queued",
        "description": ("s19volt posts boot / log signatures / no_pool / wallet events here. A boot with uptime < 15 min that "
                        "isn't a planned plug switch = reboot alert; an s19volt service restart (long uptime) is only logged."),
        "triggers": [{"trigger": "webhook", "webhook_id": "s19_alert", "allowed_methods": ["POST"], "local_only": True}],
        "actions": [
            {"if": [{"condition": "state", "entity_id": test, "state": "on"}],
             "then": [{"action": "logbook.log", "data": {"name": "S19 (test mode)", "message": "{{ trigger.json.event }}: {{ trigger.json.detail }}"}},
                      {"stop": "test mode"}]},
            {"variables": {"ev": "{{ trigger.json.event }}", "detail": "{{ trigger.json.detail }}",
                           "up": "{{ (trigger.json.detail | regex_findall_index('uptime ([0-9.]+)') | float(99999)) if trigger.json.event == 'boot' else 0 }}"}},
            {"choose": [
                {"conditions": [{"condition": "template", "value_template": "{{ ev == 'boot' }}"}],
                 "sequence": [{"if": [{"condition": "template", "value_template": "{{ up < 900 and " + age.format(e=plug) + " > up + 120 }}"}],
                               "then": [{"action": push, "continue_on_error": True,
                                         "data": {"title": "⚠️ S19 rebooted", "message": "miner rebooted on its own (uptime {{ up | int }} s, plug not switched) - watchdog/crash?"}}],
                               "else": [{"action": "logbook.log", "data": {"name": "S19", "message": "{{ detail }}"}}]}]},
                {"conditions": [{"condition": "template", "value_template": "{{ ev.endswith('_cleared') }}"}],
                 "sequence": [{"action": push, "continue_on_error": True, "data": {"title": "✅ S19 cleared", "message": "{{ detail }}"}}]}],
             "default": [{"action": push, "continue_on_error": True, "data": {"title": "⚠️ S19 {{ ev }}", "message": "{{ detail }}"}}]}]}
    return rules + [webhook]


# ---------------------------------------------------------------------------------------------------- main

def main():
    if len(sys.argv) != 2 or not HA or not TOKEN:
        sys.exit(__doc__)
    s = load_settings(sys.argv[1])
    have = {x["entity_id"] for x in api("GET", "states")}
    for need in (s["heater"], s["room_sensor"], s["plug"], s["climate"]):
        if need not in have:
            print(f"warning: {need} does not exist yet (see docs/HA-THERMOSTAT.md)")
    new = [m for e, m in helpers(s) if e not in have]
    for m, r in zip(new, ws(new) if new else []):
        print("helper", m["name"], "created" if r.get("success") else r.get("error"))
    print("script s19_set_level", api("POST", "config/script/config/s19_set_level", level_script(s)))
    reg = yaml.safe_load(render(open(os.path.join(HERE, "regulate.yaml")).read(), s))
    print("automation", reg["id"], api("POST", f"config/automation/config/{reg['id']}", reg))
    for a in alerts(s):
        print("automation", a["id"], api("POST", f"config/automation/config/{a['id']}", a))


if __name__ == "__main__":
    main()
