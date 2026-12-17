package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/broker"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/internal/tuya"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// cloud is a fake Tuya OpenAPI (signatures are checked in internal/tuya).
type cloud struct {
	mu       sync.Mutex
	devices  []map[string]any
	specs    map[string]any
	commands []string
	calls    int
}

func (c *cloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	ok := func(res any) { json.NewEncoder(w).Encode(map[string]any{"success": true, "result": res}) }
	switch {
	case strings.HasPrefix(r.URL.Path, "/v1.0/token"):
		ok(map[string]any{"access_token": "tok", "refresh_token": "ref", "expire_time": 7200})
	case r.URL.Path == "/v1.0/iot-01/associated-users/devices":
		ok(map[string]any{"devices": c.devices, "has_more": false})
	case r.URL.Path == "/v1.0/iot-03/devices/factory-infos":
		ok([]map[string]any{{"id": "bf02", "mac": "A4:CF:12:F8:42:10", "sn": "x"}})
	case strings.HasSuffix(r.URL.Path, "/specification"):
		ok(c.specs[strings.Split(r.URL.Path, "/")[4]])
	case strings.HasSuffix(r.URL.Path, "/commands"):
		b, _ := io.ReadAll(r.Body)
		c.commands = append(c.commands, string(b))
		ok(true)
	default:
		w.WriteHeader(404)
	}
}

func fn(code, typ, values string) map[string]any {
	return map[string]any{"code": code, "type": typ, "values": values}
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

func TestConnectorEndToEnd(t *testing.T) {
	light := []map[string]any{
		fn("switch_led", "Boolean", "{}"),
		fn("work_mode", "Enum", `{"range":["white","colour"]}`),
		fn("bright_value_v2", "Integer", `{"min":10,"max":1000,"scale":0,"step":1}`),
		fn("colour_data_v2", "Json", `{}`),
	}
	plug := []map[string]any{fn("switch_1", "Boolean", "{}"), fn("switch_2", "Boolean", "{}")}
	cl := &cloud{
		devices: []map[string]any{
			{"id": "bf01", "name": "Lampe salon", "category": "dj", "product_name": "RGB bulb", "online": true,
				"status": []map[string]any{{"code": "switch_led", "value": false}, {"code": "work_mode", "value": "white"}, {"code": "bright_value_v2", "value": 1000}}},
			{"id": "bf02", "name": "Prise", "category": "cz", "online": false,
				"status": []map[string]any{{"code": "switch_1", "value": true}, {"code": "switch_2", "value": false}}},
		},
		specs: map[string]any{
			"bf01": map[string]any{"category": "dj", "functions": light, "status": light},
			"bf02": map[string]any{"category": "cz", "functions": plug, "status": plug},
		},
	}
	api := httptest.NewServer(cl)
	defer api.Close()

	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	topics := protocol.NewTopics("ion")
	srv, err := broker.Start(broker.Config{TCPAddr: addr, Root: topics.Root})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	c := core.New(srv, topics, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	stPath := filepath.Join(t.TempDir(), "state.json")
	st := loadState(stPath, log)
	a := newApp(tuya.NewClient(api.URL, "id", "0123456789abcdef0123456789abcdef"), st, log)
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "tuya", Kind: "tuya", Logger: log,
		OnAction: a.action, OnRemove: a.remove, OnRename: a.rename})
	if err != nil {
		t.Fatal(err)
	}
	a.node = n
	if err := a.sync(ctx); err != nil {
		t.Fatal(err)
	}
	if err := n.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()

	reg := c.Registry
	waitFor(t, "devices", func() bool {
		_, ok1 := reg.Device("tuya.bf01")
		_, ok2 := reg.Device("tuya.bf02-2")
		v, _ := reg.Attr("tuya.bf01", "level.value")
		return ok1 && ok2 && v == int64(100)
	})
	if d, _ := reg.Device("tuya.bf02-1"); d.Name != "Prise 1" || d.Vendor != "Tuya" {
		t.Errorf("gang device = %+v", d)
	}

	if err := c.Send(ctx, "tuya.bf01", "color.set", map[string]any{"value": map[string]any{"h": 30, "s": 100}}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	cl.mu.Lock()
	got := cl.commands[len(cl.commands)-1]
	cl.mu.Unlock()
	if got != `{"commands":[{"code":"work_mode","value":"colour"},{"code":"colour_data_v2","value":"{\"h\":30,\"s\":1000,\"v\":1000}"}]}` {
		t.Errorf("commands = %s", got)
	}
	waitFor(t, "optimistic colour", func() bool {
		v, _ := reg.Attr("tuya.bf01", "color.value")
		m, _ := v.(map[string]any)
		return m != nil && (m["h"] == 30.0 || m["h"] == int64(30))
	})

	var ae *core.ActionError
	if err := c.Send(ctx, "tuya.bf02-1", "onoff.off", nil, 2*time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeUnreachable {
		t.Errorf("offline plug: want unreachable, got %v", err)
	}

	// real-time event: the plug comes back and gang 2 is switched on by hand
	a.event(tuya.Event{DevID: "bf02", BizCode: "online"})
	a.event(tuya.Event{DevID: "bf02", Status: []tuya.StatusDP{{Code: "switch_2", Value: true}}})
	waitFor(t, "event applied", func() bool {
		v, _ := reg.Attr("tuya.bf02-2", "onoff.on")
		o, _ := reg.Attr("tuya.bf02", "x-tuya.cloud.online")
		return v == true && o == true
	})

	// the MAC from the factory information is in the meta of the first part only
	if d, _ := reg.Device("tuya.bf02"); d.MAC != "a4:cf:12:f8:42:10" {
		t.Errorf("bf02 MAC = %q", d.MAC)
	}
	if d, _ := reg.Device("tuya.bf02-1"); d.MAC != "" {
		t.Errorf("bf02-1 MAC = %q, want none", d.MAC)
	}

	// renames are kept across syncs, removals are remembered
	if err := c.Rename("tuya.bf01", "Lampe du salon", ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "rename", func() bool { d, _ := reg.Device("tuya.bf01"); return d.Name == "Lampe du salon" })
	if err := a.sync(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if d, _ := reg.Device("tuya.bf01"); d.Name != "Lampe du salon" {
		t.Errorf("rename lost after sync: %q", d.Name)
	}
	if err := c.Remove("tuya.bf02-2"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "removal", func() bool { _, ok := reg.Device("tuya.bf02-2"); return !ok })

	st2 := loadState(stPath, log)
	if st2.Names["bf01"] != "Lampe du salon" || !st2.Removed["bf02-2"] || st2.Specs["bf01"] == nil {
		t.Errorf("state file = %+v", st2)
	}
	// a restart must not fetch the specifications again
	cl.mu.Lock()
	before := cl.calls
	cl.mu.Unlock()
	a2 := newApp(tuya.NewClient(api.URL, "id", "0123456789abcdef0123456789abcdef"), st2, log)
	a2.node = nopSink{}
	if err := a2.sync(ctx); err != nil {
		t.Fatal(err)
	}
	cl.mu.Lock()
	if d := cl.calls - before; d != 2 { // token + device list
		t.Errorf("restart made %d calls, want 2", d)
	}
	cl.mu.Unlock()
}

type nopSink struct{}

func (nopSink) AddDevice(connector.Device)            {}
func (nopSink) RemoveDevice(string)                   {}
func (nopSink) SetAttrs(string, map[string]any)       {}
func (nopSink) Signal(string, string, map[string]any) {}
