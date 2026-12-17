package protocol

import (
	"fmt"
	"strings"
)

// Topic kinds.
const (
	KStatus   = "status"
	KManifest = "manifest"
	KMeta     = "meta"
	KState    = "state"
	KEvt      = "evt"
	KAct      = "act"
	KAck      = "ack"
	KSys      = "sys"
)

// Topics builds and parses topics under "<prefix>/v1/".
type Topics struct {
	Root string // e.g. "ion/v1"
}

// NewTopics returns the topic helper for a prefix ("ion" by default).
func NewTopics(prefix string) Topics {
	if prefix == "" {
		prefix = "ion"
	}
	return Topics{Root: prefix + "/v1"}
}

// SplitDevice splits "node.local" into its parts.
func SplitDevice(dev string) (node, local string, ok bool) {
	i := strings.IndexByte(dev, '.')
	if i <= 0 || i == len(dev)-1 {
		return "", "", false
	}
	return dev[:i], dev[i+1:], true
}

func (t Topics) devPath(dev string) string {
	n, l, ok := SplitDevice(dev)
	if !ok {
		return dev
	}
	return n + "/" + l
}

func (t Topics) All() string                 { return t.Root + "/#" }
func (t Topics) Status(node string) string   { return t.Root + "/node/" + node + "/status" }
func (t Topics) Manifest(node string) string { return t.Root + "/node/" + node + "/manifest" }
func (t Topics) Meta(dev string) string      { return t.Root + "/dev/" + t.devPath(dev) + "/meta" }
func (t Topics) State(dev string) string     { return t.Root + "/dev/" + t.devPath(dev) + "/state" }
func (t Topics) Evt(dev string) string       { return t.Root + "/evt/" + t.devPath(dev) }
func (t Topics) Act(node string) string      { return t.Root + "/act/" + node }
func (t Topics) Ack(node string) string      { return t.Root + "/ack/" + node }
func (t Topics) Sys(node string) string      { return t.Root + "/sys/" + node }
func (t Topics) ClientID(node string) string { return "ion-" + node }

// Parsed is the result of parsing a topic.
type Parsed struct {
	Kind  string
	Node  string
	Local string // empty for node-level topics
}

// Device returns the "node.local" device id.
func (p Parsed) Device() string { return p.Node + "." + p.Local }

// Parse decodes a topic under Root.
func (t Topics) Parse(topic string) (Parsed, error) {
	rest, ok := strings.CutPrefix(topic, t.Root+"/")
	if !ok {
		return Parsed{}, fmt.Errorf("topic %q outside %s", topic, t.Root)
	}
	p := strings.Split(rest, "/")
	switch {
	case len(p) == 3 && p[0] == "node" && (p[2] == KStatus || p[2] == KManifest):
		return Parsed{Kind: p[2], Node: p[1]}, nil
	case len(p) == 4 && p[0] == "dev" && (p[3] == KMeta || p[3] == KState):
		return Parsed{Kind: p[3], Node: p[1], Local: p[2]}, nil
	case len(p) == 3 && p[0] == KEvt:
		return Parsed{Kind: KEvt, Node: p[1], Local: p[2]}, nil
	case len(p) == 2 && (p[0] == KAct || p[0] == KAck || p[0] == KSys):
		return Parsed{Kind: p[0], Node: p[1]}, nil
	}
	return Parsed{}, fmt.Errorf("unknown topic %q", topic)
}
