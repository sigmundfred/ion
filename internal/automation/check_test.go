package automation

import (
	"context"
	"strings"
	"testing"

	"github.com/sigmundfred/ion/internal/registry"
	"github.com/sigmundfred/ion/pkg/protocol"
)

func testRegistry() *registry.Registry {
	r := registry.New()
	r.SetStatus("bbox", true)
	r.SetStatus("tuya", true)
	presence := protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{"home": {Type: "bool"}}}
	lan := protocol.CapDecl{Signals: map[string]protocol.SignalDecl{"joined": {Data: map[string]protocol.TypeDecl{"mac": {Type: "string"}}}}}
	r.SetMeta("bbox.phone", &protocol.Message{Name: "Téléphone", Caps: map[string]protocol.CapDecl{"x-bbox.presence": presence}})
	r.SetMeta("bbox.box", &protocol.Message{Name: "Bbox", Caps: map[string]protocol.CapDecl{"x-bbox.lan": lan}})
	r.SetMeta("tuya.lamp", &protocol.Message{Name: "Lampe", Caps: map[string]protocol.CapDecl{"onoff": {}, "level": {}}})
	return r
}

func codes(ws []Warning) string {
	var s []string
	for _, w := range ws {
		s = append(s, w.Node+":"+w.Code)
	}
	return strings.Join(s, " ")
}

func TestCheck(t *testing.T) {
	cases := []struct{ name, graph, want string }{
		{"presence to lamp", `{"id":"a","nodes":[
			{"id":"t","type":"trigger.attr","params":{"dev":"bbox.phone","attr":"x-bbox.presence.home","to":true}},
			{"id":"on","type":"action.call","params":{"dev":"tuya.lamp","cmd":"level.set","args":{"value":40}}}],
			"links":[{"from":"t.out","to":"on.in"}]}`, ""},
		{"unknown references", `{"id":"a","nodes":[
			{"id":"a","type":"trigger.attr","params":{"dev":"bbox.gone","attr":"x-bbox.presence.home"}},
			{"id":"b","type":"data.attr","params":{"dev":"tuya.lamp","attr":"motion.detected"}},
			{"id":"c","type":"action.call","params":{"dev":"bbox.phone","cmd":"onoff.on"}},
			{"id":"d","type":"trigger.signal","params":{"dev":"tuya.lamp","sig":"button.press"}},
			{"id":"e","type":"trigger.node","params":{"node":"sonos"}}],"links":[]}`,
			"a:unknown_device b:unknown_attr c:unknown_cmd d:unknown_signal e:unknown_node"},
		{"bad values", `{"id":"a","nodes":[
			{"id":"a","type":"trigger.attr","params":{"dev":"bbox.phone","attr":"x-bbox.presence.home","to":"oui"}},
			{"id":"b","type":"action.call","params":{"dev":"tuya.lamp","cmd":"level.set","args":{"value":140}}},
			{"id":"c","type":"action.call","params":{"dev":"tuya.lamp","cmd":"level.set"}},
			{"id":"d","type":"trigger.signal","params":{"dev":"bbox.box","sig":"x-bbox.lan.joined","match":{"nope":1}}}],"links":[]}`,
			"a:bad_value b:bad_value c:missing_arg d:bad_value"},
		{"linked argument", `{"id":"a","nodes":[
			{"id":"k","type":"data.const","params":{"value":4}},
			{"id":"c","type":"action.call","params":{"dev":"tuya.lamp","cmd":"level.set"}}],
			"links":[{"from":"k.value","to":"c.arg.value"}]}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := codes(Check(load(t, c.graph), testRegistry())); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
	r := testRegistry()
	r.SetStatus("tuya", false)
	g := load(t, `{"id":"a","nodes":[{"id":"c","type":"action.call","params":{"dev":"tuya.lamp","cmd":"onoff.on"}}],"links":[]}`)
	if got := codes(Check(g, r)); got != "c:device_offline" {
		t.Fatalf("offline: got %q", got)
	}
}

// The fields of a signal are outputs of their own.
func TestSignalFieldOutputs(t *testing.T) {
	acts := &fakeActions{}
	e := NewEngine(acts, fakeState{}, "", nil)
	g := load(t, `{"id":"arrivee","nodes":[
		{"id":"t","type":"trigger.signal","params":{"dev":"bbox.box","sig":"x-bbox.lan.joined"}},
		{"id":"say","type":"action.call","params":{"dev":"tv.salon","cmd":"x-tv.say"}}],
		"links":[{"from":"t.out","to":"say.in"},{"from":"t.data.name","to":"say.arg.text"}]}`)
	if err := e.Put(g); err != nil {
		t.Fatal(err)
	}
	c := e.graphs["arrivee"]
	out, ok := c.types["t"].trigger(c.nodes["t"], registry.Event{Type: registry.EvSignal, Dev: "bbox.box", Sig: "x-bbox.lan.joined",
		Data: map[string]any{"name": "Pixel", "mac": "aa"}})
	if !ok {
		t.Fatal("trigger did not fire")
	}
	r := &run{e: e, c: c, values: map[string]map[string]any{"t": out}}
	if err := r.follow(context.Background(), "t.out"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(acts.get(), "\n"); got != `tv.salon x-tv.say {"text":"Pixel"}` {
		t.Fatalf("calls: %s", got)
	}
}
