package esphome

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sigmundfred/ion/internal/mdns"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// ServiceType is the DNS-SD type announced by ESPHome devices with the native API.
const ServiceType = "_esphomelib._tcp"

// Sink is the part of connector.Node the bridge uses (an interface for tests).
type Sink interface {
	AddDevice(d connector.Device)
	RemoveDevice(local string)
	SetAttrs(local string, set map[string]any)
	Signal(local, sig string, data map[string]any)
}

// Host is a device given by hand ("192.168.1.50", "salon.local:6053").
type Host struct {
	Addr string
	Key  string // optional encryption key of this device
}

// Options configures a Bridge.
type Options struct {
	Hosts           []Host
	Keys            map[string]string // encryption keys by device name (or address)
	DefaultKey      string            // key for the devices that announce encryption and have none in Keys
	Password        string            // legacy API password (api: password:)
	Ignore          []string          // device names to leave alone
	NoDiscovery     bool              // no mDNS
	DiscoverEvery   time.Duration     // mDNS query interval, default 1 min
	IncludeDisabled bool              // also expose the entities "disabled by default"
	DeviceLogs      int32             // forward the device logs at this level (1 error .. 5 debug), 0 = off
	Timezone        string            // POSIX TZ sent to devices asking the time; default: the local one
	ClientInfo      string
	Logger          *slog.Logger
}

// Bridge keeps one API connection per ESPHome device and exposes the
// devices as Ion devices.
type Bridge struct {
	opt  Options
	sink Sink
	log  *slog.Logger
	tz   string

	mu      sync.Mutex
	ctx     context.Context
	nodes   map[string]*node // by device name, or "@addr" for a host given by hand until connected
	byLocal map[string]*node // Ion local id -> node
}

// NewBridge returns a bridge publishing to sink.
func NewBridge(sink Sink, opt Options) *Bridge {
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if opt.DiscoverEvery <= 0 {
		opt.DiscoverEvery = time.Minute
	}
	if opt.ClientInfo == "" {
		opt.ClientInfo = "Ion"
	}
	tz := opt.Timezone
	if tz == "" {
		tz = LocalPOSIXTZ()
	}
	return &Bridge{opt: opt, sink: sink, log: opt.Logger, tz: tz, nodes: map[string]*node{}, byLocal: map[string]*node{}}
}

// Run connects to the devices until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	b.mu.Lock()
	b.ctx = ctx
	b.mu.Unlock()
	for _, h := range b.opt.Hosts {
		addr := withPort(h.Addr)
		n := b.newNode("@"+addr, "", addr)
		n.handKey = h.Key
		n.manual = true
		b.start(n)
	}
	if !b.opt.NoDiscovery {
		go mdns.Browse(ctx, ServiceType, b.opt.DiscoverEvery, b.onService, b.log)
	}
	<-ctx.Done()
	b.mu.Lock()
	nodes := make([]*node, 0, len(b.nodes))
	for _, n := range b.nodes {
		nodes = append(nodes, n)
	}
	b.mu.Unlock()
	for _, n := range nodes {
		n.mu.Lock()
		if n.conn != nil {
			n.conn.Close()
		}
		n.mu.Unlock()
	}
}

func withPort(addr string) string {
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr
	}
	return net.JoinHostPort(addr, strconv.Itoa(DefaultPort))
}

func (b *Bridge) ignored(name string) bool {
	for _, i := range b.opt.Ignore {
		if strings.EqualFold(i, name) {
			return true
		}
	}
	return false
}

// onService handles an mDNS answer.
func (b *Bridge) onService(s mdns.Service) {
	if s.Goodbye || s.Instance == "" || s.IP == nil || b.ignored(s.Instance) {
		return
	}
	port := s.Port
	if port == 0 {
		port = DefaultPort
	}
	addr := net.JoinHostPort(s.IP.String(), strconv.Itoa(int(port)))
	_, encrypted := s.TXT["api_encryption"]
	b.mu.Lock()
	n := b.nodes[s.Instance]
	if n == nil {
		for _, o := range b.nodes { // a host given by hand that is this device
			if o.manual && (o.addr == addr || o.name == s.Instance) {
				n = o
				break
			}
		}
	}
	isNew := n == nil
	if isNew {
		n = b.newNodeLocked(s.Instance, s.Instance, addr)
	}
	b.mu.Unlock()

	n.mu.Lock()
	changed := !n.manual && n.addr != addr
	if !n.manual {
		n.addr = addr
	}
	n.announced = encrypted
	if mac := s.TXT["mac"]; mac != "" {
		n.mdnsMAC = mac
	}
	connected := n.conn != nil
	n.mu.Unlock()
	if isNew {
		b.log.Info("ESPHome device found", "device", s.Instance, "addr", addr, "encrypted", encrypted,
			"version", s.TXT["version"], "friendly_name", s.TXT["friendly_name"])
		b.start(n)
		return
	}
	if !connected || changed {
		n.wake() // it just booted, or its address changed: retry now
	}
}

func (b *Bridge) newNode(id, name, addr string) *node {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.newNodeLocked(id, name, addr)
}

func (b *Bridge) newNodeLocked(id, name, addr string) *node {
	n := &node{b: b, id: id, name: name, addr: addr, kick: make(chan struct{}, 1), log: b.log.With("device", strings.TrimPrefix(id, "@"))}
	b.nodes[id] = n
	return n
}

func (b *Bridge) start(n *node) {
	b.mu.Lock()
	ctx := b.ctx
	b.mu.Unlock()
	go n.run(ctx)
}

// Devices returns a summary of the known ESPHome devices, for logs and -list.
func (b *Bridge) Devices() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, n := range b.nodes {
		n.mu.Lock()
		st := "offline"
		if n.conn != nil {
			st = fmt.Sprintf("online, %d entities", len(n.ents))
		}
		out = append(out, fmt.Sprintf("%s (%s): %s", strings.TrimPrefix(n.id, "@"), n.addr, st))
		n.mu.Unlock()
	}
	sort.Strings(out)
	return out
}

// node is one ESPHome device (one API connection).
type node struct {
	b    *Bridge
	id   string
	kick chan struct{}
	log  *slog.Logger

	mu        sync.Mutex
	name      string // device name, known from mDNS or after the first connection
	addr      string
	manual    bool
	handKey   string
	announced bool // mDNS says the API is encrypted
	plain     bool // the default key was refused: the device is not encrypted
	mdnsMAC   string
	conn      *Conn
	info      DeviceInfoResponse
	ents      map[uint32]*entity
	services  map[string]*ListEntitiesServicesResponse
	routes    map[string]map[string]*entity // Ion local -> capability -> entity
	locals    []string                      // declared Ion devices
	main      string
	lastErr   string
	asked     map[string]bool // HA states the device asked for, logged once
}

func (n *node) wake() {
	select {
	case n.kick <- struct{}{}:
	default:
	}
}

// key returns the encryption key to use and whether it was given for this device.
func (n *node) key() (string, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.handKey != "" {
		return n.handKey, true
	}
	for _, k := range []string{n.name, strings.TrimPrefix(n.id, "@"), n.addr} {
		if k == "" {
			continue
		}
		if key, ok := n.b.opt.Keys[k]; ok {
			return key, true
		}
		if host, _, err := net.SplitHostPort(k); err == nil {
			if key, ok := n.b.opt.Keys[host]; ok {
				return key, true
			}
		}
	}
	if n.plain || n.b.opt.DefaultKey == "" {
		return "", false
	}
	if n.announced || n.manual {
		return n.b.opt.DefaultKey, false
	}
	return "", false
}

func (n *node) run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		n.mu.Lock()
		addr, name, announced := n.addr, n.name, n.announced
		n.mu.Unlock()
		key, specific := n.key()
		if announced && key == "" {
			n.fail(fmt.Errorf("%w: add it to ESPHOME_KEYS (%s=<key>) or ESPHOME_KEY", ErrRequiresEncryption, name))
			if !n.sleep(ctx, 10*time.Minute) {
				return
			}
			continue
		}
		expected := ""
		if !n.manual {
			expected = name
		}
		c, err := Dial(ctx, addr, DialOptions{Key: key, Password: n.b.opt.Password, ClientInfo: n.b.opt.ClientInfo, ExpectedName: expected})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, ErrNotEncrypted) && key != "" && !specific {
				n.mu.Lock()
				n.plain = true
				n.mu.Unlock()
				n.log.Info("device not encrypted, connecting without the default key")
				continue
			}
			n.fail(err)
			if !n.sleep(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, time.Minute)
			continue
		}
		backoff = time.Second
		err = n.session(ctx, c)
		c.Close()
		n.offline()
		if ctx.Err() != nil {
			return
		}
		n.log.Warn("connection lost", "err", err)
		if !n.sleep(ctx, time.Second) {
			return
		}
	}
}

func (n *node) sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
	case <-n.kick:
	}
	return true
}

func (n *node) fail(err error) {
	n.mu.Lock()
	same := n.lastErr == err.Error()
	n.lastErr = err.Error()
	addr := n.addr
	n.mu.Unlock()
	if same {
		n.log.Debug("cannot connect", "addr", addr, "err", err)
	} else {
		n.log.Warn("cannot connect", "addr", addr, "err", err)
	}
}

// session lists the entities, declares the Ion devices and forwards states until the connection ends.
func (n *node) session(ctx context.Context, c *Conn) error {
	info := c.Info
	if err := c.Send(&ListEntitiesRequest{}); err != nil {
		return err
	}
	var ents []*entity
	var svcs []*ListEntitiesServicesResponse
	_ = c.nc.SetReadDeadline(time.Now().Add(30 * time.Second))
list:
	for {
		m, err := c.recvRaw()
		if err != nil {
			return fmt.Errorf("listing entities: %w", err)
		}
		switch m := m.(type) {
		case *ListEntitiesDoneResponse:
			break list
		case *ListEntitiesServicesResponse:
			svcs = append(svcs, m)
		case *PingRequest:
			_ = c.Send(&PingResponse{})
		default:
			if e, ok := entityOf(m); ok {
				ents = append(ents, e)
			}
		}
	}

	devs := n.layout(info, ents, svcs)
	n.mu.Lock()
	if n.name == "" && info.Name != "" {
		n.name = info.Name
		n.log = n.b.log.With("device", info.Name)
	}
	old := n.locals
	n.conn, n.info, n.lastErr = c, info, ""
	n.locals = nil
	for _, d := range devs {
		n.locals = append(n.locals, d.Local)
	}
	n.mu.Unlock()

	n.b.mu.Lock()
	for _, l := range old {
		if n.b.byLocal[l] == n {
			delete(n.b.byLocal, l)
		}
	}
	for _, d := range devs {
		n.b.byLocal[d.Local] = n
	}
	n.b.mu.Unlock()
	for _, l := range old {
		if !slices.ContainsFunc(devs, func(d connector.Device) bool { return d.Local == l }) {
			n.b.sink.RemoveDevice(l)
		}
	}
	for _, d := range devs {
		n.b.sink.AddDevice(d)
	}
	ip := ""
	if host, _, err := net.SplitHostPort(c.nc.RemoteAddr().String()); err == nil {
		ip = host
	}
	n.seen()
	for _, d := range devs {
		n.b.sink.SetAttrs(d.Local, map[string]any{CapNode + ".online": true, CapNode + ".version": info.ESPHomeVersion, CapNode + ".ip": ip})
	}
	n.log.Info("connected", "name", info.Name, "esphome", info.ESPHomeVersion, "model", info.Model,
		"entities", len(ents), "actions", len(svcs), "ion_devices", len(devs), "encrypted", c.ServerName != "" || c.ServerMAC != "")

	for _, m := range []any{&SubscribeStatesRequest{}, &SubscribeHomeassistantServicesRequest{}, &SubscribeHomeAssistantStatesRequest{}} {
		if err := c.Send(m); err != nil {
			return err
		}
	}
	if lv := n.b.opt.DeviceLogs; lv > 0 {
		_ = c.Send(&SubscribeLogsRequest{Level: lv})
	}
	for {
		m, err := c.Recv()
		if err != nil {
			return err
		}
		n.seen()
		n.handle(c, m)
	}
}

// seen dates the last reception for every Ion device of the board: they
// share its connection, so any message from it counts for all of them.
func (n *node) seen() {
	n.mu.Lock()
	locals := slices.Clone(n.locals)
	n.mu.Unlock()
	for _, l := range locals {
		connector.MarkSeen(n.b.sink, l)
	}
}

func (n *node) offline() {
	n.mu.Lock()
	n.conn = nil
	locals := slices.Clone(n.locals)
	n.mu.Unlock()
	for _, l := range locals {
		n.b.sink.SetAttrs(l, map[string]any{CapNode + ".online": false})
	}
}

func (n *node) handle(c *Conn, m any) {
	if key, ok := stateKey(m); ok {
		n.mu.Lock()
		e := n.ents[key]
		var prev any
		if e != nil {
			prev, e.last = e.last, m
		}
		n.mu.Unlock()
		if e == nil {
			return
		}
		n.report(e, prev, m)
		return
	}
	switch m := m.(type) {
	case *GetTimeRequest:
		_ = c.Send(&GetTimeResponse{EpochSeconds: uint32(time.Now().Unix()), Timezone: n.b.tz})
	case *HomeassistantActionRequest:
		n.haAction(c, m)
	case *SubscribeHomeAssistantStateResponse:
		n.mu.Lock()
		if n.asked == nil {
			n.asked = map[string]bool{}
		}
		first := !n.asked[m.EntityID+"|"+m.Attribute]
		n.asked[m.EntityID+"|"+m.Attribute] = true
		n.mu.Unlock()
		if first {
			n.log.Info("the device imports a Home Assistant state, which Ion does not provide", "entity_id", m.EntityID, "attribute", m.Attribute)
		}
	case *SubscribeLogsResponse:
		lv := slog.LevelInfo
		switch {
		case m.Level <= 1:
			lv = slog.LevelError
		case m.Level == 2:
			lv = slog.LevelWarn
		case m.Level >= 5:
			lv = slog.LevelDebug
		}
		n.log.Log(context.Background(), lv, "device log", "msg", strings.TrimSpace(stripANSI(string(m.Message))))
	case *ExecuteServiceResponse:
		if !m.Success {
			n.log.Warn("action failed on the device", "err", m.ErrorMessage)
		}
	}
}

// report publishes the attributes of a state message, and the signals of events.
func (n *node) report(e *entity, prev, m any) {
	if ev, ok := m.(*EventResponse); ok {
		n.b.sink.Signal(e.local, e.cap()+".fired", map[string]any{"type": ev.EventType})
		if e.claims["button.press"] {
			n.b.sink.Signal(e.local, "button.press", map[string]any{"button": int64(1), "kind": pressKind(ev.EventType)})
		}
		return
	}
	vendor, cat := attrsOf(e, m)
	set := make(map[string]any, len(vendor)+len(cat))
	for k, v := range vendor {
		set[e.cap()+"."+k] = v
	}
	for k, v := range cat {
		if e.claims[k] || e.claims[capOf(k)] {
			set[k] = v
		}
	}
	if len(set) > 0 {
		n.b.sink.SetAttrs(e.local, set)
	}
	if l, ok := m.(*LockStateResponse); ok && l.State == LockJammed {
		if p, ok := prev.(*LockStateResponse); !ok || p.State != LockJammed {
			n.b.sink.Signal(e.local, e.cap()+".jammed", nil)
			if e.claims["lock"] {
				n.b.sink.Signal(e.local, "lock.jammed", nil)
			}
		}
	}
}

func pressKind(t string) string {
	t = strings.ToLower(t)
	switch {
	case strings.Contains(t, "double"):
		return "double"
	case strings.Contains(t, "long") || strings.Contains(t, "hold"):
		return "long"
	}
	return "single"
}

// haAction forwards a homeassistant.action / homeassistant.event of the device as an Ion signal.
func (n *node) haAction(c *Conn, m *HomeassistantActionRequest) {
	data := map[string]string{}
	for _, kv := range m.Data {
		data[kv.Key] = kv.Value
	}
	for _, kv := range m.DataTemplate { // templates are not rendered: passed as written
		data[kv.Key] = kv.Value
	}
	js, _ := json.Marshal(data)
	n.mu.Lock()
	main := n.main
	n.mu.Unlock()
	if m.IsEvent {
		n.b.sink.Signal(main, CapHA+".event", map[string]any{"event": m.Service, "data": string(js)})
	} else {
		n.b.sink.Signal(main, CapHA+".action", map[string]any{"service": m.Service, "data": string(js)})
	}
	if m.CallID != 0 {
		_ = c.Send(&HomeassistantActionResponse{CallID: m.CallID, Success: true})
	}
}

// layout builds the Ion devices of a node: one per ESPHome device (the node
// and its sub-devices), and one per actuator when a device has several of the
// same kind (multi-relay board).
func (n *node) layout(info DeviceInfoResponse, all []*entity, svcs []*ListEntitiesServicesResponse) []connector.Device {
	base := localID(info.MACAddress)
	if base == "" {
		base = localID(n.mdnsMAC)
	}
	if base == "" {
		base = Slug(info.Name)
	}
	mac := normMAC(info.MACAddress)
	vendor, model := info.Manufacturer, info.Model
	if p, q, ok := strings.Cut(info.ProjectName, "."); ok {
		vendor, model = p, q
	}
	areas := map[uint32]string{}
	for _, a := range info.Areas {
		areas[a.AreaID] = a.Name
	}
	room := info.SuggestedArea
	if info.Area != nil && info.Area.Name != "" {
		room = info.Area.Name
	}
	name := info.FriendlyName
	if name == "" {
		name = info.Name
	}

	type group struct {
		dev  connector.Device
		ents []*entity
	}
	groups := map[uint32]*group{0: {dev: connector.Device{Local: base, Name: name, Room: room, Vendor: vendor, Model: model, MAC: mac}}}
	order := []uint32{0}
	for _, d := range info.Devices {
		if d.DeviceID == 0 {
			continue
		}
		groups[d.DeviceID] = &group{dev: connector.Device{Local: base + "-d" + strconv.FormatUint(uint64(d.DeviceID), 10),
			Name: d.Name, Room: areas[d.AreaID], Vendor: vendor, Model: model}}
		order = append(order, d.DeviceID)
	}

	ents := map[uint32]*entity{}
	routes := map[string]map[string]*entity{}
	var out []connector.Device
	nodeCap := protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{"online": tBool, "version": tString, "ip": tString}}
	reserved := map[string]bool{"node": true, "action": true, "ha": true}
	for _, e := range all {
		if e.kind == "camera" {
			n.log.Debug("camera entities are not supported", "entity", e.name)
			continue
		}
		if e.disabled && !n.b.opt.IncludeDisabled {
			continue
		}
		g := groups[e.deviceID]
		if g == nil {
			g = groups[0]
		}
		g.ents = append(g.ents, e)
	}
	for _, id := range order {
		g := groups[id]
		if id != 0 && len(g.ents) == 0 {
			continue
		}
		// capability names, unique on the device
		used := map[string]bool{}
		for _, e := range g.ents {
			s := Slug(e.objectID)
			if s == "" {
				s = Slug(e.name)
			}
			if s == "" {
				s = e.kind
			}
			if reserved[s] {
				s += "_" + e.kind
			}
			u := s
			for i := 2; used[u]; i++ {
				u = s + "_" + strconv.Itoa(i)
			}
			used[u] = true
			e.slug = u
			e.claims = map[string]bool{}
		}
		// split when two entities want the same primary capability
		count := map[string]int{}
		for _, e := range g.ents {
			for _, c := range catalogueOf(e) {
				if primaryCaps[c] {
					count[c]++
				}
			}
		}
		split := false
		for _, c := range count {
			split = split || c > 1
		}
		parent := g.dev
		parent.Caps = map[string]protocol.CapDecl{CapNode: nodeCap}
		routes[parent.Local] = map[string]*entity{}
		var children []connector.Device
		for _, e := range g.ents {
			cats := catalogueOf(e)
			isActuator := slices.ContainsFunc(cats, func(c string) bool { return primaryCaps[c] })
			dev := &parent
			if split && isActuator {
				child := connector.Device{Local: parent.Local + "-" + e.slug, Name: strings.TrimSpace(parent.Name + " " + e.name),
					Room: parent.Room, Vendor: vendor, Model: model, Caps: map[string]protocol.CapDecl{CapNode: nodeCap}}
				if e.name == "" {
					child.Name = parent.Name + " " + e.slug
				}
				routes[child.Local] = map[string]*entity{}
				children = append(children, child)
				dev = &children[len(children)-1]
			}
			e.local = dev.Local
			dev.Caps[e.cap()] = vendorCap(e)
			routes[dev.Local][e.cap()] = e
			for _, c := range cats {
				capName := capOf(c)
				if _, taken := dev.Caps[capName]; taken && routes[dev.Local][capName] != e {
					if !strings.Contains(c, ".") || claimedAttr(routes[dev.Local], c) {
						continue // first entity wins
					}
				}
				e.claims[c] = true
				if _, ok := dev.Caps[capName]; !ok {
					dev.Caps[capName] = catalogueDecl(capName, e)
				}
				if !strings.Contains(c, ".") || routes[dev.Local][capName] == nil {
					routes[dev.Local][capName] = e
				}
			}
			ents[e.key] = e
		}
		if id == 0 {
			if len(svcs) > 0 {
				parent.Caps[CapAction] = actionsCap(svcs)
			}
			parent.Caps[CapHA] = protocol.CapDecl{Signals: map[string]protocol.SignalDecl{
				"action": {Data: map[string]protocol.TypeDecl{"service": tString, "data": tString}},
				"event":  {Data: map[string]protocol.TypeDecl{"event": tString, "data": tString}},
			}}
		}
		if id == 0 || len(parent.Caps) > 1 || len(children) == 0 {
			out = append(out, parent)
		} else {
			delete(routes, parent.Local)
		}
		out = append(out, children...)
	}

	services := map[string]*ListEntitiesServicesResponse{}
	for _, s := range svcs {
		services[s.Name] = s
	}
	n.mu.Lock()
	n.ents, n.routes, n.services, n.main = ents, routes, services, base
	n.mu.Unlock()
	return out
}

// claimedAttr reports whether "cap.attr" is already fed by an entity of the device.
func claimedAttr(routes map[string]*entity, claim string) bool {
	for _, e := range routes {
		if e.claims[claim] {
			return true
		}
	}
	return false
}

func actionsCap(svcs []*ListEntitiesServicesResponse) protocol.CapDecl {
	c := protocol.CapDecl{Cmds: map[string]protocol.CmdDecl{}}
	for _, s := range svcs {
		cmd := protocol.CmdDecl{Args: map[string]protocol.TypeDecl{}}
		for _, a := range s.Args {
			var t protocol.TypeDecl
			switch a.Type {
			case ArgBool:
				t = tBool
			case ArgInt:
				t = protocol.TypeDecl{Type: "int"}
			case ArgFloat:
				t = protocol.TypeDecl{Type: "float"}
			default: // string, and arrays written "1,2,3"
				t = tString
			}
			cmd.Args[a.Name] = t
			if !a.Optional {
				cmd.Required = append(cmd.Required, a.Name)
			}
		}
		c.Cmds[s.Name] = cmd
	}
	return c
}

func localID(mac string) string {
	m := strings.ToLower(strings.NewReplacer(":", "", "-", "").Replace(strings.TrimSpace(mac)))
	if len(m) != 12 {
		return ""
	}
	return m
}

func normMAC(mac string) string {
	m := localID(mac)
	if m == "" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < 12; i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(m[i : i+2])
	}
	return b.String()
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < '@' || s[j] > '~') {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func epochString(sec uint32) string {
	return time.Unix(int64(sec), 0).Format(time.RFC3339)
}

// LocalPOSIXTZ returns the POSIX TZ string of the local time zone (the footer
// of the TZif file), e.g. "CET-1CEST,M3.5.0,M10.5.0/3", or "UTC0".
func LocalPOSIXTZ() string {
	paths := []string{"/etc/localtime"}
	if tz := os.Getenv("TZ"); tz != "" {
		if strings.Contains(tz, ",") || !strings.Contains(tz, "/") {
			return strings.TrimPrefix(tz, ":")
		}
		paths = append([]string{"/usr/share/zoneinfo/" + strings.TrimPrefix(tz, ":"), "/var/db/timezone/zoneinfo/" + strings.TrimPrefix(tz, ":")}, paths...)
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil || len(b) < 5 || string(b[:4]) != "TZif" || b[4] < '2' {
			continue
		}
		s := strings.TrimRight(string(b), "\n")
		if i := strings.LastIndexByte(s, '\n'); i >= 0 && i+1 < len(s) {
			return s[i+1:]
		}
	}
	_, off := time.Now().Zone()
	if off == 0 {
		return "UTC0"
	}
	// fixed offset, POSIX sign is inverted
	sign := "-"
	if off < 0 {
		sign, off = "", -off
	}
	return fmt.Sprintf("LOC%s%d:%02d", sign, off/3600, off%3600/60)
}

// --- actions ---

func badArgs(format string, a ...any) error {
	return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: fmt.Sprintf(format, a...)}
}

func unsupported(cmd string) error {
	return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd + " is not supported by this ESPHome entity"}
}

func num(args map[string]any, k string) (float64, bool) {
	switch v := args[k].(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	case int:
		return float64(v), true
	case float32:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

func str(args map[string]any, k string) (string, bool) {
	s, ok := args[k].(string)
	return s, ok
}

func boolean(args map[string]any, k string) (bool, bool) {
	b, ok := args[k].(bool)
	return b, ok
}

// Action executes an Ion command on the device that exposes local.
func (b *Bridge) Action(ctx context.Context, local, cmd string, args map[string]any) error {
	b.mu.Lock()
	n := b.byLocal[local]
	b.mu.Unlock()
	if n == nil {
		return &connector.ActionError{Code: protocol.CodeUnknownDevice, Msg: local}
	}
	capName, name, ok := protocol.SplitPath(cmd)
	if !ok {
		return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
	}
	if args == nil {
		args = map[string]any{}
	}
	n.mu.Lock()
	c := n.conn
	e := n.routes[local][capName]
	svc := n.services[name]
	n.mu.Unlock()
	if c == nil {
		return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: "ESPHome device offline"}
	}
	if capName == CapAction {
		if svc == nil {
			return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
		}
		req, err := serviceRequest(svc, args)
		if err != nil {
			return err
		}
		return c.Send(req)
	}
	if e == nil {
		return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
	}
	n.mu.Lock()
	last := e.last
	n.mu.Unlock()
	req, err := command(e, last, capName, name, args)
	if err != nil {
		return err
	}
	return c.Send(req)
}

func serviceRequest(s *ListEntitiesServicesResponse, args map[string]any) (*ExecuteServiceRequest, error) {
	req := &ExecuteServiceRequest{Key: s.Key}
	for _, a := range s.Args {
		var v ExecuteServiceArgument
		_, present := args[a.Name]
		if !present && !a.Optional {
			return nil, badArgs("missing argument %q", a.Name)
		}
		if present {
			switch a.Type {
			case ArgBool:
				x, ok := boolean(args, a.Name)
				if !ok {
					return nil, badArgs("%s: expected a boolean", a.Name)
				}
				v.Bool = x
			case ArgInt:
				x, ok := num(args, a.Name)
				if !ok {
					return nil, badArgs("%s: expected an integer", a.Name)
				}
				v.Int, v.LegacyInt = int32(x), int32(x)
			case ArgFloat:
				x, ok := num(args, a.Name)
				if !ok {
					return nil, badArgs("%s: expected a number", a.Name)
				}
				v.Float = float32(x)
			case ArgString:
				x, ok := str(args, a.Name)
				if !ok {
					x = fmt.Sprint(args[a.Name])
				}
				v.String = x
			default:
				items := listArg(args[a.Name])
				for _, it := range items {
					switch a.Type {
					case ArgBoolArray:
						bv, err := strconv.ParseBool(it)
						if err != nil {
							return nil, badArgs("%s: %q is not a boolean", a.Name, it)
						}
						v.BoolArray = append(v.BoolArray, bv)
					case ArgIntArray:
						iv, err := strconv.ParseInt(it, 10, 32)
						if err != nil {
							return nil, badArgs("%s: %q is not an integer", a.Name, it)
						}
						v.IntArray = append(v.IntArray, int32(iv))
					case ArgFloatArray:
						fv, err := strconv.ParseFloat(it, 32)
						if err != nil {
							return nil, badArgs("%s: %q is not a number", a.Name, it)
						}
						v.FloatArray = append(v.FloatArray, float32(fv))
					default:
						v.StringArray = append(v.StringArray, it)
					}
				}
			}
		}
		req.Args = append(req.Args, v)
	}
	return req, nil
}

// listArg accepts "1,2,3", a JSON array written as a string, or a list.
func listArg(v any) []string {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, i := range x {
			out = append(out, fmt.Sprint(i))
		}
		return out
	case string:
		s := strings.TrimSpace(x)
		if strings.HasPrefix(s, "[") {
			var arr []any
			if json.Unmarshal([]byte(s), &arr) == nil {
				return listArg(arr)
			}
		}
		if s == "" {
			return nil
		}
		parts := strings.Split(s, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts
	}
	return nil
}

// isOn returns the last on/off state of an entity.
func isOn(last any) bool {
	switch s := last.(type) {
	case *SwitchStateResponse:
		return s.State
	case *LightStateResponse:
		return s.State
	case *FanStateResponse:
		return s.State
	case *SirenStateResponse:
		return s.State
	}
	return false
}

// command builds the API request of an Ion command on entity e.
// capName is the capability used: the vendor one or a catalogue one.
func command(e *entity, last any, capName, name string, args map[string]any) (any, error) {
	vendor := capName == e.cap()
	full := capName + "." + name
	onoff := func(on bool) (any, error) {
		switch e.kind {
		case "switch":
			return &SwitchCommandRequest{Key: e.key, State: on}, nil
		case "light":
			return &LightCommandRequest{Key: e.key, HasState: true, State: on}, nil
		case "fan":
			return &FanCommandRequest{Key: e.key, HasState: true, State: on}, nil
		case "siren":
			return &SirenCommandRequest{Key: e.key, HasState: true, State: on}, nil
		}
		return nil, unsupported(full)
	}
	if (vendor || capName == "onoff") && (name == "on" || name == "off" || name == "toggle") &&
		(e.kind == "switch" || e.kind == "light" || e.kind == "fan" || e.kind == "siren") {
		on := name == "on" || (name == "toggle" && !isOn(last))
		if e.kind == "siren" && vendor && name == "on" {
			return sirenOn(e, args)
		}
		return onoff(on)
	}

	switch e.kind {
	case "light":
		return lightCommand(e, capName, name, args, vendor)
	case "fan":
		if vendor && name == "set" {
			r := &FanCommandRequest{Key: e.key}
			if v, ok := num(args, "speed"); ok {
				if v <= 0 {
					r.HasState, r.State = true, false
				} else {
					r.HasState, r.State, r.HasSpeedLevel, r.SpeedLevel = true, true, true, int32(math.Round(v))
				}
			}
			if v, ok := boolean(args, "oscillating"); ok {
				r.HasOscillating, r.Oscillating = true, v
			}
			if v, ok := str(args, "direction"); ok {
				r.HasDirection = true
				if v == "reverse" {
					r.Direction = 1
				}
			}
			if v, ok := str(args, "preset"); ok {
				r.HasPresetMode, r.PresetMode = true, v
			}
			return r, nil
		}
	case "cover":
		if vendor || capName == "cover" {
			r := &CoverCommandRequest{Key: e.key}
			switch name {
			case "open":
				r.HasPosition, r.Position = true, 1
			case "close":
				r.HasPosition, r.Position = true, 0
			case "stop":
				r.Stop = true
			case "set":
				if v, ok := num(args, "position"); ok {
					r.HasPosition, r.Position = true, float32(v/100)
				}
				if v, ok := num(args, "tilt"); ok {
					r.HasTilt, r.Tilt = true, float32(v/100)
				}
				if !r.HasPosition && !r.HasTilt {
					return nil, badArgs("position or tilt expected")
				}
			default:
				return nil, unsupported(full)
			}
			return r, nil
		}
	case "valve":
		r := &ValveCommandRequest{Key: e.key}
		switch name {
		case "open":
			r.HasPosition, r.Position = true, 1
		case "close":
			r.HasPosition, r.Position = true, 0
		case "stop":
			r.Stop = true
		case "set":
			v, ok := num(args, "position")
			if !ok {
				return nil, badArgs("position expected")
			}
			r.HasPosition, r.Position = true, float32(v/100)
		default:
			return nil, unsupported(full)
		}
		return r, nil
	case "lock":
		r := &LockCommandRequest{Key: e.key}
		switch name {
		case "lock":
			r.Command = 1
		case "unlock":
			r.Command = 0
		case "open":
			r.Command = 2
		default:
			return nil, unsupported(full)
		}
		if code, ok := str(args, "code"); ok && code != "" {
			r.HasCode, r.Code = true, code
		}
		return r, nil
	case "climate":
		if name == "set" {
			return climateCommand(e, last, args, vendor)
		}
	case "number":
		if name == "set" {
			v, ok := num(args, "value")
			if !ok {
				return nil, badArgs("value expected")
			}
			return &NumberCommandRequest{Key: e.key, State: float32(v)}, nil
		}
	case "select":
		if name == "set" {
			v, ok := str(args, "value")
			if !ok {
				return nil, badArgs("value expected")
			}
			return &SelectCommandRequest{Key: e.key, State: v}, nil
		}
	case "text":
		if name == "set" {
			v, ok := str(args, "value")
			if !ok {
				return nil, badArgs("value expected")
			}
			return &TextCommandRequest{Key: e.key, State: v}, nil
		}
	case "button":
		if name == "press" {
			return &ButtonCommandRequest{Key: e.key}, nil
		}
	case "media_player":
		return mediaCommand(e, last, capName, name, args, vendor)
	case "alarm_control_panel":
		cmds := map[string]int32{"disarm": 0, "arm_away": 1, "arm_home": 2, "arm_night": 3, "arm_vacation": 4, "arm_custom_bypass": 5, "trigger": 6}
		if c, ok := cmds[name]; ok {
			code, _ := str(args, "code")
			return &AlarmControlPanelCommandRequest{Key: e.key, Command: c, Code: code}, nil
		}
	case "date", "time", "datetime":
		if name == "set" {
			return dateCommand(e, args)
		}
	case "update":
		switch name {
		case "install":
			return &UpdateCommandRequest{Key: e.key, Command: 1}, nil
		case "check":
			return &UpdateCommandRequest{Key: e.key, Command: 2}, nil
		}
	}
	return nil, unsupported(full)
}

func sirenOn(e *entity, args map[string]any) (any, error) {
	r := &SirenCommandRequest{Key: e.key, HasState: true, State: true}
	if v, ok := str(args, "tone"); ok {
		r.HasTone, r.Tone = true, v
	}
	if v, ok := num(args, "duration"); ok {
		r.HasDuration, r.Duration = true, uint32(math.Max(0, v))
	}
	if v, ok := num(args, "volume"); ok {
		r.HasVolume, r.Volume = true, float32(v/100)
	}
	return r, nil
}

func colorArgs(r *LightCommandRequest, v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return badArgs("color must be {h,s} or {ct}")
	}
	if ct, ok := num(m, "ct"); ok {
		r.HasColorTemp, r.ColorTemp = true, float32(ct)
		return nil
	}
	h, okh := num(m, "h")
	s, oks := num(m, "s")
	if !okh || !oks {
		return badArgs("color must be {h,s} or {ct}")
	}
	red, green, blue := hsToRGB(h, s)
	r.HasRGB, r.Red, r.Green, r.Blue = true, float32(red), float32(green), float32(blue)
	r.HasColorBrightness, r.ColorBrightness = true, 1
	return nil
}

func lightCommand(e *entity, capName, name string, args map[string]any, vendor bool) (any, error) {
	r := &LightCommandRequest{Key: e.key, HasState: true, State: true}
	if v, ok := num(args, "transition"); ok {
		r.HasTransition, r.Transition = true, uint32(math.Max(0, v))
	}
	switch {
	case capName == "level" && name == "set":
		v, _ := num(args, "value")
		if v <= 0 {
			r.State = false
		} else {
			r.HasBrightness, r.Brightness = true, float32(v/100)
		}
	case capName == "color" && name == "set":
		if err := colorArgs(r, args["value"]); err != nil {
			return nil, err
		}
	case vendor && name == "set":
		if v, ok := num(args, "brightness"); ok {
			if v <= 0 {
				r.State = false
			} else {
				r.HasBrightness, r.Brightness = true, float32(v/100)
			}
		}
		if v, ok := args["color"]; ok {
			if err := colorArgs(r, v); err != nil {
				return nil, err
			}
		}
		if v, ok := num(args, "ct"); ok {
			r.HasColorTemp, r.ColorTemp = true, float32(v)
		}
		if v, ok := str(args, "effect"); ok {
			r.HasEffect, r.Effect = true, v
		}
		if v, ok := num(args, "flash"); ok {
			r.HasFlashLength, r.FlashLength = true, uint32(math.Max(0, v))
		}
	default:
		return nil, unsupported(capName + "." + name)
	}
	return r, nil
}

func climateCommand(e *entity, last any, args map[string]any, vendor bool) (any, error) {
	info := e.info.(*ListEntitiesClimateResponse)
	r := &ClimateCommandRequest{Key: e.key}
	unit := []string{"°C", "°F", "K"}[info.TemperatureUnit%3]
	fromC := func(c float64) float32 {
		switch unit {
		case "°F":
			return float32(c*9/5 + 32)
		case "K":
			return float32(c + 273.15)
		}
		return float32(c)
	}
	if !vendor { // thermostat.set {target, mode}
		if v, ok := num(args, "target"); ok {
			r.HasTargetTemp, r.TargetTemp = true, fromC(v)
		}
		if m, ok := str(args, "mode"); ok {
			cur, _ := last.(*ClimateStateResponse)
			switch m {
			case "eco":
				r.HasPreset, r.Preset = true, 5
				if cur != nil && cur.Mode == 0 {
					r.HasMode, r.Mode = true, 3 // eco implies heating when the device is off
				}
			default:
				mode, ok := climateModeFor(info, m)
				if !ok {
					return nil, badArgs("mode %q is not supported by this device", m)
				}
				r.HasMode, r.Mode = true, mode
				if cur != nil && cur.Preset == 5 && slices.Contains(info.Presets, 0) {
					r.HasPreset, r.Preset = true, 0
				}
			}
		}
		return r, nil
	}
	if m, ok := str(args, "mode"); ok {
		i, ok := enumIndex(climateModes, m)
		if !ok {
			return nil, badArgs("unknown mode %q", m)
		}
		r.HasMode, r.Mode = true, i
	}
	if v, ok := num(args, "target"); ok {
		r.HasTargetTemp, r.TargetTemp = true, float32(v)
	}
	if v, ok := num(args, "target_low"); ok {
		r.HasTargetTempLow, r.TargetTempLow = true, float32(v)
	}
	if v, ok := num(args, "target_high"); ok {
		r.HasTargetTempHigh, r.TargetTempHigh = true, float32(v)
	}
	if v, ok := num(args, "target_humidity"); ok {
		r.HasTargetHumidity, r.TargetHumidity = true, float32(v)
	}
	if v, ok := str(args, "fan_mode"); ok {
		if i, ok := enumIndex(climateFans, v); ok && slices.Contains(info.FanModes, i) {
			r.HasFanMode, r.FanMode = true, i
		} else {
			r.HasCustomFanMode, r.CustomFanMode = true, v
		}
	}
	if v, ok := str(args, "swing_mode"); ok {
		i, ok := enumIndex(climateSwings, v)
		if !ok {
			return nil, badArgs("unknown swing mode %q", v)
		}
		r.HasSwingMode, r.SwingMode = true, i
	}
	if v, ok := str(args, "preset"); ok {
		if i, ok := enumIndex(climatePresets, v); ok && slices.Contains(info.Presets, i) {
			r.HasPreset, r.Preset = true, i
		} else {
			r.HasCustomPreset, r.CustomPreset = true, v
		}
	}
	return r, nil
}

// climateModeFor maps a thermostat mode of the catalogue to a mode the device supports.
func climateModeFor(info *ListEntitiesClimateResponse, m string) (int32, bool) {
	var want []int32
	switch m {
	case "off":
		want = []int32{0}
	case "heat":
		want = []int32{3}
	case "cool":
		want = []int32{2}
	case "auto":
		want = []int32{6, 1}
	}
	for _, w := range want {
		if slices.Contains(info.Modes, w) {
			return w, true
		}
	}
	return 0, false
}

func mediaCommand(e *entity, last any, capName, name string, args map[string]any, vendor bool) (any, error) {
	r := &MediaPlayerCommandRequest{Key: e.key}
	cmd := func(c int32) (any, error) { r.HasCommand, r.Command = true, c; return r, nil }
	if capName == "media" || vendor {
		switch name {
		case "play":
			return cmd(MediaCmdPlay)
		case "pause":
			return cmd(MediaCmdPause)
		case "stop":
			return cmd(MediaCmdStop)
		case "toggle":
			return cmd(MediaCmdToggle)
		}
	}
	if capName == "volume" || vendor {
		switch name {
		case "mute":
			return cmd(MediaCmdMute)
		case "unmute":
			return cmd(MediaCmdUnmute)
		case "set", "set_volume":
			v, ok := num(args, "value")
			if !ok {
				return nil, badArgs("value expected")
			}
			r.HasVolume, r.Volume = true, float32(math.Max(0, math.Min(100, v))/100)
			return r, nil
		case "step":
			d, ok := num(args, "delta")
			if !ok {
				return nil, badArgs("delta expected")
			}
			cur := 0.0
			if s, ok := last.(*MediaPlayerStateResponse); ok {
				cur = float64(s.Volume) * 100
			}
			r.HasVolume, r.Volume = true, float32(math.Max(0, math.Min(100, cur+d))/100)
			return r, nil
		}
	}
	if vendor {
		switch name {
		case "turn_on":
			return cmd(MediaCmdTurnOn)
		case "turn_off":
			return cmd(MediaCmdTurnOff)
		case "play_media":
			u, ok := str(args, "url")
			if !ok || u == "" {
				return nil, badArgs("url expected")
			}
			r.HasMediaURL, r.MediaURL = true, u
			if a, ok := boolean(args, "announce"); ok {
				r.HasAnnouncement, r.Announcement = true, a
			}
			return r, nil
		}
	}
	return nil, unsupported(capName + "." + name)
}

func dateCommand(e *entity, args map[string]any) (any, error) {
	s, ok := str(args, "value")
	if !ok {
		return nil, badArgs("value expected")
	}
	s = strings.TrimSpace(s)
	switch e.kind {
	case "date":
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			return nil, badArgs("date expected as 2026-12-31")
		}
		return &DateCommandRequest{Key: e.key, Year: uint32(t.Year()), Month: uint32(t.Month()), Day: uint32(t.Day())}, nil
	case "time":
		for _, f := range []string{"15:04:05", "15:04"} {
			if t, err := time.Parse(f, s); err == nil {
				return &TimeCommandRequest{Key: e.key, Hour: uint32(t.Hour()), Minute: uint32(t.Minute()), Second: uint32(t.Second())}, nil
			}
		}
		return nil, badArgs("time expected as 07:30 or 07:30:00")
	default:
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return &DateTimeCommandRequest{Key: e.key, EpochSeconds: uint32(t.Unix())}, nil
		}
		for _, f := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02 15:04"} {
			if t, err := time.ParseInLocation(f, s, time.Local); err == nil {
				return &DateTimeCommandRequest{Key: e.key, EpochSeconds: uint32(t.Unix())}, nil
			}
		}
		return nil, badArgs("date and time expected as 2026-12-31T07:30:00")
	}
}
