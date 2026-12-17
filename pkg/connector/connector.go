// Package connector is the Go SDK for writing Ion connectors (Zigbee, Tuya,
// Matter...). It implements the node side of the v1 protocol: presence with
// Last Will, manifest, device meta/state, events, actions and acks, and the
// service messages (sync, rename, remove, pair, stop).
package connector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/sigmundfred/ion/pkg/protocol"
)

// Device is a device exposed by the connector.
type Device struct {
	Local  string // protocol-local id, e.g. the Zigbee IEEE address; no '/', '+', '#' or '.'
	Name   string
	Room   string
	Vendor string
	Model  string
	MAC    string                      // network address if known: the core proposes to merge devices that share it
	Caps   map[string]protocol.CapDecl // empty CapDecl{} for catalogue capabilities
}

// ActionFunc executes an action. Returning an *ActionError sets its code in the ack;
// any other error is reported as "internal". It should return once the command
// has been handed to the device; the new state is reported with SetAttrs.
type ActionFunc func(ctx context.Context, local, cmd string, args map[string]any) error

// ResultActionFunc is an ActionFunc that may answer with a result, returned
// to the caller of the action only (the core never stores or broadcasts it).
type ResultActionFunc func(ctx context.Context, local, cmd string, args map[string]any) (map[string]any, error)

// ActionError carries an ack error code (protocol.Code*).
type ActionError struct{ Code, Msg string }

func (e *ActionError) Error() string { return e.Code + ": " + e.Msg }

// Config configures a connector.
type Config struct {
	Broker   string // e.g. "tcp://192.168.1.10:1883"
	NodeID   string // e.g. "mxq-salon"
	Password string // node password if the core uses an auth file
	Prefix   string // topic prefix, default "ion"
	Kind     string // connector kind, e.g. "zigbee"
	Version  string
	Features []string // "pairing", "ota"...
	OnAction ActionFunc
	// OnActionResult replaces OnAction for connectors whose commands answer
	// with data (e.g. a generated configuration).
	OnActionResult ResultActionFunc
	OnPair         func(d time.Duration)          // optional
	OnRemove       func(local string)             // optional: forget the device on the protocol side
	OnRename       func(local, name, room string) // optional: persist the new name
	// OnStop runs when the core asks the connector to stop (Ion UI, "Arrêter").
	// By default the process sends itself an interrupt, which the usual
	// signal.NotifyContext of a connector's main turns into a clean exit.
	OnStop func()
	// NoStop leaves the "stop" feature out of the manifest and ignores stop
	// requests (e.g. a connector that must never be stopped remotely).
	NoStop bool
	Logger *slog.Logger
}

// Node is a running connector.
type Node struct {
	cfg    Config
	topics protocol.Topics
	cli    paho.Client
	log    *slog.Logger

	mu      sync.Mutex
	devices map[string]*Device
	state   map[string]map[string]any
	queues  map[string]chan func()
	seen    map[string]int64       // last message received from each device (Unix ms)
	pubAt   map[string]time.Time   // last retained state publication per device
	seenDue map[string]*time.Timer // pending throttled publication of seen
}

// SeenEvery bounds how often Seen republishes a device's retained state: a
// device that talks every second costs one message per SeenEvery.
var SeenEvery = 15 * time.Second

// New prepares a connector; call Start to connect.
func New(cfg Config) (*Node, error) {
	if cfg.NodeID == "" || cfg.Broker == "" || cfg.Kind == "" {
		return nil, errors.New("connector: Broker, NodeID and Kind are required")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	n := &Node{cfg: cfg, topics: protocol.NewTopics(cfg.Prefix), log: cfg.Logger.With("node", cfg.NodeID),
		devices: map[string]*Device{}, state: map[string]map[string]any{}, queues: map[string]chan func(){},
		seen: map[string]int64{}, pubAt: map[string]time.Time{}, seenDue: map[string]*time.Timer{}}
	o := paho.NewClientOptions().
		AddBroker(cfg.Broker).
		SetClientID(n.topics.ClientID(cfg.NodeID)).
		SetUsername(cfg.NodeID).
		SetPassword(cfg.Password).
		SetCleanSession(true).
		SetKeepAlive(30*time.Second).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(2*time.Second).
		SetMaxReconnectInterval(30*time.Second).
		SetWill(n.topics.Status(cfg.NodeID), "offline", 1, true).
		SetOnConnectHandler(func(paho.Client) { n.onConnect() })
	n.cli = paho.NewClient(o)
	return n, nil
}

// Start connects to the broker. It returns once the first connection succeeds or ctx ends.
func (n *Node) Start(ctx context.Context) error {
	tok := n.cli.Connect()
	select {
	case <-tok.Done():
		return tok.Error()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop publishes "offline" and disconnects.
func (n *Node) Stop() {
	if n.cli.IsConnected() {
		n.cli.Publish(n.topics.Status(n.cfg.NodeID), 1, true, "offline").WaitTimeout(2 * time.Second)
	}
	n.cli.Disconnect(500)
}

func (n *Node) id(local string) string { return n.cfg.NodeID + "." + local }

func (n *Node) publish(topic string, m *protocol.Message, qos byte, retain bool) {
	m.Src = n.cfg.NodeID
	n.cli.Publish(topic, qos, retain, protocol.Encode(m))
}

// onConnect runs the lifecycle steps 2 to 4 of the spec after every (re)connection.
func (n *Node) onConnect() {
	n.log.Info("connected to broker")
	n.cli.Subscribe(n.topics.Act(n.cfg.NodeID), 1, func(_ paho.Client, msg paho.Message) { n.onAction(msg.Payload()) })
	n.cli.Subscribe(n.topics.Sys(n.cfg.NodeID), 1, func(_ paho.Client, msg paho.Message) { n.onSys(msg.Payload()) })
	n.publishAll()
}

func (n *Node) publishAll() {
	m := protocol.New(protocol.TManifest, n.cfg.NodeID)
	feats := n.cfg.Features
	if !n.cfg.NoStop && !slices.Contains(feats, "stop") {
		feats = append(slices.Clone(feats), "stop")
	}
	if !slices.Contains(feats, "seen") {
		// The core then dates each device's last reception from the "seen"
		// field of its state only (see Seen), not from every event.
		feats = append(slices.Clone(feats), "seen")
	}
	m.Kind, m.Ver, m.Proto, m.Features = n.cfg.Kind, n.cfg.Version, []int{1}, feats
	m.Host = &protocol.Host{OS: runtime.GOOS, Arch: runtime.GOARCH}
	n.publish(n.topics.Manifest(n.cfg.NodeID), m, 1, true)
	n.cli.Publish(n.topics.Status(n.cfg.NodeID), 1, true, "online")
	n.mu.Lock()
	devs := make([]*Device, 0, len(n.devices))
	for _, d := range n.devices {
		devs = append(devs, d)
	}
	n.mu.Unlock()
	for _, d := range devs {
		n.publishMeta(d)
		n.publishState(d.Local)
	}
}

func (n *Node) publishMeta(d *Device) {
	m := protocol.New(protocol.TMeta, n.cfg.NodeID)
	m.Dev, m.Name, m.Room, m.Vendor, m.Model, m.Caps = n.id(d.Local), d.Name, d.Room, d.Vendor, d.Model, d.Caps
	m.MAC = d.MAC
	n.publish(n.topics.Meta(m.Dev), m, 1, true)
}

func (n *Node) publishState(local string) {
	n.mu.Lock()
	st := maps.Clone(n.state[local])
	seen := n.seen[local]
	if t := n.seenDue[local]; t != nil {
		t.Stop()
		delete(n.seenDue, local)
	}
	if len(st) == 0 && seen == 0 {
		n.mu.Unlock()
		return
	}
	n.pubAt[local] = time.Now()
	n.mu.Unlock()
	m := protocol.New(protocol.TState, n.cfg.NodeID)
	m.Dev, m.State, m.Seen = n.id(local), st, seen
	n.publish(n.topics.State(m.Dev), m, 0, true)
}

// Seen records that a message was just received from the device, even one
// that changes no value (a poll answer, a heartbeat, a repeated report). The
// core shows it as the device's last reception. Call it before SetAttrs so
// that the state SetAttrs publishes carries it; on its own it republishes the
// retained state at most once per SeenEvery (the last call is never lost).
// It is cheap: call it for every message.
func (n *Node) Seen(local string) {
	now := time.Now()
	n.mu.Lock()
	if _, ok := n.devices[local]; !ok && n.state[local] == nil {
		n.mu.Unlock()
		return
	}
	n.seen[local] = now.UnixMilli()
	// A short delay even when the last publication is old lets a SetAttrs
	// that follows carry the date in its own state publication.
	wait := max(SeenEvery-now.Sub(n.pubAt[local]), seenMerge)
	if n.seenDue[local] == nil {
		n.seenDue[local] = time.AfterFunc(wait, func() {
			if n.cli.IsConnected() {
				n.publishState(local)
			}
		})
	}
	n.mu.Unlock()
}

const seenMerge = 300 * time.Millisecond

// Seer is implemented by sinks that can date a device's last reception
// (*Node does). Bridges take narrower sink interfaces: MarkSeen calls Seen on
// those that have it, so test sinks need not implement it.
type Seer interface{ Seen(local string) }

// MarkSeen calls sink.Seen(local) if sink implements Seer.
func MarkSeen(sink any, local string) {
	if s, ok := sink.(Seer); ok {
		s.Seen(local)
	}
}

// AddDevice declares (or updates) a device and publishes its meta.
func (n *Node) AddDevice(d Device) {
	n.mu.Lock()
	n.devices[d.Local] = &d
	n.mu.Unlock()
	if n.cli.IsConnected() {
		n.publishMeta(&d)
	}
}

// RemoveDevice clears a device's retained meta and state.
func (n *Node) RemoveDevice(local string) {
	n.mu.Lock()
	delete(n.devices, local)
	delete(n.state, local)
	delete(n.seen, local)
	delete(n.pubAt, local)
	if t := n.seenDue[local]; t != nil {
		t.Stop()
		delete(n.seenDue, local)
	}
	n.mu.Unlock()
	dev := n.id(local)
	n.cli.Publish(n.topics.Meta(dev), 1, true, []byte{})
	n.cli.Publish(n.topics.State(dev), 1, true, []byte{})
}

// SetAttrs reports changed attribute values ("cap.attr": value).
func (n *Node) SetAttrs(local string, set map[string]any) {
	n.mu.Lock()
	st := n.state[local]
	if st == nil {
		st = map[string]any{}
		n.state[local] = st
	}
	actuator := false
	for k, v := range set {
		st[k] = v
		if c, _, ok := protocol.SplitPath(k); ok {
			if d := n.devices[local]; d != nil && len(protocol.ResolveCap(c, d.Caps[c]).Cmds) > 0 {
				actuator = true
			}
		}
	}
	n.mu.Unlock()
	m := protocol.New(protocol.TAttr, n.cfg.NodeID)
	m.Dev, m.Set = n.id(local), set
	qos := byte(0)
	if actuator {
		qos = 1
	}
	n.publish(n.topics.Evt(m.Dev), m, qos, false)
	n.publishState(local)
}

// Signal reports a stateless event, e.g. Signal(local, "button.press", {"button":1,"kind":"long"}).
func (n *Node) Signal(local, sig string, data map[string]any) {
	m := protocol.New(protocol.TSignal, n.cfg.NodeID)
	m.Dev, m.Sig, m.Data = n.id(local), sig, data
	n.publish(n.topics.Evt(m.Dev), m, 1, false)
}

// Log sends a log line to the core.
func (n *Node) Log(level, msg string) {
	m := protocol.New(protocol.TLog, n.cfg.NodeID)
	m.Level, m.Msg = level, msg
	n.publish(n.topics.Sys(n.cfg.NodeID), m, 1, false)
}

func (n *Node) ack(re protocol.ID, status, code, msg string) { n.ackResult(re, status, code, msg, nil) }

func (n *Node) ackResult(re protocol.ID, status, code, msg string, result map[string]any) {
	m := protocol.New(protocol.TAck, n.cfg.NodeID)
	m.Re, m.Status, m.Code, m.Msg, m.Result = re, status, code, msg, result
	n.publish(n.topics.Ack(n.cfg.NodeID), m, 1, false)
}

// onAction queues the action on its device so that actions run in order per device.
func (n *Node) onAction(payload []byte) {
	m, err := protocol.Decode(payload)
	if err != nil || m.T != protocol.TAction {
		n.log.Warn("bad action", "err", err)
		return
	}
	received := time.Now()
	node, local, ok := protocol.SplitDevice(m.Dev)
	n.mu.Lock()
	_, known := n.devices[local]
	q := n.queues[local]
	if known && q == nil {
		q = make(chan func(), 32)
		n.queues[local] = q
		go func() {
			for f := range q {
				f()
			}
		}()
	}
	n.mu.Unlock()
	if !ok || node != n.cfg.NodeID || !known {
		n.ack(m.ID, protocol.StatusError, protocol.CodeUnknownDevice, m.Dev)
		return
	}
	job := func() {
		ttl := m.TTLDuration()
		if time.Since(received) > ttl {
			n.ack(m.ID, protocol.StatusExpired, "", "")
			return
		}
		if n.cfg.OnAction == nil && n.cfg.OnActionResult == nil {
			n.ack(m.ID, protocol.StatusError, protocol.CodeUnknownCommand, "connector has no action handler")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), ttl)
		defer cancel()
		var res map[string]any
		var err error
		if n.cfg.OnActionResult != nil {
			res, err = n.cfg.OnActionResult(ctx, local, m.Cmd, m.Args)
		} else {
			err = n.cfg.OnAction(ctx, local, m.Cmd, m.Args)
		}
		var ae *ActionError
		switch {
		case err == nil:
			n.ackResult(m.ID, protocol.StatusOK, "", "", res)
		case errors.As(err, &ae):
			n.ack(m.ID, protocol.StatusError, ae.Code, ae.Msg)
		default:
			n.ack(m.ID, protocol.StatusError, protocol.CodeInternal, err.Error())
		}
	}
	select {
	case q <- job:
	default:
		n.ack(m.ID, protocol.StatusError, protocol.CodeBusy, "action queue full")
	}
}

func (n *Node) onSys(payload []byte) {
	m, err := protocol.Decode(payload)
	if err != nil || m.Src != "core" {
		return
	}
	switch m.T {
	case protocol.TSync:
		n.publishAll()
	case protocol.TPair:
		if n.cfg.OnPair != nil {
			var ms int64
			if m.Duration != nil {
				ms = *m.Duration
			}
			n.cfg.OnPair(time.Duration(ms) * time.Millisecond)
		}
	case protocol.TStop:
		if n.cfg.NoStop {
			return
		}
		n.log.Info("stop requested by the core")
		if n.cfg.OnStop != nil {
			go n.cfg.OnStop()
			return
		}
		go n.selfStop()
	case protocol.TRename, protocol.TRemove:
		_, local, ok := protocol.SplitDevice(m.Dev)
		n.mu.Lock()
		d := n.devices[local]
		n.mu.Unlock()
		if !ok || d == nil {
			return
		}
		if m.T == protocol.TRemove {
			if n.cfg.OnRemove != nil {
				n.cfg.OnRemove(local)
			}
			n.RemoveDevice(local)
			return
		}
		n.mu.Lock()
		if m.Name != "" {
			d.Name = m.Name
		}
		if m.Room != "" {
			d.Room = m.Room
		}
		cp := *d
		n.mu.Unlock()
		if n.cfg.OnRename != nil {
			n.cfg.OnRename(local, cp.Name, cp.Room)
		}
		n.publishMeta(&cp)
	default:
		n.log.Debug("ignored sys message", "t", m.T)
	}
}

// selfStop interrupts the process so that its main shuts down as on Ctrl-C.
// Where a process cannot signal itself (Windows), it disconnects and exits.
func (n *Node) selfStop() {
	if p, err := os.FindProcess(os.Getpid()); err == nil && p.Signal(os.Interrupt) == nil {
		return
	}
	n.Stop()
	os.Exit(0)
}

// String implements fmt.Stringer.
func (n *Node) String() string { return fmt.Sprintf("connector %s (%s)", n.cfg.NodeID, n.cfg.Kind) }
