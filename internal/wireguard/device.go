package wireguard

import (
	"errors"
	"net"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// Device is the running interface (wgctrl.Client, or a fake).
type Device interface {
	Device(name string) (*wgtypes.Device, error)
	ConfigureDevice(name string, cfg wgtypes.Config) error
}

// OpenDevice opens the kernel (or userspace) WireGuard control interface.
func OpenDevice() (Device, error) { return wgctrl.New() }

// Apply brings the running interface in line with the configuration, peer by
// peer: unchanged peers keep their session (like wg syncconf).
func Apply(dev Device, iface string, c *Conf) error {
	cur, err := dev.Device(iface)
	if err != nil {
		return err
	}
	have := map[wgtypes.Key]wgtypes.Peer{}
	for _, p := range cur.Peers {
		have[p.PublicKey] = p
	}
	want := map[wgtypes.Key]bool{}
	var peers []wgtypes.PeerConfig
	for _, p := range c.Peers {
		if p.Disabled || p.PublicKey == "" {
			continue
		}
		k, err := wgtypes.ParseKey(p.PublicKey)
		if err != nil {
			return err
		}
		want[k] = true
		pc := wgtypes.PeerConfig{PublicKey: k, ReplaceAllowedIPs: true}
		for _, s := range p.AllowedIPs {
			_, n, err := net.ParseCIDR(s)
			if err != nil {
				ip := net.ParseIP(s)
				if ip == nil {
					return err
				}
				bits := 32
				if ip.To4() == nil {
					bits = 128
				}
				n = &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}
			}
			pc.AllowedIPs = append(pc.AllowedIPs, *n)
		}
		if p.PresharedKey != "" {
			psk, err := wgtypes.ParseKey(p.PresharedKey)
			if err != nil {
				return err
			}
			pc.PresharedKey = &psk
		}
		if p.Keepalive > 0 {
			ka := time.Duration(p.Keepalive) * time.Second
			pc.PersistentKeepaliveInterval = &ka
		}
		if old, ok := have[k]; ok && samePeer(old, pc) {
			continue
		}
		peers = append(peers, pc)
	}
	for k := range have {
		if !want[k] {
			peers = append(peers, wgtypes.PeerConfig{PublicKey: k, Remove: true})
		}
	}
	if len(peers) == 0 {
		return nil
	}
	return dev.ConfigureDevice(iface, wgtypes.Config{Peers: peers})
}

func samePeer(old wgtypes.Peer, pc wgtypes.PeerConfig) bool {
	if len(old.AllowedIPs) != len(pc.AllowedIPs) {
		return false
	}
	for i := range old.AllowedIPs {
		if old.AllowedIPs[i].String() != pc.AllowedIPs[i].String() {
			return false
		}
	}
	psk := wgtypes.Key{}
	if pc.PresharedKey != nil {
		psk = *pc.PresharedKey
	}
	return old.PresharedKey == psk
}

// FakeDevice is an in-memory interface, for tests and for -simulate.
type FakeDevice struct {
	mu    sync.Mutex
	Key   wgtypes.Key
	Port  int
	Peers map[wgtypes.Key]*wgtypes.Peer
	// Live, when set, is called on every read to animate the peers.
	Live func(p *wgtypes.Peer)
}

// NewFakeDevice returns an empty fake interface.
func NewFakeDevice(key wgtypes.Key, port int) *FakeDevice {
	return &FakeDevice{Key: key, Port: port, Peers: map[wgtypes.Key]*wgtypes.Peer{}}
}

func (f *FakeDevice) Device(name string) (*wgtypes.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := &wgtypes.Device{Name: name, Type: wgtypes.Userspace, PrivateKey: f.Key, PublicKey: f.Key.PublicKey(), ListenPort: f.Port}
	for _, p := range f.Peers {
		if f.Live != nil {
			f.Live(p)
		}
		d.Peers = append(d.Peers, *p)
	}
	return d, nil
}

func (f *FakeDevice) ConfigureDevice(_ string, cfg wgtypes.Config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if cfg.ReplacePeers {
		f.Peers = map[wgtypes.Key]*wgtypes.Peer{}
	}
	for _, pc := range cfg.Peers {
		if pc.Remove {
			if _, ok := f.Peers[pc.PublicKey]; !ok {
				return errors.New("no such peer")
			}
			delete(f.Peers, pc.PublicKey)
			continue
		}
		p := f.Peers[pc.PublicKey]
		if p == nil {
			p = &wgtypes.Peer{PublicKey: pc.PublicKey}
			f.Peers[pc.PublicKey] = p
		}
		if pc.ReplaceAllowedIPs {
			p.AllowedIPs = append([]net.IPNet(nil), pc.AllowedIPs...)
		}
		if pc.PresharedKey != nil {
			p.PresharedKey = *pc.PresharedKey
		}
	}
	return nil
}
