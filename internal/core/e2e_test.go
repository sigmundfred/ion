package core_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/automation"
	"github.com/sigmundfred/ion/internal/broker"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/internal/registry"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

type env struct {
	core   *core.Core
	addr   string
	cancel context.CancelFunc
}

func start(t *testing.T, authFile string) *env {
	t.Helper()
	addr := freeAddr(t)
	topics := protocol.NewTopics("ion")
	srv, err := broker.Start(broker.Config{TCPAddr: addr, AuthFile: authFile, Root: topics.Root})
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(srv, topics, nil)
	ctx, cancel := context.WithCancel(context.Background())
	go c.Run(ctx)
	t.Cleanup(func() { cancel(); srv.Close() })
	return &env{core: c, addr: addr, cancel: cancel}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func lampNode(t *testing.T, addr, id, pass string) *connector.Node {
	t.Helper()
	var n *connector.Node
	n, err := connector.New(connector.Config{
		Broker: "tcp://" + addr, NodeID: id, Password: pass, Kind: "test", Version: "0",
		OnAction: func(_ context.Context, local, cmd string, args map[string]any) error {
			switch cmd {
			case "onoff.on":
				n.SetAttrs(local, map[string]any{"onoff.on": true})
			case "onoff.off":
				n.SetAttrs(local, map[string]any{"onoff.on": false})
			case "level.set":
				n.SetAttrs(local, map[string]any{"level.value": args["value"]})
			default:
				return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: "radio down"}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	n.AddDevice(connector.Device{Local: "lamp", Name: "Lampe", Caps: map[string]protocol.CapDecl{
		"onoff": {}, "level": {},
		"x-test.scene": {Cmds: map[string]protocol.CmdDecl{"recall": {}}},
	}})
	n.SetAttrs("lamp", map[string]any{"onoff.on": false, "level.value": 10})
	return n
}

func TestEndToEnd(t *testing.T) {
	e := start(t, "")
	events, cancelEv := e.core.Subscribe(256)
	defer cancelEv()

	n := lampNode(t, e.addr, "n1", "")
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	reg := e.core.Registry
	waitFor(t, "device with state", func() bool {
		v, ok := reg.Attr("n1.lamp", "level.value")
		return ok && v == int64(10) && reg.NodeOnline("n1")
	})
	d, _ := reg.Device("n1.lamp")
	if d.Name != "Lampe" || len(d.Caps["level"].Cmds) == 0 {
		t.Fatalf("device %+v", d)
	}

	ctx := context.Background()
	if err := e.core.Send(ctx, "n1.lamp", "level.set", map[string]any{"value": 55}, time.Second); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "level 55", func() bool { v, _ := reg.Attr("n1.lamp", "level.value"); return v == int64(55) })

	var ae *core.ActionError
	if err := e.core.Send(ctx, "n1.lamp", "level.set", map[string]any{"value": 255}, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("want bad_args, got %v", err)
	}
	if err := e.core.Send(ctx, "n1.lamp", "x-test.scene.recall", nil, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeUnreachable {
		t.Fatalf("want unreachable from connector, got %v", err)
	}
	if err := e.core.Send(ctx, "n1.nope", "onoff.on", nil, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeUnknownDevice {
		t.Fatalf("want unknown_device, got %v", err)
	}

	// rename round trip through sys
	if err := e.core.Rename("n1.lamp", "Plafonnier", "Cuisine"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "rename", func() bool { d, _ := reg.Device("n1.lamp"); return d.Name == "Plafonnier" && d.Room == "Cuisine" })

	// clean stop -> offline
	n.Stop()
	waitFor(t, "offline", func() bool { return !reg.NodeOnline("n1") })
	if err := e.core.Send(ctx, "n1.lamp", "onoff.on", nil, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeUnreachable {
		t.Fatalf("want unreachable when offline, got %v", err)
	}

	seen := map[string]bool{}
	for len(events) > 0 {
		seen[(<-events).Type] = true
	}
	for _, want := range []string{registry.EvNodeOnline, registry.EvDeviceAdded, registry.EvAttrChanged, registry.EvNodeOffline} {
		if !seen[want] {
			t.Errorf("event %s not seen", want)
		}
	}
}

func TestAutomationEndToEnd(t *testing.T) {
	e := start(t, "")
	n := lampNode(t, e.addr, "n2", "")
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	n.AddDevice(connector.Device{Local: "btn", Caps: map[string]protocol.CapDecl{"button": {}}})
	waitFor(t, "devices", func() bool { _, ok := e.core.Registry.Device("n2.btn"); return ok && e.core.Registry.NodeOnline("n2") })

	eng := automation.NewEngine(e.core, e.core.Registry, t.TempDir(), nil)
	g := &automation.Graph{ID: "bouton", Nodes: []automation.Node{
		{ID: "t", Type: "trigger.signal", Params: map[string]any{"dev": "n2.btn", "sig": "button.press", "match": map[string]any{"kind": "long"}}},
		{ID: "a", Type: "action.call", Params: map[string]any{"dev": "n2.lamp", "cmd": "onoff.on"}},
	}, Links: []automation.Link{{From: "t.out", To: "a.in"}}}
	if err := eng.Put(g); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(eng.Dir(), "bouton.json")); err != nil {
		t.Fatal("automation not saved:", err)
	}
	events, cancelEv := e.core.Subscribe(256)
	defer cancelEv()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go eng.Run(ctx, events)

	n.Signal("btn", "button.press", map[string]any{"button": 1, "kind": "single"})
	time.Sleep(200 * time.Millisecond)
	if v, _ := e.core.Registry.Attr("n2.lamp", "onoff.on"); v != false {
		t.Fatal("single press must not switch the lamp on")
	}
	n.Signal("btn", "button.press", map[string]any{"button": 1, "kind": "long"})
	waitFor(t, "lamp on", func() bool { v, _ := e.core.Registry.Attr("n2.lamp", "onoff.on"); return v == true })
}

func TestACL(t *testing.T) {
	dir := t.TempDir()
	auth := filepath.Join(dir, "auth.json")
	os.WriteFile(auth, []byte(`{"nodes":{"good":"s3cret","other":"x"}}`), 0o600)
	e := start(t, auth)

	bad := lampNode(t, e.addr, "good", "wrong")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_ = bad.Start(ctx) // keeps retrying in the background
	time.Sleep(300 * time.Millisecond)
	if e.core.Registry.NodeOnline("good") {
		t.Fatal("wrong password accepted")
	}
	bad.Stop()

	good := lampNode(t, e.addr, "good", "s3cret")
	if err := good.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer good.Stop()
	waitFor(t, "good online", func() bool { return e.core.Registry.NodeOnline("good") })

	root := "ion/v1"
	cases := []struct {
		node, topic string
		write, want bool
	}{
		{"good", root + "/evt/good/lamp", true, true},
		{"good", root + "/evt/other/lamp", true, false},
		{"good", root + "/act/good", true, false},
		{"good", root + "/act/good", false, true},
		{"good", root + "/act/other", false, false},
		{"good", root + "/#", false, false},
		{"good", root + "/ack/good", true, true},
	}
	for _, c := range cases {
		if got := broker.NodeAllowed(root, c.node, c.topic, c.write); got != c.want {
			t.Errorf("%s write=%v on %s: got %v", c.node, c.write, c.topic, got)
		}
	}
}

func TestPairing(t *testing.T) {
	e := start(t, "")
	reg := e.core.Registry
	got := make(chan time.Duration, 4)
	z, err := connector.New(connector.Config{
		Broker: "tcp://" + e.addr, NodeID: "zb", Kind: "zigbee", Version: "1", Features: []string{"pairing"},
		OnPair: func(d time.Duration) { got <- d },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := z.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer z.Stop()
	plain := lampNode(t, e.addr, "plain", "")
	if err := plain.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer plain.Stop()
	waitFor(t, "manifests", func() bool {
		a, _ := reg.Node("zb")
		b, _ := reg.Node("plain")
		return a.Online && a.HasFeature("pairing") && b.Online && b.Kind == "test"
	})

	var ae *core.ActionError
	if err := e.core.Pair("plain", time.Minute); !errors.As(err, &ae) || ae.Code != core.CodeNoPairing {
		t.Fatalf("want no_pairing, got %v", err)
	}
	if err := e.core.Pair("ghost", time.Minute); !errors.As(err, &ae) || ae.Code != core.CodeUnknownNode {
		t.Fatalf("want unknown_node, got %v", err)
	}

	if err := e.core.Pair("zb", 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	if d := <-got; d != 2*time.Minute {
		t.Fatalf("connector got %v", d)
	}
	n, _ := reg.Node("zb")
	if n.PairingUntil == nil || time.Until(*n.PairingUntil) < 110*time.Second {
		t.Fatalf("pairing window %+v", n.PairingUntil)
	}

	// closing sends duration 0 explicitly and clears the window
	if err := e.core.Pair("zb", 0); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-got:
		if d != 0 {
			t.Fatalf("close: connector got %v", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("close not received")
	}
	if n, _ := reg.Node("zb"); n.PairingUntil != nil {
		t.Fatal("window not cleared")
	}

	// going offline clears the window too
	_ = e.core.Pair("zb", time.Minute)
	<-got
	z.Stop()
	waitFor(t, "zb offline", func() bool { n, _ := reg.Node("zb"); return !n.Online && n.PairingUntil == nil })
}

func TestStopNode(t *testing.T) {
	e := start(t, "")
	reg := e.core.Registry
	stopped := make(chan struct{}, 1)
	var n *connector.Node
	n, err := connector.New(connector.Config{
		Broker: "tcp://" + e.addr, NodeID: "st", Kind: "test", Version: "1",
		OnStop: func() { n.Stop(); stopped <- struct{}{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	fixed, err := connector.New(connector.Config{Broker: "tcp://" + e.addr, NodeID: "fixed", Kind: "test", NoStop: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixed.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer fixed.Stop()
	waitFor(t, "manifests", func() bool {
		a, _ := reg.Node("st")
		b, _ := reg.Node("fixed")
		return a.Online && a.HasFeature("stop") && b.Online && b.Kind == "test"
	})

	var ae *core.ActionError
	if err := e.core.StopNode("fixed"); !errors.As(err, &ae) || ae.Code != core.CodeNoStop {
		t.Fatalf("want no_stop, got %v", err)
	}
	if err := e.core.StopNode("ghost"); !errors.As(err, &ae) || ae.Code != core.CodeUnknownNode {
		t.Fatalf("want unknown_node, got %v", err)
	}
	if err := e.core.StopNode("st"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("stop not received")
	}
	waitFor(t, "st offline", func() bool { n, _ := reg.Node("st"); return !n.Online })
	if err := e.core.StopNode("st"); !errors.As(err, &ae) || ae.Code != protocol.CodeUnreachable {
		t.Fatalf("offline: want unreachable, got %v", err)
	}
}

// A connector dates each device's last reception with Seen, even when no
// value changes; the core keeps it (in the retained state too) and emits
// device.seen.
func TestLastSeen(t *testing.T) {
	old := connector.SeenEvery
	connector.SeenEvery = 200 * time.Millisecond
	defer func() { connector.SeenEvery = old }()

	e := start(t, "")
	events, cancelEv := e.core.Subscribe(256)
	defer cancelEv()
	n := lampNode(t, e.addr, "n1", "")
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	reg := e.core.Registry
	waitFor(t, "device", func() bool { _, ok := reg.Attr("n1.lamp", "level.value"); return ok })
	if d, _ := reg.Device("n1.lamp"); d.Seen != 0 {
		t.Fatalf("seen before any reception: %d", d.Seen)
	}
	before := time.Now().UnixMilli()
	n.Seen("lamp")
	waitFor(t, "seen", func() bool { d, _ := reg.Device("n1.lamp"); return d.Seen >= before })
	got := false
	for !got {
		select {
		case ev := <-events:
			got = ev.Type == registry.EvDeviceSeen && ev.Dev == "n1.lamp"
		case <-time.After(2 * time.Second):
			t.Fatal("no device.seen event")
		}
	}
	first, _ := reg.Device("n1.lamp")

	// Many calls in a row: throttled, the last one still arrives.
	time.Sleep(10 * time.Millisecond)
	for range 20 {
		n.Seen("lamp")
	}
	last := time.Now().UnixMilli()
	waitFor(t, "throttled seen", func() bool { d, _ := reg.Device("n1.lamp"); return d.Seen > first.Seen && d.Seen <= last })

	// Node features: the SDK declares "seen".
	if nd, _ := reg.Node("n1"); !nd.HasFeature("seen") {
		t.Fatalf("features %v", nd.Features)
	}
}
