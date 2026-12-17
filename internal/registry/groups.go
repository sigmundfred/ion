package registry

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/sigmundfred/ion/pkg/protocol"
)

// SetGroups installs the merged objects: each key is an object id (one of its
// technical devices, usually the one that brings home-automation
// capabilities) and its value the other technical devices merged into it,
// e.g. a Tuya plug plus the Deco and Bbox views of the same Wi-Fi device.
// The object exposes the union of their capabilities; when two members
// declare the same capability, the first one in the list wins (the object
// itself, then its members in order). The caller keeps the groups (home.json).
func (r *Registry) SetGroups(groups map[string][]string) {
	g := map[string][]string{}
	alias := map[string]string{}
	for obj, members := range groups {
		var ms []string
		for _, m := range members {
			if m == "" || m == obj || alias[m] != "" || slices.Contains(ms, m) {
				continue
			}
			ms = append(ms, m)
			alias[m] = obj
		}
		if len(ms) > 0 {
			g[obj] = ms
		}
	}
	for obj := range g {
		delete(alias, obj) // an object cannot also be a member of another one
	}
	r.mu.Lock()
	r.groups, r.alias = g, alias
	r.mu.Unlock()
}

// Canonical gives the object a technical device belongs to (itself if it is
// not merged).
func (r *Registry) Canonical(id string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.canonical(id)
}

func (r *Registry) canonical(id string) string {
	if o, ok := r.alias[id]; ok {
		return o
	}
	return id
}

// membersOf lists the technical devices of an object, the object first. Caller holds mu.
func (r *Registry) membersOf(obj string) []string {
	return append([]string{obj}, r.groups[obj]...)
}

// ownerOf gives the member that brings a capability to an object. Caller holds mu.
func (r *Registry) ownerOf(obj, capName string) string {
	for _, id := range r.membersOf(obj) {
		if d, ok := r.devices[id]; ok {
			if _, has := d.Caps[capName]; has {
				return id
			}
		}
	}
	return ""
}

// Owner gives the technical device and node that serve a capability of an
// object, to route its commands.
func (r *Registry) Owner(dev, capName string) (id, node string, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	dev = r.canonical(dev)
	id = r.ownerOf(dev, capName)
	if id == "" {
		return "", "", false
	}
	return id, r.devices[id].Node, true
}

// merged builds the object made of several technical devices. Caller holds mu.
func (r *Registry) merged(obj string) (Device, bool) {
	node, _, _ := protocol.SplitDevice(obj)
	out := Device{ID: obj, Node: node, Caps: map[string]protocol.CapDecl{}, State: map[string]any{}}
	present := false
	var name, room string
	for _, id := range r.membersOf(obj) {
		n, _, _ := protocol.SplitDevice(id)
		m := Member{ID: id, Node: n, Caps: []string{}}
		d, ok := r.devices[id]
		if ok {
			present = true
			m.Present, m.Name, m.Vendor, m.Model = true, d.Name, d.Vendor, d.Model
			m.MAC, m.Seen = d.MAC, d.Seen
			out.Seen = max(out.Seen, d.Seen)
			if m.MAC == "" {
				m.MAC = macFromState(d.State)
			}
			for c, decl := range d.Caps {
				if _, taken := out.Caps[c]; taken {
					continue
				}
				out.Caps[c] = decl
				m.Caps = append(m.Caps, c)
			}
			slices.Sort(m.Caps)
			for k, v := range d.State {
				c, _, _ := protocol.SplitPath(k)
				if _, declared := d.Caps[c]; declared && !slices.Contains(m.Caps, c) {
					continue // capability served by an earlier member
				}
				if _, had := out.State[k]; !had {
					out.State[k] = v
				}
			}
			name, room = cmp(name, d.Name), cmp(room, d.Room)
			out.Vendor, out.Model, out.MAC = cmp(out.Vendor, d.Vendor), cmp(out.Model, d.Model), cmp(out.MAC, m.MAC)
			if d.Updated.After(out.Updated) {
				out.Updated = d.Updated
			}
		}
		out.Members = append(out.Members, m)
	}
	if !present {
		return Device{}, false
	}
	out.Name, out.Room = name, room
	if r.roomOf != nil {
		out.Room = r.roomOf(obj, room)
	}
	if r.nameOf != nil {
		out.Name = r.nameOf(obj, name)
	}
	return out, true
}

func cmp(cur, v string) string {
	if cur != "" {
		return cur
	}
	return v
}

// groupEvent rewrites a device event for the object the device belongs to:
// adding or removing one member of an object that has others is an update.
// Caller holds mu.
func (r *Registry) groupEvent(ev Event) Event {
	obj := r.canonical(ev.Dev)
	if obj == ev.Dev && r.groups[obj] == nil {
		return ev
	}
	if obj != ev.Dev {
		ev.From, ev.Dev = ev.Dev, obj
	}
	raw := cmp(ev.From, ev.Dev)
	if ev.Type == EvDeviceAdded || ev.Type == EvDeviceRemoved {
		for _, id := range r.membersOf(obj) {
			if _, ok := r.devices[id]; ok && id != raw {
				ev.Type = EvDeviceUpdated
				break
			}
		}
	}
	return ev
}

// Regrouped returns the events that tell subscribers how the objects changed
// after SetGroups: technical devices that disappear into an object or come
// out of it, and the objects themselves.
func (r *Registry) Regrouped(gone, back, objects []string) []Event {
	r.mu.RLock()
	defer r.mu.RUnlock()
	now := time.Now().UnixMilli()
	var evs []Event
	ev := func(t, id string) {
		n, _, _ := protocol.SplitDevice(id)
		evs = append(evs, Event{Type: t, TS: now, Node: n, Dev: id})
	}
	for _, id := range gone {
		ev(EvDeviceRemoved, id)
	}
	for _, id := range back {
		if _, ok := r.devices[id]; ok {
			ev(EvDeviceAdded, id)
		}
	}
	for _, id := range objects {
		ev(EvDeviceUpdated, id)
	}
	return evs
}

// NormMAC writes a MAC address as aa:bb:cc:dd:ee:ff, or "" if it is not one.
// It accepts ':', '-' or '.' separators, or none.
func NormMAC(s string) string {
	h := strings.Map(func(c rune) rune {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
			return c
		case c >= 'A' && c <= 'F':
			return c + 'a' - 'A'
		case c == ':', c == '-', c == '.':
			return -1
		}
		return 'x'
	}, strings.TrimSpace(s))
	if len(h) != 12 || strings.ContainsRune(h, 'x') || h == "000000000000" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < 12; i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(h[i : i+2])
	}
	return b.String()
}

// macFromState finds a MAC address among "<cap>.mac" attributes, for
// connectors that do not put it in the meta.
func macFromState(st map[string]any) string {
	for _, k := range slices.Sorted(maps.Keys(st)) {
		if strings.HasSuffix(k, ".mac") {
			if s, ok := st[k].(string); ok {
				if m := NormMAC(s); m != "" {
					return m
				}
			}
		}
	}
	return ""
}
