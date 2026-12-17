package zwave

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

func start(t *testing.T) (*fakeServer, *fakeSink, *Bridge) {
	t.Helper()
	f := newFakeServer(t, testNetwork())
	s := newSink()
	b := NewBridge(s, Options{URL: f.url()})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go b.Run(ctx)
	eventually(t, "connected", func() bool { return s.attr(LocalController, CapController+".connected") == true })
	return f, s, b
}

func TestStateMapping(t *testing.T) {
	_, s, _ := start(t)

	if s.attr(LocalController, CapController+".home_id") != "cafe0001" {
		t.Errorf("home id %v", s.attr(LocalController, CapController+".home_id"))
	}
	if _, ok := s.device("n1"); ok {
		t.Error("the controller node must not be a device")
	}
	// Double relay: one device per channel, the meter goes with channel 1.
	for _, l := range []string{"n2", "n2-e1", "n2-e2"} {
		if _, ok := s.device(l); !ok {
			t.Fatalf("device %s missing", l)
		}
	}
	e1, _ := s.device("n2-e1")
	if _, ok := e1.Caps["onoff"]; !ok {
		t.Errorf("n2-e1 caps %v", e1.Caps)
	}
	if e1.Name != "Double Switch (1)" || e1.Vendor != "Fibargroup" {
		t.Errorf("n2-e1 name %q vendor %q", e1.Name, e1.Vendor)
	}
	if s.attr("n2-e2", "onoff.on") != true || s.attr("n2-e1", "onoff.on") != false {
		t.Errorf("relay states %v %v", s.attr("n2-e1", "onoff.on"), s.attr("n2-e2", "onoff.on"))
	}
	if s.attr("n2-e1", "power.energy") != 12.5 {
		t.Errorf("energy %v", s.attr("n2-e1", "power.energy"))
	}
	main, _ := s.device("n2")
	if _, ok := main.Caps["onoff"]; ok {
		t.Error("main device of a split node must not have onoff")
	}

	// Multisensor: °F converted, notification motion, battery, button.
	if v := s.attr("n3", "temperature.value"); v != 21.1 {
		t.Errorf("temperature %v", v)
	}
	if s.attr("n3", "motion.detected") != true || s.attr("n3", "battery.level") != int64(87) || s.attr("n3", "battery.low") != false {
		t.Errorf("n3 state %v", s.state["n3"])
	}
	if s.attr("n3", CapNode+".status") != "asleep" {
		t.Errorf("status %v", s.attr("n3", CapNode+".status"))
	}
	d3, _ := s.device("n3")
	for _, c := range []string{"temperature", "motion", "battery", "button", CapNode} {
		if _, ok := d3.Caps[c]; !ok {
			t.Errorf("n3 lacks %s: %v", c, d3.Caps)
		}
	}
	// Dimmer: 99 = 100 %.
	if s.attr("n4", "level.value") != int64(100) || s.attr("n4", "onoff.on") != true {
		t.Errorf("dimmer %v", s.state["n4"])
	}
	if s.attr("n5", "thermostat.target") != 19.5 || s.attr("n5", "thermostat.mode") != "heat" {
		t.Errorf("thermostat %v", s.state["n5"])
	}
}

func TestEvents(t *testing.T) {
	f, s, _ := start(t)

	f.event(map[string]any{"source": "node", "event": "value updated", "nodeId": 2, "args": map[string]any{
		"commandClass": 37, "endpoint": 1, "property": "currentValue", "newValue": true, "prevValue": false}})
	eventually(t, "relay 1 on", func() bool { return s.attr("n2-e1", "onoff.on") == true })

	f.event(map[string]any{"source": "node", "event": "value notification", "nodeId": 3, "args": map[string]any{
		"commandClass": 91, "endpoint": 0, "property": "scene", "propertyKey": "002", "value": 3}})
	eventually(t, "button signal", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.signals) == 1 && s.signals[0] == `n3 button.press {"button":2,"kind":"double"}`
	})

	f.event(map[string]any{"source": "node", "event": "dead", "nodeId": 4})
	eventually(t, "dead", func() bool { return s.attr("n4", CapNode+".status") == "dead" })

	// A new value on a ready node adds a capability.
	f.event(map[string]any{"source": "node", "event": "value added", "nodeId": 3, "args": map[string]any{
		"commandClass": 49, "endpoint": 0, "property": "Humidity", "newValue": 55.0,
		"metadata": map[string]any{"type": "number", "unit": "%"}}})
	eventually(t, "humidity", func() bool {
		d, _ := s.device("n3")
		_, ok := d.Caps["humidity"]
		return ok && s.attr("n3", "humidity.value") == 55.0
	})
}

func TestActions(t *testing.T) {
	f, s, b := start(t)
	ctx := context.Background()

	if err := b.Action(ctx, "n2-e2", "onoff.off", nil); err != nil {
		t.Fatal(err)
	}
	c := f.waitCmd("node.set_value")
	vid := c["valueId"].(map[string]any)
	if c["nodeId"] != 2.0 || vid["endpoint"] != 2.0 || vid["property"] != "targetValue" || c["value"] != false {
		t.Errorf("set_value %v", c)
	}

	if err := b.Action(ctx, "n4", "level.set", map[string]any{"value": int64(50), "transition": int64(2000)}); err != nil {
		t.Fatal(err)
	}
	c = f.waitCmd("node.set_value")
	if c["value"] != 50.0 || c["options"].(map[string]any)["transitionDuration"] != "2s" {
		t.Errorf("level %v", c)
	}

	if err := b.Action(ctx, "n4", "onoff.toggle", nil); err != nil {
		t.Fatal(err)
	}
	if c = f.waitCmd("node.set_value"); c["value"] != 0.0 {
		t.Errorf("toggle of a lit dimmer should switch it off: %v", c)
	}

	if err := b.Action(ctx, "n5", "thermostat.set", map[string]any{"target": 21.0}); err != nil {
		t.Fatal(err)
	}
	c = f.waitCmd("node.set_value")
	vid = c["valueId"].(map[string]any)
	if vid["property"] != "setpoint" || vid["propertyKey"] != 1.0 || c["value"] != 21.0 {
		t.Errorf("setpoint %v", c)
	}

	if err := b.Action(ctx, "n5", CapNode+".set_value", map[string]any{"cc": int64(112), "property": "3", "value": "10"}); err != nil {
		t.Fatal(err)
	}
	c = f.waitCmd("node.set_value")
	vid = c["valueId"].(map[string]any)
	if vid["commandClass"] != 112.0 || vid["property"] != 3.0 || c["value"] != 10.0 {
		t.Errorf("raw set_value %v", c)
	}

	// The device refused the value.
	f.mu.Lock()
	f.results["node.set_value"] = map[string]any{"result": map[string]any{"status": 5, "message": "out of range"}}
	f.mu.Unlock()
	err := b.Action(ctx, "n4", "level.set", map[string]any{"value": int64(10)})
	var ae *connector.ActionError
	if !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Errorf("refused value: %v", err)
	}

	if err := b.Action(ctx, "n3", "onoff.on", nil); err == nil {
		t.Error("a sensor has no onoff")
	}
	if err := b.Action(ctx, "n99", "onoff.on", nil); err == nil {
		t.Error("unknown node accepted")
	}
	_ = s
}

func TestInclusionExclusion(t *testing.T) {
	f, s, b := start(t)
	ctx := context.Background()

	if err := b.Pair(ctx, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	c := f.waitCmd("controller.begin_inclusion")
	if c["options"].(map[string]any)["strategy"] != 0.0 {
		t.Errorf("inclusion %v", c)
	}
	f.event(map[string]any{"source": "controller", "event": "inclusion started", "strategy": 0})
	eventually(t, "including", func() bool { return s.attr(LocalController, CapController+".state") == "including" })

	// S2: classes granted as requested, then PIN typed in Ion.
	f.event(map[string]any{"source": "controller", "event": "grant security classes",
		"requested": map[string]any{"securityClasses": []int{0, 1}, "clientSideAuth": false}})
	c = f.waitCmd("controller.grant_security_classes")
	if g := c["inclusionGrant"].(map[string]any); len(g["securityClasses"].([]any)) != 2 {
		t.Errorf("grant %v", c)
	}
	f.event(map[string]any{"source": "controller", "event": "validate dsk and enter pin", "dsk": "-12345-67890"})
	eventually(t, "dsk shown", func() bool { return s.attr(LocalController, CapController+".dsk") == "-12345-67890" })
	if err := b.Action(ctx, LocalController, CapController+".pin", map[string]any{"pin": "12a45"}); err == nil {
		t.Error("bad PIN accepted")
	}
	if err := b.Action(ctx, LocalController, CapController+".pin", map[string]any{"pin": "54321"}); err != nil {
		t.Fatal(err)
	}
	if c = f.waitCmd("controller.validate_dsk_and_enter_pin"); c["pin"] != "54321" {
		t.Errorf("pin %v", c)
	}
	if s.attr(LocalController, CapController+".dsk") != "" {
		t.Error("dsk not cleared")
	}

	// The device joins; the window is still open, so inclusion restarts.
	n := node(6, "Plug", 4)
	n["ready"] = false
	f.event(map[string]any{"source": "controller", "event": "node added", "node": n, "result": map[string]any{"lowSecurity": false}})
	eventually(t, "n6 added", func() bool { _, ok := s.device("n6"); return ok })
	f.waitCmd("controller.begin_inclusion")
	// Interview done.
	ready := node(6, "Plug", 4,
		val(37, 0, "Binary Switch", "currentValue", nil, ro("boolean", ""), true),
		val(37, 0, "Binary Switch", "targetValue", nil, rw("boolean"), true))
	f.event(map[string]any{"source": "node", "event": "ready", "nodeId": 6, "nodeState": ready})
	eventually(t, "n6 ready", func() bool { return s.attr("n6", "onoff.on") == true })

	if err := b.Pair(ctx, 0); err != nil {
		t.Fatal(err)
	}
	f.waitCmd("controller.stop_inclusion")

	if err := b.Action(ctx, LocalController, CapController+".exclude", map[string]any{"seconds": int64(30)}); err != nil {
		t.Fatal(err)
	}
	if c = f.waitCmd("controller.begin_exclusion"); c["options"].(map[string]any)["strategy"] != 2.0 {
		t.Errorf("exclusion %v", c)
	}
	f.event(map[string]any{"source": "controller", "event": "node removed", "node": ready, "reason": 0})
	eventually(t, "n6 removed", func() bool { _, ok := s.device("n6"); return !ok })
	if s.attr(LocalController, CapController+".last") != "nœud 6 exclu" {
		t.Errorf("last %v", s.attr(LocalController, CapController+".last"))
	}

	if err := b.Action(ctx, LocalController, CapController+".provision", map[string]any{"qr": "1234"}); err == nil {
		t.Error("bad QR accepted")
	}
}

func TestReconnect(t *testing.T) {
	f, s, _ := start(t)
	f.mu.Lock()
	f.ws.Close()
	f.mu.Unlock()
	eventually(t, "disconnected", func() bool { return s.attr(LocalController, CapController+".connected") == false })
	f.mu.Lock()
	f.nodes = f.nodes[:2] // node 3, 4, 5 excluded while we were away
	f.mu.Unlock()
	eventually(t, "reconnected", func() bool { return s.attr(LocalController, CapController+".connected") == true })
	eventually(t, "n3 gone", func() bool { _, ok := s.device("n3"); return !ok })
	if _, ok := s.device("n2-e1"); !ok {
		t.Error("n2-e1 lost")
	}
}

func TestColor(t *testing.T) {
	hs := rgbToHS(map[string]any{"red": 255.0, "green": 0.0, "blue": 0.0})
	if hs["h"] != 0.0 || hs["s"] != 100.0 {
		t.Errorf("red %v", hs)
	}
	r, g, b := hsToRGB(120, 100)
	if r != 0 || g != 255 || b != 0 {
		t.Errorf("green %d %d %d", r, g, b)
	}
	if p := pct(50); p != 51 {
		t.Errorf("pct %d", p)
	}
	if l := level(100); l != 99 {
		t.Errorf("level %d", l)
	}
}
