package wireguard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// Sink is the part of connector.Node the bridge uses (an interface for tests).
type Sink interface {
	AddDevice(d connector.Device)
	RemoveDevice(local string)
	SetAttrs(local string, set map[string]any)
	Signal(local, sig string, data map[string]any)
}

// Options configures a Bridge.
type Options struct {
	Iface     string // default "wg0"
	ConfPath  string // server configuration (wg0.conf)
	ConfigDir string // linuxserver/wireguard config directory, holding the peer_<name>/ folders
	Client    ClientTemplate
	Subnet    string        // tunnel subnet, default the server address /24
	Poll      time.Duration // default 10s
	// Within is how recent the last handshake must be for a tunnel to count
	// as connected. WireGuard renews it every 2 minutes while traffic flows.
	Within   time.Duration // default 3m
	ReadOnly bool          // no create/delete/enable/disable/config commands
	Logger   *slog.Logger
	Now      func() time.Time
}

// Bridge exposes a WireGuard server as Ion devices.
type Bridge struct {
	opt  Options
	dev  Device
	sink Sink
	log  *slog.Logger

	mu        sync.Mutex
	conf      *Conf
	confMod   time.Time
	declared  map[string]string // local -> meta signature
	connected map[string]bool   // peer local -> connected
	rxBytes   map[string]int64  // peer local -> bytes received at the last poll
	last      map[string]map[string]any
	devErr    string
}

// ServerLocal is the local id of the server device.
func (b *Bridge) ServerLocal() string { return b.opt.Iface }

// PeerLocal is the local id of a tunnel device.
func PeerLocal(name string) string { return "peer-" + strings.ToLower(name) }

// NewBridge returns a bridge; call Run.
func NewBridge(dev Device, sink Sink, opt Options) *Bridge {
	if opt.Iface == "" {
		opt.Iface = "wg0"
	}
	if opt.Poll <= 0 {
		opt.Poll = 10 * time.Second
	}
	if opt.Within <= 0 {
		opt.Within = 3 * time.Minute
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.ConfigDir == "" {
		opt.ConfigDir = filepath.Dir(opt.ConfPath)
		if filepath.Base(opt.ConfigDir) == "wg_confs" {
			opt.ConfigDir = filepath.Dir(opt.ConfigDir)
		}
	}
	return &Bridge{opt: opt, dev: dev, sink: sink, log: opt.Logger,
		declared: map[string]string{}, connected: map[string]bool{}, rxBytes: map[string]int64{}, last: map[string]map[string]any{}}
}

var (
	tStr   = protocol.TypeDecl{Type: "string"}
	tBool  = protocol.TypeDecl{Type: "bool"}
	tCount = protocol.TypeDecl{Type: "int", Min: fp(0)}
	tMB    = protocol.TypeDecl{Type: "float", Unit: "Mo", Min: fp(0)}
	tWhen  = protocol.TypeDecl{Type: "time"}
)

func fp(v float64) *float64 { return &v }

// ServerCaps are the capabilities of the server device.
func (b *Bridge) ServerCaps() map[string]protocol.CapDecl {
	caps := map[string]protocol.CapDecl{
		"x-wireguard.server": {Attrs: map[string]protocol.TypeDecl{
			"up": tBool, "interface": tStr, "public_key": tStr, "listen_port": tCount, "address": tStr,
			"endpoint": tStr, "tunnels": tCount, "enabled": tCount, "connected": tCount, "rx": tMB, "tx": tMB,
			"error": tStr,
		}},
	}
	peers := protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{"names": tStr}}
	if !b.opt.ReadOnly {
		name := map[string]protocol.TypeDecl{"name": tStr}
		peers.Cmds = map[string]protocol.CmdDecl{
			"create": {Args: map[string]protocol.TypeDecl{
				"name": tStr, "public_key": tStr, "ip": tStr, "allowed_ips": tStr, "dns": tStr,
			}, Required: []string{"name"}},
			"delete":  {Args: name, Required: []string{"name"}},
			"enable":  {Args: name, Required: []string{"name"}},
			"disable": {Args: name, Required: []string{"name"}},
			"config":  {Args: name, Required: []string{"name"}},
		}
	}
	caps["x-wireguard.peers"] = peers
	return caps
}

// PeerCaps are the capabilities of a tunnel device.
func (b *Bridge) PeerCaps() map[string]protocol.CapDecl {
	c := protocol.CapDecl{
		Attrs: map[string]protocol.TypeDecl{
			"name": tStr, "ip": tStr, "public_key": tStr, "enabled": tBool, "connected": tBool,
			"handshake": tWhen, "endpoint": tStr, "rx": tMB, "tx": tMB, "managed": tBool,
		},
		Signals: map[string]protocol.SignalDecl{
			"connected":    {Data: map[string]protocol.TypeDecl{"endpoint": tStr}},
			"disconnected": {},
		},
	}
	if !b.opt.ReadOnly {
		c.Cmds = map[string]protocol.CmdDecl{"enable": {}, "disable": {}}
	}
	return map[string]protocol.CapDecl{"x-wireguard.peer": c}
}

// Run polls until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	b.Poll()
	t := time.NewTicker(b.opt.Poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			b.Poll()
		}
	}
}

// loadLocked reads the configuration again if it changed on disk.
func (b *Bridge) loadLocked(force bool) error {
	st, err := os.Stat(b.opt.ConfPath)
	if err != nil {
		return err
	}
	if !force && b.conf != nil && st.ModTime().Equal(b.confMod) {
		return nil
	}
	raw, err := os.ReadFile(b.opt.ConfPath)
	if err != nil {
		return err
	}
	b.conf, b.confMod = ParseConf(string(raw)), st.ModTime()
	return nil
}

// Poll reads the configuration and the interface, and reports them.
func (b *Bridge) Poll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pollLocked()
}

func (b *Bridge) pollLocked() {
	srv := b.ServerLocal()
	b.declare(srv, connector.Device{Local: srv, Name: "WireGuard " + b.opt.Iface, Vendor: "WireGuard", Model: "serveur", Caps: b.ServerCaps()})
	if err := b.loadLocked(false); err != nil {
		b.report(srv, map[string]any{"x-wireguard.server.up": false, "x-wireguard.server.error": "configuration : " + err.Error()})
		return
	}
	d, err := b.dev.Device(b.opt.Iface)
	live := map[string]wgtypes.Peer{}
	set := map[string]any{"x-wireguard.server.interface": b.opt.Iface, "x-wireguard.server.address": b.conf.Address(),
		"x-wireguard.server.endpoint": b.template().Endpoint}
	if err != nil {
		msg := err.Error()
		if errors.Is(err, os.ErrPermission) {
			msg += " (lancer ion-wireguard en root ou avec CAP_NET_ADMIN)"
		}
		if msg != b.devErr {
			b.log.Warn("cannot read the interface", "iface", b.opt.Iface, "err", msg)
		}
		b.devErr = msg
		set["x-wireguard.server.up"], set["x-wireguard.server.error"] = false, msg
		if k, err := wgtypes.ParseKey(b.conf.PrivateKey()); err == nil {
			set["x-wireguard.server.public_key"] = k.PublicKey().String()
		}
		set["x-wireguard.server.listen_port"] = int64(b.conf.ListenPort())
	} else {
		b.devErr = ""
		set["x-wireguard.server.up"], set["x-wireguard.server.error"] = true, ""
		set["x-wireguard.server.public_key"] = d.PublicKey.String()
		set["x-wireguard.server.listen_port"] = int64(d.ListenPort)
		for _, p := range d.Peers {
			live[p.PublicKey.String()] = p
		}
	}
	now := b.opt.Now()
	var rx, tx int64
	var enabled, connected int64
	var names []string
	seen := map[string]bool{}
	for _, p := range b.conf.Peers {
		local := PeerLocal(p.Name)
		seen[local] = true
		names = append(names, p.Name)
		b.declare(local, connector.Device{Local: local, Name: p.Name, Vendor: "WireGuard", Model: "tunnel", Caps: b.PeerCaps()})
		lp, isLive := live[p.PublicKey]
		delete(live, p.PublicKey)
		ps := b.peerAttrs(p.Name, p.PublicKey, p.TunnelIP(), !p.Disabled, true, lp, isLive, now)
		if !p.Disabled {
			enabled++
		}
		if ps["x-wireguard.peer.connected"] == true {
			connected++
		}
		rx += lp.ReceiveBytes
		tx += lp.TransmitBytes
		b.peerSeen(local, lp, isLive)
		b.report(local, ps)
		b.edge(local, ps)
	}
	// Peers set on the interface by hand (wg set) and absent from the file.
	for key, lp := range live {
		short := cleanName(strings.NewReplacer("+", "", "/", "", "=", "", "-", "", "_", "").Replace(key))
		name := "inconnu" + short[:min(6, len(short))]
		local := PeerLocal(name)
		seen[local] = true
		b.declare(local, connector.Device{Local: local, Name: name, Vendor: "WireGuard", Model: "tunnel hors configuration", Caps: b.PeerCaps()})
		ip := ""
		if len(lp.AllowedIPs) > 0 {
			ip = lp.AllowedIPs[0].IP.String()
		}
		ps := b.peerAttrs(name, key, ip, true, false, lp, true, now)
		if ps["x-wireguard.peer.connected"] == true {
			connected++
		}
		rx += lp.ReceiveBytes
		tx += lp.TransmitBytes
		b.peerSeen(local, lp, true)
		b.report(local, ps)
		b.edge(local, ps)
	}
	for local := range b.declared {
		if local != srv && !seen[local] {
			b.sink.RemoveDevice(local)
			delete(b.declared, local)
			delete(b.last, local)
			delete(b.connected, local)
			delete(b.rxBytes, local)
		}
	}
	if err == nil {
		connector.MarkSeen(b.sink, srv) // the interface answered
	}
	set["x-wireguard.server.tunnels"] = int64(len(b.conf.Peers))
	set["x-wireguard.server.enabled"] = enabled
	set["x-wireguard.server.connected"] = connected
	set["x-wireguard.server.rx"] = mb(rx)
	set["x-wireguard.server.tx"] = mb(tx)
	b.report(srv, set)
	b.report(srv, map[string]any{"x-wireguard.peers.names": strings.Join(names, ",")})
}

// peerSeen dates a peer's last reception: bytes received from it since the
// last poll (keepalives included), or a handshake newer than that poll.
func (b *Bridge) peerSeen(local string, lp wgtypes.Peer, isLive bool) {
	if !isLive {
		return
	}
	prev, known := b.rxBytes[local]
	b.rxBytes[local] = lp.ReceiveBytes
	if known && lp.ReceiveBytes > prev {
		connector.MarkSeen(b.sink, local)
	}
}

func (b *Bridge) peerAttrs(name, key, ip string, enabled, managed bool, lp wgtypes.Peer, isLive bool, now time.Time) map[string]any {
	ps := map[string]any{
		"x-wireguard.peer.name": name, "x-wireguard.peer.ip": ip, "x-wireguard.peer.public_key": key,
		"x-wireguard.peer.enabled": enabled, "x-wireguard.peer.managed": managed,
		"x-wireguard.peer.connected": false, "x-wireguard.peer.endpoint": "",
		"x-wireguard.peer.rx": 0.0, "x-wireguard.peer.tx": 0.0,
	}
	if isLive {
		if !lp.LastHandshakeTime.IsZero() && lp.LastHandshakeTime.Unix() > 0 {
			ps["x-wireguard.peer.handshake"] = lp.LastHandshakeTime.UnixMilli()
			ps["x-wireguard.peer.connected"] = now.Sub(lp.LastHandshakeTime) < b.opt.Within
		}
		if lp.Endpoint != nil {
			ps["x-wireguard.peer.endpoint"] = lp.Endpoint.String()
		}
		ps["x-wireguard.peer.rx"] = mb(lp.ReceiveBytes)
		ps["x-wireguard.peer.tx"] = mb(lp.TransmitBytes)
	}
	return ps
}

// edge sends the connected / disconnected signals.
func (b *Bridge) edge(local string, ps map[string]any) {
	on := ps["x-wireguard.peer.connected"] == true
	was, known := b.connected[local]
	b.connected[local] = on
	if !known || was == on {
		return
	}
	if on {
		b.sink.Signal(local, "x-wireguard.peer.connected", map[string]any{"endpoint": ps["x-wireguard.peer.endpoint"]})
	} else {
		b.sink.Signal(local, "x-wireguard.peer.disconnected", nil)
	}
}

func (b *Bridge) declare(local string, d connector.Device) {
	sig := d.Name + "|" + d.Model
	if b.declared[local] == sig {
		return
	}
	b.declared[local] = sig
	b.last[local] = nil
	b.sink.AddDevice(d)
}

// report sends the attributes that changed.
func (b *Bridge) report(local string, set map[string]any) {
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
	if len(changed) > 0 {
		b.sink.SetAttrs(local, changed)
	}
}

func mb(n int64) float64 { return math.Round(float64(n)/1e4) / 100 }

func (b *Bridge) template() ClientTemplate {
	return readTemplate(b.opt.ConfigDir).merge(b.opt.Client)
}

func badArgs(format string, a ...any) error {
	return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: fmt.Sprintf(format, a...)}
}

// Action runs a command.
func (b *Bridge) Action(_ context.Context, local, cmd string, args map[string]any) (map[string]any, error) {
	if b.opt.ReadOnly {
		return nil, &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: "read-only"}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.loadLocked(true); err != nil {
		return nil, err
	}
	str := func(k string) string { s, _ := args[k].(string); return strings.TrimSpace(s) }
	var res map[string]any
	var err error
	switch {
	case local == b.ServerLocal() && cmd == "x-wireguard.peers.create":
		res, err = b.create(str("name"), str("public_key"), str("ip"), str("allowed_ips"), str("dns"))
	case local == b.ServerLocal() && cmd == "x-wireguard.peers.delete":
		err = b.delete(str("name"))
	case local == b.ServerLocal() && (cmd == "x-wireguard.peers.enable" || cmd == "x-wireguard.peers.disable"):
		err = b.setEnabled(str("name"), cmd == "x-wireguard.peers.enable")
	case local == b.ServerLocal() && cmd == "x-wireguard.peers.config":
		res, err = b.config(str("name"))
	case strings.HasPrefix(local, "peer-") && (cmd == "x-wireguard.peer.enable" || cmd == "x-wireguard.peer.disable"):
		name := strings.TrimPrefix(local, "peer-")
		err = b.setEnabled(name, cmd == "x-wireguard.peer.enable")
	default:
		return nil, &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
	}
	if err != nil {
		return nil, err
	}
	b.pollLocked()
	return res, nil
}

// save writes the configuration atomically (a copy of the previous one is
// kept as wg0.conf.ion-bak) and applies it to the interface.
func (b *Bridge) save() error {
	path := b.opt.ConfPath
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	st, _ := os.Stat(path)
	mode := os.FileMode(0o600)
	if st != nil {
		mode = st.Mode().Perm()
	}
	if err := os.WriteFile(path+".ion-bak", old, 0o600); err != nil {
		return err
	}
	tmp := path + ".ion-tmp"
	if err := os.WriteFile(tmp, []byte(b.conf.String()), mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if st2, err := os.Stat(path); err == nil {
		b.confMod = st2.ModTime()
	}
	if err := Apply(b.dev, b.opt.Iface, b.conf); err != nil {
		return fmt.Errorf("configuration written, but not applied to %s: %w", b.opt.Iface, err)
	}
	return nil
}

func (b *Bridge) create(name, pubArg, ipArg, allowedArg, dnsArg string) (map[string]any, error) {
	if !validName.MatchString(name) {
		return nil, badArgs("nom %q : lettres et chiffres seulement, 32 au plus", name)
	}
	if b.conf.Peer(name) != nil {
		return nil, badArgs("le tunnel %q existe déjà", name)
	}
	if _, err := os.Stat(peerDir(b.opt.ConfigDir, name)); err == nil {
		return nil, badArgs("le dossier %s existe déjà", peerDir(b.opt.ConfigDir, name))
	}
	tpl := b.template().merge(ClientTemplate{DNS: dnsArg, AllowedIPs: allowedArg})
	if tpl.Endpoint == "" {
		return nil, badArgs("adresse publique du serveur inconnue : lancer ion-wireguard avec -endpoint hote:port")
	}
	subnet, srvIP, err := Subnet(b.conf.Address(), b.opt.Subnet)
	if err != nil {
		return nil, err
	}
	var ip netip.Addr
	if ipArg != "" {
		ip, err = netip.ParseAddr(strings.Split(ipArg, "/")[0])
		if err != nil || !subnet.Contains(ip) || ip == srvIP {
			return nil, badArgs("adresse %q hors du réseau du tunnel %s", ipArg, subnet)
		}
		for _, p := range b.conf.Peers {
			if p.TunnelIP() == ip.String() {
				return nil, badArgs("adresse %s déjà prise par %s", ip, p.Name)
			}
		}
	} else if ip, err = b.conf.NextIP(subnet, srvIP); err != nil {
		return nil, err
	}
	if tpl.DNS == "" {
		tpl.DNS = srvIP.String()
	}
	if tpl.AllowedIPs == "" {
		tpl.AllowedIPs = "0.0.0.0/0, ::/0"
	}
	srvKey, err := wgtypes.ParseKey(b.conf.PrivateKey())
	if err != nil {
		return nil, fmt.Errorf("clé privée du serveur illisible dans %s", b.opt.ConfPath)
	}
	var priv string
	var pub wgtypes.Key
	if pubArg != "" {
		if pub, err = wgtypes.ParseKey(pubArg); err != nil {
			return nil, badArgs("clé publique invalide")
		}
	} else {
		k, err := wgtypes.GeneratePrivateKey()
		if err != nil {
			return nil, err
		}
		priv, pub = k.String(), k.PublicKey()
	}
	psk, err := wgtypes.GenerateKey()
	if err != nil {
		return nil, err
	}
	conf := clientConf(ip.String(), priv, tpl.DNS, srvKey.PublicKey().String(), psk.String(), tpl.Endpoint, tpl.AllowedIPs)
	var png []byte
	if priv != "" {
		if png, err = qrPNG(conf); err != nil {
			return nil, err
		}
	}
	if err := writePeerFiles(b.opt.ConfigDir, name, conf, priv, pub.String(), psk.String(), png); err != nil {
		return nil, err
	}
	b.conf.Peers = append(b.conf.Peers, &Peer{Name: name, PublicKey: pub.String(), PresharedKey: psk.String(), AllowedIPs: []string{ip.String() + "/32"}})
	if err := b.save(); err != nil {
		return nil, err
	}
	b.log.Info("tunnel created", "name", name, "ip", ip)
	res := map[string]any{"name": name, "ip": ip.String(), "public_key": pub.String(), "config": conf,
		"file": filepath.Join(peerDir(b.opt.ConfigDir, name), "peer_"+name+".conf")}
	if png != nil {
		res["qr"] = dataURL(png)
	}
	return res, nil
}

func (b *Bridge) delete(name string) error {
	p := b.conf.Peer(name)
	if p == nil {
		return badArgs("pas de tunnel %q", name)
	}
	b.conf.Remove(p.Name)
	if err := b.save(); err != nil {
		return err
	}
	// The peer folder goes to .ion-trash rather than being deleted.
	if d := peerDir(b.opt.ConfigDir, p.Name); dirExists(d) {
		trash := filepath.Join(b.opt.ConfigDir, ".ion-trash")
		if err := os.MkdirAll(trash, 0o700); err == nil {
			_ = os.Rename(d, filepath.Join(trash, fmt.Sprintf("peer_%s-%s", p.Name, b.opt.Now().Format("20060102-150405"))))
		}
	}
	b.log.Info("tunnel deleted", "name", p.Name)
	return nil
}

func (b *Bridge) setEnabled(name string, on bool) error {
	p := b.conf.Peer(name)
	if p == nil {
		return badArgs("pas de tunnel %q", name)
	}
	if p.Disabled == !on {
		return nil
	}
	p.Disabled = !on
	return b.save()
}

func (b *Bridge) config(name string) (map[string]any, error) {
	p := b.conf.Peer(name)
	if p == nil {
		return nil, badArgs("pas de tunnel %q", name)
	}
	conf, ok := readPeerConf(b.opt.ConfigDir, p.Name)
	if !ok {
		return nil, badArgs("pas de configuration enregistrée pour %q (créée ailleurs, ou avec la clé publique de l'appareil)", p.Name)
	}
	res := map[string]any{"name": p.Name, "ip": p.TunnelIP(), "public_key": p.PublicKey, "config": conf,
		"file": filepath.Join(peerDir(b.opt.ConfigDir, p.Name), "peer_"+p.Name+".conf")}
	if strings.Contains(conf, "\nPrivateKey") || strings.HasPrefix(conf, "PrivateKey") {
		if png, err := qrPNG(conf); err == nil {
			res["qr"] = dataURL(png)
		}
	}
	return res, nil
}

func dirExists(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }
