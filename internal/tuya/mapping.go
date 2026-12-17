package tuya

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/sigmundfred/ion/pkg/protocol"
)

// Vendor capabilities added by this connector.
const (
	CapDP    = "x-tuya.dp"    // every data point not mapped to a catalogue capability
	CapCloud = "x-tuya.cloud" // cloud connection state
)

// Colour temperature range used for Tuya white lights (mireds): 2700 K to 6500 K.
const (
	miredWarm = 370
	miredCold = 153
)

// Part is an Ion device made from a Tuya device. A multi-gang switch gives one
// part per gang; other devices give one part whose Local is the Tuya id.
type Part struct {
	Local string
	Name  string
	Caps  map[string]protocol.CapDecl
	gang  string // switch code driven by this part (multi-gang switches)
	index int    // gang number
}

// Profile maps one Tuya device to Ion parts, attributes and commands.
type Profile struct {
	ID       string
	Name     string
	Category string
	Product  string
	Parts    []*Part

	fn  map[string]*DPSpec // writable data points
	st  map[string]*DPSpec // readable data points (status, then functions)
	use map[string]bool    // data points mapped to catalogue capabilities

	onoff, level, colour, temp, workMode              string
	watts, energy, temperature, humidity, illuminance string
	motion, contact, battery, batteryState, coverCmd  string
	coverSet, coverPos, target                        string
	buttons                                           map[string]int    // scene switch code -> button number
	generic                                           map[string]string // attr name -> code
}

var (
	gangRe   = regexp.MustCompile(`^switch_(\d+)$`)
	buttonRe = regexp.MustCompile(`^switch(\d*)_value$`)
	attrRe   = regexp.MustCompile(`[^a-z0-9_]+`)
)

// NewProfile builds the mapping of a device from its specification.
func NewProfile(d Device, s *Spec) *Profile {
	p := &Profile{ID: d.ID, Name: d.Name, Category: s.Category, Product: d.ProductName,
		fn: map[string]*DPSpec{}, st: map[string]*DPSpec{}, use: map[string]bool{},
		buttons: map[string]int{}, generic: map[string]string{}}
	if p.Category == "" {
		p.Category = d.Category
	}
	if p.Name == "" {
		p.Name = d.ID
	}
	for i := range s.Functions {
		dp := &s.Functions[i]
		p.fn[dp.Code] = dp.parse()
	}
	for i := range s.Status {
		dp := &s.Status[i]
		p.st[dp.Code] = dp.parse()
	}
	for c, dp := range p.fn {
		if p.st[c] == nil {
			p.st[c] = dp
		}
	}
	main := &Part{Local: d.ID, Name: p.Name, Caps: map[string]protocol.CapDecl{}}
	p.Parts = []*Part{main}
	cat := func(name string) { main.Caps[name] = protocol.CapDecl{} }
	isW := func(code, typ string) bool { dp := p.fn[code]; return dp != nil && dp.Type == typ }
	isR := func(code, typ string) bool { dp := p.st[code]; return dp != nil && dp.Type == typ }
	pick := func(ok func(string) bool, codes ...string) string {
		for _, c := range codes {
			if !p.use[c] && ok(c) {
				p.use[c] = true
				return c
			}
		}
		return ""
	}
	wBool := func(c string) bool { return isW(c, "Boolean") }
	wInt := func(c string) bool { return isW(c, "Integer") }
	rInt := func(c string) bool { return isR(c, "Integer") }
	rBool := func(c string) bool { return isR(c, "Boolean") }
	rEnum := func(c string) bool { return isR(c, "Enum") }

	// switches: several gangs become several Ion devices
	var gangs []int
	for c := range p.fn {
		if m := gangRe.FindStringSubmatch(c); m != nil && wBool(c) {
			n, _ := strconv.Atoi(m[1])
			gangs = append(gangs, n)
		}
	}
	sort.Ints(gangs)
	if len(gangs) >= 2 {
		for _, n := range gangs {
			code := "switch_" + strconv.Itoa(n)
			p.use[code] = true
			p.Parts = append(p.Parts, &Part{Local: fmt.Sprintf("%s-%d", d.ID, n), Name: fmt.Sprintf("%s %d", p.Name, n),
				Caps: map[string]protocol.CapDecl{"onoff": {}}, gang: code, index: n})
		}
	}
	if p.onoff = pick(wBool, "switch_led", "switch", "switch_1", "switch_on"); p.onoff != "" {
		cat("onoff")
	}
	// lights
	if p.level = pick(wInt, "bright_value_v2", "bright_value", "bright_value_1"); p.level != "" {
		cat("level")
	}
	p.colour = pick(func(c string) bool { return isW(c, "Json") }, "colour_data_v2", "colour_data")
	p.temp = pick(wInt, "temp_value_v2", "temp_value")
	if p.colour != "" || p.temp != "" {
		cat("color")
		p.workMode = pick(func(c string) bool { return isW(c, "Enum") }, "work_mode")
		if p.colour != "" && p.level == "" {
			cat("level")
		}
	}
	// metering
	p.watts = pick(rInt, "cur_power")
	p.energy = pick(rInt, "add_ele")
	if p.watts != "" || p.energy != "" {
		cat("power")
	}
	// sensors
	if p.temperature = pick(rInt, "va_temperature", "temp_current", "temp_indoor"); p.temperature != "" {
		cat("temperature")
	}
	if p.humidity = pick(rInt, "va_humidity", "humidity_value", "humidity_indoor"); p.humidity != "" {
		cat("humidity")
	}
	notWritable := func(c string) bool { return rInt(c) && p.fn[c] == nil }
	if p.illuminance = pick(notWritable, "illuminance_value", "bright_value"); p.illuminance != "" {
		cat("illuminance")
	}
	if p.motion = pick(rEnum, "pir", "presence_state"); p.motion != "" {
		cat("motion")
	}
	if p.contact = pick(rBool, "doorcontact_state"); p.contact != "" {
		cat("contact")
	}
	p.battery = pick(rInt, "battery_percentage", "va_battery", "residual_electricity")
	p.batteryState = pick(rEnum, "battery_state")
	if p.battery != "" || p.batteryState != "" {
		cat("battery")
	}
	// covers
	coverOK := func(c string) bool {
		dp := p.fn[c]
		return dp != nil && dp.Type == "Enum" && dp.hasValue("open", "FZ") != "" && dp.hasValue("close", "ZZ") != ""
	}
	if p.coverCmd = pick(coverOK, "control", "mach_operate"); p.coverCmd != "" {
		cat("cover")
		p.coverSet = pick(wInt, "percent_control", "position")
		p.coverPos = pick(rInt, "percent_state")
		if p.coverPos == "" {
			p.coverPos = p.coverSet
		}
	}
	// thermostats
	if p.target = pick(wInt, "temp_set"); p.target != "" {
		cat("thermostat")
	}
	// scene switches: button events
	for c, dp := range p.st {
		if m := buttonRe.FindStringSubmatch(c); m != nil && dp.Type == "Enum" {
			n, _ := strconv.Atoi(m[1])
			p.buttons[c] = max(n, 1)
			p.use[c] = true
		}
	}
	if len(p.buttons) > 0 {
		cat("button")
	}
	// everything else stays reachable through x-tuya.dp
	dp := protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{}, Cmds: map[string]protocol.CmdDecl{}}
	for c, s := range p.st {
		if p.use[c] {
			continue
		}
		name := AttrName(c)
		p.generic[name] = c
		dp.Attrs[name] = typeOf(s)
	}
	for c, s := range p.fn {
		if p.use[c] {
			continue
		}
		name := AttrName(c)
		p.generic[name] = c
		dp.Cmds[name] = protocol.CmdDecl{Args: map[string]protocol.TypeDecl{"value": typeOf(s)}, Required: []string{"value"}}
	}
	if len(dp.Attrs)+len(dp.Cmds) > 0 {
		main.Caps[CapDP] = dp
	}
	main.Caps[CapCloud] = protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{"online": {Type: "bool"}}}
	return p
}

// AttrName turns a Tuya code into a valid Ion attribute or command name.
func AttrName(code string) string {
	s := attrRe.ReplaceAllString(strings.ToLower(code), "_")
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		s = "dp_" + s
	}
	return s
}

func fp(v float64) *float64 { return &v }

func typeOf(s *DPSpec) protocol.TypeDecl {
	s.parse()
	switch s.Type {
	case "Boolean":
		return protocol.TypeDecl{Type: "bool"}
	case "Integer":
		f := s.factor()
		t := protocol.TypeDecl{Type: "int", Unit: s.unit}
		if s.scale > 0 {
			t.Type = "float"
		}
		if s.max > s.min {
			t.Min, t.Max = fp(s.min/f), fp(s.max/f)
		}
		return t
	case "Bitmap":
		return protocol.TypeDecl{Type: "int"}
	case "Enum":
		if len(s.rng) > 0 {
			return protocol.TypeDecl{Type: "enum", Values: s.rng}
		}
	}
	return protocol.TypeDecl{Type: "string"}
}

// genericValue converts a raw data point value to the Ion value of its type.
func genericValue(s *DPSpec, v any) (any, bool) {
	switch s.Type {
	case "Boolean":
		return boolOf(v)
	case "Integer":
		x, ok := s.real(v)
		if !ok {
			return nil, false
		}
		if s.scale > 0 {
			return x, true
		}
		return int64(x), true
	case "Bitmap":
		x, ok := num(v)
		return int64(x), ok
	default:
		return strOf(v), true
	}
}

type hsv struct{ H, S, V float64 }

func (p *Profile) colourOf(raw map[string]any) (hsv, bool) {
	v, ok := raw[p.colour]
	if !ok || p.colour == "" {
		return hsv{}, false
	}
	var c hsv
	switch x := v.(type) {
	case string:
		if x == "" || json.Unmarshal([]byte(x), &c) != nil {
			return hsv{}, false
		}
	case map[string]any:
		c.H, _ = num(x["h"])
		c.S, _ = num(x["s"])
		c.V, _ = num(x["v"])
	default:
		return hsv{}, false
	}
	return c, true
}

// colour scales: v2 uses 0-1000, v1 0-255.
func (p *Profile) svMax() (float64, float64) {
	dp := p.fn[p.colour]
	s, v := 1000.0, 1000.0
	if p.colour == "colour_data" {
		s, v = 255, 255
	}
	if dp != nil && dp.sMax > 0 {
		s = dp.sMax
	}
	if dp != nil && dp.vMax > 0 {
		v = dp.vMax
	}
	return s, v
}

func (p *Profile) inColour(raw map[string]any) bool {
	if p.colour == "" {
		return false
	}
	if p.workMode == "" || p.temp == "" {
		return true
	}
	return strOf(raw[p.workMode]) == "colour"
}

func pct(x, lo, hi float64) int64 {
	if hi <= lo {
		return 0
	}
	return int64(math.Round(math.Max(0, math.Min(100, (x-lo)/(hi-lo)*100))))
}

// Decode computes the Ion attributes of every part from the raw data points.
func (p *Profile) Decode(raw map[string]any, online bool) map[string]map[string]any {
	out := map[string]map[string]any{}
	main := map[string]any{"x-tuya.cloud.online": online}
	out[p.ID] = main
	has := func(code string) (any, bool) {
		if code == "" {
			return nil, false
		}
		v, ok := raw[code]
		return v, ok && v != nil
	}
	real := func(code string) (float64, bool) {
		v, ok := has(code)
		if !ok {
			return 0, false
		}
		return p.st[code].real(v)
	}
	for _, pt := range p.Parts[1:] {
		if v, ok := has(pt.gang); ok {
			if b, ok := boolOf(v); ok {
				out[pt.Local] = map[string]any{"onoff.on": b}
			}
		}
	}
	if v, ok := has(p.onoff); ok {
		if b, ok := boolOf(v); ok {
			main["onoff.on"] = b
		}
	}
	colourMode := p.inColour(raw)
	if c, ok := p.colourOf(raw); ok && colourMode {
		sMax, vMax := p.svMax()
		main["color.value"] = map[string]any{"h": math.Round(c.H), "s": float64(pct(c.S, 0, sMax))}
		main["level.value"] = pct(c.V, 0, vMax)
	} else {
		if v, ok := has(p.level); ok {
			if x, ok := num(v); ok {
				main["level.value"] = pct(x, 0, p.fn[p.level].max)
			}
		}
		if v, ok := has(p.temp); ok {
			if x, ok := num(v); ok {
				dp := p.fn[p.temp]
				f := float64(pct(x, dp.min, dp.max)) / 100
				main["color.value"] = map[string]any{"ct": int64(math.Round(miredWarm - f*(miredWarm-miredCold)))}
			}
		}
	}
	if x, ok := real(p.watts); ok {
		main["power.watts"] = x
	}
	if x, ok := real(p.energy); ok {
		main["power.energy"] = x
	}
	if x, ok := real(p.temperature); ok {
		main["temperature.value"] = x
	}
	if x, ok := real(p.humidity); ok {
		main["humidity.value"] = x
	}
	if x, ok := real(p.illuminance); ok {
		main["illuminance.value"] = x
	}
	if v, ok := has(p.motion); ok {
		s := strOf(v)
		main["motion.detected"] = s != "none" && s != "" && s != "no_presence"
	}
	if v, ok := has(p.contact); ok {
		if b, ok := boolOf(v); ok {
			main["contact.open"] = b
		}
	}
	if x, ok := real(p.battery); ok {
		main["battery.level"] = int64(math.Round(math.Max(0, math.Min(100, x))))
		if p.batteryState == "" {
			main["battery.low"] = x <= 15
		}
	}
	if v, ok := has(p.batteryState); ok {
		main["battery.low"] = strOf(v) == "low"
	}
	if x, ok := real(p.coverPos); ok {
		main["cover.position"] = int64(math.Round(math.Max(0, math.Min(100, x))))
	}
	if p.coverCmd != "" {
		moving := "stopped"
		if v, ok := has("work_state"); ok {
			switch strOf(v) {
			case "opening":
				moving = "up"
			case "closing":
				moving = "down"
			}
		}
		main["cover.moving"] = moving
	}
	if x, ok := real(p.target); ok {
		main["thermostat.target"] = x
	}
	for name, code := range p.generic {
		v, ok := has(code)
		if !ok {
			continue
		}
		if gv, ok := genericValue(p.st[code], v); ok {
			main[CapDP+"."+name] = gv
		}
	}
	return out
}

// Signals returns the button events carried by a real-time status change.
func (p *Profile) Signals(code string, value any) (sig string, data map[string]any, ok bool) {
	n, isBtn := p.buttons[code]
	if !isBtn {
		return "", nil, false
	}
	kind := "single"
	s := strings.ToLower(strOf(value))
	switch {
	case strings.Contains(s, "double"):
		kind = "double"
	case strings.Contains(s, "long") || strings.Contains(s, "hold") || s == "press":
		kind = "long"
	}
	return "button.press", map[string]any{"button": int64(n), "kind": kind}, true
}

// BadArgs is returned by Encode for invalid arguments or unknown commands.
type BadArgs struct {
	Unknown bool
	Msg     string
}

func (e *BadArgs) Error() string { return e.Msg }

func unknown(cmd string) error { return &BadArgs{Unknown: true, Msg: "unsupported command " + cmd} }

// Encode translates an Ion command into Tuya commands. raw is the current state.
func (p *Profile) Encode(local, cmd string, args map[string]any, raw map[string]any) ([]Command, error) {
	var part *Part
	for _, pt := range p.Parts {
		if pt.Local == local {
			part = pt
		}
	}
	if part == nil {
		return nil, unknown(cmd)
	}
	switchCode := p.onoff
	if part.gang != "" {
		switchCode = part.gang
	}
	capName, name, ok := protocol.SplitPath(cmd)
	if !ok {
		return nil, unknown(cmd)
	}
	if part.gang != "" && capName != "onoff" {
		return nil, unknown(cmd)
	}
	argNum := func(k string) (float64, error) {
		x, ok := num(args[k])
		if !ok {
			return 0, &BadArgs{Msg: "argument " + k + " must be a number"}
		}
		return x, nil
	}
	switch capName {
	case "onoff":
		if switchCode == "" {
			return nil, unknown(cmd)
		}
		switch name {
		case "on":
			return []Command{{switchCode, true}}, nil
		case "off":
			return []Command{{switchCode, false}}, nil
		case "toggle":
			cur, _ := boolOf(raw[switchCode])
			return []Command{{switchCode, !cur}}, nil
		}
	case "level":
		if name != "set" || (p.level == "" && p.colour == "") {
			break
		}
		x, err := argNum("value")
		if err != nil {
			return nil, err
		}
		if x <= 0 && switchCode != "" {
			return []Command{{switchCode, false}}, nil
		}
		var out []Command
		if on, _ := boolOf(raw[switchCode]); switchCode != "" && !on {
			out = append(out, Command{switchCode, true})
		}
		if p.inColour(raw) || p.level == "" {
			c, _ := p.colourOf(raw)
			sMax, vMax := p.svMax()
			if c.S == 0 && c.H == 0 {
				c.S = sMax
			}
			c.V = math.Max(1, math.Round(x/100*vMax))
			return append(out, Command{p.colour, p.colourJSON(c)}), nil
		}
		dp := p.fn[p.level]
		v := math.Round(x / 100 * dp.max)
		v = math.Max(dp.min, math.Min(dp.max, v))
		return append(out, Command{p.level, int64(v)}), nil
	case "color":
		if name != "set" {
			break
		}
		val, _ := args["value"].(map[string]any)
		if val == nil {
			return nil, &BadArgs{Msg: "value must be {h,s} or {ct}"}
		}
		var out []Command
		if ct, ok := num(val["ct"]); ok {
			if p.temp == "" {
				return nil, &BadArgs{Msg: "this light has no white temperature"}
			}
			if p.workMode != "" {
				out = append(out, Command{p.workMode, "white"})
			}
			dp := p.fn[p.temp]
			f := (miredWarm - math.Max(miredCold, math.Min(miredWarm, ct))) / (miredWarm - miredCold)
			return append(out, Command{p.temp, int64(math.Round(dp.min + f*(dp.max-dp.min)))}), nil
		}
		h, okH := num(val["h"])
		s, okS := num(val["s"])
		if !okH || !okS {
			return nil, &BadArgs{Msg: "value must be {h,s} or {ct}"}
		}
		if p.colour == "" {
			return nil, &BadArgs{Msg: "this light has no colour"}
		}
		if p.workMode != "" {
			out = append(out, Command{p.workMode, "colour"})
		}
		sMax, vMax := p.svMax()
		cur, _ := p.colourOf(raw)
		v := cur.V
		if !p.inColour(raw) || v == 0 {
			v = vMax
			if x, ok := num(raw[p.level]); ok && p.level != "" && p.fn[p.level].max > 0 {
				v = math.Max(1, math.Round(x/p.fn[p.level].max*vMax))
			}
		}
		c := hsv{H: math.Mod(math.Round(h), 360), S: math.Round(math.Max(0, math.Min(100, s)) / 100 * sMax), V: v}
		return append(out, Command{p.colour, p.colourJSON(c)}), nil
	case "cover":
		if p.coverCmd == "" {
			break
		}
		dp := p.fn[p.coverCmd]
		switch name {
		case "open":
			return []Command{{p.coverCmd, dp.hasValue("open", "FZ")}}, nil
		case "close":
			return []Command{{p.coverCmd, dp.hasValue("close", "ZZ")}}, nil
		case "stop":
			if v := dp.hasValue("stop", "STOP", "pause"); v != "" {
				return []Command{{p.coverCmd, v}}, nil
			}
		case "set":
			if p.coverSet == "" {
				break
			}
			x, err := argNum("position")
			if err != nil {
				return nil, err
			}
			return []Command{{p.coverSet, p.fn[p.coverSet].rawInt(x)}}, nil
		}
	case "thermostat":
		if name != "set" || p.target == "" {
			break
		}
		if _, ok := args["mode"]; ok {
			return nil, &BadArgs{Msg: "mode is not supported for this device; use x-tuya.dp"}
		}
		x, err := argNum("target")
		if err != nil {
			return nil, err
		}
		return []Command{{p.target, p.fn[p.target].rawInt(x)}}, nil
	case CapDP:
		code, ok := p.generic[name]
		dp := p.fn[code]
		if !ok || dp == nil {
			break
		}
		v := args["value"]
		switch dp.Type {
		case "Boolean":
			b, ok := boolOf(v)
			if !ok {
				return nil, &BadArgs{Msg: "value must be a boolean"}
			}
			return []Command{{code, b}}, nil
		case "Integer":
			x, err := argNum("value")
			if err != nil {
				return nil, err
			}
			return []Command{{code, dp.rawInt(x)}}, nil
		case "Bitmap":
			x, err := argNum("value")
			if err != nil {
				return nil, err
			}
			return []Command{{code, int64(x)}}, nil
		default:
			s, ok := v.(string)
			if !ok {
				return nil, &BadArgs{Msg: "value must be a string"}
			}
			return []Command{{code, s}}, nil
		}
	}
	return nil, unknown(cmd)
}

func (p *Profile) colourJSON(c hsv) string {
	b, _ := json.Marshal(map[string]int64{"h": int64(c.H), "s": int64(c.S), "v": int64(c.V)})
	return string(b)
}
