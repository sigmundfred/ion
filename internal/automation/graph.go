// Package automation runs automations described as typed node graphs (JSON),
// the format the visual editor will produce.
//
// A graph has two kinds of links:
//   - exec links (type "exec") say what runs next, starting from a trigger;
//   - data links carry values into a node's inputs, evaluated on demand.
//
// Every port has a type, and the loader refuses links between incompatible
// types: these are the editor's "détrompeurs".
package automation

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Graph is an automation as stored on disk and produced by the editor.
type Graph struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"` // default true
	// Mode says what to do when a trigger fires while a run is in progress:
	// "single" (default, ignore), "restart" (cancel the run), "parallel".
	Mode  string `json:"mode,omitempty"`
	Nodes []Node `json:"nodes"`
	Links []Link `json:"links"`
}

// Node is one block of the graph.
type Node struct {
	ID     string         `json:"id"`
	Type   string         `json:"type"`
	Params map[string]any `json:"params,omitempty"`
	// UI holds editor-only data (position, colour, collapsed...), ignored by the engine.
	UI json.RawMessage `json:"ui,omitempty"`
}

// Link connects an output port to an input port, written "node.port".
type Link struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// IsEnabled reports whether the graph should run.
func (g *Graph) IsEnabled() bool { return g.Enabled == nil || *g.Enabled }

// Port types.
const (
	PExec   = "exec"
	PAny    = "any"
	PBool   = "bool"
	PNumber = "number"
	PString = "string"
)

// Compatible reports whether an output of type from may feed an input of type to.
func Compatible(from, to string) bool {
	if from == PExec || to == PExec {
		return from == to
	}
	return from == to || from == PAny || to == PAny
}

func splitEnd(s string) (node, port string, err error) {
	i := strings.IndexByte(s, '.')
	if i <= 0 || i == len(s)-1 {
		return "", "", fmt.Errorf("bad link end %q, want node.port", s)
	}
	return s[:i], s[i+1:], nil
}
