package deco

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// Sink is the part of connector.Node the bridge uses (an interface for tests).
type Sink interface {
	AddDevice(d connector.Device)
	SetAttrs(local string, set map[string]any)
	Signal(local, sig string, data map[string]any)
}

// Options configures a Bridge.
type Options struct {
	Poll  time.Duration // polling interval, default 30s
	Track []string      // MAC addresses of the clients exposed as devices; empty = all
	// AwayDelay is how long a client must be missing before it is reported
	// away: phones drop their Wi-Fi while asleep. 0 = at once.
	AwayDelay time.Duration
	Logger    *slog.Logger
	Now       func() time.Time // for tests
}

// Bridge exposes the Deco units and their clients as Ion devices.
type Bridge struct {
	opt  Options
	cli  *Client
	sink Sink
	log  *slog.Logger

	mu      sync.Mutex
	units   map[string]*unit // by MAC
	master  string           // MAC of the main unit
	tracked map[string]bool  // empty = all clients
	known   map[string]*clientState
	primed  bool // a first client list was read: later arrivals are signalled
	fails   int  // consecutive polls without answer
	lastErr string
	last    map[string]map[string]any
}

type unit struct {
	MAC, Name, Model string
	raw              string // MAC as the Deco writes it, sent back as is
	Master, Online   bool
	meta             string
}

type client struct {
	MAC, Name, IP, Band, Deco string // Deco = MAC of the unit, "" if unknown
	Wired, Guest              bool
	Down, Up                  float64 // Mbit/s
}

type clientState struct {
	client
	connected, home bool
	missing         time.Time // first poll without it, zero while connected
	declared        bool
	declaredName    string
}

// NewBridge returns a bridge publishing to sink.
func NewBridge(cli *Client, sink Sink, opt Options) *Bridge {
	if opt.Poll <= 0 {
		opt.Poll = 30 * time.Second
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	b := &Bridge{opt: opt, cli: cli, sink: sink, log: opt.Logger, units: map[string]*unit{},
		tracked: map[string]bool{}, known: map[string]*clientState{}, last: map[string]map[string]any{}}
	for _, m := range opt.Track {
		if m = NormMAC(m); m != "" {
			b.tracked[m] = true
		}
	}
	return b
}

// Run polls the Deco until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	t := time.NewTicker(b.opt.Poll)
	defer t.Stop()
	for {
		b.Poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// UnitCaps returns the capabilities of a Deco; the main unit also carries the
// Internet link and the LAN counters.
func UnitCaps(master bool) map[string]protocol.CapDecl {
	str := protocol.TypeDecl{Type: "string"}
	boolean := protocol.TypeDecl{Type: "bool"}
	zero, hundred := 0.0, 100.0
	count := protocol.TypeDecl{Type: "int", Min: &zero}
	mbps := protocol.TypeDecl{Type: "float", Unit: "Mbit/s", Min: &zero}
	dev := protocol.CapDecl{
		Attrs: map[string]protocol.TypeDecl{
			"online":   boolean,
			"model":    str,
			"firmware": str,
			"hardware": str,
			"role":     str, // master, slave
			"ip":       str,
			"mac":      str,
			"clients":  count,
		},
		Cmds: map[string]protocol.CmdDecl{"reboot": {}},
	}
	caps := map[string]protocol.CapDecl{"x-deco.device": dev}
	if !master {
		dev.Attrs["signal_2g"] = protocol.TypeDecl{Type: "int"} // link to the mesh, level given by the Deco
		dev.Attrs["signal_5g"] = protocol.TypeDecl{Type: "int"}
		return caps
	}
	percent := protocol.TypeDecl{Type: "int", Unit: "%", Min: &zero, Max: &hundred}
	dev.Attrs["cpu"], dev.Attrs["memory"] = percent, percent
	hostData := map[string]protocol.TypeDecl{"mac": str, "name": str, "ip": str, "deco": str}
	caps["x-deco.wan"] = protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{
		"online": boolean, "ip": str, "link": str, "rx": mbps, "tx": mbps}}
	caps["x-deco.lan"] = protocol.CapDecl{
		Attrs:   map[string]protocol.TypeDecl{"hosts": count, "wifi": count, "ethernet": count, "guest": count},
		Signals: map[string]protocol.SignalDecl{"joined": {Data: hostData}, "left": {Data: hostData}},
	}
	return caps
}

// ClientCaps returns the capabilities of a client of the network.
func ClientCaps() map[string]protocol.CapDecl {
	str := protocol.TypeDecl{Type: "string"}
	boolean := protocol.TypeDecl{Type: "bool"}
	zero := 0.0
	mbps := protocol.TypeDecl{Type: "float", Unit: "Mbit/s", Min: &zero}
	return map[string]protocol.CapDecl{"x-deco.presence": {Attrs: map[string]protocol.TypeDecl{
		"home":      boolean, // connected, with AwayDelay
		"connected": boolean, // connected at the last poll, raw
		"wifi":      boolean,
		"guest":     boolean,
		"link":      str, // Ethernet, Wifi 2.4, Wifi 5, Wifi 6
		"ip":        str,
		"mac":       str,
		"hostname":  str,
		"deco":      str, // name of the unit it is connected to
		"rx":        mbps,
		"tx":        mbps,
	}}}
}

// Poll reads the units, the Internet link and the clients.
func (b *Bridge) Poll(ctx context.Context) {
	res, err := b.cli.Call(ctx, "device?form=device_list", "read", nil, false)
	if err != nil {
		b.failed(ctx, err)
		return
	}
	list, ok := res["device_list"].([]any)
	if !ok || len(list) == 0 {
		b.failed(ctx, errors.New("deco: empty device list"))
		return
	}
	b.mu.Lock()
	if b.lastErr != "" {
		b.log.Info("Deco answering again")
	}
	b.fails, b.lastErr = 0, ""
	b.mu.Unlock()

	b.pollUnits(list)
	b.pollWAN(ctx)
	b.pollClients(ctx)
}

// failed handles a poll without device list. Presences are left as they were.
func (b *Bridge) failed(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	b.mu.Lock()
	if msg := err.Error(); msg != b.lastErr {
		b.lastErr = msg
		if errors.Is(err, ErrBusy) {
			b.log.Info("leaving the Deco to the other session for a while", "err", err)
		} else {
			b.log.Warn("Deco poll failed", "url", b.cli.Base(), "err", err)
		}
	}
	down := false
	if !errors.Is(err, ErrBusy) && !errors.Is(err, ErrPassword) {
		b.fails++
		down = b.fails >= 2 // isolated timeouts are common on these routers
	}
	master := b.master
	b.mu.Unlock()
	if down && master != "" {
		b.report(localID(master), map[string]any{"x-deco.device.online": false})
	}
}

func (b *Bridge) pollUnits(list []any) {
	type update struct {
		u       unit
		declare bool
		set     map[string]any
	}
	var ups []update
	seen := map[string]bool{}
	b.mu.Lock()
	for _, d := range list {
		mac := NormMAC(Str(d, "mac"))
		if mac == "" {
			continue
		}
		seen[mac] = true
		u := b.units[mac]
		if u == nil {
			u = &unit{MAC: mac}
			b.units[mac] = u
		}
		u.raw, u.Name, u.Model = Str(d, "mac"), unitName(d), Str(d, "device_model")
		u.Master = Str(d, "role") == "master" || len(list) == 1
		u.Online = Str(d, "group_status") == "connected" || u.Master // the main unit answered
		if u.Master {
			b.master = mac
		}
		meta := u.Name + "|" + u.Model + "|" + Str(d, "role")
		set := map[string]any{"x-deco.device.online": u.Online, "x-deco.device.mac": mac}
		for attr, key := range map[string]string{"model": "device_model", "firmware": "software_ver",
			"hardware": "hardware_ver", "role": "role", "ip": "device_ip"} {
			if v := Str(d, key); v != "" {
				set["x-deco.device."+attr] = v
			}
		}
		if u.Master {
			if v := get(d, "inet_status"); v != nil {
				s, _ := v.(string)
				set["x-deco.wan.online"] = v == true || slices.Contains([]string{"online", "connected", "up"}, strings.ToLower(s))
			}
		} else {
			for attr, key := range map[string]string{"signal_2g": "band2_4", "signal_5g": "band5"} {
				if v, ok := Num(d, "signal_level", key); ok {
					set["x-deco.device."+attr] = int64(v)
				}
			}
		}
		ups = append(ups, update{*u, meta != u.meta, set})
		u.meta = meta
	}
	for mac, u := range b.units { // removed from the mesh, or long offline
		if !seen[mac] {
			u.Online = false
			ups = append(ups, update{*u, false, map[string]any{"x-deco.device.online": false}})
		}
	}
	b.mu.Unlock()
	for _, up := range ups {
		if up.declare {
			b.sink.AddDevice(connector.Device{Local: localID(up.u.MAC), Name: up.u.Name, Vendor: "TP-Link", MAC: up.u.MAC,
				Model: up.u.Model, Caps: UnitCaps(up.u.Master)})
		}
		if up.set["x-deco.device.online"] == true {
			connector.MarkSeen(b.sink, localID(up.u.MAC)) // answered, or reported connected by the main unit
		}
		b.report(localID(up.u.MAC), up.set)
	}
}

// pollWAN reads the optional data of the main unit; some firmwares lack them.
func (b *Bridge) pollWAN(ctx context.Context) {
	b.mu.Lock()
	master := b.master
	b.mu.Unlock()
	if master == "" {
		return
	}
	set := map[string]any{}
	if wan, err := b.cli.Call(ctx, "network?form=wan_ipv4", "read", nil, false); err == nil {
		if ip := Str(wan, "wan", "ip_info", "ip"); ip != "" {
			set["x-deco.wan.ip"] = ip
		}
		if l := Str(wan, "wan", "dial_type"); l != "" {
			set["x-deco.wan.link"] = l
		}
	} else {
		b.log.Debug("wan_ipv4", "err", err)
	}
	if perf, err := b.cli.Call(ctx, "network?form=performance", "read", nil, false); err == nil {
		for attr, key := range map[string]string{"cpu": "cpu_usage", "memory": "mem_usage"} {
			if v, ok := Num(perf, key); ok && v >= 0 && v <= 1 {
				set["x-deco.device."+attr] = int64(math.Round(v * 100))
			}
		}
	} else {
		b.log.Debug("performance", "err", err)
	}
	b.report(localID(master), set)
}

// pollClients asks each unit for its clients, which tells where each one is
// connected; if no unit answers, it asks for the whole list at once.
func (b *Bridge) pollClients(ctx context.Context) {
	b.mu.Lock()
	var macs []string
	for mac, u := range b.units {
		if u.Online {
			macs = append(macs, mac)
		}
	}
	names, raws := map[string]string{}, map[string]string{}
	for mac, u := range b.units {
		names[mac], raws[mac] = u.Name, u.raw
	}
	master := b.master
	b.mu.Unlock()
	if master == "" {
		return
	}
	slices.Sort(macs)

	found := map[string]client{}
	failed := map[string]bool{}
	perUnit := map[string]int64{}
	read := func(param, unitMAC string) error {
		res, err := b.cli.Call(ctx, "client?form=client_list", "read", map[string]any{"device_mac": param}, false)
		if err != nil {
			return err
		}
		for _, c := range parseClients(res, unitMAC) {
			found[c.MAC] = c
			perUnit[unitMAC]++
		}
		return nil
	}
	for _, mac := range macs {
		if err := read(raws[mac], mac); err != nil {
			b.log.Debug("client_list", "deco", names[mac], "err", err)
			if errors.Is(err, ErrBusy) {
				return
			}
			failed[mac] = true
		}
	}
	whole := len(failed) == len(macs)
	if whole {
		clear(failed)
		if err := read("default", ""); err != nil {
			b.log.Warn("cannot read the clients", "err", err)
			return
		}
	}

	type change struct {
		st           clientState
		declare      bool
		joined, left bool
	}
	var changes []change
	var hosts, wifi, eth, guest int64
	var rx, tx float64
	for _, c := range found {
		hosts++
		rx += c.Down
		tx += c.Up
		if c.Wired {
			eth++
		} else {
			wifi++
		}
		if c.Guest {
			guest++
		}
	}
	now := b.opt.Now()
	b.mu.Lock()
	primed := b.primed
	b.primed = true
	for mac, c := range found {
		if len(b.tracked) > 0 && !b.tracked[mac] {
			continue
		}
		if b.known[mac] == nil {
			b.known[mac] = &clientState{}
		}
		st := b.known[mac]
		if c.Deco == "" { // whole list: keep the last known unit
			c.Deco = st.Deco
		}
		if c.Name == "" {
			c.Name = st.Name
		}
		st.client = c
	}
	for mac := range b.tracked {
		if b.known[mac] == nil {
			b.known[mac] = &clientState{client: client{MAC: mac}}
		}
	}
	for mac, st := range b.known {
		_, on := found[mac]
		if !on && failed[st.Deco] {
			continue // its unit did not answer: unknown, not gone
		}
		was := st.home
		st.connected = on
		if on {
			st.home, st.missing = true, time.Time{}
		} else {
			st.Down, st.Up = 0, 0
			if st.missing.IsZero() {
				st.missing = now
			}
			if now.Sub(st.missing) >= b.opt.AwayDelay {
				st.home = false
			}
		}
		ch := change{st: *st, declare: !st.declared || st.Name != st.declaredName}
		st.declared, st.declaredName = true, st.Name
		if primed && st.home != was {
			ch.joined, ch.left = st.home, !st.home
		}
		changes = append(changes, ch)
	}
	b.mu.Unlock()
	slices.SortFunc(changes, func(a, b change) int { return strings.Compare(a.st.MAC, b.st.MAC) })

	ml := localID(master)
	if len(failed) == 0 {
		b.report(ml, map[string]any{"x-deco.lan.hosts": hosts, "x-deco.lan.wifi": wifi, "x-deco.lan.ethernet": eth,
			"x-deco.lan.guest": guest, "x-deco.wan.rx": round2(rx), "x-deco.wan.tx": round2(tx)})
	}
	if !whole {
		for _, mac := range macs {
			if !failed[mac] {
				connector.MarkSeen(b.sink, localID(mac))
				b.report(localID(mac), map[string]any{"x-deco.device.clients": perUnit[mac]})
			}
		}
	}
	for _, ch := range changes {
		c, local := ch.st, localID(ch.st.MAC)
		if ch.declare {
			name := c.Name
			if name == "" {
				name = c.MAC
			}
			b.sink.AddDevice(connector.Device{Local: local, Name: name, Model: "LAN host", MAC: c.MAC, Caps: ClientCaps()})
		}
		set := map[string]any{"home": c.home, "connected": c.connected, "mac": c.MAC, "rx": c.Down, "tx": c.Up}
		if c.connected {
			set["wifi"], set["guest"], set["link"] = !c.Wired, c.Guest, c.link()
		}
		for k, v := range map[string]string{"hostname": c.Name, "ip": c.IP, "deco": names[c.Deco]} {
			if v != "" {
				set[k] = v
			}
		}
		full := make(map[string]any, len(set))
		for k, v := range set {
			full["x-deco.presence."+k] = v
		}
		if c.connected {
			connector.MarkSeen(b.sink, local) // the mesh sees it connected
		}
		b.report(local, full)
		if ch.joined || ch.left {
			sig := "x-deco.lan.left"
			if ch.joined {
				sig = "x-deco.lan.joined"
			}
			b.sink.Signal(ml, sig, map[string]any{"mac": c.MAC, "name": c.Name, "ip": c.IP, "deco": names[c.Deco]})
		}
	}
}

func (c client) link() string {
	switch {
	case c.Wired:
		return "Ethernet"
	case c.Band != "":
		return "Wifi " + c.Band
	}
	return "Wifi"
}

// parseClients extracts the connected clients of a client_list answer.
func parseClients(res map[string]any, unitMAC string) []client {
	list, _ := res["client_list"].([]any)
	var out []client
	for _, e := range list {
		mac := NormMAC(Str(e, "mac"))
		if mac == "" || get(e, "online") == false {
			continue
		}
		conn := Str(e, "connection_type")
		c := client{MAC: mac, Name: decodeName(Str(e, "name")), IP: Str(e, "ip"), Deco: unitMAC,
			Wired: Str(e, "wire_type") == "wired" || conn == "wired", Guest: Str(e, "interface") == "guest"}
		switch {
		case strings.HasPrefix(conn, "band2"):
			c.Band = "2.4"
		case strings.HasPrefix(conn, "band5"):
			c.Band = "5"
		case strings.HasPrefix(conn, "band6"):
			c.Band = "6"
		}
		down, _ := Num(e, "down_speed") // kbit/s
		up, _ := Num(e, "up_speed")
		c.Down, c.Up = round2(max(down, 0)/1000), round2(max(up, 0)/1000)
		out = append(out, c)
	}
	return out
}

// Action runs a command.
func (b *Bridge) Action(ctx context.Context, local, cmd string, args map[string]any) error {
	b.mu.Lock()
	var mac string
	for m, u := range b.units {
		if localID(m) == local {
			mac = u.raw
		}
	}
	isClient := false
	for m := range b.known {
		isClient = isClient || localID(m) == local
	}
	b.mu.Unlock()
	if mac == "" && !isClient {
		return &connector.ActionError{Code: protocol.CodeUnknownDevice, Msg: local}
	}
	if mac == "" || cmd != "x-deco.device.reboot" {
		return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
	}
	_, err := b.cli.Call(ctx, "device?form=system", "reboot",
		map[string]any{"mac_list": []any{map[string]any{"mac": mac}}}, true)
	if err != nil {
		code := protocol.CodeUnreachable
		if errors.Is(err, ErrPassword) || errors.Is(err, ErrNoPassword) {
			code = protocol.CodeBadArgs
		}
		return &connector.ActionError{Code: code, Msg: err.Error()}
	}
	b.report(local, map[string]any{"x-deco.device.online": false})
	return nil
}

// report publishes the values that changed since last time.
func (b *Bridge) report(local string, set map[string]any) {
	b.mu.Lock()
	last := b.last[local]
	if last == nil {
		last = map[string]any{}
		b.last[local] = last
	}
	changed := map[string]any{}
	for k, v := range set {
		if old, ok := last[k]; !ok || old != v {
			changed[k] = v
			last[k] = v
		}
	}
	b.mu.Unlock()
	if len(changed) > 0 {
		b.sink.SetAttrs(local, changed)
	}
}

// unitName returns "Deco <place>": the place is a custom name in base64, or a
// preset such as "living_room".
func unitName(d any) string {
	n := decodeName(Str(d, "custom_nickname"))
	if n == "" {
		n = strings.ReplaceAll(Str(d, "nickname"), "_", " ")
	}
	if n == "" {
		return "Deco"
	}
	if strings.HasPrefix(strings.ToLower(n), "deco") {
		return n
	}
	return "Deco " + n
}

// decodeName decodes the base64 names of the API; other names are returned as is.
func decodeName(s string) string {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil || !utf8.Valid(raw) || strings.ContainsFunc(string(raw), unicode.IsControl) {
		return s
	}
	return string(raw)
}

// NormMAC returns a MAC address as "aa:bb:cc:dd:ee:ff", or "" if invalid.
func NormMAC(s string) string {
	raw, err := hex.DecodeString(strings.NewReplacer(":", "", "-", "").Replace(strings.TrimSpace(s)))
	if err != nil || len(raw) != 6 {
		return ""
	}
	return net.HardwareAddr(raw).String()
}

func localID(mac string) string { return strings.ReplaceAll(mac, ":", "") }

func round2(v float64) float64 { return math.Round(v*100) / 100 }
