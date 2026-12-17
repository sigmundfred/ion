// Package registry keeps the core's view of nodes, devices and their state,
// rebuilt from the retained manifest/meta/state topics and from events.
package registry

import (
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/sigmundfred/ion/pkg/protocol"
)

// Event types emitted inside the core.
const (
	EvAttrChanged   = "attr.changed"
	EvSignal        = "signal"
	EvDeviceAdded   = "device.added"
	EvDeviceUpdated = "device.updated"
	EvDeviceRemoved = "device.removed"
	EvDeviceSeen    = "device.seen" // a message was received from the device (TS = when)
	EvNodeOnline    = "node.online"
	EvNodeOffline   = "node.offline"
	EvNodeUpdated   = "node.updated" // manifest received or pairing opened/closed

	// EvServiceUpdated: a connector run by the core started, stopped or
	// crashed (Node = its node id, Data = service and state).
	EvServiceUpdated = "service.updated"
)

// Event is the core-internal event, consumed by automations and the API.
type Event struct {
	Type  string         `json:"type"`
	TS    int64          `json:"ts"`
	Node  string         `json:"node,omitempty"`
	Dev   string         `json:"dev,omitempty"`
	Attr  string         `json:"attr,omitempty"`
	Value any            `json:"value,omitempty"`
	Prev  any            `json:"prev,omitempty"`
	Sig   string         `json:"sig,omitempty"`
	Data  map[string]any `json:"data,omitempty"`
	// From is the technical device that produced the event when Dev is the
	// merged object it belongs to (see SetGroups).
	From string `json:"from,omitempty"`
}

// Node is a process connected to the broker.
type Node struct {
	ID       string         `json:"id"`
	Online   bool           `json:"online"`
	Kind     string         `json:"kind,omitempty"`
	Version  string         `json:"version,omitempty"`
	Proto    []int          `json:"proto,omitempty"`
	Host     *protocol.Host `json:"host,omitempty"`
	Features []string       `json:"features,omitempty"`
	LastSeen time.Time      `json:"last_seen"`
	// Pairing window opened by the core (nil when closed). The connector does
	// not report it: it is the core's record of the last pair request.
	PairingSince *time.Time `json:"pairing_since,omitempty"`
	PairingUntil *time.Time `json:"pairing_until,omitempty"`
}

// HasFeature reports whether the node's manifest declares a feature.
func (n Node) HasFeature(f string) bool { return slices.Contains(n.Features, f) }

// Device is an equipment exposed by a node.
type Device struct {
	ID      string                      `json:"id"`
	Node    string                      `json:"node"`
	Name    string                      `json:"name,omitempty"`
	Room    string                      `json:"room,omitempty"`
	Vendor  string                      `json:"vendor,omitempty"`
	Model   string                      `json:"model,omitempty"`
	MAC     string                      `json:"mac,omitempty"` // network address, from the meta or a "*.mac" attribute
	Caps    map[string]protocol.CapDecl `json:"caps"`          // resolved against the catalogue
	State   map[string]any              `json:"state"`
	Updated time.Time                   `json:"updated"`
	// Seen is when its connector last received a message from the device,
	// Unix ms (0 = unknown); for a merged object, the latest of its members.
	Seen int64 `json:"seen,omitempty"`
	// Members lists the technical devices merged into this object, the first
	// one being the object itself; empty for a device seen by one connector.
	Members []Member `json:"members,omitempty"`
}

// Member is one technical device of a merged object.
type Member struct {
	ID      string   `json:"id"`
	Node    string   `json:"node"`
	Name    string   `json:"name,omitempty"` // technical name, as its connector declares it
	Vendor  string   `json:"vendor,omitempty"`
	Model   string   `json:"model,omitempty"`
	MAC     string   `json:"mac,omitempty"`
	Present bool     `json:"present"` // its connector declared it
	Seen    int64    `json:"seen,omitempty"`
	Caps    []string `json:"caps"` // capabilities this member brings to the object
}

// Registry is safe for concurrent use.
type Registry struct {
	mu      sync.RWMutex
	nodes   map[string]*Node
	devices map[string]*Device
	roomOf  func(dev, declared string) string
	nameOf  func(dev, declared string) string
	groups  map[string][]string // merged object id -> its other technical devices
	alias   map[string]string   // technical device -> merged object id
}

// SetRoomResolver installs the function that gives a device's room from the
// room its connector declares (the user's assignments live in the core).
// It must not call back into the registry.
func (r *Registry) SetRoomResolver(f func(dev, declared string) string) {
	r.mu.Lock()
	r.roomOf = f
	r.mu.Unlock()
}

// SetNameResolver installs the function that gives a device's name from the
// technical name its connector declares (user names live in the core).
// It must not call back into the registry.
func (r *Registry) SetNameResolver(f func(dev, declared string) string) {
	r.mu.Lock()
	r.nameOf = f
	r.mu.Unlock()
}

// copyOf returns a copy of d with its effective name and room. Caller holds mu.
func (r *Registry) copyOf(d *Device) Device {
	c := *d
	c.State = maps.Clone(d.State)
	if c.MAC == "" {
		c.MAC = macFromState(d.State)
	}
	if r.roomOf != nil {
		c.Room = r.roomOf(d.ID, d.Room)
	}
	if r.nameOf != nil {
		c.Name = r.nameOf(d.ID, d.Name)
	}
	return c
}

func New() *Registry {
	return &Registry{nodes: map[string]*Node{}, devices: map[string]*Device{}}
}

func (r *Registry) node(id string) *Node {
	n, ok := r.nodes[id]
	if !ok {
		n = &Node{ID: id}
		r.nodes[id] = n
	}
	n.LastSeen = time.Now()
	return n
}

// SetStatus records online/offline and returns the matching event, if it changed.
func (r *Registry) SetStatus(node string, online bool) []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := r.node(node)
	if n.Online == online {
		return nil
	}
	n.Online = online
	if !online {
		n.PairingSince, n.PairingUntil = nil, nil
	}
	t := EvNodeOffline
	if online {
		t = EvNodeOnline
	}
	return []Event{{Type: t, TS: time.Now().UnixMilli(), Node: node}}
}

// SetManifest records a node manifest.
func (r *Registry) SetManifest(m *protocol.Message) []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := r.node(m.Src)
	n.Kind, n.Version, n.Proto, n.Host, n.Features = m.Kind, m.Ver, m.Proto, m.Host, m.Features
	return []Event{{Type: EvNodeUpdated, TS: time.Now().UnixMilli(), Node: m.Src}}
}

// SetPairing records the pairing window of a node (d <= 0 closes it).
func (r *Registry) SetPairing(node string, d time.Duration) []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, ok := r.nodes[node]
	if !ok {
		return nil
	}
	now := time.Now()
	if d <= 0 {
		n.PairingSince, n.PairingUntil = nil, nil
	} else {
		until := now.Add(d)
		n.PairingSince, n.PairingUntil = &now, &until
	}
	return []Event{{Type: EvNodeUpdated, TS: now.UnixMilli(), Node: node}}
}

// Node returns a copy of a node, its pairing window cleared once expired.
func (r *Registry) Node(id string) (Node, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n, ok := r.nodes[id]
	if !ok {
		return Node{}, false
	}
	return nodeCopy(n), true
}

func nodeCopy(n *Node) Node {
	c := *n
	if c.PairingUntil != nil && time.Now().After(*c.PairingUntil) {
		c.PairingSince, c.PairingUntil = nil, nil
	}
	return c
}

// SetMeta adds or updates a device. A nil message removes it.
func (r *Registry) SetMeta(dev string, m *protocol.Message) []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if m == nil {
		d, ok := r.devices[dev]
		if !ok {
			return nil
		}
		delete(r.devices, dev)
		return []Event{r.groupEvent(Event{Type: EvDeviceRemoved, TS: now.UnixMilli(), Node: d.Node, Dev: dev})}
	}
	node, _, _ := protocol.SplitDevice(dev)
	caps := map[string]protocol.CapDecl{}
	for name, decl := range m.Caps {
		caps[name] = protocol.ResolveCap(name, decl)
	}
	d, existed := r.devices[dev]
	if !existed {
		d = &Device{ID: dev, Node: node, State: map[string]any{}}
		r.devices[dev] = d
	}
	d.Name, d.Room, d.Vendor, d.Model, d.Caps, d.Updated = m.Name, m.Room, m.Vendor, m.Model, caps, now
	d.MAC = NormMAC(m.MAC)
	t := EvDeviceUpdated
	if !existed {
		t = EvDeviceAdded
	}
	return []Event{r.groupEvent(Event{Type: t, TS: now.UnixMilli(), Node: node, Dev: dev})}
}

// ApplyAttrs merges attribute values and returns one event per changed attribute.
func (r *Registry) ApplyAttrs(dev string, set map[string]any, ts int64) []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.devices[dev]
	if !ok {
		// State may arrive before meta: keep it on a placeholder device.
		node, _, _ := protocol.SplitDevice(dev)
		d = &Device{ID: dev, Node: node, State: map[string]any{}, Caps: map[string]protocol.CapDecl{}}
		r.devices[dev] = d
	}
	var evs []Event
	obj := r.canonical(dev)
	keys := slices.Sorted(maps.Keys(set))
	for _, k := range keys {
		v := set[k]
		prev, had := d.State[k]
		if had && reflect.DeepEqual(prev, v) {
			continue
		}
		d.State[k] = v
		ev := Event{Type: EvAttrChanged, TS: ts, Node: d.Node, Dev: dev, Attr: k, Value: v, Prev: prev}
		if obj != dev || r.groups[dev] != nil {
			// Part of a merged object: only the member that brings the
			// capability speaks for it.
			if c, _, ok := protocol.SplitPath(k); ok {
				if owner := r.ownerOf(obj, c); owner != "" && owner != dev {
					continue
				}
			}
			if obj != dev {
				ev.Dev, ev.From = obj, dev
			}
		}
		evs = append(evs, ev)
	}
	d.Updated = time.Now()
	return evs
}

// MarkSeen records that a message from the device was received at ts (Unix
// ms) and returns a device.seen event if that is newer than what was known.
func (r *Registry) MarkSeen(dev string, ts int64) []Event {
	if ts <= 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.devices[dev]
	if !ok || ts <= d.Seen {
		return nil
	}
	d.Seen = ts
	ev := Event{Type: EvDeviceSeen, TS: ts, Node: d.Node, Dev: dev}
	if obj := r.canonical(dev); obj != dev {
		ev.Dev, ev.From = obj, dev
	}
	return []Event{ev}
}

// Device returns a copy of a device. The id of a technical device merged into
// an object gives the object.
func (r *Registry) Device(id string) (Device, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id = r.canonical(id)
	if r.groups[id] != nil {
		return r.merged(id)
	}
	d, ok := r.devices[id]
	if !ok {
		return Device{}, false
	}
	return r.copyOf(d), true
}

// Attr returns the current value of an attribute.
func (r *Registry) Attr(dev, attr string) (any, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	dev = r.canonical(dev)
	if r.groups[dev] != nil {
		if c, _, ok := protocol.SplitPath(attr); ok {
			if owner := r.ownerOf(dev, c); owner != "" {
				v, ok := r.devices[owner].State[attr]
				return v, ok
			}
		}
		for _, id := range r.membersOf(dev) {
			if d, ok := r.devices[id]; ok {
				if v, ok := d.State[attr]; ok {
					return v, true
				}
			}
		}
		return nil, false
	}
	d, ok := r.devices[dev]
	if !ok {
		return nil, false
	}
	v, ok := d.State[attr]
	return v, ok
}

// Devices returns copies of all devices, sorted by id. Technical devices
// merged into an object appear once, as that object.
func (r *Registry) Devices() []Device {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Device, 0, len(r.devices))
	seen := map[string]bool{}
	for id, d := range r.devices {
		obj := r.canonical(id)
		if seen[obj] {
			continue
		}
		seen[obj] = true
		if r.groups[obj] != nil {
			m, _ := r.merged(obj)
			out = append(out, m)
		} else {
			out = append(out, r.copyOf(d))
		}
	}
	slices.SortFunc(out, func(a, b Device) int { return compare(a.ID, b.ID) })
	return out
}

// Raw returns a technical device as its connector declares it, never merged.
func (r *Registry) Raw(id string) (Device, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.devices[id]
	if !ok {
		return Device{}, false
	}
	return r.copyOf(d), true
}

// Nodes returns copies of all nodes, sorted by id.
func (r *Registry) Nodes() []Node {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Node, 0, len(r.nodes))
	for _, n := range r.nodes {
		out = append(out, nodeCopy(n))
	}
	slices.SortFunc(out, func(a, b Node) int { return compare(a.ID, b.ID) })
	return out
}

// NodeOnline reports whether a node is online.
func (r *Registry) NodeOnline(id string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n, ok := r.nodes[id]
	return ok && n.Online
}

func compare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
