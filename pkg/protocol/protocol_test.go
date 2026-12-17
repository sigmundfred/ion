package protocol

import (
	"testing"

	"github.com/fxamacker/cbor/v2"
)

func TestDecodeJSONAttr(t *testing.T) {
	m, err := Decode([]byte(`{"v":1,"t":"attr","id":7,"ts":0,"src":"esp32-cave","dev":"esp32-cave.0","set":{"temperature.value":12.4,"battery.level":80}}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "7" {
		t.Errorf("id = %q", m.ID)
	}
	if m.TS == 0 {
		t.Error("ts not filled in")
	}
	if v, ok := m.Set["temperature.value"].(float64); !ok || v != 12.4 {
		t.Errorf("temperature = %#v", m.Set["temperature.value"])
	}
	if v, ok := m.Set["battery.level"].(int64); !ok || v != 80 {
		t.Errorf("battery = %#v", m.Set["battery.level"])
	}
}

func TestDecodeCBOR(t *testing.T) {
	raw := map[string]any{"v": 1, "t": "attr", "id": 42, "ts": 0, "src": "esp", "dev": "esp.0",
		"set": map[string]any{"onoff.on": true, "level.value": 30}}
	b, err := cbor.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "42" || m.Dev != "esp.0" || m.Set["onoff.on"] != true || m.Set["level.value"] != int64(30) {
		t.Fatalf("decoded %+v", m)
	}
}

func TestRoundTripAction(t *testing.T) {
	ttl := int64(2000)
	m := New(TAction, "core")
	m.Dev, m.Cmd, m.Args, m.TTL = "n.1", "level.set", map[string]any{"value": int64(30)}, &ttl
	back, err := Decode(Encode(m))
	if err != nil {
		t.Fatal(err)
	}
	if back.Cmd != "level.set" || back.TTLDuration().Milliseconds() != 2000 || back.Args["value"] != int64(30) {
		t.Fatalf("round trip %+v", back)
	}
}

func TestTopics(t *testing.T) {
	tp := NewTopics("ion")
	if got := tp.Evt("mxq-salon.0x00158d0001a2b3c4"); got != "ion/v1/evt/mxq-salon/0x00158d0001a2b3c4" {
		t.Fatal(got)
	}
	cases := map[string]Parsed{
		"ion/v1/node/a/status":   {Kind: KStatus, Node: "a"},
		"ion/v1/node/a/manifest": {Kind: KManifest, Node: "a"},
		"ion/v1/dev/a/b/meta":    {Kind: KMeta, Node: "a", Local: "b"},
		"ion/v1/dev/a/b/state":   {Kind: KState, Node: "a", Local: "b"},
		"ion/v1/evt/a/b":         {Kind: KEvt, Node: "a", Local: "b"},
		"ion/v1/ack/a":           {Kind: KAck, Node: "a"},
	}
	for topic, want := range cases {
		got, err := tp.Parse(topic)
		if err != nil || got != want {
			t.Errorf("%s: %+v %v", topic, got, err)
		}
	}
	if _, err := tp.Parse("ion/v1/foo"); err == nil {
		t.Error("expected error")
	}
}

func TestCheckArgs(t *testing.T) {
	c := ResolveCap("level", CapDecl{}).Cmds["set"]
	if err := CheckArgs(c, map[string]any{"value": int64(30)}); err != nil {
		t.Error(err)
	}
	if err := CheckArgs(c, map[string]any{"value": int64(130)}); err == nil {
		t.Error("expected range error")
	}
	if err := CheckArgs(c, map[string]any{}); err == nil {
		t.Error("expected missing arg")
	}
}
