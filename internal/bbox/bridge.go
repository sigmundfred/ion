package bbox

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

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
	Poll  time.Duration // box, WAN and bandwidth polling, default 10s
	Hosts time.Duration // connected hosts polling, default 30s
	Track []string      // MAC addresses of the hosts exposed as devices; empty = every host the box knows
	// AwayDelay is how long a host must stay disconnected before it is reported
	// away: phones drop their Wi-Fi while asleep. 0 = at once.
	AwayDelay time.Duration
	Logger    *slog.Logger
	Now       func() time.Time // for tests
}

// Bridge exposes a Bbox, and optionally some LAN hosts, as Ion devices.
type Bridge struct {
	opt  Options
	cli  *Client
	sink Sink
	log  *slog.Logger
	kick chan struct{}

	mu        sync.Mutex
	box       string // local id of the box device (serial number), "" until /device answered
	boxMeta   string
	hostsOK   bool // /hosts readable
	hostsWarn bool // "needs password" already logged
	hostsInit bool
	tracked   map[string]bool       // normalized MACs, empty = all hosts
	known     map[string]*hostState // hosts exposed as devices, by MAC
	last      map[string]map[string]any
}

type host struct {
	MAC, Name, IP, Link, Type string
	Active                    bool
}

type hostState struct {
	host
	home     bool
	lastSeen time.Time // last poll where the box saw it connected
	meta     string    // name|type last declared
}

// NewBridge returns a bridge publishing to sink.
func NewBridge(cli *Client, sink Sink, opt Options) *Bridge {
	if opt.Poll <= 0 {
		opt.Poll = 10 * time.Second
	}
	if opt.Hosts <= 0 {
		opt.Hosts = 30 * time.Second
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	b := &Bridge{opt: opt, cli: cli, sink: sink, log: opt.Logger, kick: make(chan struct{}, 1),
		tracked: map[string]bool{}, known: map[string]*hostState{}, last: map[string]map[string]any{}, hostsOK: true}
	for _, m := range opt.Track {
		if m = NormMAC(m); m != "" {
			b.tracked[m] = true
		}
	}
	return b
}

// Run polls the box until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	b.Poll(ctx)
	b.PollHosts(ctx)
	poll := time.NewTicker(b.opt.Poll)
	hosts := time.NewTicker(b.opt.Hosts)
	defer poll.Stop()
	defer hosts.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			b.Poll(ctx)
		case <-hosts.C:
			b.PollHosts(ctx)
		case <-b.kick:
			b.Poll(ctx)
		}
	}
}

// BoxID returns the local id of the box device ("" before the first answer).
func (b *Bridge) BoxID() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.box
}

// Caps returns the capabilities of the box device.
func Caps(withTemp bool) map[string]protocol.CapDecl {
	str := protocol.TypeDecl{Type: "string"}
	zero, hundred := 0.0, 100.0
	mbps := protocol.TypeDecl{Type: "float", Unit: "Mbit/s", Min: &zero}
	count := protocol.TypeDecl{Type: "int", Min: &zero}
	hostData := map[string]protocol.TypeDecl{"mac": str, "name": str, "ip": str}
	caps := map[string]protocol.CapDecl{
		"x-bbox.device": {
			Attrs: map[string]protocol.TypeDecl{
				"reachable": {Type: "bool"},
				"model":     str,
				"firmware":  str,
				"uptime":    {Type: "int", Unit: "s", Min: &zero},
				"boots":     count,
				"memory":    {Type: "int", Unit: "%", Min: &zero, Max: &hundred},
			},
			Cmds: map[string]protocol.CmdDecl{"reboot": {}},
		},
		"x-bbox.wan": {Attrs: map[string]protocol.TypeDecl{
			"online": {Type: "bool"},
			"ip":     str,
			"link":   str, // ftth, vdsl, adsl...
			"rx":     mbps,
			"tx":     mbps,
			"rx_max": mbps,
			"tx_max": mbps,
		}},
		"x-bbox.lan": {
			Attrs: map[string]protocol.TypeDecl{"hosts": count, "wifi": count, "ethernet": count},
			Signals: map[string]protocol.SignalDecl{
				"joined": {Data: hostData},
				"left":   {Data: hostData},
			},
		},
	}
	if withTemp {
		caps["temperature"] = protocol.CapDecl{}
	}
	return caps
}

// HostCaps returns the capabilities of a LAN host.
func HostCaps() map[string]protocol.CapDecl {
	str := protocol.TypeDecl{Type: "string"}
	return map[string]protocol.CapDecl{
		"x-bbox.presence": {Attrs: map[string]protocol.TypeDecl{
			"home":      {Type: "bool"}, // connected to the box (with AwayDelay)
			"connected": {Type: "bool"}, // connected at the last poll, raw
			"ip":        str,
			"link":      str, // Ethernet, Wifi 2.4, Wifi 5...
			"wifi":      {Type: "bool"},
			"mac":       str,
			"hostname":  str,
		}},
	}
}

// Poll reads the box state, the Internet link and the bandwidth.
func (b *Bridge) Poll(ctx context.Context) {
	dev, err := b.cli.Get(ctx, "device")
	if err != nil {
		b.mu.Lock()
		box := b.box
		b.mu.Unlock()
		if box != "" {
			b.report(box, map[string]any{"x-bbox.device.reachable": false})
		}
		b.log.Debug("bbox unreachable", "url", b.cli.Base(), "err", err)
		return
	}
	d := Get(dev, "device")
	serial := Str(d, "serialnumber")
	if serial = localID(serial); serial == "" {
		serial = "box"
	}
	model := Str(d, "modelname")
	temp, hasTemp := Num(d, "temperature", "current")
	hasTemp = hasTemp && temp > 0

	b.mu.Lock()
	b.box = serial
	key := model + "|" + boolKey(hasTemp)
	declare := key != b.boxMeta
	b.boxMeta = key
	b.mu.Unlock()
	if declare {
		b.sink.AddDevice(connector.Device{Local: serial, Name: "Bbox", Vendor: "Bouygues Telecom", Model: model, Caps: Caps(hasTemp)})
	}

	set := map[string]any{"x-bbox.device.reachable": true}
	if model != "" {
		set["x-bbox.device.model"] = model
	}
	if v := Str(d, "main", "version"); v != "" {
		set["x-bbox.device.firmware"] = v
	}
	if v, ok := Num(d, "uptime"); ok {
		set["x-bbox.device.uptime"] = int64(v)
	}
	if v, ok := Num(d, "numberofboots"); ok {
		set["x-bbox.device.boots"] = int64(v)
	} else if v, ok := Num(d, "number_of_boots"); ok {
		set["x-bbox.device.boots"] = int64(v)
	}
	if hasTemp {
		set["temperature.value"] = temp
	}
	connector.MarkSeen(b.sink, serial)
	if mem, err := b.cli.Get(ctx, "device/mem"); err == nil {
		total, ok1 := Num(mem, "device", "mem", "total")
		free, ok2 := Num(mem, "device", "mem", "free")
		if ok1 && ok2 && total > 0 {
			set["x-bbox.device.memory"] = int64(math.Round((total - free) / total * 100))
		}
	}
	if wan, err := b.cli.Get(ctx, "wan/ip"); err == nil {
		w := Get(wan, "wan")
		st, _ := Num(w, "internet", "state")
		set["x-bbox.wan.online"] = st == 2 || strings.EqualFold(Str(w, "ip", "state"), "up")
		if ip := Str(w, "ip", "address"); ip != "" {
			set["x-bbox.wan.ip"] = ip
		}
		if l := Str(w, "link", "type"); l != "" {
			set["x-bbox.wan.link"] = strings.ToLower(l)
		}
	} else {
		b.log.Debug("wan/ip", "err", err)
	}
	if stats, err := b.cli.Get(ctx, "wan/ip/stats"); err == nil {
		s := Get(stats, "wan", "ip", "stats")
		for _, dir := range []string{"rx", "tx"} {
			if v, ok := Num(s, dir, "bandwidth"); ok {
				set["x-bbox.wan."+dir] = kbpsToMbps(v)
			}
			if v, ok := Num(s, dir, "maxBandwidth"); ok {
				set["x-bbox.wan."+dir+"_max"] = kbpsToMbps(v)
			}
		}
	} else {
		b.log.Debug("wan/ip/stats", "err", err)
	}
	b.report(serial, set)
}

// PollHosts reads the hosts known to the box (/api/v1/hosts): one device per
// host with its connection state, the counters of the box and the joined/left
// signals.
func (b *Bridge) PollHosts(ctx context.Context) {
	b.mu.Lock()
	box, ok := b.box, b.hostsOK
	b.mu.Unlock()
	if box == "" || !ok {
		return
	}
	m, err := b.cli.Get(ctx, "hosts")
	if err != nil {
		if errors.Is(err, ErrAuth) && !b.cli.HasPassword() {
			b.mu.Lock()
			b.hostsOK = false
			warn := !b.hostsWarn
			b.hostsWarn = true
			b.mu.Unlock()
			if warn {
				b.log.Warn("the box needs its admin password to list connected hosts (-bbox-password / BBOX_PASSWORD)")
			}
			return
		}
		b.log.Debug("hosts", "err", err)
		return
	}
	connector.MarkSeen(b.sink, box)
	hosts := ParseHosts(m)
	now := b.opt.Now()

	b.mu.Lock()
	inList := map[string]bool{}
	for _, h := range hosts {
		if len(b.tracked) > 0 && !b.tracked[h.MAC] {
			continue
		}
		inList[h.MAC] = true
		st := b.known[h.MAC]
		if st == nil {
			st = &hostState{}
			b.known[h.MAC] = st
		}
		st.host = h
	}
	for mac := range b.tracked {
		if b.known[mac] == nil {
			b.known[mac] = &hostState{host: host{MAC: mac}}
		}
	}
	type change struct {
		st           hostState
		declare      bool
		joined, left bool
	}
	var changes []change
	var home, wifi, eth int64 // every connected host, tracked or not
	for _, h := range hosts {
		if h.Active {
			home++
			if isWifi(h.Link) {
				wifi++
			} else if h.Link != "" {
				eth++
			}
		}
	}
	init := b.hostsInit
	b.hostsInit = true
	for mac, st := range b.known {
		if !inList[mac] {
			st.Active = false
		}
		was := st.home
		if st.Active {
			st.lastSeen = now
			st.home = true
		} else if st.home && now.Sub(st.lastSeen) >= b.opt.AwayDelay {
			st.home = false
		}
		meta := st.Name + "|" + st.Type
		c := change{st: *st, declare: meta != st.meta}
		st.meta = meta
		if init && st.home != was {
			c.joined, c.left = st.home, !st.home
		}
		changes = append(changes, c)
	}
	b.mu.Unlock()
	slices.SortFunc(changes, func(a, b change) int { return strings.Compare(a.st.MAC, b.st.MAC) })

	b.report(box, map[string]any{
		"x-bbox.lan.hosts":    home,
		"x-bbox.lan.wifi":     wifi,
		"x-bbox.lan.ethernet": eth,
	})
	for _, c := range changes {
		h := c.st
		local := localID(h.MAC)
		if c.declare {
			name := h.Name
			if name == "" {
				name = h.MAC
			}
			model := h.Type
			if model == "" {
				model = "LAN host"
			}
			b.sink.AddDevice(connector.Device{Local: local, Name: name, Model: model, MAC: h.MAC, Caps: HostCaps()})
		}
		set := map[string]any{
			"x-bbox.presence.home":      h.home,
			"x-bbox.presence.connected": h.Active,
			"x-bbox.presence.mac":       h.MAC,
		}
		if h.Name != "" {
			set["x-bbox.presence.hostname"] = h.Name
		}
		if h.IP != "" {
			set["x-bbox.presence.ip"] = h.IP
		}
		if h.Link != "" {
			set["x-bbox.presence.link"] = h.Link
			set["x-bbox.presence.wifi"] = isWifi(h.Link)
		}
		if h.Active {
			connector.MarkSeen(b.sink, local) // the box sees it connected
		}
		b.report(local, set)
		if c.joined {
			b.sink.Signal(box, "x-bbox.lan.joined", hostData(h.host))
		}
		if c.left {
			b.sink.Signal(box, "x-bbox.lan.left", hostData(h.host))
		}
	}
}

func isWifi(link string) bool {
	l := strings.ToLower(link)
	return strings.Contains(l, "wifi") || strings.Contains(l, "wi-fi") || strings.Contains(l, "wlan")
}

// ParseHosts extracts the host list of a /hosts answer.
func ParseHosts(m map[string]any) []host {
	list, _ := Get(m, "hosts", "list").([]any)
	out := make([]host, 0, len(list))
	for _, e := range list {
		mac := NormMAC(Str(e, "macaddress"))
		if mac == "" {
			continue
		}
		act, _ := Num(e, "active")
		out = append(out, host{MAC: mac, Name: Str(e, "hostname"), IP: Str(e, "ipaddress"), Link: Str(e, "link"),
			Type: Str(e, "devicetype"), Active: act == 1})
	}
	slices.SortFunc(out, func(a, b host) int { return strings.Compare(a.MAC, b.MAC) })
	return out
}

func hostData(h host) map[string]any {
	return map[string]any{"mac": h.MAC, "name": h.Name, "ip": h.IP}
}

// Action runs a command on the box.
func (b *Bridge) Action(ctx context.Context, local, cmd string, args map[string]any) error {
	box := b.BoxID()
	if local != box || box == "" {
		if b.isHostLocal(local) {
			return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
		}
		return &connector.ActionError{Code: protocol.CodeUnknownDevice, Msg: local}
	}
	switch cmd {
	case "x-bbox.device.reboot":
		if !b.cli.HasPassword() {
			return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: "reboot needs the box admin password (-bbox-password / BBOX_PASSWORD)"}
		}
		if err := b.cli.Post(ctx, "device/reboot", nil); err != nil {
			if errors.Is(err, ErrAuth) {
				return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: err.Error()}
			}
			return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: err.Error()}
		}
		b.report(box, map[string]any{"x-bbox.device.reachable": false})
		return nil
	}
	return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
}

func (b *Bridge) isHostLocal(local string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for mac := range b.known {
		if localID(mac) == local {
			return true
		}
	}
	return false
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

// NormMAC returns a MAC address as "aa:bb:cc:dd:ee:ff", or "" if invalid.
func NormMAC(s string) string {
	h := strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
			return r
		case r >= 'A' && r <= 'F':
			return r + 'a' - 'A'
		}
		return -1
	}, s)
	if len(h) != 12 {
		return ""
	}
	var sb strings.Builder
	for i := 0; i < 12; i += 2 {
		if i > 0 {
			sb.WriteByte(':')
		}
		sb.WriteString(h[i : i+2])
	}
	return sb.String()
}

// localID makes a protocol-safe local id (no '.', '/', '+', '#', ':').
func localID(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '.', '/', '+', '#', ':', ' ':
			return -1
		}
		return r
	}, s)
}

func kbpsToMbps(v float64) float64 { return math.Round(v/10) / 100 }

func boolKey(b bool) string {
	if b {
		return "t"
	}
	return "f"
}
