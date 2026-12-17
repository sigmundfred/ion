package main

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"

	"github.com/sigmundfred/ion/internal/tuya"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// sink is the part of connector.Node used by the app (replaced in tests).
type sink interface {
	AddDevice(connector.Device)
	RemoveDevice(local string)
	SetAttrs(local string, set map[string]any)
	Signal(local, sig string, data map[string]any)
}

type entry struct {
	dev    tuya.Device
	prof   *tuya.Profile
	raw    map[string]any
	online bool
	last   map[string]map[string]any // published attributes per part
	meta   map[string]string         // published name (and MAC) per part
	mac    string                    // from the factory information, "" if unknown
}

type app struct {
	cli     *tuya.Client
	st      *state
	log     *slog.Logger
	node    sink
	refresh chan struct{}

	syncMu sync.Mutex // one inventory at a time
	mu     sync.Mutex
	devs   map[string]*entry // by Tuya id
	parts  map[string]*entry // by Ion local id
	macs   map[string]string // MAC by Tuya id, "" when unknown
}

func newApp(cli *tuya.Client, st *state, log *slog.Logger) *app {
	return &app{cli: cli, st: st, log: log, refresh: make(chan struct{}, 1),
		devs: map[string]*entry{}, parts: map[string]*entry{}}
}

func (a *app) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.devs)
}

func (a *app) askRefresh() {
	select {
	case a.refresh <- struct{}{}:
	default:
	}
}

// sync lists the devices, declares new ones, forgets vanished ones and
// publishes state changes.
func (a *app) sync(ctx context.Context) error {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	devs, err := a.cli.Devices(ctx)
	if err != nil {
		return err
	}
	// some accounts list devices without status: fetch it in batches
	var missing []string
	for _, d := range devs {
		if d.Status == nil {
			missing = append(missing, d.ID)
		}
	}
	var statuses map[string][]tuya.StatusDP
	if len(missing) > 0 {
		if statuses, err = a.cli.Statuses(ctx, missing); err != nil {
			a.log.Warn("tuya: status query failed", "err", err)
		}
	}
	a.fetchMACs(ctx, devs)
	seen := map[string]bool{}
	specsChanged := false
	for _, d := range devs {
		seen[d.ID] = true
		if d.Status == nil {
			d.Status = statuses[d.ID]
		}
		a.mu.Lock()
		e := a.devs[d.ID]
		a.mu.Unlock()
		if e == nil {
			cached := a.st.cached(d.ID)
			s, err := spec(ctx, a.cli, a.st, d.ID)
			if err != nil {
				a.log.Warn("tuya: specification unavailable, device skipped", "dev", d.Name, "id", d.ID, "err", err)
				continue
			}
			specsChanged = specsChanged || !cached
			e = &entry{prof: tuya.NewProfile(d, s), raw: map[string]any{}, last: map[string]map[string]any{}, meta: map[string]string{}}
			a.mu.Lock()
			a.devs[d.ID] = e
			for _, pt := range e.prof.Parts {
				a.parts[pt.Local] = e
			}
			a.mu.Unlock()
			a.log.Info("tuya device", "name", d.Name, "id", d.ID, "category", e.prof.Category, "parts", len(e.prof.Parts))
		}
		a.mu.Lock()
		e.dev = d
		e.online = d.Online
		e.mac = a.macs[d.ID]
		for k, v := range rawOf(d.Status) {
			e.raw[k] = v
		}
		a.mu.Unlock()
		a.declare(e)
		a.publish(e)
	}
	a.mu.Lock()
	var gone []*entry
	for id, e := range a.devs {
		if !seen[id] {
			gone = append(gone, e)
			delete(a.devs, id)
			for _, pt := range e.prof.Parts {
				delete(a.parts, pt.Local)
			}
			a.st.mu.Lock()
			delete(a.st.Specs, id)
			a.st.mu.Unlock()
			specsChanged = true
		}
	}
	a.mu.Unlock()
	for _, e := range gone {
		a.log.Info("tuya device gone", "id", e.dev.ID)
		for _, pt := range e.prof.Parts {
			a.node.RemoveDevice(pt.Local)
		}
	}
	if specsChanged {
		a.st.save()
	}
	return nil
}

// declare (re)publishes the meta of a device's parts when their name changed.
func (a *app) declare(e *entry) {
	var add []connector.Device
	a.mu.Lock()
	for i, pt := range e.prof.Parts {
		if a.st.removed(pt.Local) {
			continue
		}
		name := a.st.name(pt.Local)
		if name == "" {
			name = e.dev.Name
			if i > 0 {
				name = pt.Name
				if e.dev.Name != e.prof.Name {
					name = strings.Replace(pt.Name, e.prof.Name, e.dev.Name, 1)
				}
			}
		}
		mac := ""
		if i == 0 { // the other parts of a multi-gang device share it: one is enough to merge
			mac = e.mac
		}
		if e.meta[pt.Local] == name+"|"+mac {
			continue
		}
		e.meta[pt.Local] = name + "|" + mac
		add = append(add, connector.Device{Local: pt.Local, Name: name, Vendor: "Tuya",
			Model: model(e.dev), MAC: mac, Caps: pt.Caps})
	}
	a.mu.Unlock()
	for _, d := range add {
		a.node.AddDevice(d)
	}
}

// fetchMACs asks once the MAC address of the devices seen for the first time,
// so that the core can merge them with what the Bbox or the Deco see. The
// answers are kept in the state file. A refusal (API not granted to the cloud
// project) only costs the merge hints and is asked again at the next start.
func (a *app) fetchMACs(ctx context.Context, devs []tuya.Device) {
	a.mu.Lock()
	if a.macs == nil {
		a.macs = map[string]string{}
	}
	a.st.mu.Lock()
	var ids []string
	for _, d := range devs {
		if mac, ok := a.st.MACs[d.ID]; ok {
			a.macs[d.ID] = mac
			continue
		}
		if _, asked := a.macs[d.ID]; !asked && !d.Sub { // a sub-device (Zigbee, BLE) has no MAC of its own
			ids = append(ids, d.ID)
		}
	}
	a.st.mu.Unlock()
	a.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	got, err := a.cli.FactoryMACs(ctx, ids)
	a.mu.Lock()
	for _, id := range ids {
		a.macs[id] = got[id]
	}
	a.mu.Unlock()
	if err != nil {
		a.log.Info("tuya: MAC addresses unavailable", "err", err)
		return
	}
	a.st.update(func(s *state) {
		for _, id := range ids {
			s.MACs[id] = got[id]
		}
	})
}

func model(d tuya.Device) string {
	if d.ProductName != "" {
		return d.ProductName
	}
	if d.Model != "" {
		return d.Model
	}
	return d.Category
}

// publish sends the attributes that changed since the last publication.
func (a *app) publish(e *entry) {
	a.mu.Lock()
	attrs := e.prof.Decode(e.raw, e.online)
	type upd struct {
		local string
		set   map[string]any
	}
	var ups []upd
	for local, set := range attrs {
		if a.st.removed(local) {
			continue
		}
		prev := e.last[local]
		if prev == nil {
			prev = map[string]any{}
			e.last[local] = prev
		}
		changed := map[string]any{}
		for k, v := range set {
			if old, ok := prev[k]; !ok || !reflect.DeepEqual(old, v) {
				changed[k] = v
				prev[k] = v
			}
		}
		if len(changed) > 0 {
			ups = append(ups, upd{local, changed})
		}
	}
	a.mu.Unlock()
	for _, u := range ups {
		a.node.SetAttrs(u.local, u.set)
	}
}

// event handles a real-time message.
func (a *app) event(ev tuya.Event) {
	a.mu.Lock()
	e := a.devs[ev.DevID]
	a.mu.Unlock()
	if e == nil {
		if ev.BizCode == "bindUser" || len(ev.Status) > 0 {
			a.askRefresh() // a new device
		}
		return
	}
	switch ev.BizCode {
	case "":
	case "online", "offline":
		a.mu.Lock()
		e.online = ev.BizCode == "online"
		a.mu.Unlock()
	case "nameUpdate":
		if ev.Name != "" {
			a.mu.Lock()
			e.dev.Name = ev.Name
			a.mu.Unlock()
			a.declare(e)
		}
		return
	default: // delete, bindUser, dpNameUpdate…
		a.askRefresh()
		return
	}
	type sig struct {
		name string
		data map[string]any
	}
	var sigs []sig
	a.mu.Lock()
	if len(ev.Status) > 0 {
		e.online = true
	}
	for _, s := range ev.Status {
		e.raw[s.Code] = s.Value
		if name, data, ok := e.prof.Signals(s.Code, s.Value); ok {
			sigs = append(sigs, sig{name, data})
		}
	}
	spoke := len(ev.Status) > 0 || ev.BizCode == "online"
	var parts []string
	if spoke {
		for _, pt := range e.prof.Parts {
			parts = append(parts, pt.Local)
		}
	}
	a.mu.Unlock()
	for _, l := range parts { // a real-time message from the device itself
		if !a.st.removed(l) {
			connector.MarkSeen(a.node, l)
		}
	}
	a.publish(e)
	if !a.st.removed(e.prof.ID) {
		for _, s := range sigs {
			a.node.Signal(e.prof.ID, s.name, s.data)
		}
	}
}

// action runs an Ion command.
func (a *app) action(ctx context.Context, local, cmd string, args map[string]any) error {
	a.mu.Lock()
	e := a.parts[local]
	var raw map[string]any
	online := false
	if e != nil {
		raw = make(map[string]any, len(e.raw))
		for k, v := range e.raw {
			raw[k] = v
		}
		online = e.online
	}
	a.mu.Unlock()
	if e == nil {
		return &connector.ActionError{Code: protocol.CodeUnknownDevice, Msg: local}
	}
	if !online {
		return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: "device offline in the Tuya cloud"}
	}
	cmds, err := e.prof.Encode(local, cmd, args, raw)
	var bad *tuya.BadArgs
	if errors.As(err, &bad) {
		code := protocol.CodeBadArgs
		if bad.Unknown {
			code = protocol.CodeUnknownCommand
		}
		return &connector.ActionError{Code: code, Msg: bad.Msg}
	}
	if err != nil {
		return err
	}
	if err := a.cli.Send(ctx, e.prof.ID, cmds); err != nil {
		var ae *tuya.APIError
		if errors.As(err, &ae) && (ae.Code == 2001 || strings.Contains(strings.ToLower(ae.Msg), "offline")) {
			return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: ae.Msg}
		}
		return err
	}
	// optimistic update; the message service confirms shortly after
	a.mu.Lock()
	for _, c := range cmds {
		e.raw[c.Code] = c.Value
	}
	a.mu.Unlock()
	a.publish(e)
	return nil
}

func (a *app) remove(local string) {
	a.mu.Lock()
	if e := a.parts[local]; e != nil {
		delete(e.meta, local)
		delete(e.last, local)
	}
	a.mu.Unlock()
	a.st.update(func(s *state) { s.Removed[local] = true })
}

func (a *app) rename(local, name, _ string) {
	a.mu.Lock()
	if e := a.parts[local]; e != nil {
		e.meta[local] = name
	}
	a.mu.Unlock()
	a.st.update(func(s *state) { s.Names[local] = name })
}
