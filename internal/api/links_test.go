package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/automation"
	"github.com/sigmundfred/ion/internal/broker"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/internal/home"
	"github.com/sigmundfred/ion/internal/registry"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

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

func node(t *testing.T, addr, id string, dev connector.Device, state map[string]any, got *[]string) *connector.Node {
	t.Helper()
	var n *connector.Node
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: id, Kind: "test", Version: "0",
		OnAction: func(_ context.Context, local, cmd string, _ map[string]any) error {
			*got = append(*got, id+"."+local+" "+cmd)
			if cmd == "onoff.on" {
				n.SetAttrs(local, map[string]any{"onoff.on": true})
			}
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	n.AddDevice(dev)
	n.SetAttrs(dev.Local, state)
	if err := n.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Stop)
	return n
}

// One Wi-Fi plug seen by Tuya (home automation) and by the Deco (network).
func TestMergeEndToEnd(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	topics := protocol.NewTopics("ion")
	srv, err := broker.Start(broker.Config{TCPAddr: addr, Root: topics.Root})
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(srv, topics, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); srv.Close() })
	go c.Run(ctx)
	hs, err := home.Open(filepath.Join(t.TempDir(), "home.json"))
	if err != nil {
		t.Fatal(err)
	}
	c.Registry.SetNameResolver(hs.NameOf)
	c.Registry.SetRoomResolver(hs.RoomOf)
	eng := automation.NewEngine(c, c.Registry, t.TempDir(), nil)
	events, stop := c.Subscribe(256)
	defer stop()
	go eng.Run(ctx, events)
	ts := httptest.NewServer((&Server{Core: c, Engine: eng, Home: hs}).Handler())
	defer ts.Close()

	call := func(method, path string, body, out any) int {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader(b))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if out != nil {
			json.NewDecoder(res.Body).Decode(out)
		}
		return res.StatusCode
	}

	var cmds []string
	node(t, addr, "tuya", connector.Device{Local: "plug", Name: "Prise bureau", MAC: "A4:CF:12:F8:42:10",
		Caps: map[string]protocol.CapDecl{"onoff": {}, "power": {}}}, map[string]any{"onoff.on": false, "power.watts": 3.5}, &cmds)
	presence := protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{"home": {Type: "bool"}, "mac": {Type: "string"}}}
	deco := node(t, addr, "deco", connector.Device{Local: "a4cf12f84210", Name: "ESP_F84210",
		Caps: map[string]protocol.CapDecl{"x-deco.presence": presence}}, map[string]any{"x-deco.presence.home": true, "x-deco.presence.mac": "a4:cf:12:f8:42:10"}, &cmds)
	node(t, addr, "bbox", connector.Device{Local: "a4cf12f84210", Name: "ESP_F84210",
		Caps: map[string]protocol.CapDecl{"x-bbox.presence": presence}}, map[string]any{"x-bbox.presence.mac": "A4-CF-12-F8-42-10"}, &cmds)
	waitFor(t, "three devices", func() bool { return len(c.Registry.Devices()) == 3 })

	var sug []Suggestion
	call("GET", "/api/links/suggestions", nil, &sug)
	if len(sug) != 2 || sug[0].Obj != "tuya.plug" || sug[0].MAC != "a4:cf:12:f8:42:10" {
		t.Fatalf("suggestions = %+v", sug)
	}
	// refuse one, accept the other
	call("POST", "/api/links/dismiss", map[string]string{"a": "bbox.a4cf12f84210", "b": "tuya.plug"}, &sug)
	if len(sug) != 1 || sug[0].Dev != "deco.a4cf12f84210" {
		t.Fatalf("after dismiss = %+v", sug)
	}
	// the user had named and historised the Deco view before merging
	call("POST", "/api/devices/deco.a4cf12f84210/rename", map[string]string{"name": "Prise du bureau"}, nil)
	var d registry.Device
	if st := call("POST", "/api/devices/tuya.plug/links", map[string]string{"dev": "deco.a4cf12f84210"}, &d); st != 200 {
		t.Fatalf("link status %d", st)
	}
	if d.ID != "tuya.plug" || len(d.Members) != 2 || d.Name != "Prise du bureau" || d.State["x-deco.presence.home"] != true {
		t.Fatalf("merged = %+v", d)
	}
	if n := len(c.Registry.Devices()); n != 2 {
		t.Errorf("%d devices after merge, want 2", n)
	}
	call("GET", "/api/links/suggestions", nil, &sug)
	if len(sug) != 0 {
		t.Errorf("suggestions after merge = %+v", sug)
	}

	// an automation written for the Deco device still fires, on the object
	g := &automation.Graph{ID: "away", Nodes: []automation.Node{
		{ID: "t", Type: "trigger.attr", Params: map[string]any{"dev": "deco.a4cf12f84210", "attr": "x-deco.presence.home", "to": false}},
		{ID: "a", Type: "action.call", Params: map[string]any{"dev": "deco.a4cf12f84210", "cmd": "onoff.on"}},
	}, Links: []automation.Link{{From: "t.out", To: "a.in"}}}
	if err := eng.Put(g); err != nil {
		t.Fatal(err)
	}
	deco.SetAttrs("a4cf12f84210", map[string]any{"x-deco.presence.home": false})
	// the command goes to Tuya, which brings onoff
	waitFor(t, "routed command", func() bool { v, _ := c.Registry.Attr("tuya.plug", "onoff.on"); return v == true })
	if len(cmds) != 1 || cmds[0] != "tuya.plug onoff.on" {
		t.Errorf("commands = %v", cmds)
	}

	// separate them again
	var d2 registry.Device
	call("POST", "/api/devices/deco.a4cf12f84210/unlink", nil, &d2)
	if d2.ID != "tuya.plug" || len(d2.Members) != 0 || len(c.Registry.Devices()) != 3 {
		t.Errorf("after unlink: %+v, %d devices", d2, len(c.Registry.Devices()))
	}
	call("GET", "/api/links/suggestions", nil, &sug)
	if len(sug) != 0 {
		t.Errorf("refused pairs proposed again: %+v", sug)
	}
}
