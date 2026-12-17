package zwave

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// Local id and capability of the controller (the USB stick).
const (
	LocalController = "controller"
	CapController   = "x-zwave.controller"
)

var controllerCap = protocol.CapDecl{
	Attrs: map[string]protocol.TypeDecl{
		"connected": tBool,
		"home_id":   tString,
		"state":     {Type: "enum", Values: []string{"idle", "including", "excluding"}},
		"dsk":       tString, // DSK of a device waiting for its PIN (S2), "" otherwise
		"last":      tString, // outcome of the last inclusion / exclusion
		"nodes":     tInt,
		"driver":    tString,
	},
	Cmds: map[string]protocol.CmdDecl{
		"include": {Args: map[string]protocol.TypeDecl{"seconds": {Type: "int", Min: fp(10), Max: fp(600)}}},
		"exclude": {Args: map[string]protocol.TypeDecl{"seconds": {Type: "int", Min: fp(10), Max: fp(600)}}},
		"stop":    {},
		// PIN (first 5 digits of the DSK printed on the device) for S2 Authenticated / Access Control.
		"pin": {Args: map[string]protocol.TypeDecl{"pin": tString}, Required: []string{"pin"}},
		// SmartStart: the device's QR code text (90 digits starting with "90").
		"provision":      {Args: map[string]protocol.TypeDecl{"qr": tString}, Required: []string{"qr"}},
		"rebuild_routes": {},
	},
}

func fp(v float64) *float64 { return &v }

// Sink is the part of connector.Node the bridge uses (an interface for tests).
type Sink interface {
	AddDevice(d connector.Device)
	RemoveDevice(local string)
	SetAttrs(local string, set map[string]any)
	Signal(local, sig string, data map[string]any)
	Log(level, msg string)
}

// Options configures a Bridge.
type Options struct {
	URL    string // ws://host:3000
	Logger *slog.Logger
}

// Bridge keeps the Ion view of a Z-Wave network in step with Z-Wave JS Server.
type Bridge struct {
	opt  Options
	sink Sink
	log  *slog.Logger

	mu       sync.Mutex
	cli      *Client
	nodes    map[int]*Node
	declared map[string]string         // local -> fingerprint of the published meta
	sent     map[string]map[string]any // local -> attributes already reported
	ctrl     map[string]any            // controller attributes
	pairEnd  time.Time                 // inclusion window opened from Ion
	stopT    *time.Timer
}

// NewBridge prepares a bridge; call Run.
func NewBridge(sink Sink, opt Options) *Bridge {
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	b := &Bridge{opt: opt, sink: sink, log: opt.Logger, nodes: map[int]*Node{},
		declared: map[string]string{}, sent: map[string]map[string]any{},
		ctrl: map[string]any{}}
	sink.AddDevice(connector.Device{Local: LocalController, Name: "Contrôleur Z-Wave", Vendor: "Z-Wave JS",
		Caps: map[string]protocol.CapDecl{CapController: controllerCap}})
	b.setCtrl(map[string]any{"connected": false, "state": "idle", "dsk": "", "last": ""})
	return b
}

// Run connects to the server and follows it until ctx ends, reconnecting as needed.
func (b *Bridge) Run(ctx context.Context) {
	wait := 2 * time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := b.session(ctx)
		if ctx.Err() != nil {
			return
		}
		b.setCtrl(map[string]any{"connected": false, "state": "idle", "dsk": ""})
		if time.Since(start) > time.Minute {
			wait = 2 * time.Second
		}
		b.log.Warn("Z-Wave JS Server unreachable, retrying", "url", b.opt.URL, "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, 30*time.Second)
	}
}

type listenResult struct {
	State struct {
		Controller struct {
			HomeID uint32 `json:"homeId"`
		} `json:"controller"`
		Nodes []NodeState `json:"nodes"`
	} `json:"state"`
}

func (b *Bridge) session(ctx context.Context) error {
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	cli, err := Dial(dctx, b.opt.URL)
	cancel()
	if err != nil {
		return err
	}
	defer cli.Close()
	lctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	raw, err := cli.Call(lctx, "start_listening", nil)
	cancel()
	if err != nil {
		return fmt.Errorf("start_listening: %w", err)
	}
	var st listenResult
	if err := json.Unmarshal(raw, &st); err != nil {
		return fmt.Errorf("state: %w", err)
	}
	b.log.Info("connected to Z-Wave JS Server", "url", b.opt.URL, "driver", cli.Version.DriverVersion,
		"server", cli.Version.ServerVersion, "schema", cli.Schema, "nodes", len(st.State.Nodes))

	b.mu.Lock()
	b.cli = cli
	old := b.nodes
	b.nodes = map[int]*Node{}
	for _, ns := range st.State.Nodes {
		if ns.IsControllerNode {
			continue
		}
		b.nodes[ns.NodeID] = newNode(ns)
	}
	b.mu.Unlock()
	for id := range old {
		if _, still := b.nodes[id]; !still {
			b.forget(id)
		}
	}
	for id := range b.snapshotIDs() {
		b.refresh(id)
	}
	homeID := st.State.Controller.HomeID
	if homeID == 0 {
		homeID = cli.Version.HomeID
	}
	connector.MarkSeen(b.sink, LocalController)
	b.setCtrl(map[string]any{"connected": true, "home_id": fmt.Sprintf("%08x", homeID),
		"driver": cli.Version.DriverVersion, "nodes": int64(len(b.nodes)), "state": "idle", "dsk": ""})
	defer func() {
		b.mu.Lock()
		b.cli = nil
		b.mu.Unlock()
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e, ok := <-cli.Events():
			if !ok {
				if err := cli.Err(); err != nil {
					return err
				}
				return errors.New("connection closed")
			}
			b.handle(ctx, e)
		}
	}
}

func (b *Bridge) snapshotIDs() map[int]bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := map[int]bool{}
	for id := range b.nodes {
		ids[id] = true
	}
	return ids
}

func (b *Bridge) client() *Client {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cli
}

// handle applies one server event.
func (b *Bridge) handle(ctx context.Context, e Event) {
	switch e.Source {
	case "node":
		b.nodeEvent(e)
	case "controller":
		b.controllerEvent(ctx, e)
	}
}

func (b *Bridge) nodeEvent(e Event) {
	var ev struct {
		Args      valueArgs  `json:"args"`
		NodeState *NodeState `json:"nodeState"`
	}
	json.Unmarshal(e.Raw, &ev)
	b.mu.Lock()
	n := b.nodes[e.NodeID]
	if n == nil && e.Event != "ready" {
		b.mu.Unlock()
		return
	}
	switch e.Event {
	case "value updated", "value added":
		a := ev.Args
		v := n.values[a.Key()]
		if v == nil {
			v = &Value{ValueID: a.ValueID, CCName: a.CCName, PropertyName: a.PropertyName, PropertyKeyName: a.PropertyKeyName}
			n.values[a.Key()] = v
		}
		if a.Metadata != nil {
			v.Meta = *a.Metadata
		}
		v.Value = a.NewValue
	case "value removed":
		delete(n.values, ev.Args.Key())
	case "metadata updated":
		if v := n.values[ev.Args.Key()]; v != nil && ev.Args.Metadata != nil {
			v.Meta = *ev.Args.Metadata
		} else if ev.Args.Metadata != nil {
			a := ev.Args
			n.values[a.Key()] = &Value{ValueID: a.ValueID, CCName: a.CCName, PropertyName: a.PropertyName, PropertyKeyName: a.PropertyKeyName, Meta: *a.Metadata}
		}
	case "value notification":
		a := ev.Args
		b.mu.Unlock()
		if a.CC == ccCentralScene && str(a.Property) == "scene" {
			x, _ := num(a.Value)
			if kind := sceneKind(x); kind != "" {
				btn, _ := strconv.Atoi(str(a.PropertyKey))
				b.mu.Lock()
				local := n.localFor(a.Endpoint, n.split())
				b.mu.Unlock()
				b.sink.Signal(local, "button.press", map[string]any{"button": int64(max(btn, 1)), "kind": kind})
			}
		}
		b.nodeSeen(e.NodeID)
		return
	case "ready":
		if ev.NodeState == nil {
			b.mu.Unlock()
			return
		}
		b.nodes[e.NodeID] = newNode(*ev.NodeState)
	case "dead":
		n.Status = 3
	case "alive":
		n.Status = 4
	case "sleep":
		n.Status = 1
	case "wake up":
		n.Status = 2
	default:
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	b.refresh(e.NodeID)
	switch e.Event {
	case "value updated", "value added", "ready", "alive", "wake up":
		b.nodeSeen(e.NodeID) // the node itself spoke
	}
}

// nodeSeen dates the last reception for every Ion device of a Z-Wave node
// (one per endpoint when it is split).
func (b *Bridge) nodeSeen(id int) {
	prefix := baseLocal(id)
	b.mu.Lock()
	var locals []string
	for l := range b.declared {
		if l == prefix || strings.HasPrefix(l, prefix+"-e") {
			locals = append(locals, l)
		}
	}
	b.mu.Unlock()
	for _, l := range locals {
		connector.MarkSeen(b.sink, l)
	}
}

func (b *Bridge) controllerEvent(ctx context.Context, e Event) {
	connector.MarkSeen(b.sink, LocalController)
	switch e.Event {
	case "node added":
		var ev struct {
			Node   NodeState `json:"node"`
			Result struct {
				LowSecurity bool `json:"lowSecurity"`
			} `json:"result"`
		}
		if json.Unmarshal(e.Raw, &ev) != nil || ev.Node.NodeID == 0 {
			return
		}
		b.mu.Lock()
		b.nodes[ev.Node.NodeID] = newNode(ev.Node)
		count := len(b.nodes)
		reopen := time.Until(b.pairEnd) > 5*time.Second
		b.mu.Unlock()
		msg := fmt.Sprintf("nœud %d inclus", ev.Node.NodeID)
		if ev.Result.LowSecurity {
			msg += " (sécurité réduite)"
		}
		b.log.Info("node added", "node", ev.Node.NodeID, "lowSecurity", ev.Result.LowSecurity)
		b.sink.Log("info", "Z-Wave : "+msg)
		b.setCtrl(map[string]any{"last": msg, "nodes": int64(count), "dsk": ""})
		b.refresh(ev.Node.NodeID)
		if reopen {
			// zwave-js stops after each device: keep the window open as asked.
			go func() {
				time.Sleep(2 * time.Second)
				if err := b.beginInclusion(ctx); err != nil {
					b.log.Warn("reopen inclusion", "err", err)
				}
			}()
		}
	case "node removed":
		var ev struct {
			Node NodeState `json:"node"`
		}
		if json.Unmarshal(e.Raw, &ev) != nil || ev.Node.NodeID == 0 {
			return
		}
		b.forget(ev.Node.NodeID)
		b.mu.Lock()
		count := len(b.nodes)
		b.mu.Unlock()
		msg := fmt.Sprintf("nœud %d exclu", ev.Node.NodeID)
		b.log.Info("node removed", "node", ev.Node.NodeID)
		b.sink.Log("info", "Z-Wave : "+msg)
		b.setCtrl(map[string]any{"last": msg, "nodes": int64(count)})
	case "inclusion started":
		b.setCtrl(map[string]any{"state": "including"})
	case "exclusion started":
		b.setCtrl(map[string]any{"state": "excluding"})
	case "inclusion stopped", "exclusion stopped":
		b.setCtrl(map[string]any{"state": "idle"})
	case "inclusion failed":
		b.setCtrl(map[string]any{"state": "idle", "last": "échec de l'inclusion", "dsk": ""})
	case "exclusion failed":
		b.setCtrl(map[string]any{"state": "idle", "last": "échec de l'exclusion"})
	case "inclusion aborted":
		b.setCtrl(map[string]any{"last": "sécurité S2 abandonnée", "dsk": ""})
	case "grant security classes":
		// Grant what the device asks for, as the Z-Wave JS UI and Home Assistant do by default.
		var ev struct {
			Requested map[string]any `json:"requested"`
		}
		json.Unmarshal(e.Raw, &ev)
		if ev.Requested == nil {
			ev.Requested = map[string]any{"securityClasses": []int{}, "clientSideAuth": false}
		}
		go func() {
			if cli := b.client(); cli != nil {
				c, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				if _, err := cli.Call(c, "controller.grant_security_classes", map[string]any{"inclusionGrant": ev.Requested}); err != nil {
					b.log.Warn("grant security classes", "err", err)
				}
			}
		}()
	case "validate dsk and enter pin":
		var ev struct {
			DSK string `json:"dsk"`
		}
		json.Unmarshal(e.Raw, &ev)
		b.log.Info("S2: PIN needed", "dsk", ev.DSK)
		b.sink.Log("warn", "Z-Wave : saisir le code PIN de l'appareil (5 premiers chiffres du DSK, sur l'étiquette), DSK "+ev.DSK)
		b.setCtrl(map[string]any{"dsk": ev.DSK})
	}
}

// refresh publishes a node's devices and the attributes that changed.
func (b *Bridge) refresh(id int) {
	b.mu.Lock()
	n := b.nodes[id]
	if n == nil {
		b.mu.Unlock()
		return
	}
	units := n.Units()
	type pub struct {
		dev   *connector.Device
		local string
		set   map[string]any
	}
	var pubs []pub
	present := map[string]bool{}
	title := n.Title()
	for _, u := range units {
		present[u.Local] = true
		p := pub{local: u.Local}
		name := title
		if u.Local != baseLocal(id) {
			_, ep, _ := parseLocal(u.Local)
			name = fmt.Sprintf("%s (%d)", title, ep)
		}
		d := connector.Device{Local: u.Local, Name: name, Room: n.Location, Vendor: n.Vendor(), Model: n.Model(), Caps: u.Caps}
		fpr, _ := json.Marshal(d)
		if b.declared[u.Local] != string(fpr) {
			b.declared[u.Local] = string(fpr)
			p.dev = &d
		}
		prev := b.sent[u.Local]
		if prev == nil {
			prev = map[string]any{}
			b.sent[u.Local] = prev
		}
		for k, v := range u.Attrs {
			if old, ok := prev[k]; !ok || !reflect.DeepEqual(old, v) {
				if p.set == nil {
					p.set = map[string]any{}
				}
				p.set[k] = v
				prev[k] = v
			}
		}
		pubs = append(pubs, p)
	}
	var gone []string
	prefix := baseLocal(id)
	for l := range b.declared {
		if (l == prefix || strings.HasPrefix(l, prefix+"-e")) && !present[l] {
			gone = append(gone, l)
			delete(b.declared, l)
			delete(b.sent, l)
		}
	}
	b.mu.Unlock()
	for _, l := range gone {
		b.sink.RemoveDevice(l)
	}
	for _, p := range pubs {
		if p.dev != nil {
			b.sink.AddDevice(*p.dev)
		}
		if len(p.set) > 0 {
			b.sink.SetAttrs(p.local, p.set)
		}
	}
}

// forget removes a node and its devices.
func (b *Bridge) forget(id int) {
	b.mu.Lock()
	delete(b.nodes, id)
	prefix := baseLocal(id)
	var gone []string
	for l := range b.declared {
		if l == prefix || strings.HasPrefix(l, prefix+"-e") {
			gone = append(gone, l)
			delete(b.declared, l)
			delete(b.sent, l)
		}
	}
	b.mu.Unlock()
	for _, l := range gone {
		b.sink.RemoveDevice(l)
	}
}

func (b *Bridge) setCtrl(set map[string]any) {
	b.mu.Lock()
	ch := map[string]any{}
	for k, v := range set {
		if old, ok := b.ctrl[k]; !ok || !reflect.DeepEqual(old, v) {
			ch[CapController+"."+k] = v
		}
		b.ctrl[k] = v
	}
	b.mu.Unlock()
	if len(ch) > 0 {
		b.sink.SetAttrs(LocalController, ch)
	}
}

// Pair opens (d > 0) or closes (d <= 0) inclusion, as asked from the Connecteurs page.
func (b *Bridge) Pair(ctx context.Context, d time.Duration) error {
	b.mu.Lock()
	if b.stopT != nil {
		b.stopT.Stop()
		b.stopT = nil
	}
	if d <= 0 {
		b.pairEnd = time.Time{}
		b.mu.Unlock()
		return b.call(ctx, "controller.stop_inclusion", nil)
	}
	b.pairEnd = time.Now().Add(d)
	b.stopT = time.AfterFunc(d, func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		b.call(c, "controller.stop_inclusion", nil)
	})
	b.mu.Unlock()
	return b.beginInclusion(ctx)
}

func (b *Bridge) beginInclusion(ctx context.Context) error {
	// Strategy 0 = Default: S2 when the device supports it, S0 only if it must.
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return b.call(c, "controller.begin_inclusion", map[string]any{"options": map[string]any{"strategy": 0}})
}

func (b *Bridge) exclude(ctx context.Context, d time.Duration) error {
	b.mu.Lock()
	if b.stopT != nil {
		b.stopT.Stop()
	}
	b.pairEnd = time.Time{}
	b.stopT = time.AfterFunc(d, func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		b.call(c, "controller.stop_exclusion", nil)
	})
	b.mu.Unlock()
	// Strategy 2 = Unprovision: also forget the device's SmartStart entry.
	return b.call(ctx, "controller.begin_exclusion", map[string]any{"options": map[string]any{"strategy": 2}})
}

// call runs a command whose result is a plain success flag.
func (b *Bridge) call(ctx context.Context, command string, args map[string]any) error {
	cli := b.client()
	if cli == nil {
		return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: "Z-Wave JS Server not connected"}
	}
	raw, err := cli.Call(ctx, command, args)
	if err != nil {
		return err
	}
	var r struct {
		Success *bool `json:"success"`
	}
	if json.Unmarshal(raw, &r) == nil && r.Success != nil && !*r.Success {
		return &connector.ActionError{Code: protocol.CodeBusy, Msg: command + " refused by the controller"}
	}
	return nil
}

// Rename stores the new name and room in the Z-Wave JS cache of the node.
func (b *Bridge) Rename(local, name, room string) {
	id, ep, ok := parseLocal(local)
	if !ok || ep >= 0 {
		return
	}
	b.mu.Lock()
	if n := b.nodes[id]; n != nil {
		n.Name, n.Location = name, room
	}
	b.mu.Unlock()
	go func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		b.call(c, "node.set_name", map[string]any{"nodeId": id, "name": name, "updateCC": false})
		if room != "" {
			b.call(c, "node.set_location", map[string]any{"nodeId": id, "location": room, "updateCC": false})
		}
	}()
}

// Remove is called when a device is deleted in Ion. A device that still
// answers must be excluded (button on the device); a dead one is removed
// from the controller.
func (b *Bridge) Remove(local string) {
	id, ep, ok := parseLocal(local)
	if !ok || ep >= 0 {
		return
	}
	go func() { // the check pings the node: do not hold the MQTT handler
		c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if err := b.call(c, "controller.remove_failed_node", map[string]any{"nodeId": id}); err != nil {
			b.log.Warn("node not removed from the controller (it still answers: exclude it instead)", "node", id, "err", err)
			b.sink.Log("warn", fmt.Sprintf("Z-Wave : le nœud %d répond encore, il reviendra ; utilisez « Exclure » puis le bouton de l'appareil", id))
		}
	}()
}

// Action executes an Ion command.
func (b *Bridge) Action(ctx context.Context, local, cmd string, args map[string]any) error {
	if local == LocalController {
		return b.controllerAction(ctx, cmd, args)
	}
	id, ep, ok := parseLocal(local)
	if !ok {
		return &connector.ActionError{Code: protocol.CodeUnknownDevice, Msg: local}
	}
	b.mu.Lock()
	n := b.nodes[id]
	if n == nil {
		b.mu.Unlock()
		return &connector.ActionError{Code: protocol.CodeUnknownDevice, Msg: local}
	}
	eps := n.endpointsOf(ep)
	find := func(cc int, prop, key string) *Value {
		for _, e := range eps {
			if v := n.get(cc, e, prop, key); v != nil && v.Meta.Writeable {
				return v
			}
		}
		return nil
	}
	asleep := n.Status == 1
	cur := maps.Clone(b.sent[local])
	type write struct {
		v     *Value
		value any
		opts  map[string]any
	}
	var writes []write
	var invoke map[string]any
	bad := func(msg string) error { return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: msg} }
	var err error
	unknown := &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}

	switch cmd {
	case "onoff.on", "onoff.off", "onoff.toggle":
		on := cmd == "onoff.on"
		if cmd == "onoff.toggle" {
			was, _ := cur["onoff.on"].(bool)
			on = !was
		}
		if v := find(ccBinarySwitch, "targetValue", ""); v != nil {
			writes = append(writes, write{v: v, value: on})
		} else if v := find(ccMultilevel, "targetValue", ""); v != nil {
			writes = append(writes, write{v: v, value: map[bool]int64{true: 255, false: 0}[on]}) // 255 = previous level
		} else {
			err = unknown
		}
	case "level.set":
		v := find(ccMultilevel, "targetValue", "")
		p, ok := num(args["value"])
		switch {
		case v == nil:
			err = unknown
		case !ok:
			err = bad("value")
		default:
			w := write{v: v, value: level(p)}
			if t, ok := num(args["transition"]); ok && t >= 0 {
				w.opts = map[string]any{"transitionDuration": fmt.Sprintf("%ds", int(math.Round(t/1000)))}
			}
			writes = append(writes, w)
		}
	case "cover.open", "cover.close", "cover.set":
		v := find(ccMultilevel, "targetValue", "")
		target := map[string]float64{"cover.open": 99, "cover.close": 0}[cmd]
		if cmd == "cover.set" {
			p, ok := num(args["position"])
			if !ok {
				err = bad("position")
				break
			}
			target = float64(level(p))
		}
		if v == nil {
			err = unknown
		} else if err == nil {
			writes = append(writes, write{v: v, value: int64(target)})
		}
	case "cover.stop":
		if v := find(ccMultilevel, "targetValue", ""); v != nil {
			invoke = map[string]any{"nodeId": id, "endpoint": v.Endpoint, "commandClass": ccMultilevel, "methodName": "stopLevelChange", "args": []any{}}
		} else {
			err = unknown
		}
	case "lock.lock", "lock.unlock":
		if v := find(ccDoorLock, "targetMode", ""); v != nil {
			writes = append(writes, write{v: v, value: map[string]int64{"lock.lock": 255, "lock.unlock": 0}[cmd]})
		} else {
			err = unknown
		}
	case "thermostat.set":
		mode, _ := args["mode"].(string)
		if mode != "" {
			code := -1
			for k, m := range thermoModes {
				if m == mode {
					code = k
				}
			}
			v := find(ccThermoMode, "mode", "")
			if v == nil || code < 0 {
				err = bad("mode " + mode)
				break
			}
			writes = append(writes, write{v: v, value: int64(code)})
		}
		if t, ok := num(args["target"]); ok {
			m := mode
			if m == "" {
				m, _ = cur["thermostat.mode"].(string)
			}
			key := modeSetpoint[m]
			if key == "" {
				key = "1"
			}
			v := find(ccThermoSetp, "setpoint", key)
			if v == nil {
				v = find(ccThermoSetp, "setpoint", "1")
			}
			if v == nil {
				v = find(ccThermoSetp, "setpoint", "2")
			}
			if v == nil {
				err = unknown
				break
			}
			writes = append(writes, write{v: v, value: fromCelsius(t, v.Meta.Unit)})
		}
		if len(writes) == 0 && err == nil {
			err = bad("target or mode")
		}
	case "color.set":
		c, _ := args["value"].(map[string]any)
		h, okH := num(c["h"])
		s, okS := num(c["s"])
		if !okH || !okS {
			err = bad("colour needs h and s")
			break
		}
		r, g, bl := hsToRGB(h, s)
		if v := find(ccColor, "targetColor", ""); v != nil {
			writes = append(writes, write{v: v, value: map[string]any{"red": r, "green": g, "blue": bl, "warmWhite": 0, "coldWhite": 0}})
		} else if v := find(ccColor, "hexColor", ""); v != nil {
			writes = append(writes, write{v: v, value: fmt.Sprintf("%02x%02x%02x", r, g, bl)})
		} else {
			err = unknown
		}
	case CapNode + ".refresh":
		b.mu.Unlock()
		return b.call(ctx, "node.refresh_values", map[string]any{"nodeId": id})
	case CapNode + ".ping":
		b.mu.Unlock()
		cli := b.client()
		if cli == nil {
			return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: "Z-Wave JS Server not connected"}
		}
		raw, err := cli.Call(ctx, "node.ping", map[string]any{"nodeId": id})
		if err != nil {
			return err
		}
		var r struct {
			Responded bool `json:"responded"`
		}
		if json.Unmarshal(raw, &r) == nil && !r.Responded {
			return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: "no answer"}
		}
		return nil
	case CapNode + ".set_value":
		cc, okC := num(args["cc"])
		prop, _ := args["property"].(string)
		raw, _ := args["value"].(string)
		var val any
		if !okC || prop == "" || json.Unmarshal([]byte(raw), &val) != nil {
			err = bad("cc, property and a JSON value are needed")
			break
		}
		vid := ValueID{CC: int(cc), Property: prop}
		if p, e := strconv.Atoi(prop); e == nil {
			vid.Property = p // configuration parameters are numbers
		}
		if k, _ := args["key"].(string); k != "" {
			vid.PropertyKey = k
			if p, e := strconv.Atoi(k); e == nil {
				vid.PropertyKey = p
			}
		}
		if e, ok := num(args["endpoint"]); ok {
			vid.Endpoint = int(e)
		} else if len(eps) == 1 {
			vid.Endpoint = eps[0]
		}
		writes = append(writes, write{v: &Value{ValueID: vid}, value: val})
	default:
		err = unknown
	}
	b.mu.Unlock()
	if err != nil {
		return err
	}
	if invoke != nil {
		return b.call(ctx, "endpoint.invoke_cc_api", invoke)
	}
	for _, w := range writes {
		if asleep {
			// zwave-js queues the command until the device wakes up (minutes or
			// hours): do not hold the action until then.
			go func() {
				c, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
				defer cancel()
				if err := b.setValue(c, id, w.v.ValueID, w.value, w.opts); err != nil {
					b.log.Warn("queued command failed", "node", id, "err", err)
				}
			}()
			continue
		}
		if err := b.setValue(ctx, id, w.v.ValueID, w.value, w.opts); err != nil {
			return err
		}
	}
	return nil
}

// SetValueResult statuses (zwave-js SetValueStatus).
const (
	svNoDeviceSupport  = 0
	svFail             = 2
	svEndpointNotFound = 3
	svNotImplemented   = 4
	svInvalidValue     = 5
)

func (b *Bridge) setValue(ctx context.Context, nodeID int, vid ValueID, value any, opts map[string]any) error {
	cli := b.client()
	if cli == nil {
		return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: "Z-Wave JS Server not connected"}
	}
	vidm := map[string]any{"commandClass": vid.CC, "endpoint": vid.Endpoint, "property": vid.Property}
	if vid.PropertyKey != nil {
		vidm["propertyKey"] = vid.PropertyKey
	}
	args := map[string]any{"nodeId": nodeID, "valueId": vidm, "value": value}
	if opts != nil {
		args["options"] = opts
	}
	raw, err := cli.Call(ctx, "node.set_value", args)
	if err != nil {
		return err
	}
	var r struct {
		Result *struct {
			Status  int    `json:"status"`
			Message string `json:"message"`
		} `json:"result"`
		Success *bool `json:"success"`
	}
	json.Unmarshal(raw, &r)
	if r.Result != nil {
		switch r.Result.Status {
		case svInvalidValue:
			return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: r.Result.Message}
		case svNoDeviceSupport, svEndpointNotFound, svNotImplemented:
			return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: r.Result.Message}
		case svFail:
			return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: "the device did not confirm " + r.Result.Message}
		}
		return nil
	}
	if r.Success != nil && !*r.Success {
		return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: "the device did not confirm"}
	}
	return nil
}

func (b *Bridge) controllerAction(ctx context.Context, cmd string, args map[string]any) error {
	seconds := func() time.Duration {
		if s, ok := num(args["seconds"]); ok && s > 0 {
			return time.Duration(s) * time.Second
		}
		return time.Minute
	}
	switch strings.TrimPrefix(cmd, CapController+".") {
	case "include":
		return b.Pair(ctx, seconds())
	case "exclude":
		return b.exclude(ctx, seconds())
	case "stop":
		b.mu.Lock()
		if b.stopT != nil {
			b.stopT.Stop()
			b.stopT = nil
		}
		b.pairEnd = time.Time{}
		state, _ := b.ctrl["state"].(string)
		b.mu.Unlock()
		if state == "excluding" {
			return b.call(ctx, "controller.stop_exclusion", nil)
		}
		return b.call(ctx, "controller.stop_inclusion", nil)
	case "pin":
		pin, _ := args["pin"].(string)
		pin = strings.TrimSpace(pin)
		if len(pin) != 5 || strings.Trim(pin, "0123456789") != "" {
			return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: "the PIN is 5 digits"}
		}
		if err := b.call(ctx, "controller.validate_dsk_and_enter_pin", map[string]any{"pin": pin}); err != nil {
			return err
		}
		b.setCtrl(map[string]any{"dsk": ""})
		return nil
	case "provision":
		qr, _ := args["qr"].(string)
		qr = strings.TrimSpace(qr)
		if !strings.HasPrefix(qr, "90") || len(qr) < 52 {
			return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: "not a Z-Wave SmartStart QR code (90 followed by digits)"}
		}
		return b.call(ctx, "controller.provision_smart_start_node", map[string]any{"entry": qr})
	case "rebuild_routes":
		return b.call(ctx, "controller.begin_rebuilding_routes", nil)
	}
	return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
}
