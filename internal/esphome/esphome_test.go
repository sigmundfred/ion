package esphome

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/mdns"
	"golang.org/x/net/dns/dnsmessage"
)

func TestProtobufRoundTrip(t *testing.T) {
	in := &ListEntitiesClimateResponse{
		ObjectID: "clim", Key: 0xdeadbeef, Name: "Clim", Modes: []int32{0, 3, 6}, MinTemp: 7.5, MaxTemp: 30,
		CustomPresets: []string{"nuit", "jour"}, DeviceID: 300, FeatureFlags: climateCurrentTemp | climateAction,
	}
	out := &ListEntitiesClimateResponse{}
	if err := Unmarshal(Marshal(in), out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", out, in)
	}

	req := &ExecuteServiceRequest{Key: 7, Args: []ExecuteServiceArgument{{Int: -5, LegacyInt: -5}, {IntArray: []int32{-1, 2}, String: "é"}}}
	got := &ExecuteServiceRequest{}
	if err := Unmarshal(Marshal(req), got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(req, got) {
		t.Fatalf("service round trip: %+v", got)
	}
	// sint32 -5 is zigzag 9; int32 -5 is a 10-byte varint
	b := Marshal(&ExecuteServiceArgument{Int: -5})
	if len(b) != 2 || b[0] != 5<<3 || b[1] != 9 {
		t.Fatalf("zigzag encoding: % x", b)
	}
	// unpacked repeated enums (older encoders) and unknown fields are accepted
	raw := []byte{7 << 3, 3, 7 << 3, 6, 15 << 3, 1, 2<<3 | 5, 1, 0, 0, 0}
	var c ListEntitiesClimateResponse
	if err := Unmarshal(raw, &c); err != nil || !reflect.DeepEqual(c.Modes, []int32{3, 6}) || c.Key != 1 {
		t.Fatalf("unpacked: %+v %v", c, err)
	}
	if err := Unmarshal([]byte{3<<3 | 2, 10, 'a'}, &c); err == nil {
		t.Fatal("truncated message accepted")
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"Relais 2": "relais_2", "Température salon": "temperature_salon",
		"WiFi Signal (dBm)": "wifi_signal_dbm", "  ": "", "Porte d'entrée": "porte_d_entree"} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func dial(t *testing.T, addr, key string) (*Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return Dial(ctx, addr, DialOptions{Key: key, Timeout: 2 * time.Second})
}

func TestConnection(t *testing.T) {
	enc := newFake(t, testKey)
	c, err := dial(t, enc.addr(), testKey)
	if err != nil {
		t.Fatal(err)
	}
	if c.Info.Name != "atelier" || c.ServerName != "atelier" || c.ServerMAC != "AA:BB:CC:DD:EE:FF" || c.Hello.Name != "atelier" {
		t.Fatalf("hello/info: %+v %q %q", c.Info, c.ServerName, c.ServerMAC)
	}
	c.Close()

	other := "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	if _, err := dial(t, enc.addr(), other); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("wrong key: %v", err)
	}
	if _, err := dial(t, enc.addr(), ""); !errors.Is(err, ErrRequiresEncryption) {
		t.Fatalf("no key on an encrypted device: %v", err)
	}
	plain := newFake(t, "")
	if _, err := dial(t, plain.addr(), testKey); !errors.Is(err, ErrNotEncrypted) {
		t.Fatalf("key on a plaintext device: %v", err)
	}
	c, err = dial(t, plain.addr(), "")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if _, err := DecodeKey("abc"); !errors.Is(err, ErrInvalidKey) {
		t.Fatal("short key accepted")
	}
}

// A board with two relays, a light, sensors, a climate, a cover, a button,
// an event, a select and a user-defined action.
func board(f *fakeDevice) {
	f.entities = []any{
		&ListEntitiesSwitchResponse{Key: 1, Name: "Relais 1"},
		&ListEntitiesSwitchResponse{Key: 2, Name: "Relais 2"},
		&ListEntitiesSwitchResponse{Key: 3, Name: "Redémarrer", EntityCategory: CategoryConfig},
		&ListEntitiesLightResponse{Key: 4, Name: "Ruban", ColorModes: []int32{ColorModeRGB, ColorModeColorTemp}, MinMireds: 153, MaxMireds: 500, Effects: []string{"Rainbow"}},
		&ListEntitiesSensorResponse{Key: 5, Name: "Température", Unit: "°C", AccuracyDecimals: 1, DeviceClass: "temperature"},
		&ListEntitiesSensorResponse{Key: 6, Name: "Puissance", Unit: "W", DeviceClass: "power"},
		&ListEntitiesSensorResponse{Key: 7, Name: "Énergie", Unit: "Wh", DeviceClass: "energy"},
		&ListEntitiesSensorResponse{Key: 8, Name: "WiFi", Unit: "dBm", DeviceClass: "signal_strength", EntityCategory: CategoryDiagnostic},
		&ListEntitiesSensorResponse{Key: 9, Name: "Debug", Disabled: true},
		&ListEntitiesBinarySensorResponse{Key: 10, Name: "Présence", DeviceClass: "occupancy"},
		&ListEntitiesClimateResponse{Key: 11, Name: "Radiateur", Modes: []int32{0, 3}, MinTemp: 5, MaxTemp: 30, TempStep: 0.5,
			Presets: []int32{0, 5}, FeatureFlags: climateCurrentTemp | climateAction},
		&ListEntitiesCoverResponse{Key: 12, Name: "Volet", SupportsPosition: true, SupportsStop: true},
		&ListEntitiesButtonResponse{Key: 13, Name: "Sonnette test"},
		&ListEntitiesEventResponse{Key: 14, Name: "Bouton", DeviceClass: "button", EventTypes: []string{"single_click", "double_click"}},
		&ListEntitiesSelectResponse{Key: 15, Name: "Mode", Options: []string{"Auto", "Manuel"}},
		&ListEntitiesTextSensorResponse{Key: 16, Name: "Version"},
		&ListEntitiesNumberResponse{Key: 17, Name: "Seuil", Min: 0, Max: 10, Step: 0.5},
		&ListEntitiesServicesResponse{Key: 18, Name: "notifier", Args: []ServiceArgument{{Name: "message", Type: ArgString}, {Name: "n", Type: ArgInt}, {Name: "l", Type: ArgIntArray, Optional: true}}},
		&ListEntitiesSensorResponse{Key: 19, Name: "Température", Unit: "°C", AccuracyDecimals: 2, DeviceClass: "temperature", DeviceID: 77},
	}
	f.info.Devices = []SubDeviceInfo{{DeviceID: 77, Name: "Sonde cave", AreaID: 5}}
	f.info.Areas = []AreaInfo{{AreaID: 5, Name: "Cave"}}
	f.states = []any{
		&SwitchStateResponse{Key: 1, State: true},
		&SwitchStateResponse{Key: 2},
		&LightStateResponse{Key: 4, State: true, Brightness: 0.5, ColorMode: ColorModeRGB, Red: 1, Green: 0, Blue: 0},
		&SensorStateResponse{Key: 5, State: 21.04},
		&SensorStateResponse{Key: 6, State: 1200},
		&SensorStateResponse{Key: 7, State: 4500},
		&SensorStateResponse{Key: 8, State: -61},
		&SensorStateResponse{Key: 9, State: float32(math.NaN()), Missing: true},
		&BinarySensorStateResponse{Key: 10, State: true},
		&ClimateStateResponse{Key: 11, Mode: 3, CurrentTemp: 19.5, TargetTemp: 20, Action: 3, Preset: 5},
		&CoverStateResponse{Key: 12, Position: 0.3, Operation: 2},
		&SelectStateResponse{Key: 15, State: "Auto"},
		&TextSensorStateResponse{Key: 16, State: "1.2.3"},
		&NumberStateResponse{Key: 17, State: 2.5},
		&SensorStateResponse{Key: 19, State: 12.34},
	}
}

func startBridge(t *testing.T, f *fakeDevice, opt Options) (*Bridge, *memSink) {
	t.Helper()
	sink := newSink()
	opt.NoDiscovery = true
	opt.Hosts = append(opt.Hosts, Host{Addr: f.addr()})
	br := NewBridge(sink, opt)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go br.Run(ctx)
	return br, sink
}

func TestBridge(t *testing.T) {
	f := newFake(t, testKey)
	board(f)
	br, s := startBridge(t, f, Options{DefaultKey: testKey, Timezone: "CET-1CEST,M3.5.0,M10.5.0/3"})
	const main = "aabbccddeeff"
	waitFor(t, "node online", func() bool { return s.attr(main, CapNode+".online") == true })
	waitFor(t, "states", func() bool { return s.attr(main, "x-esphome.mode.value") == "Auto" })

	d, _ := s.device(main)
	if d.Name != "Atelier" || d.Room != "Atelier" || d.MAC != "aa:bb:cc:dd:ee:ff" || d.Vendor != "Espressif" {
		t.Fatalf("main device: %+v", d)
	}
	for _, c := range []string{"temperature", "power", "motion", "link", "x-esphome.temperature", "x-esphome.redemarrer", CapAction, CapHA, "x-esphome.mode"} {
		if _, ok := d.Caps[c]; !ok {
			t.Errorf("main device has no %s: %v", c, keys(d.Caps))
		}
	}
	for _, c := range []string{"onoff", "x-esphome.relais_1", "x-esphome.debug"} {
		if _, ok := d.Caps[c]; ok {
			t.Errorf("main device should not have %s", c)
		}
	}
	// two relays + a light: one Ion device each
	for local, caps := range map[string][]string{
		main + "-relais_1":  {"onoff", "x-esphome.relais_1"},
		main + "-ruban":     {"onoff", "level", "color", "x-esphome.ruban"},
		main + "-radiateur": {"thermostat", "x-esphome.radiateur"},
		main + "-volet":     {"cover"},
	} {
		cd, ok := s.device(local)
		if !ok {
			t.Fatalf("no device %s", local)
		}
		for _, c := range caps {
			if _, ok := cd.Caps[c]; !ok {
				t.Errorf("%s has no %s: %v", local, c, keys(cd.Caps))
			}
		}
	}
	sub, ok := s.device(main + "-d77")
	if !ok || sub.Name != "Sonde cave" || sub.Room != "Cave" {
		t.Fatalf("sub-device: %+v", sub)
	}
	if s.attr(main+"-d77", "temperature.value") != 12.34 {
		t.Errorf("sub-device temperature: %v", s.attr(main+"-d77", "temperature.value"))
	}

	for k, want := range map[string]any{
		"temperature.value": 21.0, "power.watts": 1200.0, "power.energy": 4.5, "link.rssi": int64(-61), "motion.detected": true,
		"x-esphome.temperature.value": 21.0, "x-esphome.version.value": "1.2.3", "x-esphome.seuil.value": 2.5,
	} {
		if got := s.attr(main, k); got != want {
			t.Errorf("%s = %v (%T), want %v", k, got, got, want)
		}
	}
	if v := s.attr(main, "x-esphome.debug.value"); v != nil {
		t.Errorf("disabled entity reported: %v", v)
	}
	for local, want := range map[string]map[string]any{
		main + "-relais_1":  {"onoff.on": true},
		main + "-ruban":     {"onoff.on": true, "level.value": int64(50), "x-esphome.ruban.brightness": int64(50)},
		main + "-radiateur": {"thermostat.target": 20.0, "thermostat.mode": "eco", "x-esphome.radiateur.action": "heating", "x-esphome.radiateur.current": 19.5},
		main + "-volet":     {"cover.position": int64(30), "cover.moving": "down"},
	} {
		for k, v := range want {
			if got := s.attr(local, k); got != v {
				t.Errorf("%s %s = %v (%T), want %v", local, k, got, got, v)
			}
		}
	}
	col, _ := s.attr(main+"-ruban", "color.value").(map[string]any)
	if col["h"] != 0.0 || col["s"] != 100.0 {
		t.Errorf("light colour: %v", col)
	}

	ctx := context.Background()
	// relay 2 toggle (was off) -> on, echoed back
	if err := br.Action(ctx, main+"-relais_2", "onoff.toggle", nil); err != nil {
		t.Fatal(err)
	}
	if m, ok := f.next(t).(*SwitchCommandRequest); !ok || m.Key != 2 || !m.State {
		t.Fatalf("toggle: %+v", m)
	}
	waitFor(t, "relay 2 on", func() bool { return s.attr(main+"-relais_2", "onoff.on") == true })

	if err := br.Action(ctx, main+"-ruban", "color.set", map[string]any{"value": map[string]any{"h": int64(120), "s": int64(100)}}); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*LightCommandRequest); !m.HasRGB || m.Green != 1 || m.Red != 0 || !m.State {
		t.Fatalf("color: %+v", m)
	}
	if err := br.Action(ctx, main+"-ruban", "level.set", map[string]any{"value": int64(0)}); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*LightCommandRequest); m.State || m.HasBrightness {
		t.Fatalf("level 0 must switch off: %+v", m)
	}
	if err := br.Action(ctx, main+"-ruban", "x-esphome.ruban.set", map[string]any{"effect": "Rainbow", "transition": int64(500)}); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*LightCommandRequest); m.Effect != "Rainbow" || m.Transition != 500 {
		t.Fatalf("effect: %+v", m)
	}
	if err := br.Action(ctx, main+"-radiateur", "thermostat.set", map[string]any{"target": 21.5, "mode": "heat"}); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*ClimateCommandRequest); !m.HasTargetTemp || m.TargetTemp != 21.5 || m.Mode != 3 || !m.HasPreset || m.Preset != 0 {
		t.Fatalf("thermostat (heat leaves eco): %+v", m)
	}
	if err := br.Action(ctx, main+"-radiateur", "thermostat.set", map[string]any{"mode": "cool"}); err == nil {
		t.Fatal("unsupported mode accepted")
	}
	if err := br.Action(ctx, main+"-volet", "cover.set", map[string]any{"position": int64(80)}); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*CoverCommandRequest); !m.HasPosition || math.Abs(float64(m.Position)-0.8) > 1e-6 {
		t.Fatalf("cover: %+v", m)
	}
	if err := br.Action(ctx, main, "x-esphome.sonnette_test.press", nil); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*ButtonCommandRequest); m.Key != 13 {
		t.Fatalf("button: %+v", m)
	}
	if err := br.Action(ctx, main, "x-esphome.mode.set", map[string]any{"value": "Manuel"}); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*SelectCommandRequest); m.State != "Manuel" {
		t.Fatalf("select: %+v", m)
	}
	if err := br.Action(ctx, main, "x-esphome.action.notifier", map[string]any{"message": "coucou", "n": int64(-3), "l": "1, 2,3"}); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*ExecuteServiceRequest); m.Key != 18 || len(m.Args) != 3 || m.Args[0].String != "coucou" || m.Args[1].Int != -3 ||
		!reflect.DeepEqual(m.Args[2].IntArray, []int32{1, 2, 3}) {
		t.Fatalf("action: %+v", m)
	}
	if err := br.Action(ctx, main, "x-esphome.action.notifier", map[string]any{"n": int64(1)}); err == nil {
		t.Fatal("missing argument accepted")
	}

	// events and Home Assistant actions sent by the device
	f.push(&EventResponse{Key: 14, EventType: "double_click"})
	waitFor(t, "button signal", func() bool { _, ok := s.hasSignal(main + " button.press"); return ok })
	if d, _ := s.hasSignal(main + " button.press"); d["kind"] != "double" {
		t.Fatalf("press kind: %v", d)
	}
	if d, _ := s.hasSignal(main + " x-esphome.bouton.fired"); d["type"] != "double_click" {
		t.Fatalf("event: %v", d)
	}
	f.push(&HomeassistantActionRequest{Service: "light.turn_on", Data: []HomeassistantServiceMap{{Key: "entity_id", Value: "light.salon"}}})
	waitFor(t, "HA action", func() bool { _, ok := s.hasSignal(main + " " + CapHA + ".action"); return ok })
	if d, _ := s.hasSignal(main + " " + CapHA + ".action"); d["service"] != "light.turn_on" || !strings.Contains(d["data"].(string), "light.salon") {
		t.Fatalf("HA action: %v", d)
	}
	f.push(&GetTimeRequest{})
	m := f.next(t)
	if tr, ok := m.(*GetTimeResponse); !ok || time.Since(time.Unix(int64(tr.EpochSeconds), 0)).Abs() > 5*time.Second || tr.Timezone != "CET-1CEST,M3.5.0,M10.5.0/3" {
		t.Fatalf("time: %+v", m)
	}

	// the device reboots: offline, then back
	f.dropAll()
	waitFor(t, "offline", func() bool { return s.attr(main, CapNode+".online") == false })
	waitFor(t, "back online", func() bool { return s.attr(main, CapNode+".online") == true })
	if err := br.Action(ctx, main+"-relais_1", "onoff.off", nil); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*SwitchCommandRequest); m.Key != 1 || m.State {
		t.Fatalf("after reconnection: %+v", m)
	}
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestSingleActuatorNotSplit(t *testing.T) {
	f := newFake(t, "")
	f.entities = []any{
		&ListEntitiesSwitchResponse{Key: 1, Name: "Prise"},
		&ListEntitiesSensorResponse{Key: 2, Name: "Puissance", Unit: "kW", AccuracyDecimals: 3, DeviceClass: "power"},
		&ListEntitiesSensorResponse{Key: 3, Name: "Température 2", Unit: "°F", DeviceClass: "temperature"},
	}
	f.states = []any{&SwitchStateResponse{Key: 1, State: true}, &SensorStateResponse{Key: 2, State: 1.5}, &SensorStateResponse{Key: 3, State: 212}}
	_, s := startBridge(t, f, Options{DefaultKey: testKey}) // default key on a plaintext device: falls back
	const main = "aabbccddeeff"
	waitFor(t, "states", func() bool { return s.attr(main, "temperature.value") != nil })
	d, _ := s.device(main)
	if _, ok := d.Caps["onoff"]; !ok {
		t.Fatalf("a single plug keeps onoff on the device: %v", keys(d.Caps))
	}
	if s.attr(main, "onoff.on") != true || s.attr(main, "power.watts") != 1500.0 || s.attr(main, "temperature.value") != 100.0 {
		t.Fatalf("attrs: %v", s.attrs[main])
	}
	if _, ok := s.device(main + "-prise"); ok {
		t.Fatal("split without reason")
	}
}

func TestParseServices(t *testing.T) {
	svc := dnsmessage.MustNewName("_esphomelib._tcp.local.")
	inst := dnsmessage.MustNewName(`salon\032capteur._esphomelib._tcp.local.`)
	host := dnsmessage.MustNewName("salon-capteur.local.")
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{Response: true, Authoritative: true})
	_ = b.StartAnswers()
	_ = b.PTRResource(dnsmessage.ResourceHeader{Name: svc, Class: dnsmessage.ClassINET, TTL: 4500}, dnsmessage.PTRResource{PTR: inst})
	_ = b.StartAdditionals()
	_ = b.SRVResource(dnsmessage.ResourceHeader{Name: inst, Class: dnsmessage.ClassINET, TTL: 120}, dnsmessage.SRVResource{Port: 6053, Target: host})
	_ = b.TXTResource(dnsmessage.ResourceHeader{Name: inst, Class: dnsmessage.ClassINET, TTL: 120},
		dnsmessage.TXTResource{TXT: []string{"mac=aabbccddeeff", "api_encryption=Noise_NNpsk0_25519_ChaChaPoly_SHA256"}})
	_ = b.AResource(dnsmessage.ResourceHeader{Name: host, Class: dnsmessage.ClassINET, TTL: 120}, dnsmessage.AResource{A: [4]byte{192, 168, 1, 42}})
	pkt, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	got := mdns.ParseServices(pkt, "_esphomelib._tcp.local.", nil)
	if len(got) != 1 {
		t.Fatalf("services: %+v", got)
	}
	s := got[0]
	if s.Instance != "salon capteur" || s.Port != 6053 || s.IP.String() != "192.168.1.42" || s.TXT["mac"] != "aabbccddeeff" || s.Host != "salon-capteur.local" {
		t.Fatalf("service: %+v", s)
	}
	if _, ok := s.TXT["api_encryption"]; !ok {
		t.Fatal("encryption flag lost")
	}
}

func TestPOSIXTZ(t *testing.T) {
	t.Setenv("TZ", "Europe/Paris")
	if tz := LocalPOSIXTZ(); tz != "CET-1CEST,M3.5.0,M10.5.0/3" {
		t.Skipf("no zoneinfo for Europe/Paris here: %q", tz)
	}
}
