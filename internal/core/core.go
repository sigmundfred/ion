// Package core wires the embedded broker, the device registry and action routing.
package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/sigmundfred/ion/internal/registry"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// AckGrace is added to an action's TTL before the core gives up waiting for its ack.
const AckGrace = 2 * time.Second

// Error codes produced by the core for node-level requests.
const (
	CodeUnknownNode = "unknown_node"
	CodeNoPairing   = "no_pairing"
	CodeNoStop      = "no_stop"
)

// ActionError is returned when an action is refused or fails.
type ActionError struct {
	Code string
	Msg  string
}

func (e *ActionError) Error() string {
	if e.Msg == "" {
		return e.Code
	}
	return e.Code + ": " + e.Msg
}

// Core is the running orchestrator.
type Core struct {
	Topics   protocol.Topics
	Registry *registry.Registry
	log      *slog.Logger
	srv      *mqtt.Server

	inbox chan inbound

	subMu sync.RWMutex
	subs  map[int]chan registry.Event
	nextS int

	ackMu   sync.Mutex
	pending map[protocol.ID]chan *protocol.Message
}

type inbound struct {
	topic   string
	payload []byte
}

// New creates a core on top of a started broker (Options.InlineClient must be true).
func New(srv *mqtt.Server, topics protocol.Topics, log *slog.Logger) *Core {
	if log == nil {
		log = slog.Default()
	}
	return &Core{
		Topics:   topics,
		Registry: registry.New(),
		log:      log.With("component", "core"),
		srv:      srv,
		inbox:    make(chan inbound, 1024),
		subs:     map[int]chan registry.Event{},
		pending:  map[protocol.ID]chan *protocol.Message{},
	}
}

// Run subscribes to the protocol topics and processes messages until ctx ends.
func (c *Core) Run(ctx context.Context) error {
	err := c.srv.Subscribe(c.Topics.All(), 1, func(_ *mqtt.Client, _ packets.Subscription, pk packets.Packet) {
		p := make([]byte, len(pk.Payload))
		copy(p, pk.Payload)
		select {
		case c.inbox <- inbound{pk.TopicName, p}:
		default:
			c.log.Warn("inbox full, message dropped", "topic", pk.TopicName)
		}
	})
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case in := <-c.inbox:
			c.handle(in.topic, in.payload)
		}
	}
}

// Subscribe returns a channel of core events and a function to cancel it.
func (c *Core) Subscribe(buf int) (<-chan registry.Event, func()) {
	ch := make(chan registry.Event, buf)
	c.subMu.Lock()
	id := c.nextS
	c.nextS++
	c.subs[id] = ch
	c.subMu.Unlock()
	return ch, func() {
		c.subMu.Lock()
		if _, ok := c.subs[id]; ok {
			delete(c.subs, id)
			close(ch)
		}
		c.subMu.Unlock()
	}
}

func (c *Core) emit(evs []registry.Event) {
	if len(evs) == 0 {
		return
	}
	c.subMu.RLock()
	defer c.subMu.RUnlock()
	for _, ev := range evs {
		c.log.Debug("event", "type", ev.Type, "dev", ev.Dev, "attr", ev.Attr, "value", ev.Value, "sig", ev.Sig)
		for _, ch := range c.subs {
			select {
			case ch <- ev:
			default:
				c.log.Warn("subscriber too slow, event dropped", "type", ev.Type)
			}
		}
	}
}

func (c *Core) handle(topic string, payload []byte) {
	p, err := c.Topics.Parse(topic)
	if err != nil {
		c.log.Debug("ignored topic", "topic", topic)
		return
	}
	switch p.Kind {
	case protocol.KAct:
		return // our own actions
	case protocol.KStatus:
		switch string(payload) {
		case "online":
			c.emit(c.Registry.SetStatus(p.Node, true))
		case "offline", "":
			c.emit(c.Registry.SetStatus(p.Node, false))
		default:
			c.log.Warn("bad status payload", "node", p.Node)
		}
		return
	}

	m, err := protocol.Decode(payload)
	if errors.Is(err, protocol.ErrEmpty) {
		if p.Kind == protocol.KMeta {
			c.emit(c.Registry.SetMeta(p.Device(), nil))
		}
		return
	}
	if err != nil {
		c.log.Warn("undecodable message", "topic", topic, "err", err)
		return
	}
	if p.Kind != protocol.KSys && m.Src != p.Node {
		c.log.Warn("src does not match topic, ignored", "topic", topic, "src", m.Src)
		return
	}
	switch p.Kind {
	case protocol.KManifest:
		c.emit(c.Registry.SetManifest(m))
	case protocol.KMeta:
		if m.Dev != p.Device() {
			c.log.Warn("dev does not match topic", "topic", topic, "dev", m.Dev)
			return
		}
		c.emit(c.Registry.SetMeta(m.Dev, m))
	case protocol.KState:
		c.emit(c.Registry.ApplyAttrs(p.Device(), m.State, m.TS))
		c.emit(c.Registry.MarkSeen(p.Device(), m.Seen))
	case protocol.KEvt:
		switch m.T {
		case protocol.TAttr:
			c.checkAttrs(p.Device(), m.Set)
			c.emit(c.Registry.ApplyAttrs(p.Device(), m.Set, m.TS))
			c.seenByEvent(p.Node, p.Device(), m.TS)
		case protocol.TSignal:
			ev := registry.Event{Type: registry.EvSignal, TS: m.TS, Node: p.Node, Dev: p.Device(), Sig: m.Sig, Data: m.Data}
			if obj := c.Registry.Canonical(ev.Dev); obj != ev.Dev {
				ev.Dev, ev.From = obj, p.Device()
			}
			c.emit([]registry.Event{ev})
			c.seenByEvent(p.Node, p.Device(), m.TS)
		}
	case protocol.KAck:
		c.ackMu.Lock()
		ch, ok := c.pending[m.Re]
		if ok {
			delete(c.pending, m.Re)
		}
		c.ackMu.Unlock()
		if ok {
			ch <- m
		}
	case protocol.KSys:
		if m.T == protocol.TLog {
			c.log.Info("node log", "node", p.Node, "level", m.Level, "msg", m.Msg)
		}
	}
}

// seenByEvent dates the last reception of a device from its events, for the
// nodes that do not report it themselves (dongle, ESP32 component): those
// send an event only when they hear from the device. Nodes built on the Go
// SDK declare "seen" and give it in their state, events or not.
func (c *Core) seenByEvent(node, dev string, ts int64) {
	if n, ok := c.Registry.Node(node); ok && n.HasFeature("seen") {
		return
	}
	c.emit(c.Registry.MarkSeen(dev, ts))
}

func (c *Core) checkAttrs(dev string, set map[string]any) {
	d, ok := c.Registry.Device(dev)
	if !ok {
		return
	}
	for k, v := range set {
		capName, attr, ok := protocol.SplitPath(k)
		if !ok {
			c.log.Warn("bad attribute path", "dev", dev, "attr", k)
			continue
		}
		cd, ok := d.Caps[capName]
		if !ok {
			continue
		}
		if t, ok := cd.Attrs[attr]; ok {
			if err := protocol.CheckValue(t, v); err != nil {
				c.log.Warn("attribute does not match its type", "dev", dev, "attr", k, "err", err)
			}
		}
	}
}

// Send validates and publishes an action, then waits for its ack.
func (c *Core) Send(ctx context.Context, dev, cmd string, args map[string]any, ttl time.Duration) error {
	_, err := c.SendResult(ctx, dev, cmd, args, ttl)
	return err
}

// SendResult is Send that also returns the optional result carried by the ack.
func (c *Core) SendResult(ctx context.Context, dev, cmd string, args map[string]any, ttl time.Duration) (map[string]any, error) {
	d, ok := c.Registry.Device(dev)
	if !ok {
		return nil, &ActionError{Code: protocol.CodeUnknownDevice, Msg: dev}
	}
	capName, name, ok := protocol.SplitPath(cmd)
	if !ok {
		return nil, &ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
	}
	cd, ok := d.Caps[capName]
	if !ok {
		return nil, &ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
	}
	decl, ok := cd.Cmds[name]
	if !ok {
		return nil, &ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
	}
	for k, v := range args {
		args[k] = protocol.NormaliseValue(v)
	}
	if err := protocol.CheckArgs(decl, args); err != nil {
		return nil, &ActionError{Code: protocol.CodeBadArgs, Msg: err.Error()}
	}
	// A merged object sends each command to the technical device that brings
	// its capability.
	target, node, ok := c.Registry.Owner(dev, capName)
	if !ok {
		target, node = d.ID, d.Node
	}
	if !c.Registry.NodeOnline(node) {
		return nil, &ActionError{Code: protocol.CodeUnreachable, Msg: "node " + node + " offline"}
	}
	if ttl <= 0 {
		ttl = protocol.DefaultTTL
	}
	ms := ttl.Milliseconds()
	m := protocol.New(protocol.TAction, "core")
	m.Dev, m.Cmd, m.Args, m.TTL = target, cmd, args, &ms

	ch := make(chan *protocol.Message, 1)
	c.ackMu.Lock()
	c.pending[m.ID] = ch
	c.ackMu.Unlock()
	defer func() {
		c.ackMu.Lock()
		delete(c.pending, m.ID)
		c.ackMu.Unlock()
	}()

	if err := c.srv.Publish(c.Topics.Act(node), protocol.Encode(m), false, 1); err != nil {
		return nil, &ActionError{Code: protocol.CodeInternal, Msg: err.Error()}
	}
	timer := time.NewTimer(ttl + AckGrace)
	defer timer.Stop()
	select {
	case ack := <-ch:
		switch ack.Status {
		case protocol.StatusOK:
			return ack.Result, nil
		case protocol.StatusExpired:
			return nil, &ActionError{Code: protocol.StatusExpired}
		default:
			return nil, &ActionError{Code: ack.Code, Msg: ack.Msg}
		}
	case <-timer.C:
		return nil, &ActionError{Code: protocol.CodeTimeout, Msg: fmt.Sprintf("no ack after %s", ttl+AckGrace)}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SendSys publishes a service message to a node.
func (c *Core) SendSys(node string, m *protocol.Message) error {
	m.Src = "core"
	return c.srv.Publish(c.Topics.Sys(node), protocol.Encode(m), false, 1)
}

// Sync asks a node to republish its manifest, metas and states.
func (c *Core) Sync(node string) error { return c.SendSys(node, protocol.New(protocol.TSync, "core")) }

// StopNode asks a node to exit (protocol message "stop"). The node must be
// online and declare the "stop" feature; it goes offline once it has exited.
func (c *Core) StopNode(node string) error {
	n, ok := c.Registry.Node(node)
	if !ok {
		return &ActionError{Code: CodeUnknownNode, Msg: node}
	}
	if !n.Online {
		return &ActionError{Code: protocol.CodeUnreachable, Msg: "node " + node + " offline"}
	}
	if !n.HasFeature("stop") {
		return &ActionError{Code: CodeNoStop, Msg: "node " + node + " cannot be stopped remotely"}
	}
	return c.SendSys(node, protocol.New(protocol.TStop, "core"))
}

// Notify sends an event produced outside of the protocol (e.g. a connector
// process started by the core) to the subscribers.
func (c *Core) Notify(ev registry.Event) {
	if ev.TS == 0 {
		ev.TS = time.Now().UnixMilli()
	}
	c.emit([]registry.Event{ev})
}

// Pair opens pairing on a node for d (d <= 0 closes it). The node must be
// known and online; a node whose manifest does not declare the "pairing"
// feature is refused.
func (c *Core) Pair(node string, d time.Duration) error {
	n, ok := c.Registry.Node(node)
	if !ok {
		return &ActionError{Code: CodeUnknownNode, Msg: node}
	}
	if !n.Online {
		return &ActionError{Code: protocol.CodeUnreachable, Msg: "node " + node + " offline"}
	}
	if !n.HasFeature("pairing") {
		return &ActionError{Code: CodeNoPairing, Msg: "node " + node + " does not support pairing"}
	}
	if d < 0 {
		d = 0
	}
	m := protocol.New(protocol.TPair, "core")
	ms := d.Milliseconds()
	m.Duration = &ms
	if err := c.SendSys(node, m); err != nil {
		return err
	}
	c.emit(c.Registry.SetPairing(node, d))
	return nil
}

// Touch tells subscribers that a device changed outside of its connector
// (e.g. the user renamed it).
func (c *Core) Touch(dev string) {
	node, _, _ := protocol.SplitDevice(dev)
	c.emit([]registry.Event{{Type: registry.EvDeviceUpdated, TS: time.Now().UnixMilli(), Node: node, Dev: dev}})
}

// SetGroups installs the merged objects (see registry.SetGroups) and tells
// subscribers which devices disappeared into an object or came out of it.
func (c *Core) SetGroups(groups map[string][]string) {
	before := map[string]string{}
	for _, d := range c.Registry.Devices() {
		for _, m := range d.Members {
			before[m.ID] = d.ID
		}
	}
	c.Registry.SetGroups(groups)
	after := map[string]string{}
	for _, d := range c.Registry.Devices() {
		for _, m := range d.Members {
			after[m.ID] = d.ID
		}
	}
	objs := map[string]bool{}
	var gone, back []string
	for id, obj := range after {
		if before[id] != obj {
			objs[obj] = true
			if id != obj {
				gone = append(gone, id)
			}
		}
	}
	for id, obj := range before {
		if after[id] != obj {
			objs[obj] = true
			if id != obj && after[id] == "" {
				back = append(back, id)
			}
			if after[id] != "" {
				objs[after[id]] = true
			}
		}
	}
	var updated []string
	for o := range objs {
		updated = append(updated, o)
	}
	c.emit(c.Registry.Regrouped(gone, back, updated))
}

// Rename asks a connector to rename a device (protocol "rename"). The API no
// longer uses it: names given by the user are kept by the core.
func (c *Core) Rename(dev, name, room string) error {
	node, _, ok := protocol.SplitDevice(dev)
	if !ok {
		return &ActionError{Code: protocol.CodeUnknownDevice, Msg: dev}
	}
	m := protocol.New(protocol.TRename, "core")
	m.Dev, m.Name, m.Room = dev, name, room
	return c.SendSys(node, m)
}

// Remove asks a node to forget a device.
func (c *Core) Remove(dev string) error {
	node, _, ok := protocol.SplitDevice(dev)
	if !ok {
		return &ActionError{Code: protocol.CodeUnknownDevice, Msg: dev}
	}
	m := protocol.New(protocol.TRemove, "core")
	m.Dev = dev
	return c.SendSys(node, m)
}
