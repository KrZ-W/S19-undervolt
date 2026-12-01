"""Thermostat entity for an S19 miner used as a room heater, run by s19volt.

The entity only holds the target temperature and the heat/off mode, and shows the room temperature, whether the
miner heats and at what wall power. The "S19 thermostat - regulate" automation reads it and asks s19volt for a level.

configuration.yaml:
  climate:
    - platform: s19_heater
      name: S19 heater
      room_sensor: sensor.my_room_temperature
      heater_sensor: sensor.s19volt          # the rest sensor on s19volt's /api/heater
      initial_target: 21
"""
from homeassistant.components.climate import (
    ClimateEntity,
    ClimateEntityFeature,
    HVACAction,
    HVACMode,
)
from homeassistant.const import ATTR_TEMPERATURE, UnitOfTemperature
from homeassistant.core import callback
from homeassistant.helpers.event import async_track_state_change_event
from homeassistant.helpers.restore_state import RestoreEntity

CONF_ROOM = "room_sensor"
CONF_HEATER = "heater_sensor"


async def async_setup_platform(hass, config, async_add_entities, discovery_info=None):
    async_add_entities([S19Heater(
        config.get("name", "S19 heater"),
        config[CONF_ROOM],
        config.get(CONF_HEATER, "sensor.s19volt"),
        float(config.get("initial_target", 21)),
        config.get("unique_id", "s19_heater"),
    )])


class S19Heater(ClimateEntity, RestoreEntity):
    _attr_hvac_modes = [HVACMode.HEAT, HVACMode.OFF]
    _attr_supported_features = (
        ClimateEntityFeature.TARGET_TEMPERATURE
        | ClimateEntityFeature.TURN_ON
        | ClimateEntityFeature.TURN_OFF
    )
    _attr_temperature_unit = UnitOfTemperature.CELSIUS
    _attr_target_temperature_step = 0.5
    _attr_min_temp = 10
    _attr_max_temp = 26
    _attr_should_poll = False

    def __init__(self, name, room, heater, target, unique_id):
        self._attr_name = name
        self._attr_unique_id = unique_id
        self._room, self._heater = room, heater
        self._attr_target_temperature = target
        self._attr_hvac_mode = HVACMode.HEAT

    async def async_added_to_hass(self):
        await super().async_added_to_hass()
        if (last := await self.async_get_last_state()) is not None:
            if last.state in (HVACMode.HEAT, HVACMode.OFF):
                self._attr_hvac_mode = HVACMode(last.state)
            if (t := last.attributes.get(ATTR_TEMPERATURE)) is not None:
                self._attr_target_temperature = float(t)

        @callback
        def _changed(_event):
            self.async_write_ha_state()

        self.async_on_remove(async_track_state_change_event(self.hass, [self._room, self._heater], _changed))

    def _wall(self):
        """Estimated wall watts of the level s19volt runs (0 = paused / none / unknown)."""
        s = self.hass.states.get(self._heater)
        if s is None or not s.attributes.get("mining"):
            return 0
        try:
            level = int(float(s.state))
        except (TypeError, ValueError):
            return 0
        for x in s.attributes.get("levels") or []:
            if x.get("level") == level:
                return x.get("wall") or level
        return 0

    @property
    def current_temperature(self):
        s = self.hass.states.get(self._room)
        try:
            return float(s.state)
        except (AttributeError, TypeError, ValueError):
            return None

    @property
    def hvac_action(self):
        if self._attr_hvac_mode == HVACMode.OFF:
            return HVACAction.OFF
        return HVACAction.HEATING if self._wall() > 0 else HVACAction.IDLE

    @property
    def extra_state_attributes(self):
        return {"power_w": self._wall()}

    async def async_set_temperature(self, **kwargs):
        if (mode := kwargs.get("hvac_mode")) is not None:
            self._attr_hvac_mode = HVACMode(mode)
        if (t := kwargs.get(ATTR_TEMPERATURE)) is not None:
            self._attr_target_temperature = float(t)
        self.async_write_ha_state()

    async def async_set_hvac_mode(self, hvac_mode):
        self._attr_hvac_mode = HVACMode(hvac_mode)
        self.async_write_ha_state()

    async def async_turn_on(self):
        await self.async_set_hvac_mode(HVACMode.HEAT)

    async def async_turn_off(self):
        await self.async_set_hvac_mode(HVACMode.OFF)
