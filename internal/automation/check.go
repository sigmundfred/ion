package automation

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/sigmundfred/ion/internal/registry"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// Lookup gives the real devices and nodes (implemented by registry.Registry).
type Lookup interface {
	Device(id string) (registry.Device, bool)
	Node(id string) (registry.Node, bool)
}

// Warning is a reference of a graph that does not match the devices known now.
// It never prevents saving: a device may simply not have shown up yet.
type Warning struct {
	Node  string `json:"node"`
	Param string `json:"param,omitempty"`
	Code  string `json:"code"` // unknown_device, device_offline, unknown_attr, unknown_cmd, unknown_signal, bad_value, missing_arg, unknown_node
	Msg   string `json:"msg"`
}

// Check compares the devices, attributes, commands, arguments and signals used
// by a graph with the ones the core really exposes.
func Check(g *Graph, look Lookup) []Warning {
	out := []Warning{}
	linked := map[string]bool{}
	for _, l := range g.Links {
		linked[l.To] = true
	}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		warn := func(param, code, format string, a ...any) {
			out = append(out, Warning{Node: n.ID, Param: param, Code: code, Msg: fmt.Sprintf(format, a...)})
		}
		if n.Type == "trigger.node" {
			if id := str(n, "node"); id != "" {
				if _, ok := look.Node(id); !ok {
					warn("node", "unknown_node", "connecteur %s inconnu du core", id)
				}
			}
			continue
		}
		t, ok := Types[n.Type]
		if !ok || !hasParam(t, "dev") || str(n, "dev") == "" {
			continue // incomplete blocks are reported by Compile
		}
		d, ok := look.Device(str(n, "dev"))
		if !ok {
			warn("dev", "unknown_device", "objet %s inconnu du core", str(n, "dev"))
			continue
		}
		if node, ok := look.Node(d.Node); ok && !node.Online {
			warn("dev", "device_offline", "connecteur %s hors ligne", d.Node)
		}
		if a := str(n, "attr"); a != "" {
			decl, ok := attrDecl(d, a)
			if _, seen := d.State[a]; !ok && !seen {
				warn("attr", "unknown_attr", "%s n'a pas d'attribut %s", deviceName(d), a)
			} else if to, set := n.Params["to"]; ok && set && n.Type == "trigger.attr" {
				if err := protocol.CheckValue(decl, to); err != nil {
					warn("to", "bad_value", "valeur attendue de %s : %v", a, err)
				}
			}
		}
		if s := str(n, "sig"); s != "" {
			decl, ok := signalDecl(d, s)
			if !ok {
				warn("sig", "unknown_signal", "%s n'émet pas le signal %s", deviceName(d), s)
			} else if m, isMap := n.Params["match"].(map[string]any); isMap {
				for _, k := range slices.Sorted(maps.Keys(m)) {
					t, ok := decl.Data[k]
					if !ok {
						warn("match", "bad_value", "le signal %s n'a pas de champ %s", s, k)
					} else if err := protocol.CheckValue(t, m[k]); err != nil {
						warn("match", "bad_value", "champ %s de %s : %v", k, s, err)
					}
				}
			}
		}
		if c := str(n, "cmd"); c != "" {
			decl, ok := cmdDecl(d, c)
			if !ok {
				warn("cmd", "unknown_cmd", "%s n'a pas de commande %s", deviceName(d), c)
				continue
			}
			args, _ := n.Params["args"].(map[string]any)
			for _, r := range decl.Required {
				if _, set := args[r]; !set && !linked[n.ID+".arg."+r] {
					warn("args", "missing_arg", "argument %s de %s manquant", r, c)
				}
			}
			for _, k := range slices.Sorted(maps.Keys(args)) {
				if linked[n.ID+".arg."+k] {
					continue
				}
				t, ok := decl.Args[k]
				if !ok {
					warn("args", "bad_value", "%s n'a pas d'argument %s", c, k)
				} else if err := protocol.CheckValue(t, args[k]); err != nil {
					warn("args", "bad_value", "argument %s de %s : %v", k, c, err)
				}
			}
		}
	}
	return out
}

func hasParam(t *NodeType, name string) bool {
	return slices.ContainsFunc(t.Params, func(p Param) bool { return p.Name == name })
}

func deviceName(d registry.Device) string {
	if n := strings.TrimSpace(d.Name); n != "" {
		return n
	}
	return d.ID
}

func attrDecl(d registry.Device, path string) (protocol.TypeDecl, bool) {
	c, name, ok := protocol.SplitPath(path)
	if !ok {
		return protocol.TypeDecl{}, false
	}
	t, ok := d.Caps[c].Attrs[name]
	return t, ok
}

func cmdDecl(d registry.Device, path string) (protocol.CmdDecl, bool) {
	c, name, ok := protocol.SplitPath(path)
	if !ok {
		return protocol.CmdDecl{}, false
	}
	t, ok := d.Caps[c].Cmds[name]
	return t, ok
}

func signalDecl(d registry.Device, path string) (protocol.SignalDecl, bool) {
	c, name, ok := protocol.SplitPath(path)
	if !ok {
		return protocol.SignalDecl{}, false
	}
	t, ok := d.Caps[c].Signals[name]
	return t, ok
}
