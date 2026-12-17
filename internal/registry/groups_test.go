package registry

import (
	"testing"

	"github.com/sigmundfred/ion/pkg/protocol"
)

func meta(dev, name, mac string, caps ...string) *protocol.Message {
	m := protocol.New(protocol.TMeta, "x")
	m.Dev, m.Name, m.MAC = dev, name, mac
	m.Caps = map[string]protocol.CapDecl{}
	for _, c := range caps {
		m.Caps[c] = protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{"v": {Type: "string"}, "mac": {Type: "string"}}}
	}
	return m
}

func TestNormMAC(t *testing.T) {
	for in, want := range map[string]string{
		"A4:CF:12:F8:42:10": "a4:cf:12:f8:42:10", "a4-cf-12-f8-42-10": "a4:cf:12:f8:42:10",
		"a4cf12f84210": "a4:cf:12:f8:42:10", "a4cf.12f8.4210": "a4:cf:12:f8:42:10",
		"00:00:00:00:00:00": "", "zz:cf:12:f8:42:10": "", "a4cf12f842": "",
	} {
		if got := NormMAC(in); got != want {
			t.Errorf("NormMAC(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMergedObject(t *testing.T) {
	r := New()
	r.SetMeta("tuya.plug", meta("tuya.plug", "Prise", "A4:CF:12:F8:42:10", "onoff", "power"))
	r.SetMeta("deco.a4cf12f84210", meta("deco.a4cf12f84210", "ESP_F84210", "", "x-deco.presence", "onoff"))
	r.ApplyAttrs("tuya.plug", map[string]any{"onoff.on": true}, 1)
	r.ApplyAttrs("deco.a4cf12f84210", map[string]any{"x-deco.presence.mac": "a4:cf:12:f8:42:10", "x-deco.presence.home": true, "onoff.on": false}, 1)
	if d, _ := r.Device("deco.a4cf12f84210"); d.MAC != "a4:cf:12:f8:42:10" {
		t.Errorf("MAC from state = %q", d.MAC)
	}

	r.SetGroups(map[string][]string{"tuya.plug": {"deco.a4cf12f84210"}})
	ds := r.Devices()
	if len(ds) != 1 || ds[0].ID != "tuya.plug" || len(ds[0].Members) != 2 {
		t.Fatalf("devices = %+v", ds)
	}
	d := ds[0]
	if d.Name != "Prise" || len(d.Caps) != 3 || d.State["x-deco.presence.home"] != true {
		t.Errorf("merged = %+v", d)
	}
	// onoff is declared by both: the object's own member wins
	if d.State["onoff.on"] != true {
		t.Errorf("onoff.on = %v, want the Tuya value", d.State["onoff.on"])
	}
	if v, _ := r.Attr("tuya.plug", "onoff.on"); v != true {
		t.Errorf("Attr onoff.on = %v", v)
	}
	if v, _ := r.Attr("tuya.plug", "x-deco.presence.home"); v != true {
		t.Errorf("Attr presence = %v", v)
	}
	if m, _ := r.Device("deco.a4cf12f84210"); m.ID != "tuya.plug" {
		t.Errorf("member id gives %q, want the object", m.ID)
	}
	if id, node, ok := r.Owner("deco.a4cf12f84210", "x-deco.presence"); !ok || id != "deco.a4cf12f84210" || node != "deco" {
		t.Errorf("owner = %s %s %v", id, node, ok)
	}
	if id, _, _ := r.Owner("tuya.plug", "onoff"); id != "tuya.plug" {
		t.Errorf("onoff owner = %s", id)
	}

	// events speak for the object; the hidden duplicate capability is silent
	evs := r.ApplyAttrs("deco.a4cf12f84210", map[string]any{"x-deco.presence.home": false, "onoff.on": true}, 2)
	if len(evs) != 1 || evs[0].Dev != "tuya.plug" || evs[0].From != "deco.a4cf12f84210" || evs[0].Attr != "x-deco.presence.home" {
		t.Errorf("events = %+v", evs)
	}
	// a member that comes and goes only updates the object
	if evs := r.SetMeta("deco.a4cf12f84210", nil); evs[0].Type != EvDeviceUpdated || evs[0].Dev != "tuya.plug" {
		t.Errorf("removal = %+v", evs)
	}
	if evs := r.SetMeta("deco.a4cf12f84210", meta("deco.a4cf12f84210", "ESP", "", "x-deco.presence")); evs[0].Type != EvDeviceUpdated {
		t.Errorf("re-add = %+v", evs)
	}
	// the object stays visible while only a member is present
	r.SetMeta("tuya.plug", nil)
	if d, ok := r.Device("tuya.plug"); !ok || d.Members[0].Present || !d.Members[1].Present {
		t.Errorf("object without its own device = %+v %v", d, ok)
	}

	r.SetGroups(nil)
	if _, ok := r.Device("tuya.plug"); ok {
		t.Error("ungrouped: tuya.plug should be gone")
	}
	if d, ok := r.Device("deco.a4cf12f84210"); !ok || d.ID != "deco.a4cf12f84210" || d.Members != nil {
		t.Errorf("ungrouped deco = %+v", d)
	}
}

func TestMarkSeen(t *testing.T) {
	r := New()
	r.SetMeta("tuya.plug", meta("tuya.plug", "Prise", "", "onoff"))
	r.SetMeta("deco.a4", meta("deco.a4", "ESP", "", "x-deco.presence"))
	if evs := r.MarkSeen("tuya.plug", 1000); len(evs) != 1 || evs[0].Type != EvDeviceSeen || evs[0].TS != 1000 {
		t.Fatalf("events %+v", evs)
	}
	if evs := r.MarkSeen("tuya.plug", 900); evs != nil {
		t.Fatalf("older date accepted: %+v", evs)
	}
	if evs := r.MarkSeen("absent.dev", 900); evs != nil {
		t.Fatalf("unknown device: %+v", evs)
	}
	r.SetGroups(map[string][]string{"tuya.plug": {"deco.a4"}})
	evs := r.MarkSeen("deco.a4", 2000)
	if len(evs) != 1 || evs[0].Dev != "tuya.plug" || evs[0].From != "deco.a4" {
		t.Fatalf("merged event %+v", evs)
	}
	d, _ := r.Device("tuya.plug")
	if d.Seen != 2000 || d.Members[0].Seen != 1000 || d.Members[1].Seen != 2000 {
		t.Fatalf("merged seen %d, members %+v", d.Seen, d.Members)
	}
}
