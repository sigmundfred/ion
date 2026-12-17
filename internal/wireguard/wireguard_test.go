package wireguard

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/sigmundfred/ion/pkg/connector"
)

const sample = `[Interface]
Address = 10.13.13.1
ListenPort = 51820
PrivateKey = %SRV%
PostUp = iptables -A FORWARD -i %i -j ACCEPT; iptables -t nat -A POSTROUTING -o eth+ -j MASQUERADE
PostDown = iptables -D FORWARD -i %i -j ACCEPT; iptables -t nat -D POSTROUTING -o eth+ -j MASQUERADE

[Peer]
# peer_macbook
PublicKey = %MAC%
PresharedKey = %PSK%
AllowedIPs = 10.13.13.2/32

[Peer]
# peer_iphone
PublicKey = %IPH%
AllowedIPs = 10.13.13.3/32
PersistentKeepalive = 25
`

func key(t *testing.T) wgtypes.Key {
	t.Helper()
	k, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

type sink struct {
	mu      sync.Mutex
	devs    map[string]connector.Device
	attrs   map[string]map[string]any
	signals []string
	removed []string
}

func newSink() *sink {
	return &sink{devs: map[string]connector.Device{}, attrs: map[string]map[string]any{}}
}
func (s *sink) AddDevice(d connector.Device) { s.mu.Lock(); s.devs[d.Local] = d; s.mu.Unlock() }
func (s *sink) RemoveDevice(l string) {
	s.mu.Lock()
	delete(s.devs, l)
	s.removed = append(s.removed, l)
	s.mu.Unlock()
}
func (s *sink) SetAttrs(l string, set map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attrs[l] == nil {
		s.attrs[l] = map[string]any{}
	}
	for k, v := range set {
		s.attrs[l][k] = v
	}
}
func (s *sink) Signal(l, sig string, _ map[string]any) {
	s.mu.Lock()
	s.signals = append(s.signals, l+" "+sig)
	s.mu.Unlock()
}

type fixture struct {
	dir, conf string
	srv       wgtypes.Key
	dev       *FakeDevice
	sink      *sink
	br        *Bridge
	now       time.Time
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{dir: t.TempDir(), srv: key(t), sink: newSink(), now: time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)}
	mac, iph, psk := key(t).PublicKey(), key(t).PublicKey(), key(t)
	text := strings.NewReplacer("%SRV%", f.srv.String(), "%MAC%", mac.String(), "%IPH%", iph.String(), "%PSK%", psk.String()).Replace(sample)
	f.conf = filepath.Join(f.dir, "wg_confs", "wg0.conf")
	os.MkdirAll(filepath.Dir(f.conf), 0o700)
	if err := os.WriteFile(f.conf, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	// an existing client configuration, as the container writes it
	os.MkdirAll(filepath.Join(f.dir, "peer_macbook"), 0o700)
	os.WriteFile(filepath.Join(f.dir, "peer_macbook", "peer_macbook.conf"), []byte("[Interface]\nAddress = 10.13.13.2\nPrivateKey = x\nDNS = 10.13.13.1\n\n[Peer]\nPublicKey = y\nEndpoint = maison.dyndns.org:51820\nAllowedIPs = 192.168.10.0/24, 10.13.13.0/24\n"), 0o600)
	f.dev = NewFakeDevice(f.srv, 51820)
	if err := Apply(f.dev, "wg0", ParseConf(text)); err != nil {
		t.Fatal(err)
	}
	f.br = NewBridge(f.dev, f.sink, Options{ConfPath: f.conf, Now: func() time.Time { return f.now }})
	return f
}

func TestParseRoundTrip(t *testing.T) {
	c := ParseConf(strings.ReplaceAll(sample, "%", "x"))
	if len(c.Peers) != 2 || c.Peers[0].Name != "macbook" || c.Peers[1].Name != "iphone" || c.Peers[1].Keepalive != 25 {
		t.Fatalf("peers: %+v", c.Peers)
	}
	if c.Address() != "10.13.13.1" || c.ListenPort() != 51820 {
		t.Fatal(c.Address(), c.ListenPort())
	}
	c.Peers[0].Disabled = true
	again := ParseConf(c.String())
	if len(again.Peers) != 2 || !again.Peers[0].Disabled || again.Peers[0].Name != "macbook" || again.Peers[1].Disabled {
		t.Fatalf("after write: %+v\n%s", again.Peers, c.String())
	}
	if !strings.Contains(c.String(), "PostUp = iptables") || !strings.Contains(c.String(), "#ion-disabled PublicKey") {
		t.Fatal(c.String())
	}
	if again.String() != c.String() {
		t.Fatalf("not stable:\n%s\n---\n%s", c.String(), again.String())
	}
	subnet, srv, _ := Subnet(c.Address(), "")
	ip, _ := again.NextIP(subnet, srv)
	if ip.String() != "10.13.13.4" {
		t.Fatal(ip)
	}
}

func TestPollAndSignals(t *testing.T) {
	f := setup(t)
	f.br.Poll()
	if len(f.sink.devs) != 3 {
		t.Fatalf("devices: %v", f.sink.devs)
	}
	srv := f.sink.attrs["wg0"]
	if srv["x-wireguard.server.up"] != true || srv["x-wireguard.server.tunnels"] != int64(2) || srv["x-wireguard.server.public_key"] != f.srv.PublicKey().String() {
		t.Fatalf("server: %v", srv)
	}
	if srv["x-wireguard.server.endpoint"] != "maison.dyndns.org:51820" {
		t.Fatal(srv["x-wireguard.server.endpoint"])
	}
	// the iPhone connects
	for _, p := range f.dev.Peers {
		if p.AllowedIPs[0].IP.String() == "10.13.13.3" {
			p.LastHandshakeTime = f.now.Add(-30 * time.Second)
			p.ReceiveBytes = 2_500_000
		}
	}
	f.br.Poll()
	ip := f.sink.attrs["peer-iphone"]
	if ip["x-wireguard.peer.connected"] != true || ip["x-wireguard.peer.rx"] != 2.5 {
		t.Fatalf("iphone: %v", ip)
	}
	if f.sink.attrs["wg0"]["x-wireguard.server.connected"] != int64(1) {
		t.Fatal(f.sink.attrs["wg0"])
	}
	f.now = f.now.Add(5 * time.Minute)
	f.br.Poll()
	if got := strings.Join(f.sink.signals, ";"); got != "peer-iphone x-wireguard.peer.connected;peer-iphone x-wireguard.peer.disconnected" {
		t.Fatal(got)
	}
}

func TestCreateDisableDelete(t *testing.T) {
	f := setup(t)
	f.br.Poll()
	ctx := context.Background()
	res, err := f.br.Action(ctx, "wg0", "x-wireguard.peers.create", map[string]any{"name": "ipad"})
	if err != nil {
		t.Fatal(err)
	}
	conf := res["config"].(string)
	for _, want := range []string{"Address = 10.13.13.4", "PrivateKey = ", "DNS = 10.13.13.1", "Endpoint = maison.dyndns.org:51820", "AllowedIPs = 192.168.10.0/24, 10.13.13.0/24", "PublicKey = " + f.srv.PublicKey().String()} {
		if !strings.Contains(conf, want) {
			t.Fatalf("missing %q in\n%s", want, conf)
		}
	}
	if !strings.HasPrefix(res["qr"].(string), "data:image/png;base64,") {
		t.Fatal("no qr")
	}
	for _, f2 := range []string{"peer_ipad.conf", "peer_ipad.png", "privatekey-peer_ipad", "publickey-peer_ipad", "presharedkey-peer_ipad"} {
		if _, err := os.Stat(filepath.Join(f.dir, "peer_ipad", f2)); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.dev.Peers) != 3 {
		t.Fatalf("live peers: %d", len(f.dev.Peers))
	}
	if _, ok := f.sink.devs["peer-ipad"]; !ok {
		t.Fatal("no device for the new tunnel")
	}
	// the same name again, a bad name, an address taken
	if _, err := f.br.Action(ctx, "wg0", "x-wireguard.peers.create", map[string]any{"name": "ipad"}); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := f.br.Action(ctx, "wg0", "x-wireguard.peers.create", map[string]any{"name": "mon ipad"}); err == nil {
		t.Fatal("bad name accepted")
	}
	if _, err := f.br.Action(ctx, "wg0", "x-wireguard.peers.create", map[string]any{"name": "pc", "ip": "10.13.13.2"}); err == nil {
		t.Fatal("taken address accepted")
	}
	// with the device's own public key: no private key anywhere
	pub := key(t).PublicKey().String()
	res, err = f.br.Action(ctx, "wg0", "x-wireguard.peers.create", map[string]any{"name": "pc", "public_key": pub, "ip": "10.13.13.20"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res["config"].(string), "\nPrivateKey") || res["qr"] != nil {
		t.Fatal(res)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "peer_pc", "privatekey-peer_pc")); err == nil {
		t.Fatal("private key file written")
	}
	// stored configuration
	res, err = f.br.Action(ctx, "wg0", "x-wireguard.peers.config", map[string]any{"name": "ipad"})
	if err != nil || res["qr"] == nil {
		t.Fatal(res, err)
	}
	// disable from the tunnel device
	if _, err := f.br.Action(ctx, "peer-ipad", "x-wireguard.peer.disable", nil); err != nil {
		t.Fatal(err)
	}
	if len(f.dev.Peers) != 3 || f.sink.attrs["peer-ipad"]["x-wireguard.peer.enabled"] != false {
		t.Fatalf("after disable: %d live, %v", len(f.dev.Peers), f.sink.attrs["peer-ipad"])
	}
	raw, _ := os.ReadFile(f.conf)
	if !strings.Contains(string(raw), "#ion-disabled [Peer]") {
		t.Fatal(string(raw))
	}
	if _, err := os.Stat(f.conf + ".ion-bak"); err != nil {
		t.Fatal("no backup")
	}
	if _, err := f.br.Action(ctx, "wg0", "x-wireguard.peers.enable", map[string]any{"name": "ipad"}); err != nil {
		t.Fatal(err)
	}
	if len(f.dev.Peers) != 4 {
		t.Fatal("not enabled")
	}
	// delete: folder to the trash, device removed
	if _, err := f.br.Action(ctx, "wg0", "x-wireguard.peers.delete", map[string]any{"name": "ipad"}); err != nil {
		t.Fatal(err)
	}
	if dirExists(filepath.Join(f.dir, "peer_ipad")) {
		t.Fatal("folder still there")
	}
	trash, _ := filepath.Glob(filepath.Join(f.dir, ".ion-trash", "peer_ipad-*"))
	if len(trash) != 1 {
		t.Fatal("not in the trash")
	}
	if _, ok := f.sink.devs["peer-ipad"]; ok || len(f.dev.Peers) != 3 {
		t.Fatal("still exposed or live")
	}
	// the other peers kept their session (no ReplacePeers)
	raw, _ = os.ReadFile(f.conf)
	if c := ParseConf(string(raw)); len(c.Peers) != 3 || c.Peer("macbook") == nil {
		t.Fatal(string(raw))
	}
}

func TestReadOnly(t *testing.T) {
	f := setup(t)
	f.br.opt.ReadOnly = true
	if caps := f.br.ServerCaps(); len(caps["x-wireguard.peers"].Cmds) != 0 {
		t.Fatal("commands in read-only mode")
	}
	if _, err := f.br.Action(context.Background(), "wg0", "x-wireguard.peers.create", map[string]any{"name": "x"}); err == nil {
		t.Fatal("create in read-only mode")
	}
}
