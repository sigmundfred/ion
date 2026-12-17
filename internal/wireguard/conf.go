// Package wireguard exposes a WireGuard server (the linuxserver/wireguard
// container of the homelab, or WireGuard installed natively) as Ion devices:
// the server, and one device per tunnel with its live connection state. It
// creates, deletes, enables and disables tunnels by editing the server
// configuration and applying the change to the running interface, without
// restarting it (like wg syncconf).
package wireguard

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// disabledPrefix comments out the lines of a disabled peer: wg-quick ignores
// them, and Ion can bring the peer back as it was.
const disabledPrefix = "#ion-disabled "

// Peer is a [Peer] section of the server configuration.
type Peer struct {
	Name         string
	PublicKey    string
	PresharedKey string
	AllowedIPs   []string
	Endpoint     string
	Keepalive    int
	Disabled     bool
	extra        []string // other lines, kept as they are
}

// Conf is a server configuration (wg0.conf). Everything before the first
// [Peer] is kept verbatim.
type Conf struct {
	Head  []string
	Peers []*Peer
}

// Interface fields read from the head.
func (c *Conf) field(key string) string {
	in := false
	for _, l := range c.Head {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") {
			in = strings.EqualFold(t, "[Interface]")
			continue
		}
		if !in {
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), key) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Address is the server's tunnel address, e.g. "10.13.13.1" or "10.13.13.1/24".
func (c *Conf) Address() string { return strings.TrimSpace(strings.Split(c.field("Address"), ",")[0]) }

// ListenPort is the UDP port of the server.
func (c *Conf) ListenPort() int { n, _ := strconv.Atoi(c.field("ListenPort")); return n }

// PrivateKey of the server.
func (c *Conf) PrivateKey() string { return c.field("PrivateKey") }

// Peer returns a peer by name.
func (c *Conf) Peer(name string) *Peer {
	for _, p := range c.Peers {
		if strings.EqualFold(p.Name, name) {
			return p
		}
	}
	return nil
}

// Remove deletes a peer by name.
func (c *Conf) Remove(name string) bool {
	for i, p := range c.Peers {
		if strings.EqualFold(p.Name, name) {
			c.Peers = append(c.Peers[:i], c.Peers[i+1:]...)
			return true
		}
	}
	return false
}

// ParseConf reads a server configuration.
func ParseConf(text string) *Conf {
	c := &Conf{}
	var cur *Peer
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line, disabled := raw, false
		if rest, ok := strings.CutPrefix(raw, disabledPrefix); ok {
			line, disabled = rest, true
		}
		t := strings.TrimSpace(line)
		if strings.EqualFold(t, "[Peer]") {
			cur = &Peer{Disabled: disabled}
			c.Peers = append(c.Peers, cur)
			continue
		}
		if cur == nil {
			c.Head = append(c.Head, raw)
			continue
		}
		if strings.HasPrefix(t, "[") { // another section after the peers: keep it in the last peer
			cur.extra = append(cur.extra, line)
			continue
		}
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#") {
			if cur.Name == "" && len(cur.extra) == 0 && cur.PublicKey == "" {
				cur.Name = cleanName(strings.TrimSpace(strings.TrimLeft(t, "#")))
				continue
			}
			cur.extra = append(cur.extra, line)
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if !ok {
			cur.extra = append(cur.extra, line)
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch strings.ToLower(k) {
		case "publickey":
			cur.PublicKey = v
		case "presharedkey":
			cur.PresharedKey = v
		case "allowedips":
			for _, ip := range strings.Split(v, ",") {
				if ip = strings.TrimSpace(ip); ip != "" {
					cur.AllowedIPs = append(cur.AllowedIPs, ip)
				}
			}
		case "endpoint":
			cur.Endpoint = v
		case "persistentkeepalive":
			cur.Keepalive, _ = strconv.Atoi(v)
		default:
			cur.extra = append(cur.extra, line)
		}
	}
	for len(c.Head) > 0 && strings.TrimSpace(c.Head[len(c.Head)-1]) == "" {
		c.Head = c.Head[:len(c.Head)-1]
	}
	// Peers without a name comment get one from their address.
	for i, p := range c.Peers {
		if p.Name == "" {
			p.Name = fmt.Sprintf("peer%d", i+1)
			if ip := p.TunnelIP(); ip != "" {
				p.Name = "peer" + strings.NewReplacer(".", "", ":", "").Replace(ip)
			}
		}
	}
	return c
}

// cleanName turns the "# peer_macbook" comment of linuxserver into "macbook".
func cleanName(s string) string {
	s = strings.TrimPrefix(s, "peer_")
	var b strings.Builder
	for _, r := range s {
		if r < 128 && (r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// String writes the configuration back.
func (c *Conf) String() string {
	var b strings.Builder
	for _, l := range c.Head {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	for _, p := range c.Peers {
		pre := ""
		if p.Disabled {
			pre = disabledPrefix
		}
		w := func(s string) { b.WriteString(pre + s + "\n") }
		b.WriteByte('\n')
		w("[Peer]")
		w("# peer_" + p.Name)
		if p.PublicKey != "" {
			w("PublicKey = " + p.PublicKey)
		}
		if p.PresharedKey != "" {
			w("PresharedKey = " + p.PresharedKey)
		}
		if len(p.AllowedIPs) > 0 {
			w("AllowedIPs = " + strings.Join(p.AllowedIPs, ", "))
		}
		if p.Endpoint != "" {
			w("Endpoint = " + p.Endpoint)
		}
		if p.Keepalive > 0 {
			w("PersistentKeepalive = " + strconv.Itoa(p.Keepalive))
		}
		for _, l := range p.extra {
			w(l)
		}
	}
	return b.String()
}

// TunnelIP is the first address of the peer, without its mask.
func (p *Peer) TunnelIP() string {
	if len(p.AllowedIPs) == 0 {
		return ""
	}
	if pf, err := netip.ParsePrefix(p.AllowedIPs[0]); err == nil {
		return pf.Addr().String()
	}
	if a, err := netip.ParseAddr(p.AllowedIPs[0]); err == nil {
		return a.String()
	}
	return ""
}

// validName is what linuxserver/wireguard accepts as a peer name.
var validName = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)

// Subnet of the tunnel: the server address with its mask, /24 when it has none
// (linuxserver writes "Address = 10.13.13.1" for INTERNAL_SUBNET 10.13.13.0).
func Subnet(address string, override string) (netip.Prefix, netip.Addr, error) {
	if override != "" {
		pf, err := netip.ParsePrefix(override)
		if err != nil {
			return netip.Prefix{}, netip.Addr{}, err
		}
		srv, _ := netip.ParseAddr(strings.Split(address, "/")[0])
		return pf.Masked(), srv, nil
	}
	if pf, err := netip.ParsePrefix(address); err == nil {
		bits := pf.Bits()
		if bits == 32 {
			bits = 24
		}
		return netip.PrefixFrom(pf.Addr(), bits).Masked(), pf.Addr(), nil
	}
	a, err := netip.ParseAddr(address)
	if err != nil {
		return netip.Prefix{}, netip.Addr{}, fmt.Errorf("server address %q: %w", address, err)
	}
	return netip.PrefixFrom(a, 24).Masked(), a, nil
}

// NextIP returns the first free address of the subnet.
func (c *Conf) NextIP(subnet netip.Prefix, server netip.Addr) (netip.Addr, error) {
	used := map[netip.Addr]bool{server: true}
	for _, p := range c.Peers {
		if ip, err := netip.ParseAddr(p.TunnelIP()); err == nil {
			used[ip] = true
		}
	}
	a := subnet.Addr().Next() // skip the network address
	for subnet.Contains(a) {
		n := a.Next()
		if !subnet.Contains(n) { // broadcast
			break
		}
		if !used[a] {
			return a, nil
		}
		a = n
	}
	return netip.Addr{}, fmt.Errorf("no free address in %s", subnet)
}

// FindConf returns the server configuration of the interface in a
// linuxserver/wireguard config directory (wg_confs/wg0.conf, or wg0.conf in
// older images), or the path itself if it is a file.
func FindConf(path, iface string) (string, error) {
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		return path, nil
	}
	for _, p := range []string{filepath.Join(path, "wg_confs", iface+".conf"), filepath.Join(path, iface+".conf")} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no %s.conf in %s (nor in %s)", iface, path, filepath.Join(path, "wg_confs"))
}
