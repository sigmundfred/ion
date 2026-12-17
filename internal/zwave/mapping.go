package zwave

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/sigmundfred/ion/pkg/protocol"
)

// Capability of the node itself (link status, raw access).
const CapNode = "x-zwave.node"

var (
	tBool   = protocol.TypeDecl{Type: "bool"}
	tString = protocol.TypeDecl{Type: "string"}
	tInt    = protocol.TypeDecl{Type: "int"}

	nodeCap = protocol.CapDecl{
		Attrs: map[string]protocol.TypeDecl{
			"status":   {Type: "enum", Values: statusNames},
			"ready":    tBool,
			"security": tString,
			"firmware": tString,
			"node_id":  tInt,
		},
		Cmds: map[string]protocol.CmdDecl{
			"refresh": {},
			"ping":    {},
			// Escape hatch for what the mapping does not cover (configuration
			// parameters...). value is JSON: true, 42, "text", {"red":255}.
			"set_value": {Args: map[string]protocol.TypeDecl{
				"cc": tInt, "endpoint": tInt, "property": tString, "key": tString, "value": tString,
			}, Required: []string{"cc", "property", "value"}},
		},
	}
)

// Thermostat modes (Thermostat Mode CC) known to the Ion catalogue.
var thermoModes = map[int]string{0: "off", 1: "heat", 2: "cool", 3: "auto", 11: "eco"}

// Setpoint type used for the target of each mode.
var modeSetpoint = map[string]string{"heat": "1", "cool": "2", "eco": "11", "auto": "1"}

// Unit is the Ion device a value belongs to.
type unit struct {
	Local string
	Caps  map[string]protocol.CapDecl
	Attrs map[string]any
}

func baseLocal(nodeID int) string { return "n" + strconv.Itoa(nodeID) }

// parseLocal splits "n5" / "n5-e2" into node 5 and endpoint -1 (main) or 2.
func parseLocal(local string) (nodeID, ep int, ok bool) {
	if !strings.HasPrefix(local, "n") {
		return 0, 0, false
	}
	s, e, split := strings.Cut(local[1:], "-e")
	nodeID, err := strconv.Atoi(s)
	if err != nil {
		return 0, 0, false
	}
	if !split {
		return nodeID, -1, true
	}
	ep, err = strconv.Atoi(e)
	return nodeID, ep, err == nil
}

func isActuator(v *Value) bool {
	if !v.Meta.Writeable {
		return false
	}
	switch v.CC {
	case ccBinarySwitch, ccMultilevel, ccColor, ccDoorLock, ccThermoMode, ccThermoSetp:
		return true
	}
	return false
}

// split returns the endpoints that get their own Ion device: those with an
// actuator, when more than one endpoint has one (double relays, multi-socket
// strips). Endpoint 0 always stays on the main device.
func (n *Node) split() map[int]bool {
	eps := map[int]bool{}
	for _, v := range n.values {
		if v.Endpoint > 0 && isActuator(v) {
			eps[v.Endpoint] = true
		}
	}
	root := false
	for _, v := range n.values {
		if v.Endpoint == 0 && isActuator(v) {
			root = true
		}
	}
	if len(eps)+btoi(root) < 2 {
		return nil
	}
	return eps
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (n *Node) localFor(ep int, split map[int]bool) string {
	if split[ep] {
		return baseLocal(n.NodeID) + "-e" + strconv.Itoa(ep)
	}
	return baseLocal(n.NodeID)
}

// endpointsOf lists the endpoints whose values land on a local device.
func (n *Node) endpointsOf(ep int) []int {
	split := n.split()
	if ep >= 0 {
		return []int{ep}
	}
	set := map[int]bool{}
	for _, v := range n.values {
		if !split[v.Endpoint] {
			set[v.Endpoint] = true
		}
	}
	out := make([]int, 0, len(set))
	for e := range set {
		out = append(out, e)
	}
	slices.Sort(out)
	return out
}

// sortedValues returns values by endpoint then key, so that the first
// endpoint wins when two report the same Ion attribute.
func (n *Node) sortedValues() []*Value {
	vs := make([]*Value, 0, len(n.values))
	for _, v := range n.values {
		vs = append(vs, v)
	}
	slices.SortFunc(vs, func(a, b *Value) int {
		if a.Endpoint != b.Endpoint {
			return a.Endpoint - b.Endpoint
		}
		return strings.Compare(a.Key(), b.Key())
	})
	return vs
}

// isCover tells whether a Multilevel Switch drives a blind or shutter.
func (n *Node) isCover(ep int) bool {
	if n.get(ccMultilevel, ep, "Open", "") != nil || n.get(ccMultilevel, ep, "Close", "") != nil {
		return true
	}
	if n.DeviceClass != nil {
		g := strings.ToLower(n.DeviceClass.Generic.Label + " " + n.DeviceClass.Specific.Label)
		for _, w := range []string{"window covering", "motor", "blind", "shade", "shutter", "curtain"} {
			if strings.Contains(g, w) {
				return true
			}
		}
	}
	return false
}

// Units computes the Ion devices of a node with their capabilities and the
// current value of their attributes.
func (n *Node) Units() []*unit {
	split := n.split()
	main := &unit{Local: baseLocal(n.NodeID), Caps: map[string]protocol.CapDecl{CapNode: nodeCap}, Attrs: map[string]any{}}
	units := map[string]*unit{main.Local: main}
	get := func(ep int) *unit {
		l := n.localFor(ep, split)
		u := units[l]
		if u == nil {
			u = &unit{Local: l, Caps: map[string]protocol.CapDecl{}, Attrs: map[string]any{}}
			units[l] = u
		}
		return u
	}
	main.Attrs[CapNode+".status"] = n.StatusName()
	main.Attrs[CapNode+".ready"] = n.Ready
	main.Attrs[CapNode+".node_id"] = int64(n.NodeID)
	if n.FirmwareVersion != "" {
		main.Attrs[CapNode+".firmware"] = n.FirmwareVersion
	}
	switch s := n.IsSecure.(type) {
	case bool:
		main.Attrs[CapNode+".security"] = map[bool]string{true: "secure", false: "none"}[s]
	}

	for _, v := range n.sortedValues() {
		u := get(v.Endpoint)
		set := func(path string, val any) {
			if _, done := u.Attrs[path]; !done && val != nil {
				u.Attrs[path] = val
			}
		}
		decl := func(c string) {
			if _, ok := u.Caps[c]; !ok {
				u.Caps[c] = protocol.CapDecl{}
			}
		}
		prop, key := v.Prop(), v.PKey()
		switch v.CC {
		case ccBinarySwitch:
			if prop == "targetValue" && v.Meta.Writeable {
				decl("onoff")
			}
			if b, ok := v.Value.(bool); ok && prop == "currentValue" {
				set("onoff.on", b)
			}
		case ccMultilevel:
			cover := n.isCover(v.Endpoint)
			if prop == "targetValue" && v.Meta.Writeable {
				if cover {
					decl("cover")
				} else {
					decl("level")
					decl("onoff")
				}
			}
			if x, ok := num(v.Value); ok && prop == "currentValue" {
				p := pct(x)
				if cover {
					set("cover.position", p)
				} else {
					set("level.value", p)
					set("onoff.on", p > 0)
				}
			}
		case ccColor:
			if (prop == "targetColor" || prop == "hexColor") && v.Meta.Writeable {
				decl("color")
			}
			if c, ok := v.Value.(map[string]any); ok && prop == "currentColor" && key == "" {
				if hs := rgbToHS(c); hs != nil {
					set("color.value", hs)
				}
			}
		case ccDoorLock:
			if prop == "targetMode" && v.Meta.Writeable {
				decl("lock")
			}
			if x, ok := num(v.Value); ok && prop == "currentMode" {
				set("lock.locked", x == 255)
			}
		case ccThermoMode:
			if prop == "mode" {
				if v.Meta.Writeable {
					decl("thermostat")
				}
				if x, ok := num(v.Value); ok {
					if m, known := thermoModes[int(x)]; known {
						set("thermostat.mode", m)
					}
				}
			}
		case ccThermoSetp:
			if prop == "setpoint" {
				if v.Meta.Writeable {
					decl("thermostat")
				}
				if key == "1" || (key == "2" && n.get(ccThermoSetp, v.Endpoint, "setpoint", "1") == nil) {
					if x, ok := num(v.Value); ok {
						set("thermostat.target", round1(toCelsius(x, v.Meta.Unit)))
					}
				}
			}
		case ccSensor:
			x, ok := num(v.Value)
			switch {
			case prop == "Air temperature":
				decl("temperature")
				if ok {
					set("temperature.value", round1(toCelsius(x, v.Meta.Unit)))
				}
			case prop == "Humidity" && v.Meta.Unit == "%":
				decl("humidity")
				if ok {
					set("humidity.value", x)
				}
			case prop == "Illuminance" && strings.EqualFold(v.Meta.Unit, "lux"):
				decl("illuminance")
				if ok {
					set("illuminance.value", x)
				}
			case prop == "Power" && v.Meta.Unit == "W":
				decl("power")
				if ok {
					set("power.watts", x)
				}
			}
		case ccMeter:
			if prop != "value" {
				break
			}
			x, ok := num(v.Value)
			switch v.Meta.Unit {
			case "kWh":
				decl("power")
				if ok {
					set("power.energy", x)
				}
			case "W":
				decl("power")
				if ok {
					set("power.watts", x)
				}
			}
		case ccBinarySensor:
			b, ok := v.Value.(bool)
			switch prop {
			case "Motion":
				decl("motion")
				if ok {
					set("motion.detected", b)
				}
			case "Door/Window":
				decl("contact")
				if ok {
					set("contact.open", b)
				}
			}
		case ccNotification:
			x, ok := num(v.Value)
			switch {
			case prop == "Home Security" && key == "Motion sensor status":
				decl("motion")
				if ok {
					set("motion.detected", x != 0)
				}
			case prop == "Access Control" && (key == "Door state" || key == "Door state (simple)"):
				decl("contact")
				if ok {
					set("contact.open", x != 23)
				}
			}
		case ccBattery:
			switch prop {
			case "level":
				decl("battery")
				if x, ok := num(v.Value); ok {
					set("battery.level", int64(math.Round(x)))
				}
			case "isLow":
				decl("battery")
				if b, ok := v.Value.(bool); ok {
					set("battery.low", b)
				}
			}
		case ccCentralScene:
			if prop == "scene" {
				decl("button")
			}
		}
	}
	out := []*unit{main}
	for l, u := range units {
		if l != main.Local && len(u.Caps) > 0 {
			out = append(out, u)
		} else if l != main.Local {
			for c, d := range u.Caps {
				main.Caps[c] = d
			}
		}
	}
	slices.SortFunc(out[1:], func(a, b *unit) int { return strings.Compare(a.Local, b.Local) })
	return out
}

// pct converts a Multilevel Switch level (0-99, 255 = last level) to %.
func pct(x float64) int64 {
	if x >= 99 {
		return 100
	}
	if x <= 0 {
		return 0
	}
	return int64(math.Round(x * 100 / 99))
}

// level converts % to a Multilevel Switch level (0-99).
func level(p float64) int64 {
	return int64(math.Round(math.Max(0, math.Min(99, p*99/100))))
}

func toCelsius(x float64, unit string) float64 {
	if strings.Contains(unit, "F") {
		return (x - 32) * 5 / 9
	}
	return x
}

func fromCelsius(x float64, unit string) float64 {
	if strings.Contains(unit, "F") {
		return math.Round(x*9/5 + 32)
	}
	return x
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }

// rgbToHS converts a Color Switch colour to Ion's {h, s}; nil if no RGB.
func rgbToHS(c map[string]any) map[string]any {
	r, okR := num(c["red"])
	g, okG := num(c["green"])
	b, okB := num(c["blue"])
	if !okR || !okG || !okB || r+g+b == 0 {
		return nil
	}
	r, g, b = r/255, g/255, b/255
	mx, mn := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	d := mx - mn
	var h float64
	switch {
	case d == 0:
		h = 0
	case mx == r:
		h = 60 * math.Mod((g-b)/d, 6)
	case mx == g:
		h = 60 * ((b-r)/d + 2)
	default:
		h = 60 * ((r-g)/d + 4)
	}
	if h < 0 {
		h += 360
	}
	s := 0.0
	if mx > 0 {
		s = d / mx
	}
	return map[string]any{"h": math.Round(h), "s": math.Round(s * 100)}
}

// hsToRGB is the inverse of rgbToHS at full brightness.
func hsToRGB(h, s float64) (r, g, b int64) {
	s = math.Max(0, math.Min(100, s)) / 100
	h = math.Mod(math.Mod(h, 360)+360, 360)
	c := s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	m := 1 - c
	var rf, gf, bf float64
	switch {
	case h < 60:
		rf, gf, bf = c, x, 0
	case h < 120:
		rf, gf, bf = x, c, 0
	case h < 180:
		rf, gf, bf = 0, c, x
	case h < 240:
		rf, gf, bf = 0, x, c
	case h < 300:
		rf, gf, bf = x, 0, c
	default:
		rf, gf, bf = c, 0, x
	}
	to := func(v float64) int64 { return int64(math.Round((v + m) * 255)) }
	return to(rf), to(gf), to(bf)
}

// sceneKind maps a Central Scene key attribute to the catalogue's press kinds.
func sceneKind(x float64) string {
	switch int(x) {
	case 0:
		return "single"
	case 2:
		return "long"
	case 3:
		return "double"
	}
	return ""
}
