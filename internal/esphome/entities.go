package esphome

import (
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/sigmundfred/ion/pkg/protocol"
)

// VendorPrefix prefixes the capability of every ESPHome entity: an entity
// "Relais 2" becomes the capability x-esphome.relais_2.
const VendorPrefix = "x-esphome."

// Capabilities that are not entities.
const (
	CapNode   = VendorPrefix + "node"   // online, version, ip
	CapAction = VendorPrefix + "action" // user-defined actions (api: actions:)
	CapHA     = VendorPrefix + "ha"     // Home Assistant actions and events sent by the device
)

// entity is one entity of a node, whatever its platform.
type entity struct {
	kind     string // binary_sensor, sensor, switch, light...
	key      uint32
	name     string
	objectID string
	deviceID uint32
	class    string
	category int32
	disabled bool
	info     any // the ListEntities*Response

	slug   string          // capability suffix, unique on its Ion device
	local  string          // Ion device that exposes it
	claims map[string]bool // catalogue capabilities or attributes it feeds ("onoff", "power.watts"...)
	last   any             // last state message
}

func (e *entity) cap() string { return VendorPrefix + e.slug }

// entityOf turns a ListEntities*Response into an entity; ok is false for other messages.
func entityOf(m any) (*entity, bool) {
	e := &entity{info: m}
	switch v := m.(type) {
	case *ListEntitiesBinarySensorResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.class, e.category, e.disabled = "binary_sensor", v.Key, v.Name, v.ObjectID, v.DeviceID, v.DeviceClass, v.EntityCategory, v.Disabled
	case *ListEntitiesCoverResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.class, e.category, e.disabled = "cover", v.Key, v.Name, v.ObjectID, v.DeviceID, v.DeviceClass, v.EntityCategory, v.Disabled
	case *ListEntitiesFanResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "fan", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesLightResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "light", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesSensorResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.class, e.category, e.disabled = "sensor", v.Key, v.Name, v.ObjectID, v.DeviceID, v.DeviceClass, v.EntityCategory, v.Disabled
	case *ListEntitiesSwitchResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.class, e.category, e.disabled = "switch", v.Key, v.Name, v.ObjectID, v.DeviceID, v.DeviceClass, v.EntityCategory, v.Disabled
	case *ListEntitiesTextSensorResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.class, e.category, e.disabled = "text_sensor", v.Key, v.Name, v.ObjectID, v.DeviceID, v.DeviceClass, v.EntityCategory, v.Disabled
	case *ListEntitiesCameraResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "camera", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesClimateResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "climate", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesNumberResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.class, e.category, e.disabled = "number", v.Key, v.Name, v.ObjectID, v.DeviceID, v.DeviceClass, v.EntityCategory, v.Disabled
	case *ListEntitiesSelectResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "select", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesSirenResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "siren", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesLockResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "lock", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesButtonResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.class, e.category, e.disabled = "button", v.Key, v.Name, v.ObjectID, v.DeviceID, v.DeviceClass, v.EntityCategory, v.Disabled
	case *ListEntitiesMediaPlayerResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "media_player", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesAlarmControlPanelResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "alarm_control_panel", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesTextResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "text", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesDateResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "date", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesTimeResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "time", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesDateTimeResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.category, e.disabled = "datetime", v.Key, v.Name, v.ObjectID, v.DeviceID, v.EntityCategory, v.Disabled
	case *ListEntitiesEventResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.class, e.category, e.disabled = "event", v.Key, v.Name, v.ObjectID, v.DeviceID, v.DeviceClass, v.EntityCategory, v.Disabled
	case *ListEntitiesValveResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.class, e.category, e.disabled = "valve", v.Key, v.Name, v.ObjectID, v.DeviceID, v.DeviceClass, v.EntityCategory, v.Disabled
	case *ListEntitiesUpdateResponse:
		e.kind, e.key, e.name, e.objectID, e.deviceID, e.class, e.category, e.disabled = "update", v.Key, v.Name, v.ObjectID, v.DeviceID, v.DeviceClass, v.EntityCategory, v.Disabled
	default:
		return nil, false
	}
	return e, true
}

// stateKey returns the entity key of a state message, or false.
func stateKey(m any) (uint32, bool) {
	switch v := m.(type) {
	case *BinarySensorStateResponse:
		return v.Key, true
	case *CoverStateResponse:
		return v.Key, true
	case *FanStateResponse:
		return v.Key, true
	case *LightStateResponse:
		return v.Key, true
	case *SensorStateResponse:
		return v.Key, true
	case *SwitchStateResponse:
		return v.Key, true
	case *TextSensorStateResponse:
		return v.Key, true
	case *ClimateStateResponse:
		return v.Key, true
	case *NumberStateResponse:
		return v.Key, true
	case *SelectStateResponse:
		return v.Key, true
	case *SirenStateResponse:
		return v.Key, true
	case *LockStateResponse:
		return v.Key, true
	case *MediaPlayerStateResponse:
		return v.Key, true
	case *AlarmControlPanelStateResponse:
		return v.Key, true
	case *TextStateResponse:
		return v.Key, true
	case *DateStateResponse:
		return v.Key, true
	case *TimeStateResponse:
		return v.Key, true
	case *DateTimeStateResponse:
		return v.Key, true
	case *EventResponse:
		return v.Key, true
	case *ValveStateResponse:
		return v.Key, true
	case *UpdateStateResponse:
		return v.Key, true
	}
	return 0, false
}

// Slug turns an entity name into a capability suffix, like ESPHome builds
// object ids: lower case, accents removed, anything else becomes "_".
func Slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		r = unaccent(r)
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || unicode.IsSpace(r) || r == '.' || r == '/' || r == '\'':
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "_") {
				b.WriteByte('_')
			}
		}
	}
	return strings.Trim(b.String(), "_")
}

func unaccent(r rune) rune {
	switch r {
	case 'à', 'â', 'ä', 'á', 'ã', 'å':
		return 'a'
	case 'ç':
		return 'c'
	case 'é', 'è', 'ê', 'ë':
		return 'e'
	case 'î', 'ï', 'í', 'ì':
		return 'i'
	case 'ô', 'ö', 'ó', 'ò', 'õ':
		return 'o'
	case 'ù', 'û', 'ü', 'ú':
		return 'u'
	case 'ÿ':
		return 'y'
	case 'ñ':
		return 'n'
	case 'œ':
		return 'o'
	}
	return r
}

// --- catalogue mapping ---

// primary catalogue capabilities: at most one entity per device can bring each;
// a device with two of them (multi-relay board) is split, one Ion device per entity.
var primaryCaps = map[string]bool{"onoff": true, "cover": true, "lock": true, "thermostat": true, "media": true}

// catalogueOf lists what the entity can bring from the catalogue: capability
// names, or "cap.attr" for sensors sharing a capability (power.watts / power.energy).
func catalogueOf(e *entity) []string {
	actuator := e.category == CategoryNone
	switch v := e.info.(type) {
	case *ListEntitiesSwitchResponse, *ListEntitiesFanResponse, *ListEntitiesSirenResponse:
		if actuator {
			return []string{"onoff"}
		}
	case *ListEntitiesLightResponse:
		if !actuator {
			return nil
		}
		out := []string{"onoff"}
		caps := lightCaps(v)
		if caps&capBrightness != 0 {
			out = append(out, "level")
		}
		if caps&(capRGB|capColorTemp|capColdWarm) != 0 {
			out = append(out, "color")
		}
		return out
	case *ListEntitiesCoverResponse:
		if actuator {
			return []string{"cover"}
		}
	case *ListEntitiesLockResponse:
		if actuator {
			return []string{"lock"}
		}
	case *ListEntitiesClimateResponse:
		if actuator {
			out := []string{"thermostat"}
			if climateFlags(v)&climateCurrentTemp != 0 && v.TemperatureUnit != 1 {
				out = append(out, "temperature.value")
			}
			return out
		}
	case *ListEntitiesMediaPlayerResponse:
		if actuator {
			return []string{"media", "volume"}
		}
	case *ListEntitiesSensorResponse:
		unit := strings.TrimSpace(v.Unit)
		switch {
		case e.class == "temperature" || unit == "°C" || unit == "°F" || unit == "K":
			if unit == "°C" || unit == "°F" || unit == "K" {
				return []string{"temperature.value"}
			}
		case e.class == "humidity" && unit == "%":
			return []string{"humidity.value"}
		case e.class == "illuminance" || unit == "lx":
			return []string{"illuminance.value"}
		case e.class == "power" && (unit == "W" || unit == "kW"):
			return []string{"power.watts"}
		case e.class == "energy" && (unit == "Wh" || unit == "kWh"):
			return []string{"power.energy"}
		case e.class == "battery" && unit == "%":
			return []string{"battery.level"}
		case e.class == "signal_strength" && unit == "dBm":
			return []string{"link.rssi"}
		}
	case *ListEntitiesBinarySensorResponse:
		switch e.class {
		case "motion", "occupancy", "presence":
			return []string{"motion.detected"}
		case "door", "window", "opening", "garage_door":
			return []string{"contact.open"}
		case "battery":
			return []string{"battery.low"}
		}
	case *ListEntitiesEventResponse:
		if e.class == "button" || e.class == "doorbell" {
			return []string{"button.press"}
		}
	}
	return nil
}

func capOf(claim string) string {
	if c, _, ok := strings.Cut(claim, "."); ok {
		return c
	}
	return claim
}

func lightCaps(v *ListEntitiesLightResponse) int32 {
	var caps int32
	for _, m := range v.ColorModes {
		caps |= m
	}
	if len(v.ColorModes) == 0 { // before ESPHome 2021.8
		if v.LegacyBrightness {
			caps |= capBrightness
		}
		if v.LegacyRGB {
			caps |= capRGB
		}
		if v.LegacyColorTemp {
			caps |= capColorTemp
		}
	}
	return caps
}

func climateFlags(v *ListEntitiesClimateResponse) uint32 {
	if v.FeatureFlags != 0 {
		return v.FeatureFlags
	}
	var f uint32
	if v.SupportsCurrentTemp {
		f |= climateCurrentTemp
	}
	if v.SupportsTwoPoint {
		f |= climateTwoPoint
	}
	if v.SupportsAction {
		f |= climateAction
	}
	if v.SupportsCurrentHumidity {
		f |= climateCurrentHumidity
	}
	if v.SupportsTargetHumidity {
		f |= climateTargetHumidity
	}
	return f
}

// --- enums ---

var (
	climateModes   = []string{"off", "heat_cool", "cool", "heat", "fan_only", "dry", "auto"}
	climateActions = map[int32]string{0: "off", 2: "cooling", 3: "heating", 4: "idle", 5: "drying", 6: "fan", 7: "defrosting"}
	climateFans    = []string{"on", "off", "auto", "low", "medium", "high", "middle", "focus", "diffuse", "quiet"}
	climateSwings  = []string{"off", "both", "vertical", "horizontal"}
	climatePresets = []string{"none", "home", "away", "boost", "comfort", "eco", "sleep", "activity"}
	lockStates     = []string{"none", "locked", "unlocked", "jammed", "locking", "unlocking", "opening", "open"}
	mediaStates    = []string{"none", "idle", "playing", "paused", "announcing", "off", "on"}
	alarmStates    = []string{"disarmed", "armed_home", "armed_away", "armed_night", "armed_vacation", "armed_custom_bypass", "pending", "arming", "disarming", "triggered"}
	coverMoves     = []string{"stopped", "up", "down"}
	valveMoves     = []string{"stopped", "opening", "closing"}
)

func enumName(list []string, i int32) string {
	if i >= 0 && int(i) < len(list) {
		return list[i]
	}
	return ""
}

func enumIndex(list []string, s string) (int32, bool) {
	for i, v := range list {
		if v == s {
			return int32(i), true
		}
	}
	return 0, false
}

func namesOf(list []string, idx []int32) []string {
	out := make([]string, 0, len(idx))
	for _, i := range idx {
		if n := enumName(list, i); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// --- declarations ---

func fp(v float64) *float64 { return &v }

var (
	tBool    = protocol.TypeDecl{Type: "bool"}
	tString  = protocol.TypeDecl{Type: "string"}
	tPercent = protocol.TypeDecl{Type: "int", Unit: "%", Min: fp(0), Max: fp(100)}
	tColor   = protocol.TypeDecl{Type: "color"}
	tDur     = protocol.TypeDecl{Type: "duration"}
)

func tEnum(v []string) protocol.TypeDecl { return protocol.TypeDecl{Type: "enum", Values: v} }

func onOffCmds() map[string]protocol.CmdDecl {
	return map[string]protocol.CmdDecl{"on": {}, "off": {}, "toggle": {}}
}

// vendorCap declares the x-esphome.<slug> capability of an entity.
func vendorCap(e *entity) protocol.CapDecl {
	c := protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{}, Cmds: map[string]protocol.CmdDecl{}}
	switch v := e.info.(type) {
	case *ListEntitiesBinarySensorResponse:
		c.Attrs["on"] = tBool
	case *ListEntitiesSensorResponse:
		t := protocol.TypeDecl{Type: "float", Unit: v.Unit}
		if v.AccuracyDecimals > 0 {
			t.Step = fp(math.Pow10(-int(v.AccuracyDecimals)))
		} else {
			t.Step = fp(1)
		}
		c.Attrs["value"] = t
	case *ListEntitiesTextSensorResponse:
		c.Attrs["value"] = tString
	case *ListEntitiesSwitchResponse:
		c.Attrs["on"] = tBool
		c.Cmds = onOffCmds()
	case *ListEntitiesLightResponse:
		c.Attrs["on"] = tBool
		c.Cmds = onOffCmds()
		set := protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"transition": tDur, "flash": tDur}}
		caps := lightCaps(v)
		if caps&capBrightness != 0 {
			c.Attrs["brightness"] = tPercent
			set.Args["brightness"] = tPercent
		}
		if caps&(capRGB|capColorTemp|capColdWarm) != 0 {
			c.Attrs["color"] = tColor
			set.Args["color"] = tColor
		}
		if caps&capColorTemp != 0 || caps&capColdWarm != 0 {
			ct := protocol.TypeDecl{Type: "int", Unit: "mired"}
			if v.MinMireds > 0 && v.MaxMireds > v.MinMireds {
				ct.Min, ct.Max = fp(math.Round(float64(v.MinMireds))), fp(math.Round(float64(v.MaxMireds)))
			}
			c.Attrs["ct"] = ct
			set.Args["ct"] = ct
		}
		if len(v.Effects) > 0 {
			c.Attrs["effect"] = tEnum(v.Effects)
			set.Args["effect"] = tEnum(v.Effects)
		}
		c.Cmds["set"] = set
	case *ListEntitiesFanResponse:
		c.Attrs["on"] = tBool
		c.Cmds = onOffCmds()
		set := protocol.CmdDecl{Args: map[string]protocol.TypeDecl{}}
		if v.SupportsSpeed && v.SpeedCount > 0 {
			t := protocol.TypeDecl{Type: "int", Min: fp(0), Max: fp(float64(v.SpeedCount))}
			c.Attrs["speed"], set.Args["speed"] = t, t
		}
		if v.SupportsOscillation {
			c.Attrs["oscillating"], set.Args["oscillating"] = tBool, tBool
		}
		if v.SupportsDirection {
			t := tEnum([]string{"forward", "reverse"})
			c.Attrs["direction"], set.Args["direction"] = t, t
		}
		if len(v.PresetModes) > 0 {
			t := tEnum(v.PresetModes)
			c.Attrs["preset"], set.Args["preset"] = t, t
		}
		if len(set.Args) > 0 {
			c.Cmds["set"] = set
		}
	case *ListEntitiesCoverResponse:
		c.Attrs["position"] = tPercent
		c.Attrs["moving"] = tEnum(coverMoves)
		c.Cmds["open"], c.Cmds["close"] = protocol.CmdDecl{}, protocol.CmdDecl{}
		if v.SupportsStop {
			c.Cmds["stop"] = protocol.CmdDecl{}
		}
		set := protocol.CmdDecl{Args: map[string]protocol.TypeDecl{}}
		if v.SupportsPosition {
			set.Args["position"] = tPercent
		}
		if v.SupportsTilt {
			c.Attrs["tilt"] = tPercent
			set.Args["tilt"] = tPercent
		}
		if len(set.Args) > 0 {
			c.Cmds["set"] = set
		}
	case *ListEntitiesValveResponse:
		c.Attrs["position"] = tPercent
		c.Attrs["moving"] = tEnum(valveMoves)
		c.Cmds["open"], c.Cmds["close"] = protocol.CmdDecl{}, protocol.CmdDecl{}
		if v.SupportsStop {
			c.Cmds["stop"] = protocol.CmdDecl{}
		}
		if v.SupportsPosition {
			c.Cmds["set"] = protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"position": tPercent}, Required: []string{"position"}}
		}
	case *ListEntitiesLockResponse:
		c.Attrs["state"] = tEnum(lockStates[1:])
		c.Attrs["locked"] = tBool
		code := protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"code": tString}}
		if v.RequiresCode {
			code.Required = []string{"code"}
		}
		c.Cmds["lock"], c.Cmds["unlock"] = code, code
		if v.SupportsOpen {
			c.Cmds["open"] = code
		}
		c.Signals = map[string]protocol.SignalDecl{"jammed": {}}
	case *ListEntitiesClimateResponse:
		unit := "°C"
		if v.TemperatureUnit == 1 {
			unit = "°F"
		} else if v.TemperatureUnit == 2 {
			unit = "K"
		}
		temp := protocol.TypeDecl{Type: "float", Unit: unit}
		target := temp
		if v.MaxTemp > v.MinTemp {
			target.Min, target.Max = fp(float64(v.MinTemp)), fp(float64(v.MaxTemp))
		}
		if v.TempStep > 0 {
			target.Step = fp(float64(v.TempStep))
		}
		flags := climateFlags(v)
		set := protocol.CmdDecl{Args: map[string]protocol.TypeDecl{}}
		if modes := namesOf(climateModes, v.Modes); len(modes) > 0 {
			c.Attrs["mode"], set.Args["mode"] = tEnum(modes), tEnum(modes)
		}
		if flags&climateCurrentTemp != 0 {
			c.Attrs["current"] = temp
		}
		if flags&(climateTwoPoint|climateRequiresTwoPoint) != 0 {
			c.Attrs["target_low"], c.Attrs["target_high"] = target, target
			set.Args["target_low"], set.Args["target_high"] = target, target
		}
		if flags&climateRequiresTwoPoint == 0 {
			c.Attrs["target"], set.Args["target"] = target, target
		}
		if flags&climateAction != 0 {
			c.Attrs["action"] = tEnum([]string{"off", "cooling", "heating", "idle", "drying", "fan", "defrosting"})
		}
		if flags&climateCurrentHumidity != 0 {
			c.Attrs["humidity"] = protocol.TypeDecl{Type: "float", Unit: "%"}
		}
		if flags&climateTargetHumidity != 0 {
			t := protocol.TypeDecl{Type: "float", Unit: "%"}
			if v.MaxHumidity > v.MinHumidity {
				t.Min, t.Max = fp(float64(v.MinHumidity)), fp(float64(v.MaxHumidity))
			}
			c.Attrs["target_humidity"], set.Args["target_humidity"] = t, t
		}
		if fans := append(namesOf(climateFans, v.FanModes), v.CustomFanModes...); len(fans) > 0 {
			c.Attrs["fan_mode"], set.Args["fan_mode"] = tEnum(fans), tEnum(fans)
		}
		if sw := namesOf(climateSwings, v.SwingModes); len(sw) > 0 {
			c.Attrs["swing_mode"], set.Args["swing_mode"] = tEnum(sw), tEnum(sw)
		}
		if pr := append(namesOf(climatePresets, v.Presets), v.CustomPresets...); len(pr) > 0 {
			c.Attrs["preset"], set.Args["preset"] = tEnum(pr), tEnum(pr)
		}
		c.Cmds["set"] = set
	case *ListEntitiesNumberResponse:
		t := protocol.TypeDecl{Type: "float", Unit: v.Unit, Min: fp(float64(v.Min)), Max: fp(float64(v.Max))}
		if v.Step > 0 {
			t.Step = fp(float64(v.Step))
		}
		c.Attrs["value"] = t
		c.Cmds["set"] = protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"value": t}, Required: []string{"value"}}
	case *ListEntitiesSelectResponse:
		c.Attrs["value"] = tEnum(v.Options)
		c.Cmds["set"] = protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"value": tEnum(v.Options)}, Required: []string{"value"}}
	case *ListEntitiesTextResponse:
		if v.Mode != 1 { // a password is never reported
			c.Attrs["value"] = tString
		}
		c.Cmds["set"] = protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"value": tString}, Required: []string{"value"}}
	case *ListEntitiesButtonResponse:
		c.Cmds["press"] = protocol.CmdDecl{}
	case *ListEntitiesSirenResponse:
		c.Attrs["on"] = tBool
		c.Cmds = onOffCmds()
		on := protocol.CmdDecl{Args: map[string]protocol.TypeDecl{}}
		if len(v.Tones) > 0 {
			on.Args["tone"] = tEnum(v.Tones)
		}
		if v.SupportsDuration {
			on.Args["duration"] = protocol.TypeDecl{Type: "int", Unit: "s", Min: fp(0)}
		}
		if v.SupportsVolume {
			on.Args["volume"] = tPercent
		}
		c.Cmds["on"] = on
	case *ListEntitiesMediaPlayerResponse:
		c.Attrs["state"] = tEnum(mediaStates[1:])
		c.Attrs["volume"] = tPercent
		c.Attrs["muted"] = tBool
		for _, k := range []string{"play", "pause", "toggle", "stop", "mute", "unmute", "turn_on", "turn_off"} {
			c.Cmds[k] = protocol.CmdDecl{}
		}
		c.Cmds["set_volume"] = protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"value": tPercent}, Required: []string{"value"}}
		c.Cmds["play_media"] = protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"url": tString, "announce": tBool}, Required: []string{"url"}}
	case *ListEntitiesAlarmControlPanelResponse:
		c.Attrs["state"] = tEnum(alarmStates)
		code := protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"code": tString}}
		arm := code
		if v.RequiresCode {
			code.Required = []string{"code"}
		}
		if v.RequiresCode && v.RequiresCodeToArm {
			arm.Required = []string{"code"}
		}
		c.Cmds["disarm"] = code
		for bit, name := range map[uint32]string{alarmArmHome: "arm_home", alarmArmAway: "arm_away", alarmArmNight: "arm_night",
			alarmArmVacation: "arm_vacation", alarmArmCustomBypass: "arm_custom_bypass", alarmTrigger: "trigger"} {
			if v.SupportedFeatures&bit != 0 {
				c.Cmds[name] = arm
			}
		}
	case *ListEntitiesDateResponse, *ListEntitiesTimeResponse, *ListEntitiesDateTimeResponse:
		c.Attrs["value"] = tString // 2026-12-16, 07:30:00, 2026-12-16T07:30:00+01:00
		c.Cmds["set"] = protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"value": tString}, Required: []string{"value"}}
	case *ListEntitiesEventResponse:
		c.Signals = map[string]protocol.SignalDecl{"fired": {Data: map[string]protocol.TypeDecl{"type": tEnum(v.EventTypes)}}}
	case *ListEntitiesUpdateResponse:
		c.Attrs["installed"] = tString
		c.Attrs["latest"] = tString
		c.Attrs["title"] = tString
		c.Attrs["in_progress"] = tBool
		c.Attrs["progress"] = tPercent
		c.Cmds["install"], c.Cmds["check"] = protocol.CmdDecl{}, protocol.CmdDecl{}
	}
	if len(c.Attrs) == 0 {
		c.Attrs = nil
	}
	if len(c.Cmds) == 0 {
		c.Cmds = nil
	}
	return c
}

// catalogueDecl returns the declaration of a catalogue capability brought by e
// (empty = catalogue as is; thermostat gets the range of the device).
func catalogueDecl(cap string, e *entity) protocol.CapDecl {
	if v, ok := e.info.(*ListEntitiesClimateResponse); ok && cap == "thermostat" {
		t := protocol.TypeDecl{Type: "float", Unit: "°C"}
		if v.MaxTemp > v.MinTemp && v.TemperatureUnit == 0 {
			t.Min, t.Max = fp(float64(v.MinTemp)), fp(float64(v.MaxTemp))
		}
		if v.TempStep > 0 && v.TemperatureUnit == 0 {
			t.Step = fp(float64(v.TempStep))
		}
		modes := []string{}
		seen := map[string]bool{}
		for _, m := range v.Modes {
			if n := ionMode(m); n != "" && !seen[n] {
				seen[n] = true
				modes = append(modes, n)
			}
		}
		for _, p := range v.Presets {
			if p == 5 && !seen["eco"] {
				modes = append(modes, "eco")
				seen["eco"] = true
			}
		}
		mode := tEnum(modes)
		return protocol.CapDecl{
			Attrs: map[string]protocol.TypeDecl{"target": t, "mode": mode},
			Cmds:  map[string]protocol.CmdDecl{"set": {Args: map[string]protocol.TypeDecl{"target": t, "mode": mode}}},
		}
	}
	return protocol.CapDecl{}
}

// ionMode maps an ESPHome climate mode to the thermostat modes of the catalogue.
func ionMode(m int32) string {
	switch m {
	case 0:
		return "off"
	case 2:
		return "cool"
	case 3:
		return "heat"
	case 1, 6:
		return "auto"
	}
	return ""
}

// --- states ---

func pct(f float32) int64 { return int64(math.Round(float64(f) * 100)) }

func round(v float64, decimals int32) float64 {
	if decimals < 0 {
		decimals = 0
	}
	if decimals > 6 {
		decimals = 6
	}
	p := math.Pow10(int(decimals))
	return math.Round(v*p) / p
}

func toCelsius(v float64, unit string) float64 {
	switch unit {
	case "°F":
		return round((v-32)*5/9, 2)
	case "K":
		return round(v-273.15, 2)
	}
	return v
}

// attrsOf returns the attributes of a state message: those of the vendor
// capability (without prefix) and the catalogue ones ("cap.attr") the entity may feed.
func attrsOf(e *entity, m any) (vendor, cat map[string]any) {
	vendor, cat = map[string]any{}, map[string]any{}
	switch s := m.(type) {
	case *BinarySensorStateResponse:
		if s.Missing {
			return
		}
		vendor["on"] = s.State
		switch e.class {
		case "motion", "occupancy", "presence":
			cat["motion.detected"] = s.State
		case "door", "window", "opening", "garage_door":
			cat["contact.open"] = s.State
		case "battery":
			cat["battery.low"] = s.State
		}
	case *SensorStateResponse:
		v := float64(s.State)
		if s.Missing || math.IsNaN(v) || math.IsInf(v, 0) {
			return
		}
		info := e.info.(*ListEntitiesSensorResponse)
		v = round(v, info.AccuracyDecimals)
		vendor["value"] = v
		unit := strings.TrimSpace(info.Unit)
		switch {
		case unit == "°C" || unit == "°F" || unit == "K":
			cat["temperature.value"] = toCelsius(v, unit)
		case e.class == "humidity":
			cat["humidity.value"] = v
		case e.class == "illuminance" || unit == "lx":
			cat["illuminance.value"] = v
		case e.class == "power":
			if unit == "kW" {
				v *= 1000
			}
			cat["power.watts"] = v
		case e.class == "energy":
			if unit == "Wh" {
				v /= 1000
			}
			cat["power.energy"] = v
		case e.class == "battery":
			cat["battery.level"] = int64(math.Round(v))
		case e.class == "signal_strength":
			cat["link.rssi"] = int64(math.Round(v))
		}
	case *TextSensorStateResponse:
		if !s.Missing {
			vendor["value"] = s.State
		}
	case *SwitchStateResponse:
		if !s.Missing {
			vendor["on"] = s.State
			cat["onoff.on"] = s.State
		}
	case *LightStateResponse:
		info := e.info.(*ListEntitiesLightResponse)
		caps := lightCaps(info)
		vendor["on"] = s.State
		cat["onoff.on"] = s.State
		if caps&capBrightness != 0 {
			vendor["brightness"] = pct(s.Brightness)
			cat["level.value"] = pct(s.Brightness)
		}
		mode := s.ColorMode
		if mode == 0 {
			mode = caps
		}
		h, sat := rgbToHS(float64(s.Red), float64(s.Green), float64(s.Blue))
		whiteCT := mode&(capColorTemp|capColdWarm) != 0 && s.ColorTemp > 0
		switch {
		case mode&capRGB != 0 && (sat > 0 || !whiteCT):
			col := map[string]any{"h": h, "s": sat}
			vendor["color"], cat["color.value"] = col, col
		case whiteCT:
			col := map[string]any{"ct": int64(math.Round(float64(s.ColorTemp)))}
			vendor["color"], cat["color.value"] = col, col
		}
		if caps&(capColorTemp|capColdWarm) != 0 && s.ColorTemp > 0 {
			vendor["ct"] = int64(math.Round(float64(s.ColorTemp)))
		}
		if len(info.Effects) > 0 && s.Effect != "" {
			vendor["effect"] = s.Effect
		}
	case *FanStateResponse:
		info := e.info.(*ListEntitiesFanResponse)
		vendor["on"] = s.State
		cat["onoff.on"] = s.State
		if info.SupportsSpeed && info.SpeedCount > 0 {
			vendor["speed"] = int64(s.SpeedLevel)
		}
		if info.SupportsOscillation {
			vendor["oscillating"] = s.Oscillating
		}
		if info.SupportsDirection {
			vendor["direction"] = []string{"forward", "reverse"}[s.Direction&1]
		}
		if len(info.PresetModes) > 0 && s.PresetMode != "" {
			vendor["preset"] = s.PresetMode
		}
	case *CoverStateResponse:
		info := e.info.(*ListEntitiesCoverResponse)
		vendor["position"] = pct(s.Position)
		vendor["moving"] = enumName(coverMoves, s.Operation)
		cat["cover.position"] = pct(s.Position)
		cat["cover.moving"] = enumName(coverMoves, s.Operation)
		if info.SupportsTilt {
			vendor["tilt"] = pct(s.Tilt)
		}
	case *ValveStateResponse:
		vendor["position"] = pct(s.Position)
		vendor["moving"] = enumName(valveMoves, s.Operation)
	case *LockStateResponse:
		if s.State == LockNone {
			return
		}
		vendor["state"] = enumName(lockStates, s.State)
		vendor["locked"] = s.State == LockLocked
		cat["lock.locked"] = s.State == LockLocked
	case *ClimateStateResponse:
		if s.Missing {
			return
		}
		info := e.info.(*ListEntitiesClimateResponse)
		flags := climateFlags(info)
		unit := []string{"°C", "°F", "K"}[info.TemperatureUnit%3]
		vendor["mode"] = enumName(climateModes, s.Mode)
		if flags&climateCurrentTemp != 0 && !math.IsNaN(float64(s.CurrentTemp)) {
			vendor["current"] = round(float64(s.CurrentTemp), 2)
			cat["temperature.value"] = toCelsius(round(float64(s.CurrentTemp), 2), unit)
		}
		if flags&climateRequiresTwoPoint == 0 && !math.IsNaN(float64(s.TargetTemp)) {
			vendor["target"] = round(float64(s.TargetTemp), 2)
			cat["thermostat.target"] = toCelsius(round(float64(s.TargetTemp), 2), unit)
		}
		if flags&(climateTwoPoint|climateRequiresTwoPoint) != 0 {
			vendor["target_low"] = round(float64(s.TargetTempLow), 2)
			vendor["target_high"] = round(float64(s.TargetTempHigh), 2)
		}
		if flags&climateAction != 0 {
			vendor["action"] = climateActions[s.Action]
		}
		if flags&climateCurrentHumidity != 0 && !math.IsNaN(float64(s.CurrentHumidity)) {
			vendor["humidity"] = round(float64(s.CurrentHumidity), 1)
		}
		if flags&climateTargetHumidity != 0 {
			vendor["target_humidity"] = round(float64(s.TargetHumidity), 1)
		}
		if s.CustomFanMode != "" {
			vendor["fan_mode"] = s.CustomFanMode
		} else if len(info.FanModes) > 0 {
			vendor["fan_mode"] = enumName(climateFans, s.FanMode)
		}
		if len(info.SwingModes) > 0 {
			vendor["swing_mode"] = enumName(climateSwings, s.SwingMode)
		}
		if s.CustomPreset != "" {
			vendor["preset"] = s.CustomPreset
		} else if len(info.Presets) > 0 {
			vendor["preset"] = enumName(climatePresets, s.Preset)
		}
		if s.Preset == 5 && s.Mode != 0 {
			cat["thermostat.mode"] = "eco"
		} else if m := ionMode(s.Mode); m != "" {
			cat["thermostat.mode"] = m
		}
	case *NumberStateResponse:
		v := float64(s.State)
		if s.Missing || math.IsNaN(v) {
			return
		}
		info := e.info.(*ListEntitiesNumberResponse)
		d := int32(0)
		if info.Step > 0 && info.Step < 1 {
			d = int32(math.Ceil(-math.Log10(float64(info.Step))))
		}
		vendor["value"] = round(v, d)
	case *SelectStateResponse:
		if !s.Missing {
			vendor["value"] = s.State
		}
	case *TextStateResponse:
		if info := e.info.(*ListEntitiesTextResponse); !s.Missing && info.Mode != 1 {
			vendor["value"] = s.State
		}
	case *SirenStateResponse:
		vendor["on"] = s.State
		cat["onoff.on"] = s.State
	case *MediaPlayerStateResponse:
		st := enumName(mediaStates, s.State)
		if st == "none" || st == "" {
			return
		}
		vendor["state"] = st
		vendor["volume"] = pct(s.Volume)
		vendor["muted"] = s.Muted
		switch st {
		case "playing", "announcing":
			cat["media.state"] = "playing"
		case "paused":
			cat["media.state"] = "paused"
		default:
			cat["media.state"] = "stopped"
		}
		cat["volume.value"] = pct(s.Volume)
		cat["volume.muted"] = s.Muted
	case *AlarmControlPanelStateResponse:
		vendor["state"] = enumName(alarmStates, s.State)
	case *DateStateResponse:
		if !s.Missing {
			vendor["value"] = pad(s.Year, 4) + "-" + pad(s.Month, 2) + "-" + pad(s.Day, 2)
		}
	case *TimeStateResponse:
		if !s.Missing {
			vendor["value"] = pad(s.Hour, 2) + ":" + pad(s.Minute, 2) + ":" + pad(s.Second, 2)
		}
	case *DateTimeStateResponse:
		if !s.Missing {
			vendor["value"] = epochString(s.EpochSeconds)
		}
	case *UpdateStateResponse:
		if s.Missing {
			return
		}
		vendor["installed"] = s.CurrentVersion
		vendor["latest"] = s.LatestVersion
		vendor["title"] = s.Title
		vendor["in_progress"] = s.InProgress
		if s.HasProgress {
			vendor["progress"] = int64(math.Round(float64(s.Progress)))
		}
	}
	return
}

func pad(v uint32, n int) string {
	s := strconv.FormatUint(uint64(v), 10)
	for len(s) < n {
		s = "0" + s
	}
	return s
}

// rgbToHS converts RGB (0..1) to the hue (0..360) and saturation (0..100) of Ion colours.
func rgbToHS(r, g, b float64) (float64, float64) {
	mx := math.Max(r, math.Max(g, b))
	mn := math.Min(r, math.Min(g, b))
	if mx <= 0 {
		return 0, 0
	}
	d := mx - mn
	var h float64
	switch {
	case d == 0:
		h = 0
	case mx == r:
		h = math.Mod((g-b)/d, 6)
	case mx == g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return math.Round(h), math.Round(d / mx * 100)
}

// hsToRGB converts a hue (0..360) and saturation (0..100) to RGB at full value.
func hsToRGB(h, s float64) (float64, float64, float64) {
	s = math.Max(0, math.Min(100, s)) / 100
	h = math.Mod(math.Mod(h, 360)+360, 360) / 60
	c := s
	x := c * (1 - math.Abs(math.Mod(h, 2)-1))
	m := 1 - c
	var r, g, b float64
	switch int(h) {
	case 0:
		r, g, b = c, x, 0
	case 1:
		r, g, b = x, c, 0
	case 2:
		r, g, b = 0, c, x
	case 3:
		r, g, b = 0, x, c
	case 4:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return r + m, g + m, b + m
}
