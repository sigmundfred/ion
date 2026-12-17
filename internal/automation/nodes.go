package automation

import (
	"context"
	"fmt"
	"maps"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/sigmundfred/ion/internal/registry"
)

// Port describes a node input or output.
type Port struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Param describes a node parameter (set in the editor, not linked).
type Param struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"` // string, number, bool, any, device, attr, cmd, signal, time, days, args, match
	Required bool     `json:"required,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// NodeType is the definition of a block, exported to the editor by the API.
type NodeType struct {
	Type     string  `json:"type"`
	Category string  `json:"category"` // trigger, data, logic, math, flow, action: one colour each
	Label    string  `json:"label"`
	Params   []Param `json:"params,omitempty"`
	Inputs   []Port  `json:"inputs,omitempty"`
	Outputs  []Port  `json:"outputs,omitempty"`
	// DynamicInputs lets a node accept extra inputs named "<prefix><name>" of type any.
	DynamicInputs string `json:"dynamic_inputs,omitempty"`
	// DynamicOutputs is the same for outputs, e.g. one per field of a signal.
	DynamicOutputs string `json:"dynamic_outputs,omitempty"`

	trigger triggerFn
	eval    evalFn
	exec    execFn
}

// inputs resolves a data input of the current node.
type inputs func(port string) (any, bool, error)

// triggerFn says whether an event fires a trigger node and with which outputs.
type triggerFn func(n *Node, ev registry.Event) (map[string]any, bool)

// evalFn computes the data outputs of a pure node.
type evalFn func(r *run, n *Node, in inputs) (map[string]any, error)

// execFn runs a flow node and returns the exec output to follow ("" = stop)
// plus any data outputs it produced.
type execFn func(ctx context.Context, r *run, n *Node, in inputs) (next string, out map[string]any, err error)

// Types lists every node type, keyed by name.
var Types = map[string]*NodeType{}

func reg(t *NodeType) { Types[t.Type] = t }

// sameDev reports whether an event concerns a device: the object, or the
// technical device merged into it that the automation was written for.
func sameDev(ev registry.Event, dev string) bool {
	return ev.Dev == dev || ev.From != "" && ev.From == dev
}

func exec(name string) Port { return Port{Name: name, Type: PExec} }

func init() {
	// ---- triggers
	reg(&NodeType{
		Type: "trigger.attr", Category: "trigger", Label: "Quand un attribut change",
		Params:  []Param{{Name: "dev", Type: "device", Required: true}, {Name: "attr", Type: "attr", Required: true}, {Name: "to", Type: "any"}},
		Outputs: []Port{exec("out"), {Name: "value", Type: PAny}, {Name: "prev", Type: PAny}},
		trigger: func(n *Node, ev registry.Event) (map[string]any, bool) {
			if ev.Type != registry.EvAttrChanged || !sameDev(ev, str(n, "dev")) || ev.Attr != str(n, "attr") {
				return nil, false
			}
			if to, ok := n.Params["to"]; ok && !equal(to, ev.Value) {
				return nil, false
			}
			return map[string]any{"value": ev.Value, "prev": ev.Prev}, true
		},
	})
	reg(&NodeType{
		Type: "trigger.signal", Category: "trigger", Label: "Quand un signal arrive",
		Params:         []Param{{Name: "dev", Type: "device", Required: true}, {Name: "sig", Type: "signal", Required: true}, {Name: "match", Type: "match"}},
		Outputs:        []Port{exec("out"), {Name: "data", Type: PAny}},
		DynamicOutputs: "data.",
		trigger: func(n *Node, ev registry.Event) (map[string]any, bool) {
			if ev.Type != registry.EvSignal || !sameDev(ev, str(n, "dev")) || ev.Sig != str(n, "sig") {
				return nil, false
			}
			if m, ok := n.Params["match"].(map[string]any); ok {
				for k, v := range m {
					if !equal(v, ev.Data[k]) {
						return nil, false
					}
				}
			}
			out := map[string]any{"data": ev.Data}
			for k, v := range ev.Data {
				out["data."+k] = v
			}
			return out, true
		},
	})
	reg(&NodeType{
		Type: "trigger.node", Category: "trigger", Label: "Quand un nœud se connecte ou se déconnecte",
		Params:  []Param{{Name: "node", Type: "string", Required: true}, {Name: "online", Type: "bool"}},
		Outputs: []Port{exec("out"), {Name: "online", Type: PBool}},
		trigger: func(n *Node, ev registry.Event) (map[string]any, bool) {
			if (ev.Type != registry.EvNodeOnline && ev.Type != registry.EvNodeOffline) || ev.Node != str(n, "node") {
				return nil, false
			}
			online := ev.Type == registry.EvNodeOnline
			if want, ok := n.Params["online"].(bool); ok && want != online {
				return nil, false
			}
			return map[string]any{"online": online}, true
		},
	})
	// trigger.time and trigger.interval are fired by the engine's clock, not by events.
	reg(&NodeType{
		Type: "trigger.time", Category: "trigger", Label: "À une heure donnée",
		Params:  []Param{{Name: "at", Type: "time", Required: true}, {Name: "days", Type: "days"}},
		Outputs: []Port{exec("out")},
	})
	reg(&NodeType{
		Type: "trigger.interval", Category: "trigger", Label: "Toutes les N millisecondes",
		Params:  []Param{{Name: "every", Type: "number", Required: true}},
		Outputs: []Port{exec("out")},
	})

	// ---- data
	reg(&NodeType{
		Type: "data.attr", Category: "data", Label: "Valeur d'un attribut",
		Params:  []Param{{Name: "dev", Type: "device", Required: true}, {Name: "attr", Type: "attr", Required: true}},
		Outputs: []Port{{Name: "value", Type: PAny}, {Name: "known", Type: PBool}},
		eval: func(r *run, n *Node, _ inputs) (map[string]any, error) {
			v, ok := r.e.state.Attr(str(n, "dev"), str(n, "attr"))
			return map[string]any{"value": v, "known": ok}, nil
		},
	})
	reg(&NodeType{
		Type: "data.const", Category: "data", Label: "Constante",
		Params:  []Param{{Name: "value", Type: "any", Required: true}},
		Outputs: []Port{{Name: "value", Type: PAny}},
		eval: func(_ *run, n *Node, _ inputs) (map[string]any, error) {
			return map[string]any{"value": n.Params["value"]}, nil
		},
	})
	reg(&NodeType{
		Type: "data.get", Category: "data", Label: "Champ d'un objet",
		Params:  []Param{{Name: "key", Type: "string", Required: true}},
		Inputs:  []Port{{Name: "obj", Type: PAny}},
		Outputs: []Port{{Name: "value", Type: PAny}},
		eval: func(_ *run, n *Node, in inputs) (map[string]any, error) {
			o, _, err := in("obj")
			if err != nil {
				return nil, err
			}
			m, _ := o.(map[string]any)
			return map[string]any{"value": m[str(n, "key")]}, nil
		},
	})
	reg(&NodeType{
		Type: "data.now", Category: "data", Label: "Date et heure",
		Outputs: []Port{{Name: "hour", Type: PNumber}, {Name: "minute", Type: PNumber}, {Name: "weekday", Type: PNumber}},
		eval: func(r *run, _ *Node, _ inputs) (map[string]any, error) {
			t := r.e.now()
			return map[string]any{"hour": float64(t.Hour()), "minute": float64(t.Minute()), "weekday": float64(isoWeekday(t))}, nil
		},
	})

	// ---- logic
	reg(&NodeType{
		Type: "logic.compare", Category: "logic", Label: "Comparer",
		Params:  []Param{{Name: "op", Type: "string", Required: true, Options: []string{"==", "!=", "<", "<=", ">", ">="}}},
		Inputs:  []Port{{Name: "a", Type: PAny}, {Name: "b", Type: PAny}},
		Outputs: []Port{{Name: "result", Type: PBool}},
		eval: func(_ *run, n *Node, in inputs) (map[string]any, error) {
			a, _, err := in("a")
			if err != nil {
				return nil, err
			}
			b, _, err := in("b")
			if err != nil {
				return nil, err
			}
			res, err := compare(str(n, "op"), a, b)
			return map[string]any{"result": res}, err
		},
	})
	for _, op := range []string{"and", "or"} {
		op := op
		reg(&NodeType{
			Type: "logic." + op, Category: "logic", Label: map[string]string{"and": "Et", "or": "Ou"}[op],
			Inputs:  []Port{{Name: "a", Type: PBool}, {Name: "b", Type: PBool}},
			Outputs: []Port{{Name: "result", Type: PBool}},
			eval: func(_ *run, _ *Node, in inputs) (map[string]any, error) {
				a, err := inBool(in, "a")
				if err != nil {
					return nil, err
				}
				b, err := inBool(in, "b")
				if err != nil {
					return nil, err
				}
				if op == "and" {
					return map[string]any{"result": a && b}, nil
				}
				return map[string]any{"result": a || b}, nil
			},
		})
	}
	reg(&NodeType{
		Type: "logic.not", Category: "logic", Label: "Non",
		Inputs:  []Port{{Name: "a", Type: PBool}},
		Outputs: []Port{{Name: "result", Type: PBool}},
		eval: func(_ *run, _ *Node, in inputs) (map[string]any, error) {
			a, err := inBool(in, "a")
			return map[string]any{"result": !a}, err
		},
	})
	reg(&NodeType{
		Type: "logic.time_between", Category: "logic", Label: "Entre deux heures",
		Params:  []Param{{Name: "from", Type: "time", Required: true}, {Name: "to", Type: "time", Required: true}},
		Outputs: []Port{{Name: "result", Type: PBool}},
		eval: func(r *run, n *Node, _ inputs) (map[string]any, error) {
			from, err := parseHM(str(n, "from"))
			if err != nil {
				return nil, err
			}
			to, err := parseHM(str(n, "to"))
			if err != nil {
				return nil, err
			}
			t := r.e.now()
			cur := t.Hour()*60 + t.Minute()
			in := cur >= from && cur < to
			if from > to { // crosses midnight
				in = cur >= from || cur < to
			}
			return map[string]any{"result": in}, nil
		},
	})

	// ---- math
	reg(&NodeType{
		Type: "math.op", Category: "math", Label: "Calcul",
		Params:  []Param{{Name: "op", Type: "string", Required: true, Options: []string{"+", "-", "*", "/", "min", "max"}}},
		Inputs:  []Port{{Name: "a", Type: PNumber}, {Name: "b", Type: PNumber}},
		Outputs: []Port{{Name: "result", Type: PNumber}},
		eval: func(_ *run, n *Node, in inputs) (map[string]any, error) {
			a, err := inNumber(in, "a")
			if err != nil {
				return nil, err
			}
			b, err := inNumber(in, "b")
			if err != nil {
				return nil, err
			}
			var r float64
			switch str(n, "op") {
			case "+":
				r = a + b
			case "-":
				r = a - b
			case "*":
				r = a * b
			case "/":
				if b == 0 {
					return nil, fmt.Errorf("division by zero")
				}
				r = a / b
			case "min":
				r = math.Min(a, b)
			case "max":
				r = math.Max(a, b)
			default:
				return nil, fmt.Errorf("unknown op %q", str(n, "op"))
			}
			return map[string]any{"result": r}, nil
		},
	})

	// ---- flow
	reg(&NodeType{
		Type: "flow.if", Category: "flow", Label: "Si",
		Inputs:  []Port{exec("in"), {Name: "cond", Type: PBool}},
		Outputs: []Port{exec("then"), exec("else")},
		exec: func(_ context.Context, _ *run, _ *Node, in inputs) (string, map[string]any, error) {
			c, err := inBool(in, "cond")
			if err != nil {
				return "", nil, err
			}
			if c {
				return "then", nil, nil
			}
			return "else", nil, nil
		},
	})
	reg(&NodeType{
		Type: "flow.delay", Category: "flow", Label: "Attendre",
		Params:  []Param{{Name: "ms", Type: "number"}},
		Inputs:  []Port{exec("in"), {Name: "ms", Type: PNumber}},
		Outputs: []Port{exec("out")},
		exec: func(ctx context.Context, _ *run, _ *Node, in inputs) (string, map[string]any, error) {
			ms, err := inNumber(in, "ms")
			if err != nil {
				return "", nil, err
			}
			t := time.NewTimer(time.Duration(ms) * time.Millisecond)
			defer t.Stop()
			select {
			case <-t.C:
				return "out", nil, nil
			case <-ctx.Done():
				return "", nil, ctx.Err()
			}
		},
	})

	// ---- actions
	reg(&NodeType{
		Type: "action.call", Category: "action", Label: "Commander un appareil",
		Params: []Param{{Name: "dev", Type: "device", Required: true}, {Name: "cmd", Type: "cmd", Required: true},
			{Name: "args", Type: "args"}, {Name: "ttl", Type: "number"}},
		Inputs:        []Port{exec("in")},
		DynamicInputs: "arg.",
		Outputs:       []Port{exec("out"), exec("error"), {Name: "err", Type: PString}},
		exec: func(ctx context.Context, r *run, n *Node, in inputs) (string, map[string]any, error) {
			args := map[string]any{}
			if a, ok := n.Params["args"].(map[string]any); ok {
				maps.Copy(args, a)
			}
			for _, port := range r.c.dynInputs[n.ID] {
				v, _, err := in(port)
				if err != nil {
					return "", nil, err
				}
				args[strings.TrimPrefix(port, "arg.")] = v
			}
			ttl := time.Duration(num(n, "ttl")) * time.Millisecond
			if err := r.e.actions.Send(ctx, str(n, "dev"), str(n, "cmd"), args, ttl); err != nil {
				if ctx.Err() != nil {
					return "", nil, ctx.Err()
				}
				r.e.log.Warn("action failed", "automation", r.c.g.ID, "node", n.ID, "err", err)
				return "error", map[string]any{"err": err.Error()}, nil
			}
			return "out", map[string]any{"err": ""}, nil
		},
	})
	reg(&NodeType{
		Type: "action.log", Category: "action", Label: "Journal",
		Params:  []Param{{Name: "msg", Type: "string"}},
		Inputs:  []Port{exec("in"), {Name: "value", Type: PAny}},
		Outputs: []Port{exec("out")},
		exec: func(_ context.Context, r *run, n *Node, in inputs) (string, map[string]any, error) {
			v, _, err := in("value")
			if err != nil {
				return "", nil, err
			}
			r.e.log.Info("automation log", "automation", r.c.g.ID, "msg", str(n, "msg"), "value", v)
			return "out", nil, nil
		},
	})
}

// ---- helpers

func str(n *Node, k string) string {
	s, _ := n.Params[k].(string)
	return s
}

func num(n *Node, k string) float64 {
	f, _ := toNumber(n.Params[k])
	return f
}

func toNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int64:
		return float64(x), true
	case int:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

func inBool(in inputs, port string) (bool, error) {
	v, _, err := in(port)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok && v != nil {
		return false, fmt.Errorf("input %s: expected bool, got %T", port, v)
	}
	return b, nil
}

func inNumber(in inputs, port string) (float64, error) {
	v, _, err := in(port)
	if err != nil {
		return 0, err
	}
	f, ok := toNumber(v)
	if !ok {
		return 0, fmt.Errorf("input %s: expected number, got %T", port, v)
	}
	return f, nil
}

func equal(a, b any) bool {
	fa, oka := toNumber(a)
	fb, okb := toNumber(b)
	if oka && okb {
		_, sa := a.(string)
		_, sb := b.(string)
		if !sa && !sb {
			return fa == fb
		}
	}
	return reflect.DeepEqual(a, b)
}

func compare(op string, a, b any) (bool, error) {
	switch op {
	case "==":
		return equal(a, b), nil
	case "!=":
		return !equal(a, b), nil
	}
	fa, oka := toNumber(a)
	fb, okb := toNumber(b)
	if !oka || !okb {
		return false, fmt.Errorf("compare %s needs numbers, got %T and %T", op, a, b)
	}
	switch op {
	case "<":
		return fa < fb, nil
	case "<=":
		return fa <= fb, nil
	case ">":
		return fa > fb, nil
	case ">=":
		return fa >= fb, nil
	}
	return false, fmt.Errorf("unknown op %q", op)
}

func parseHM(s string) (int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("bad time %q, want HH:MM", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

func isoWeekday(t time.Time) int {
	if t.Weekday() == time.Sunday {
		return 7
	}
	return int(t.Weekday())
}
