package zwave

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sigmundfred/ion/pkg/connector"
)

// fakeServer imitates Z-Wave JS Server: version, initialize, start_listening,
// and records every other command (answered with success).
type fakeServer struct {
	t     *testing.T
	srv   *httptest.Server
	nodes []map[string]any

	mu   sync.Mutex
	ws   *websocket.Conn
	cmds []map[string]any
	// results overrides the result of a command.
	results map[string]any
}

func newFakeServer(t *testing.T, nodes []map[string]any) *fakeServer {
	f := &fakeServer{t: t, nodes: nodes, results: map[string]any{}}
	up := websocket.Upgrader{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.ws = ws
		f.mu.Unlock()
		f.send(map[string]any{"type": "version", "driverVersion": "15.0.0", "serverVersion": "3.0.0",
			"homeId": 0xcafe0001, "minSchemaVersion": 0, "maxSchemaVersion": 53})
		for {
			var m map[string]any
			if err := ws.ReadJSON(&m); err != nil {
				return
			}
			cmd, _ := m["command"].(string)
			var res any = map[string]any{}
			switch cmd {
			case "start_listening":
				f.mu.Lock()
				nodes := f.nodes
				f.mu.Unlock()
				res = map[string]any{"state": map[string]any{
					"driver":     map[string]any{},
					"controller": map[string]any{"homeId": 0xcafe0001},
					"nodes":      nodes,
				}}
			case "initialize":
			default:
				f.mu.Lock()
				f.cmds = append(f.cmds, m)
				if r, ok := f.results[cmd]; ok {
					res = r
				}
				f.mu.Unlock()
			}
			f.send(map[string]any{"type": "result", "messageId": m["messageId"], "success": true, "result": res})
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeServer) url() string { return "ws" + strings.TrimPrefix(f.srv.URL, "http") }

func (f *fakeServer) send(m map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ws != nil {
		f.ws.WriteJSON(m)
	}
}

func (f *fakeServer) event(ev map[string]any) { f.send(map[string]any{"type": "event", "event": ev}) }

// waitCmd waits for a command and returns it.
func (f *fakeServer) waitCmd(name string) map[string]any {
	f.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		for i, c := range f.cmds {
			if c["command"] == name {
				f.cmds = append(f.cmds[:i], f.cmds[i+1:]...)
				f.mu.Unlock()
				return c
			}
		}
		f.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	f.t.Fatalf("command %s not received", name)
	return nil
}

// fakeSink records what the bridge publishes.
type fakeSink struct {
	mu      sync.Mutex
	devices map[string]connector.Device
	state   map[string]map[string]any
	signals []string
	removed []string
	logs    []string
}

func newSink() *fakeSink {
	return &fakeSink{devices: map[string]connector.Device{}, state: map[string]map[string]any{}}
}

func (s *fakeSink) AddDevice(d connector.Device) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices[d.Local] = d
}

func (s *fakeSink) RemoveDevice(local string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.devices, local)
	delete(s.state, local)
	s.removed = append(s.removed, local)
}

func (s *fakeSink) SetAttrs(local string, set map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state[local]
	if st == nil {
		st = map[string]any{}
		s.state[local] = st
	}
	for k, v := range set {
		st[k] = v
	}
}

func (s *fakeSink) Signal(local, sig string, data map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(data)
	s.signals = append(s.signals, local+" "+sig+" "+string(b))
}

func (s *fakeSink) Log(level, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, level+" "+msg)
}

func (s *fakeSink) attr(local, path string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state[local][path]
}

func (s *fakeSink) device(local string) (connector.Device, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.devices[local]
	return d, ok
}

// eventually retries cond for up to 3 s.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout: %s", what)
}

// Value builders for the test network.

func val(cc, ep int, ccName, prop string, key any, meta map[string]any, v any) map[string]any {
	m := map[string]any{"commandClass": cc, "commandClassName": ccName, "endpoint": ep, "property": prop,
		"propertyName": prop, "metadata": meta, "value": v}
	if key != nil {
		m["propertyKey"] = key
	}
	return m
}

func ro(typ, unit string) map[string]any {
	return map[string]any{"type": typ, "readable": true, "writeable": false, "unit": unit}
}

func rw(typ string) map[string]any {
	return map[string]any{"type": typ, "readable": true, "writeable": true}
}

func node(id int, desc string, status int, values ...map[string]any) map[string]any {
	return map[string]any{"nodeId": id, "status": status, "ready": true, "isSecure": true,
		"label": "M" + desc, "firmwareVersion": "1.2",
		"deviceConfig": map[string]any{"manufacturer": "Fibargroup", "label": "FGS", "description": desc},
		"values":       values}
}

func testNetwork() []map[string]any {
	return []map[string]any{
		{"nodeId": 1, "isControllerNode": true, "status": 4, "ready": true, "values": []any{}},
		// double relay with a meter on channel 1
		node(2, "Double Switch", 4,
			val(37, 1, "Binary Switch", "currentValue", nil, ro("boolean", ""), false),
			val(37, 1, "Binary Switch", "targetValue", nil, rw("boolean"), false),
			val(37, 2, "Binary Switch", "currentValue", nil, ro("boolean", ""), true),
			val(37, 2, "Binary Switch", "targetValue", nil, rw("boolean"), true),
			val(50, 1, "Meter", "value", 65537, ro("number", "kWh"), 12.5),
		),
		// battery multisensor reporting in Fahrenheit
		node(3, "Multisensor", 1,
			val(49, 0, "Multilevel Sensor", "Air temperature", nil, ro("number", "°F"), 70.0),
			val(113, 0, "Notification", "Home Security", "Motion sensor status", ro("number", ""), 8),
			val(128, 0, "Battery", "level", nil, ro("number", "%"), 87),
			val(128, 0, "Battery", "isLow", nil, ro("boolean", ""), false),
			val(91, 0, "Central Scene", "scene", "001", ro("number", ""), nil),
		),
		// dimmer
		node(4, "Dimmer", 4,
			val(38, 0, "Multilevel Switch", "currentValue", nil, ro("number", ""), 99),
			val(38, 0, "Multilevel Switch", "targetValue", nil, rw("number"), 99),
		),
		// thermostat
		node(5, "Thermostat", 4,
			val(64, 0, "Thermostat Mode", "mode", nil, rw("number"), 1),
			val(67, 0, "Thermostat Setpoint", "setpoint", 1, map[string]any{"type": "number", "writeable": true, "unit": "°C"}, 19.5),
		),
	}
}
