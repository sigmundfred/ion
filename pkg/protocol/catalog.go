package protocol

import (
	"fmt"
	"strings"
)

func f(v float64) *float64 { return &v }

var (
	tBool    = TypeDecl{Type: "bool"}
	tPercent = TypeDecl{Type: "int", Unit: "%", Min: f(0), Max: f(100)}
	tColor   = TypeDecl{Type: "color"}
	tDur     = TypeDecl{Type: "duration"}
)

// Catalog is the built-in capability catalogue (spec, section "Modèle d'entités").
var Catalog = map[string]CapDecl{
	"onoff": {
		Attrs: map[string]TypeDecl{"on": tBool},
		Cmds:  map[string]CmdDecl{"on": {}, "off": {}, "toggle": {}},
	},
	"level": {
		Attrs: map[string]TypeDecl{"value": tPercent},
		Cmds: map[string]CmdDecl{"set": {
			Args:     map[string]TypeDecl{"value": tPercent, "transition": tDur},
			Required: []string{"value"},
		}},
	},
	"color": {
		Attrs: map[string]TypeDecl{"value": tColor},
		Cmds: map[string]CmdDecl{"set": {
			Args:     map[string]TypeDecl{"value": tColor, "transition": tDur},
			Required: []string{"value"},
		}},
	},
	"cover": {
		Attrs: map[string]TypeDecl{
			"position": tPercent,
			"moving":   {Type: "enum", Values: []string{"up", "down", "stopped"}},
		},
		Cmds: map[string]CmdDecl{
			"open": {}, "close": {}, "stop": {},
			"set": {Args: map[string]TypeDecl{"position": tPercent}, Required: []string{"position"}},
		},
	},
	"lock": {
		Attrs:   map[string]TypeDecl{"locked": tBool},
		Cmds:    map[string]CmdDecl{"lock": {}, "unlock": {}},
		Signals: map[string]SignalDecl{"jammed": {}},
	},
	"thermostat": {
		Attrs: map[string]TypeDecl{
			"target": {Type: "float", Unit: "°C"},
			"mode":   {Type: "enum", Values: []string{"off", "heat", "cool", "auto", "eco"}},
		},
		Cmds: map[string]CmdDecl{"set": {Args: map[string]TypeDecl{
			"target": {Type: "float", Unit: "°C"},
			"mode":   {Type: "enum", Values: []string{"off", "heat", "cool", "auto", "eco"}},
		}}},
	},
	"temperature": {Attrs: map[string]TypeDecl{"value": {Type: "float", Unit: "°C"}}},
	"humidity":    {Attrs: map[string]TypeDecl{"value": {Type: "float", Unit: "%", Min: f(0), Max: f(100)}}},
	"illuminance": {Attrs: map[string]TypeDecl{"value": {Type: "float", Unit: "lx", Min: f(0)}}},
	"motion":      {Attrs: map[string]TypeDecl{"detected": tBool}},
	"contact":     {Attrs: map[string]TypeDecl{"open": tBool}},
	"power": {Attrs: map[string]TypeDecl{
		"watts":  {Type: "float", Unit: "W"},
		"energy": {Type: "float", Unit: "kWh"},
	}},
	"battery": {Attrs: map[string]TypeDecl{"level": tPercent, "low": tBool}},
	"button": {Signals: map[string]SignalDecl{"press": {Data: map[string]TypeDecl{
		"button": {Type: "int", Min: f(1)},
		"kind":   {Type: "enum", Values: []string{"single", "double", "long"}},
	}}}},
	// Audio players (Sonos, later Chromecast, Kodi...). For a grouped speaker the
	// media attributes and commands are those of its group.
	"media": {
		Attrs: map[string]TypeDecl{
			"state":  {Type: "enum", Values: []string{"playing", "paused", "stopped", "transitioning"}},
			"title":  {Type: "string"},
			"artist": {Type: "string"},
			"album":  {Type: "string"},
			"art":    {Type: "string"}, // cover URL
			"source": {Type: "string"}, // radio, tv, line-in, spotify, airplay, library, stream
		},
		Cmds: map[string]CmdDecl{"play": {}, "pause": {}, "toggle": {}, "stop": {}, "next": {}, "previous": {}},
	},
	"volume": {
		Attrs: map[string]TypeDecl{"value": tPercent, "muted": tBool},
		Cmds: map[string]CmdDecl{
			"set":    {Args: map[string]TypeDecl{"value": tPercent}, Required: []string{"value"}},
			"step":   {Args: map[string]TypeDecl{"delta": {Type: "int", Min: f(-100), Max: f(100)}}, Required: []string{"delta"}},
			"mute":   {},
			"unmute": {},
		},
	},
	// Video cameras (RTSP/ONVIF). The video itself does not go through MQTT: the
	// connector serves it over HTTP at "endpoint" (fragmented MP4 at
	// <endpoint>/live.mp4, JPEG at <endpoint>/snapshot.jpg) and the core relays
	// it to API clients (GET /api/devices/{id}/camera/live.mp4).
	"camera": {Attrs: map[string]TypeDecl{
		"online":    tBool, // the stream answered at the last check
		"streaming": tBool, // someone is watching: the connector reads the camera
		"viewers":   {Type: "int", Min: f(0)},
		"codec":     {Type: "string"}, // MSE codec string, e.g. avc1.64001f
		"width":     {Type: "int", Unit: "px"},
		"height":    {Type: "int", Unit: "px"},
		"snapshot":  tBool,            // a still image can be served
		"endpoint":  {Type: "string"}, // connector URL, used by the core only
	}},
	"link": {Attrs: map[string]TypeDecl{
		"rssi": {Type: "int", Unit: "dBm"},
		"lqi":  {Type: "int", Min: f(0), Max: f(255)},
	}},
}

// SplitPath splits "cap.name" (cap may be "x-vendor.cap") into its parts.
func SplitPath(p string) (capName, name string, ok bool) {
	i := strings.LastIndexByte(p, '.')
	if i <= 0 || i == len(p)-1 {
		return "", "", false
	}
	return p[:i], p[i+1:], true
}

// ResolveCap merges a device's declaration with the catalogue entry.
// Declared fields override catalogue ones (restrictions, vendor capabilities).
func ResolveCap(name string, declared CapDecl) CapDecl {
	base, ok := Catalog[name]
	if !ok {
		return declared
	}
	out := CapDecl{
		Attrs:   map[string]TypeDecl{},
		Cmds:    map[string]CmdDecl{},
		Signals: map[string]SignalDecl{},
	}
	for k, v := range base.Attrs {
		out.Attrs[k] = v
	}
	for k, v := range base.Cmds {
		out.Cmds[k] = v
	}
	for k, v := range base.Signals {
		out.Signals[k] = v
	}
	for k, v := range declared.Attrs {
		out.Attrs[k] = v
	}
	for k, v := range declared.Cmds {
		out.Cmds[k] = v
	}
	for k, v := range declared.Signals {
		out.Signals[k] = v
	}
	return out
}

// CheckValue verifies that v matches the declared type.
func CheckValue(t TypeDecl, v any) error {
	switch t.Type {
	case "bool":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("expected bool, got %T", v)
		}
	case "int", "duration", "time":
		n, ok := v.(int64)
		if !ok {
			if fl, isF := v.(float64); isF && fl == float64(int64(fl)) {
				n, ok = int64(fl), true
			}
		}
		if !ok {
			return fmt.Errorf("expected integer, got %T", v)
		}
		return checkRange(t, float64(n))
	case "float":
		var x float64
		switch n := v.(type) {
		case float64:
			x = n
		case int64:
			x = float64(n)
		default:
			return fmt.Errorf("expected number, got %T", v)
		}
		return checkRange(t, x)
	case "enum":
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("expected string, got %T", v)
		}
		for _, e := range t.Values {
			if e == s {
				return nil
			}
		}
		return fmt.Errorf("%q not in %v", s, t.Values)
	case "string":
		if _, ok := v.(string); !ok {
			return fmt.Errorf("expected string, got %T", v)
		}
	case "color":
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("expected colour object, got %T", v)
		}
		_, h := m["h"]
		_, ct := m["ct"]
		if !h && !ct {
			return fmt.Errorf("colour needs h/s or ct")
		}
	}
	return nil
}

func checkRange(t TypeDecl, x float64) error {
	if t.Min != nil && x < *t.Min {
		return fmt.Errorf("%v below min %v", x, *t.Min)
	}
	if t.Max != nil && x > *t.Max {
		return fmt.Errorf("%v above max %v", x, *t.Max)
	}
	return nil
}

// CheckArgs validates command arguments against a declaration.
func CheckArgs(c CmdDecl, args map[string]any) error {
	for _, r := range c.Required {
		if _, ok := args[r]; !ok {
			return fmt.Errorf("missing argument %q", r)
		}
	}
	for k, v := range args {
		t, ok := c.Args[k]
		if !ok {
			return fmt.Errorf("unknown argument %q", k)
		}
		if err := CheckValue(t, v); err != nil {
			return fmt.Errorf("argument %q: %w", k, err)
		}
	}
	return nil
}
