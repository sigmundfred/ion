package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sigmundfred/ion/internal/registry"
)

// Actions sends device commands (implemented by core.Core).
type Actions interface {
	Send(ctx context.Context, dev, cmd string, args map[string]any, ttl time.Duration) error
}

// State reads current attribute values (implemented by registry.Registry).
type State interface {
	Attr(dev, attr string) (any, bool)
}

// MaxSteps bounds the number of nodes a single run may execute.
const MaxSteps = 1000

// MaxParallel bounds concurrent runs of one automation in "parallel" mode.
const MaxParallel = 10

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type compiled struct {
	g         *Graph
	nodes     map[string]*Node
	types     map[string]*NodeType
	execNext  map[string][]string // "node.port" -> target node ids
	dataIn    map[string]string   // "node.port" -> "src.port"
	dynInputs map[string][]string // node -> dynamic input ports
	triggers  []*Node
}

// Compile validates a graph: node types, params, port names, port types, cycles.
func Compile(g *Graph) (*compiled, error) {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if !validID.MatchString(g.ID) {
		bad("id %q: use lower-case letters, digits, - and _", g.ID)
	}
	switch g.Mode {
	case "", "single", "restart", "parallel":
	default:
		bad("mode %q: want single, restart or parallel", g.Mode)
	}
	c := &compiled{g: g, nodes: map[string]*Node{}, types: map[string]*NodeType{},
		execNext: map[string][]string{}, dataIn: map[string]string{}, dynInputs: map[string][]string{}}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.ID == "" || strings.Contains(n.ID, ".") {
			bad("node #%d: id %q must be non-empty and contain no dot", i, n.ID)
			continue
		}
		if _, dup := c.nodes[n.ID]; dup {
			bad("node %s: duplicate id", n.ID)
			continue
		}
		t, ok := Types[n.Type]
		if !ok {
			bad("node %s: unknown type %q", n.ID, n.Type)
			continue
		}
		for _, p := range t.Params {
			if p.Required && n.Params[p.Name] == nil {
				bad("node %s (%s): missing param %q", n.ID, n.Type, p.Name)
			}
		}
		switch n.Type {
		case "trigger.time":
			if _, err := parseHM(str(n, "at")); err != nil {
				bad("node %s: %v", n.ID, err)
			}
		case "trigger.interval":
			if num(n, "every") < 1000 {
				bad("node %s: every must be at least 1000 ms", n.ID)
			}
		}
		c.nodes[n.ID], c.types[n.ID] = n, t
		if strings.HasPrefix(t.Category, "trigger") {
			c.triggers = append(c.triggers, n)
		}
	}
	if len(c.triggers) == 0 {
		bad("graph has no trigger")
	}

	adj := map[string][]string{}
	for _, l := range g.Links {
		fn, fp, err1 := splitEnd(l.From)
		tn, tp, err2 := splitEnd(l.To)
		if err := errors.Join(err1, err2); err != nil {
			bad("link %s -> %s: %v", l.From, l.To, err)
			continue
		}
		ft, ok1 := c.types[fn]
		tt, ok2 := c.types[tn]
		if !ok1 || !ok2 {
			bad("link %s -> %s: unknown node", l.From, l.To)
			continue
		}
		out, ok := findPort(ft.Outputs, fp)
		if !ok && ft.DynamicOutputs != "" && strings.HasPrefix(fp, ft.DynamicOutputs) && len(fp) > len(ft.DynamicOutputs) {
			out, ok = Port{Name: fp, Type: PAny}, true
		}
		if !ok {
			bad("link %s -> %s: %s has no output %q", l.From, l.To, ft.Type, fp)
			continue
		}
		in, ok := findPort(tt.Inputs, tp)
		if !ok && tt.DynamicInputs != "" && strings.HasPrefix(tp, tt.DynamicInputs) && len(tp) > len(tt.DynamicInputs) {
			in, ok = Port{Name: tp, Type: PAny}, true
			c.dynInputs[tn] = append(c.dynInputs[tn], tp)
		}
		if !ok {
			bad("link %s -> %s: %s has no input %q", l.From, l.To, tt.Type, tp)
			continue
		}
		if !Compatible(out.Type, in.Type) {
			bad("link %s -> %s: type %s cannot feed %s", l.From, l.To, out.Type, in.Type)
			continue
		}
		if out.Type == PExec {
			c.execNext[l.From] = append(c.execNext[l.From], tn)
		} else {
			if prev, dup := c.dataIn[l.To]; dup {
				bad("input %s already fed by %s", l.To, prev)
				continue
			}
			c.dataIn[l.To] = l.From
		}
		adj[fn] = append(adj[fn], tn)
	}
	if cyc := findCycle(adj); cyc != "" {
		bad("cycle through node %s", cyc)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return c, nil
}

func findPort(ps []Port, name string) (Port, bool) {
	for _, p := range ps {
		if p.Name == name {
			return p, true
		}
	}
	return Port{}, false
}

func findCycle(adj map[string][]string) string {
	const (
		white = iota
		grey
		black
	)
	color := map[string]int{}
	var visit func(string) string
	visit = func(n string) string {
		color[n] = grey
		for _, m := range adj[n] {
			switch color[m] {
			case grey:
				return m
			case white:
				if c := visit(m); c != "" {
					return c
				}
			}
		}
		color[n] = black
		return ""
	}
	keys := make([]string, 0, len(adj))
	for k := range adj {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if color[k] == white {
			if c := visit(k); c != "" {
				return c
			}
		}
	}
	return ""
}

// Engine runs automations.
type Engine struct {
	log     *slog.Logger
	actions Actions
	state   State
	dir     string
	now     func() time.Time

	mu      sync.Mutex
	graphs  map[string]*compiled
	running map[string]*runSet
	wg      sync.WaitGroup
}

type runSet struct {
	n       int
	cancels map[int]context.CancelFunc
	next    int
}

// NewEngine creates an engine. dir is where automations are loaded from and saved to.
func NewEngine(actions Actions, state State, dir string, log *slog.Logger) *Engine {
	if log == nil {
		log = slog.Default()
	}
	return &Engine{log: log.With("component", "automation"), actions: actions, state: state, dir: dir,
		now: time.Now, graphs: map[string]*compiled{}, running: map[string]*runSet{}}
}

// LoadDir loads every *.json file of the engine's directory. Invalid files are
// reported and skipped.
func (e *Engine) LoadDir() error {
	if e.dir == "" {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(e.dir, "*.json"))
	if err != nil {
		return err
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var g Graph
		if err := json.Unmarshal(b, &g); err != nil {
			e.log.Error("automation file unreadable", "file", f, "err", err)
			continue
		}
		if err := e.set(&g); err != nil {
			e.log.Error("automation invalid", "file", f, "err", err)
			continue
		}
		e.log.Info("automation loaded", "id", g.ID, "name", g.Name)
	}
	return nil
}

func (e *Engine) set(g *Graph) error {
	c, err := Compile(g)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.graphs[g.ID] = c
	e.mu.Unlock()
	return nil
}

// Put validates, installs and saves an automation.
func (e *Engine) Put(g *Graph) error {
	if err := e.set(g); err != nil {
		return err
	}
	if e.dir == "" {
		return nil
	}
	b, _ := json.MarshalIndent(g, "", "  ")
	tmp := filepath.Join(e.dir, "."+g.ID+".json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(e.dir, g.ID+".json"))
}

// Delete removes an automation and its file.
func (e *Engine) Delete(id string) error {
	e.mu.Lock()
	_, ok := e.graphs[id]
	delete(e.graphs, id)
	if rs, running := e.running[id]; running {
		for _, cancel := range rs.cancels {
			cancel()
		}
	}
	e.mu.Unlock()
	if !ok {
		return os.ErrNotExist
	}
	if e.dir != "" && validID.MatchString(id) {
		if err := os.Remove(filepath.Join(e.dir, id+".json")); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// List returns the installed automations, sorted by id.
func (e *Engine) List() []*Graph {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]*Graph, 0, len(e.graphs))
	for _, c := range e.graphs {
		out = append(out, c.g)
	}
	slices.SortFunc(out, func(a, b *Graph) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Get returns one automation.
func (e *Engine) Get(id string) (*Graph, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, ok := e.graphs[id]
	if !ok {
		return nil, false
	}
	return c.g, true
}

// Run consumes core events and the clock until ctx ends, then waits for runs to stop.
func (e *Engine) Run(ctx context.Context, events <-chan registry.Event) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	lastMinute := e.now().Truncate(time.Minute)
	lastInterval := map[string]time.Time{}
	for {
		select {
		case <-ctx.Done():
			e.wg.Wait()
			return
		case ev, ok := <-events:
			if !ok {
				e.wg.Wait()
				return
			}
			e.dispatch(ctx, func(n *Node, t *NodeType) (map[string]any, bool) {
				if t.trigger == nil {
					return nil, false
				}
				return t.trigger(n, ev)
			})
		case <-tick.C:
			now := e.now()
			minute := now.Truncate(time.Minute)
			newMinute := minute.After(lastMinute)
			lastMinute = minute
			e.dispatch(ctx, func(n *Node, _ *NodeType) (map[string]any, bool) {
				switch n.Type {
				case "trigger.time":
					return nil, newMinute && timeMatches(n, now)
				case "trigger.interval":
					key := fmt.Sprintf("%p", n)
					every := time.Duration(num(n, "every")) * time.Millisecond
					last, seen := lastInterval[key]
					if !seen {
						lastInterval[key] = now
						return nil, false
					}
					if now.Sub(last) >= every {
						lastInterval[key] = now
						return nil, true
					}
				}
				return nil, false
			})
		}
	}
}

func timeMatches(n *Node, now time.Time) bool {
	at, err := parseHM(str(n, "at"))
	if err != nil || now.Hour()*60+now.Minute() != at {
		return false
	}
	days, ok := n.Params["days"].([]any)
	if !ok || len(days) == 0 {
		return true
	}
	wd := float64(isoWeekday(now))
	for _, d := range days {
		if f, ok := toNumber(d); ok && f == wd {
			return true
		}
	}
	return false
}

func (e *Engine) dispatch(ctx context.Context, match func(*Node, *NodeType) (map[string]any, bool)) {
	e.mu.Lock()
	graphs := make([]*compiled, 0, len(e.graphs))
	for _, c := range e.graphs {
		if c.g.IsEnabled() {
			graphs = append(graphs, c)
		}
	}
	e.mu.Unlock()
	for _, c := range graphs {
		for _, n := range c.triggers {
			if out, ok := match(n, c.types[n.ID]); ok {
				e.start(ctx, c, n, out)
			}
		}
	}
}

func (e *Engine) start(parent context.Context, c *compiled, trig *Node, out map[string]any) {
	id := c.g.ID
	e.mu.Lock()
	rs := e.running[id]
	if rs == nil {
		rs = &runSet{cancels: map[int]context.CancelFunc{}}
		e.running[id] = rs
	}
	switch c.g.Mode {
	case "", "single":
		if rs.n > 0 {
			e.mu.Unlock()
			e.log.Debug("automation busy, trigger ignored", "automation", id)
			return
		}
	case "restart":
		for _, cancel := range rs.cancels {
			cancel()
		}
	case "parallel":
		if rs.n >= MaxParallel {
			e.mu.Unlock()
			e.log.Warn("automation at max parallel runs, trigger ignored", "automation", id)
			return
		}
	}
	ctx, cancel := context.WithCancel(parent)
	key := rs.next
	rs.next++
	rs.n++
	rs.cancels[key] = cancel
	e.mu.Unlock()

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer func() {
			cancel()
			e.mu.Lock()
			rs.n--
			delete(rs.cancels, key)
			e.mu.Unlock()
		}()
		r := &run{e: e, c: c, values: map[string]map[string]any{trig.ID: out}}
		e.log.Debug("automation started", "automation", id, "trigger", trig.ID)
		if err := r.follow(ctx, trig.ID+".out"); err != nil && !errors.Is(err, context.Canceled) {
			e.log.Error("automation failed", "automation", id, "err", err)
		}
	}()
}

type run struct {
	e      *Engine
	c      *compiled
	values map[string]map[string]any // outputs of triggers and executed flow nodes
	steps  int
}

func (r *run) follow(ctx context.Context, from string) error {
	for _, target := range r.c.execNext[from] {
		if err := ctx.Err(); err != nil {
			return err
		}
		r.steps++
		if r.steps > MaxSteps {
			return fmt.Errorf("more than %d steps", MaxSteps)
		}
		n, t := r.c.nodes[target], r.c.types[target]
		if t.exec == nil {
			return fmt.Errorf("node %s (%s) cannot be executed", n.ID, n.Type)
		}
		next, out, err := t.exec(ctx, r, n, r.inputsOf(n, 0))
		if err != nil {
			return fmt.Errorf("node %s: %w", n.ID, err)
		}
		if out != nil {
			r.values[n.ID] = out
		}
		if next != "" {
			if err := r.follow(ctx, n.ID+"."+next); err != nil {
				return err
			}
		}
	}
	return nil
}

// inputsOf returns the resolver of n's data inputs. depth guards runaway evaluation.
func (r *run) inputsOf(n *Node, depth int) inputs {
	return func(port string) (any, bool, error) {
		src, linked := r.c.dataIn[n.ID+"."+port]
		if !linked {
			v, ok := n.Params[port]
			return v, ok, nil
		}
		sn, sp, _ := splitEnd(src)
		if vals, ok := r.values[sn]; ok {
			v, ok := vals[sp]
			return v, ok, nil
		}
		t := r.c.types[sn]
		if t.eval == nil {
			return nil, false, nil // flow node not executed yet
		}
		if depth > 64 {
			return nil, false, fmt.Errorf("data chain too deep at %s", sn)
		}
		out, err := t.eval(r, r.c.nodes[sn], r.inputsOf(r.c.nodes[sn], depth+1))
		if err != nil {
			return nil, false, fmt.Errorf("node %s: %w", sn, err)
		}
		v, ok := out[sp]
		return v, ok, nil
	}
}

// Dir returns the directory automations are saved to.
func (e *Engine) Dir() string { return e.dir }
