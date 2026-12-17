package tuya

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const (
	testID     = "abcdefghij0123456789"
	testSecret = "0123456789abcdef0123456789abcdef"
)

// Vectors computed with an independent implementation (Python hmac/hashlib)
// following Tuya's signature documentation.
func TestSign(t *testing.T) {
	body := []byte(`{"commands":[{"code":"switch_led","value":true}]}`)
	got := sign(testID, testSecret, "tok123", 1700000000000, "POST", "/v1.0/iot-03/devices/dev1/commands", body)
	if got != "FF15ED97C83F1FD8EBF420087B06273F17ECA1782502B56ED01023288233D864" {
		t.Fatalf("business sign = %s", got)
	}
	got = sign(testID, testSecret, "", 1700000000000, "GET", "/v1.0/token?grant_type=1", nil)
	if got != "2AA16BA30469799719FEF38351F089B0987E6CCF7786D191955897211ACF2003" {
		t.Fatalf("token sign = %s", got)
	}
}

// fakeCloud is a minimal Tuya OpenAPI that checks signatures.
type fakeCloud struct {
	t        *testing.T
	mu       sync.Mutex
	tokens   int
	expireOn int // answer 1010 to this request number
	reqs     int
	commands []string
	devices  []Device
	specs    map[string]Spec
}

func (f *fakeCloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs++
	body, _ := io.ReadAll(r.Body)
	q := r.URL.Query()
	signed := signedPath(r.URL.Path, q)
	var ts int64
	json.Unmarshal([]byte(r.Header.Get("t")), &ts)
	tok := r.Header.Get("access_token")
	if want := sign(testID, testSecret, tok, ts, r.Method, signed, body); r.Header.Get("sign") != want || r.Header.Get("client_id") != testID {
		f.t.Errorf("%s %s: bad signature", r.Method, signed)
		json.NewEncoder(w).Encode(map[string]any{"success": false, "code": 1004, "msg": "sign invalid"})
		return
	}
	ok := func(res any) {
		json.NewEncoder(w).Encode(map[string]any{"success": true, "result": res, "t": time.Now().UnixMilli()})
	}
	if strings.HasPrefix(r.URL.Path, "/v1.0/token") {
		f.tokens++
		ok(map[string]any{"access_token": "tok" + string(rune('0'+f.tokens)), "refresh_token": "ref", "expire_time": 7200, "uid": "u1"})
		return
	}
	if f.reqs == f.expireOn {
		json.NewEncoder(w).Encode(map[string]any{"success": false, "code": 1010, "msg": "token invalid"})
		return
	}
	switch {
	case r.URL.Path == "/v1.0/iot-01/associated-users/devices":
		if q.Get("last_row_key") == "" {
			ok(map[string]any{"devices": f.devices[:1], "has_more": true, "last_row_key": "k1"})
		} else {
			ok(map[string]any{"devices": f.devices[1:], "has_more": false})
		}
	case strings.HasSuffix(r.URL.Path, "/specification"):
		id := strings.Split(r.URL.Path, "/")[4]
		ok(f.specs[id])
	case strings.HasSuffix(r.URL.Path, "/commands"):
		f.commands = append(f.commands, string(body))
		ok(true)
	default:
		w.WriteHeader(404)
	}
}

func TestClient(t *testing.T) {
	f := &fakeCloud{t: t, expireOn: 3, devices: []Device{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}},
		specs: map[string]Spec{"a": {Category: "dj"}}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(srv.URL, testID, testSecret)
	ctx := context.Background()
	devs, err := c.Devices(ctx) // token, page 1, page 2 (gets 1010, new token, retry)
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 2 || devs[1].ID != "b" {
		t.Fatalf("devices = %+v", devs)
	}
	if f.tokens != 2 {
		t.Fatalf("tokens = %d, want 2 (refresh after 1010)", f.tokens)
	}
	s, err := c.Specification(ctx, "a")
	if err != nil || s.Category != "dj" {
		t.Fatalf("spec = %+v, %v", s, err)
	}
	if err := c.Send(ctx, "a", []Command{{"switch_led", true}}); err != nil {
		t.Fatal(err)
	}
	if len(f.commands) != 1 || f.commands[0] != `{"commands":[{"code":"switch_led","value":true}]}` {
		t.Fatalf("commands = %v", f.commands)
	}
}

func dp(code, typ, values string) DPSpec { return DPSpec{Code: code, Type: typ, Values: values} }

const colourValues = `{"h":{"min":0,"max":360},"s":{"min":0,"max":1000},"v":{"min":0,"max":1000}}`

func lightSpec() *Spec {
	fns := []DPSpec{
		dp("switch_led", "Boolean", "{}"),
		dp("work_mode", "Enum", `{"range":["white","colour","scene","music"]}`),
		dp("bright_value_v2", "Integer", `{"min":10,"max":1000,"scale":0,"step":1}`),
		dp("temp_value_v2", "Integer", `{"min":0,"max":1000,"scale":0,"step":1}`),
		dp("colour_data_v2", "Json", colourValues),
		dp("countdown_1", "Integer", `{"unit":"s","min":0,"max":86400,"scale":0,"step":1}`),
	}
	return &Spec{Category: "dj", Functions: fns, Status: fns}
}

func TestLight(t *testing.T) {
	p := NewProfile(Device{ID: "l1", Name: "Lampe"}, lightSpec())
	if len(p.Parts) != 1 {
		t.Fatalf("parts = %d", len(p.Parts))
	}
	for _, c := range []string{"onoff", "level", "color", CapDP, CapCloud} {
		if _, ok := p.Parts[0].Caps[c]; !ok {
			t.Errorf("missing cap %s", c)
		}
	}
	if _, ok := p.Parts[0].Caps[CapDP].Cmds["countdown_1"]; !ok {
		t.Error("countdown_1 should be a generic command")
	}
	raw := map[string]any{"switch_led": true, "work_mode": "white", "bright_value_v2": 500.0, "temp_value_v2": 1000.0,
		"colour_data_v2": `{"h":120,"s":1000,"v":250}`}
	a := p.Decode(raw, true)["l1"]
	if a["onoff.on"] != true || a["level.value"] != int64(50) {
		t.Errorf("white attrs = %v", a)
	}
	if ct := a["color.value"].(map[string]any)["ct"]; ct != int64(miredCold) {
		t.Errorf("ct = %v", ct)
	}
	raw["work_mode"] = "colour"
	a = p.Decode(raw, true)["l1"]
	if c := a["color.value"].(map[string]any); c["h"] != 120.0 || c["s"] != 100.0 || a["level.value"] != int64(25) {
		t.Errorf("colour attrs = %v", a)
	}

	enc := func(cmd string, args map[string]any) []Command {
		t.Helper()
		c, err := p.Encode("l1", cmd, args, raw)
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		return c
	}
	if c := enc("color.set", map[string]any{"value": map[string]any{"h": 240.0, "s": 50.0}}); len(c) != 2 ||
		c[0] != (Command{"work_mode", "colour"}) || c[1] != (Command{"colour_data_v2", `{"h":240,"s":500,"v":250}`}) {
		t.Errorf("colour set = %v", c)
	}
	if c := enc("color.set", map[string]any{"value": map[string]any{"ct": int64(miredWarm)}}); c[1] != (Command{"temp_value_v2", int64(0)}) {
		t.Errorf("ct set = %v", c)
	}
	if c := enc("level.set", map[string]any{"value": int64(80)}); c[0] != (Command{"colour_data_v2", `{"h":120,"s":1000,"v":800}`}) {
		t.Errorf("level in colour mode = %v", c)
	}
	raw["work_mode"] = "white"
	if c := enc("level.set", map[string]any{"value": int64(1)}); c[0] != (Command{"bright_value_v2", int64(10)}) {
		t.Errorf("level min = %v", c)
	}
	if c := enc("level.set", map[string]any{"value": int64(0)}); c[0] != (Command{"switch_led", false}) {
		t.Errorf("level 0 = %v", c)
	}
	if c := enc("onoff.toggle", nil); c[0] != (Command{"switch_led", false}) {
		t.Errorf("toggle = %v", c)
	}
	if c := enc("x-tuya.dp.countdown_1", map[string]any{"value": int64(60)}); c[0] != (Command{"countdown_1", int64(60)}) {
		t.Errorf("generic = %v", c)
	}
	if _, err := p.Encode("l1", "cover.open", nil, raw); err == nil {
		t.Error("cover.open on a light should fail")
	}
}

func TestMultiGangAndMetering(t *testing.T) {
	fns := []DPSpec{dp("switch_1", "Boolean", "{}"), dp("switch_2", "Boolean", "{}"), dp("switch_3", "Boolean", "{}"),
		dp("relay_status", "Enum", `{"range":["power_off","power_on","last"]}`)}
	st := append([]DPSpec{
		dp("cur_power", "Integer", `{"unit":"W","min":0,"max":99999,"scale":1,"step":1}`),
		dp("add_ele", "Integer", `{"unit":"kwh","min":0,"max":50000,"scale":3,"step":100}`),
		dp("cur_voltage", "Integer", `{"unit":"V","min":0,"max":5000,"scale":1,"step":1}`),
	}, fns...)
	p := NewProfile(Device{ID: "s1", Name: "Multiprise"}, &Spec{Category: "pc", Functions: fns, Status: st})
	if len(p.Parts) != 4 || p.Parts[2].Local != "s1-2" || p.Parts[2].Name != "Multiprise 2" {
		t.Fatalf("parts = %+v", p.Parts)
	}
	if _, ok := p.Parts[0].Caps["onoff"]; ok {
		t.Error("main part should not have onoff")
	}
	raw := map[string]any{"switch_1": true, "switch_2": false, "cur_power": 425.0, "add_ele": 1500.0, "cur_voltage": 2301.0, "relay_status": "last"}
	out := p.Decode(raw, true)
	if out["s1-1"]["onoff.on"] != true || out["s1-2"]["onoff.on"] != false || out["s1-3"] != nil {
		t.Errorf("gangs = %v", out)
	}
	m := out["s1"]
	if m["power.watts"] != 42.5 || m["power.energy"] != 1.5 || m["x-tuya.dp.cur_voltage"] != 230.1 || m["x-tuya.dp.relay_status"] != "last" {
		t.Errorf("main = %v", m)
	}
	c, err := p.Encode("s1-2", "onoff.toggle", nil, raw)
	if err != nil || c[0] != (Command{"switch_2", true}) {
		t.Errorf("gang toggle = %v %v", c, err)
	}
	if typ := p.Parts[0].Caps[CapDP].Attrs["cur_voltage"]; typ.Type != "float" || *typ.Max != 500 || typ.Unit != "V" {
		t.Errorf("voltage type = %+v", typ)
	}
}

func TestSensorsCoverButton(t *testing.T) {
	st := []DPSpec{
		dp("va_temperature", "Integer", `{"unit":"℃","min":-200,"max":600,"scale":1,"step":1}`),
		dp("va_humidity", "Integer", `{"unit":"%","min":0,"max":100,"scale":0,"step":1}`),
		dp("battery_state", "Enum", `{"range":["low","middle","high"]}`),
		dp("pir", "Enum", `{"range":["pir","none"]}`),
		dp("bright_value", "Integer", `{"unit":"lux","min":0,"max":10000,"scale":0,"step":1}`),
	}
	p := NewProfile(Device{ID: "t1", Name: "Capteur"}, &Spec{Category: "wsdcg", Status: st})
	a := p.Decode(map[string]any{"va_temperature": 215.0, "va_humidity": 48.0, "battery_state": "low", "pir": "pir", "bright_value": 300.0}, true)["t1"]
	if a["temperature.value"] != 21.5 || a["humidity.value"] != 48.0 || a["battery.low"] != true || a["motion.detected"] != true || a["illuminance.value"] != 300.0 {
		t.Errorf("sensor = %v", a)
	}
	if _, ok := p.Parts[0].Caps["level"]; ok {
		t.Error("a lux sensor is not dimmable")
	}

	fns := []DPSpec{dp("control", "Enum", `{"range":["open","stop","close","continue"]}`),
		dp("percent_control", "Integer", `{"unit":"%","min":0,"max":100,"scale":0,"step":1}`)}
	cv := NewProfile(Device{ID: "c1"}, &Spec{Category: "cl", Functions: fns,
		Status: append(fns, dp("percent_state", "Integer", `{"min":0,"max":100,"scale":0,"step":1}`), dp("work_state", "Enum", `{"range":["opening","closing"]}`))})
	a = cv.Decode(map[string]any{"percent_state": 30.0, "work_state": "opening"}, true)["c1"]
	if a["cover.position"] != int64(30) || a["cover.moving"] != "up" {
		t.Errorf("cover = %v", a)
	}
	if c, _ := cv.Encode("c1", "cover.set", map[string]any{"position": int64(75)}, nil); c[0] != (Command{"percent_control", int64(75)}) {
		t.Errorf("cover set = %v", c)
	}
	if c, _ := cv.Encode("c1", "cover.stop", nil, nil); c[0] != (Command{"control", "stop"}) {
		t.Errorf("cover stop = %v", c)
	}

	bt := NewProfile(Device{ID: "b1"}, &Spec{Category: "wxkg", Status: []DPSpec{
		dp("switch1_value", "Enum", `{"range":["single_click","double_click","long_press"]}`),
		dp("switch2_value", "Enum", `{"range":["single_click","double_click","long_press"]}`)}})
	sig, data, ok := bt.Signals("switch2_value", "long_press")
	if !ok || sig != "button.press" || data["button"] != int64(2) || data["kind"] != "long" {
		t.Errorf("signal = %v %v %v", sig, data, ok)
	}
	if _, ok := bt.Decode(map[string]any{"switch1_value": "single_click"}, true)["b1"]["x-tuya.dp.switch1_value"]; ok {
		t.Error("button values should not be attributes")
	}
}

func TestAttrName(t *testing.T) {
	for in, want := range map[string]string{"switch_1": "switch_1", "Switch-LED": "switch_led", "1": "dp_1"} {
		if got := AttrName(in); got != want {
			t.Errorf("AttrName(%q) = %q, want %q", in, got, want)
		}
	}
}

func ecbEncrypt(data, key []byte) []byte {
	b, _ := aes.NewCipher(key)
	pad := 16 - len(data)%16
	data = append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(data))
	for i := 0; i < len(data); i += 16 {
		b.Encrypt(out[i:i+16], data[i:i+16])
	}
	return out
}

func gcmEncrypt(data, key []byte) []byte {
	b, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(b)
	nonce := []byte("123456789012")
	return append(nonce, g.Seal(nil, nonce, data, nil)...)
}

func wsMsg(id string, data []byte, em string) []byte {
	inner, _ := json.Marshal(map[string]any{"data": base64.StdEncoding.EncodeToString(data), "protocol": 4, "pv": "2.0"})
	m := map[string]any{"messageId": id, "payload": base64.StdEncoding.EncodeToString(inner)}
	if em != "" {
		m["properties"] = map[string]string{"em": em}
	}
	b, _ := json.Marshal(m)
	return b
}

func TestListener(t *testing.T) {
	key := []byte(testSecret[8:24])
	ev1 := []byte(`{"devId":"l1","status":[{"code":"switch_led","value":true,"t":1}]}`)
	ev2 := []byte(`{"devId":"l1","bizCode":"offline"}`)
	acks := make(chan string, 4)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("username") != testID || r.Header.Get("password") != md5hex(testID + md5hex(testSecret))[8:24] {
			w.WriteHeader(401)
			return
		}
		if !strings.Contains(r.URL.Path, "/out/event/"+testID+"-sub") {
			w.WriteHeader(404)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		c.WriteMessage(websocket.TextMessage, wsMsg("m1", ecbEncrypt(ev1, key), ""))
		c.WriteMessage(websocket.TextMessage, wsMsg("m2", gcmEncrypt(ev2, key), "aes_gcm"))
		for {
			_, b, err := c.ReadMessage()
			if err != nil {
				return
			}
			acks <- string(b)
		}
	}))
	defer srv.Close()
	l := &Listener{URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/", ID: testID, Secret: testSecret,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evs := make(chan Event, 4)
	go l.Run(ctx, func(e Event) { evs <- e }, nil)
	for i, want := range []string{"switch_led", "offline"} {
		select {
		case e := <-evs:
			if e.DevID != "l1" || (i == 0 && (len(e.Status) != 1 || e.Status[0].Code != want || e.Status[0].Value != true)) || (i == 1 && e.BizCode != want) {
				t.Errorf("event %d = %+v", i, e)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("no event")
		}
		select {
		case a := <-acks:
			if a != `{"messageId":"m`+string(rune('1'+i))+`"}` {
				t.Errorf("ack = %s", a)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("no ack")
		}
	}
}
