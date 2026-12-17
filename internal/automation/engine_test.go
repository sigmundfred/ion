package automation

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/registry"
)

type fakeActions struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeActions) Send(_ context.Context, dev, cmd string, args map[string]any, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := json.Marshal(args)
	f.calls = append(f.calls, dev+" "+cmd+" "+string(b))
	return nil
}

func (f *fakeActions) get() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

type fakeState map[string]any

func (s fakeState) Attr(dev, attr string) (any, bool) { v, ok := s[dev+"/"+attr]; return v, ok }

const motionLight = `{
  "id": "lumiere-couloir",
  "nodes": [
    {"id": "t", "type": "trigger.attr", "params": {"dev": "sim.motion", "attr": "motion.detected", "to": true}},
    {"id": "lux", "type": "data.attr", "params": {"dev": "sim.motion", "attr": "illuminance.value"}},
    {"id": "dark", "type": "logic.compare", "params": {"op": "<", "b": 50}},
    {"id": "if", "type": "flow.if"},
    {"id": "on", "type": "action.call", "params": {"dev": "sim.lamp", "cmd": "level.set", "args": {"transition": 500}}},
    {"id": "lvl", "type": "data.const", "params": {"value": 40}},
    {"id": "wait", "type": "flow.delay", "params": {"ms": 50}},
    {"id": "off", "type": "action.call", "params": {"dev": "sim.lamp", "cmd": "onoff.off"}}
  ],
  "links": [
    {"from": "t.out", "to": "if.in"},
    {"from": "lux.value", "to": "dark.a"},
    {"from": "dark.result", "to": "if.cond"},
    {"from": "if.then", "to": "on.in"},
    {"from": "lvl.value", "to": "on.arg.value"},
    {"from": "on.out", "to": "wait.in"},
    {"from": "wait.out", "to": "off.in"}
  ]
}`

func load(t *testing.T, s string) *Graph {
	t.Helper()
	var g Graph
	if err := json.Unmarshal([]byte(s), &g); err != nil {
		t.Fatal(err)
	}
	return &g
}

func TestMotionLight(t *testing.T) {
	acts := &fakeActions{}
	st := fakeState{"sim.motion/illuminance.value": int64(12)}
	e := NewEngine(acts, st, "", nil)
	if err := e.Put(load(t, motionLight)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	evs := make(chan registry.Event, 4)
	done := make(chan struct{})
	go func() { e.Run(ctx, evs); close(done) }()

	evs <- registry.Event{Type: registry.EvAttrChanged, Dev: "sim.motion", Attr: "motion.detected", Value: false}
	evs <- registry.Event{Type: registry.EvAttrChanged, Dev: "sim.motion", Attr: "motion.detected", Value: true}
	deadline := time.Now().Add(2 * time.Second)
	for len(acts.get()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	got := acts.get()
	want := []string{`sim.lamp level.set {"transition":500,"value":40}`, `sim.lamp onoff.off {}`}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestBrightRoomDoesNothing(t *testing.T) {
	acts := &fakeActions{}
	e := NewEngine(acts, fakeState{"sim.motion/illuminance.value": 300.0}, "", nil)
	if err := e.Put(load(t, motionLight)); err != nil {
		t.Fatal(err)
	}
	c := e.graphs["lumiere-couloir"]
	r := &run{e: e, c: c, values: map[string]map[string]any{"t": {"value": true}}}
	if err := r.follow(context.Background(), "t.out"); err != nil {
		t.Fatal(err)
	}
	if len(acts.get()) != 0 {
		t.Fatalf("unexpected calls %v", acts.get())
	}
}

func TestCompileRejects(t *testing.T) {
	cases := map[string]string{
		"type mismatch": `{"id":"a","nodes":[{"id":"t","type":"trigger.interval","params":{"every":1000}},{"id":"i","type":"flow.if"}],
			"links":[{"from":"t.out","to":"i.cond"}]}`,
		"unknown port": `{"id":"a","nodes":[{"id":"t","type":"trigger.interval","params":{"every":1000}},{"id":"i","type":"flow.if"}],
			"links":[{"from":"t.nope","to":"i.in"}]}`,
		"missing param": `{"id":"a","nodes":[{"id":"t","type":"trigger.attr","params":{"dev":"x.y"}}],"links":[]}`,
		"no trigger":    `{"id":"a","nodes":[{"id":"c","type":"data.const","params":{"value":1}}],"links":[]}`,
		"cycle": `{"id":"a","nodes":[{"id":"t","type":"trigger.interval","params":{"every":1000}},
			{"id":"d1","type":"flow.delay","params":{"ms":1}},{"id":"d2","type":"flow.delay","params":{"ms":1}}],
			"links":[{"from":"t.out","to":"d1.in"},{"from":"d1.out","to":"d2.in"},{"from":"d2.out","to":"d1.in"}]}`,
		"bad id": `{"id":"A B","nodes":[{"id":"t","type":"trigger.interval","params":{"every":1000}}],"links":[]}`,
	}
	for name, s := range cases {
		if _, err := Compile(load(t, s)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTimeTrigger(t *testing.T) {
	n := &Node{Type: "trigger.time", Params: map[string]any{"at": "07:30", "days": []any{1.0, 2.0, 3.0, 4.0, 5.0}}}
	mon := time.Date(2026, 12, 14, 7, 30, 0, 0, time.Local) // Monday
	sun := time.Date(2026, 12, 13, 7, 30, 0, 0, time.Local)
	if !timeMatches(n, mon) || timeMatches(n, sun) || timeMatches(n, mon.Add(time.Minute)) {
		t.Fatal("time trigger mismatch")
	}
}
