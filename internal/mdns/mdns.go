// Package mdns is a minimal mDNS / DNS-SD responder (RFC 6762, RFC 6763) that
// announces one service, so that nodes on the LAN (ESP32, dongles) can find the
// core without configuration. IPv4 only, no dependency besides golang.org/x/net.
//
// It answers:
//
//	PTR  _services._dns-sd._udp.local  -> _ion._tcp.local
//	PTR  _ion._tcp.local            -> <instance>._ion._tcp.local
//	SRV  <instance>._ion._tcp.local -> <host>.local:<port>
//	TXT  <instance>._ion._tcp.local -> TXT entries
//	A    <host>.local                  -> address of the interface the query came from
package mdns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
)

const (
	ttlShared       = 4500 // PTR (RFC 6762 §10: 75 min)
	ttlUnique       = 120  // SRV, TXT, A
	ttlLegacy       = 10   // answers to one-shot (non 5353) queriers
	cacheFlush      = 1 << 15
	unicastResponse = 1 << 15
)

var group = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

// Config describes the announced service.
type Config struct {
	Service  string   // e.g. "_ion._tcp"
	Instance string   // instance label, e.g. "ion-myhost" (default: "ion-" + host)
	Host     string   // host label, without ".local" (default: os.Hostname)
	Port     uint16   // service port (MQTT)
	TXT      []string // e.g. "v=1"
	Logger   *slog.Logger
}

type responder struct {
	cfg      Config
	pc       *ipv4.PacketConn
	log      *slog.Logger
	svc      dnsmessage.Name // _ion._tcp.local.
	inst     dnsmessage.Name // <instance>._ion._tcp.local.
	host     dnsmessage.Name // <host>.local.
	services dnsmessage.Name // _services._dns-sd._udp.local.
}

// Run announces the service until ctx is cancelled, then sends a goodbye.
func Run(ctx context.Context, cfg Config) error {
	if cfg.Service == "" || cfg.Port == 0 {
		return errors.New("mdns: service and port are required")
	}
	if cfg.Host == "" {
		cfg.Host = DefaultHost()
	}
	if cfg.Instance == "" {
		cfg.Instance = "ion-" + cfg.Host
	}
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}

	r := &responder{cfg: cfg, log: log}
	var err error
	if r.svc, err = dnsmessage.NewName(cfg.Service + ".local."); err != nil {
		return fmt.Errorf("mdns: %w", err)
	}
	if r.inst, err = dnsmessage.NewName(cfg.Instance + "." + cfg.Service + ".local."); err != nil {
		return fmt.Errorf("mdns: %w", err)
	}
	if r.host, err = dnsmessage.NewName(cfg.Host + ".local."); err != nil {
		return fmt.Errorf("mdns: %w", err)
	}
	r.services = dnsmessage.MustNewName("_services._dns-sd._udp.local.")

	// ListenMulticastUDP sets SO_REUSEADDR/SO_REUSEPORT: works next to
	// mDNSResponder (macOS) or avahi (Linux).
	conn, err := net.ListenMulticastUDP("udp4", nil, group)
	if err != nil {
		return fmt.Errorf("mdns: %w", err)
	}
	defer conn.Close()
	r.pc = ipv4.NewPacketConn(conn)
	_ = r.pc.SetControlMessage(ipv4.FlagInterface, true)
	_ = r.pc.SetMulticastTTL(255)
	_ = r.pc.SetMulticastLoopback(true)
	for _, ifi := range r.interfaces() {
		_ = r.pc.JoinGroup(&ifi, group) // already joined on the default one
	}

	go func() {
		<-ctx.Done()
		r.announce(0) // goodbye
		conn.Close()
	}()

	// Announce twice, one second apart (RFC 6762 §8.3)
	go func() {
		for i := 0; i < 2; i++ {
			r.announce(ttlUnique)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()

	log.Info("mdns: announcing", "service", cfg.Service, "instance", cfg.Instance, "host", cfg.Host+".local", "port", cfg.Port)
	buf := make([]byte, 9000)
	for {
		n, cm, src, err := r.pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("mdns: %w", err)
		}
		ifIndex := 0
		if cm != nil {
			ifIndex = cm.IfIndex
		}
		udp, _ := src.(*net.UDPAddr)
		if udp == nil {
			continue
		}
		r.handle(buf[:n], ifIndex, udp)
	}
}

// DefaultHost returns the short host name, as a valid DNS label.
func DefaultHost() string {
	h, _ := os.Hostname()
	h = strings.ToLower(strings.TrimSuffix(h, ".local"))
	if i := strings.IndexByte(h, '.'); i >= 0 {
		h = h[:i]
	}
	var b strings.Builder
	for _, c := range h {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			b.WriteRune(c)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "ion"
	}
	return b.String()
}

func (r *responder) interfaces() []net.Interface {
	all, _ := net.Interfaces()
	var out []net.Interface
	for _, ifi := range all {
		if ifi.Flags&net.FlagUp != 0 && ifi.Flags&net.FlagMulticast != 0 && ifi.Flags&net.FlagLoopback == 0 {
			if ifaceIPv4(&ifi, nil) != nil {
				out = append(out, ifi)
			}
		}
	}
	return out
}

// ifaceIPv4 returns the IPv4 address of ifi, preferring the one on the same
// subnet as peer.
func ifaceIPv4(ifi *net.Interface, peer net.IP) net.IP {
	addrs, err := ifi.Addrs()
	if err != nil {
		return nil
	}
	var first net.IP
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip4 := ipn.IP.To4()
		if ip4 == nil {
			continue
		}
		if peer != nil && ipn.Contains(peer) {
			return ip4
		}
		if first == nil {
			first = ip4
		}
	}
	return first
}

// localIPv4 picks the address to announce for a query received on ifIndex from peer.
func (r *responder) localIPv4(ifIndex int, peer net.IP) net.IP {
	if ifIndex > 0 {
		if ifi, err := net.InterfaceByIndex(ifIndex); err == nil {
			if ip := ifaceIPv4(ifi, peer); ip != nil {
				return ip
			}
		}
	}
	for _, ifi := range r.interfaces() {
		if ip := ifaceIPv4(&ifi, peer); ip != nil {
			return ip
		}
	}
	return nil
}

// Which records a query asks for.
type wanted struct{ services, ptr, srv, txt, a bool }

func (r *responder) handle(pkt []byte, ifIndex int, src *net.UDPAddr) {
	var p dnsmessage.Parser
	hdr, err := p.Start(pkt)
	if err != nil || hdr.Response || hdr.OpCode != 0 {
		return
	}
	qs, err := p.AllQuestions()
	if err != nil {
		return
	}
	var w wanted
	unicast := src.Port != group.Port // legacy one-shot querier (RFC 6762 §6.7)
	var asked []dnsmessage.Question
	for _, q := range qs {
		name := strings.ToLower(q.Name.String())
		t := q.Type
		any := t == dnsmessage.TypeALL
		hit := true
		switch name {
		case strings.ToLower(r.services.String()):
			if t == dnsmessage.TypePTR || any {
				w.services = true
			} else {
				hit = false
			}
		case strings.ToLower(r.svc.String()):
			if t == dnsmessage.TypePTR || any {
				w.ptr = true
			} else {
				hit = false
			}
		case strings.ToLower(r.inst.String()):
			switch {
			case any:
				w.srv, w.txt = true, true
			case t == dnsmessage.TypeSRV:
				w.srv = true
			case t == dnsmessage.TypeTXT:
				w.txt = true
			default:
				hit = false
			}
		case strings.ToLower(r.host.String()):
			if t == dnsmessage.TypeA || any {
				w.a = true
			} else {
				hit = false
			}
		default:
			hit = false
		}
		if hit {
			asked = append(asked, q)
			if q.Class&unicastResponse != 0 {
				unicast = true
			}
		}
	}
	if len(asked) == 0 {
		return
	}
	ip := r.localIPv4(ifIndex, src.IP)
	if ip == nil {
		return
	}
	legacy := src.Port != group.Port
	msg, err := r.build(hdr.ID, legacy, asked, w, ip, ttlUnique)
	if err != nil {
		r.log.Debug("mdns: build", "err", err)
		return
	}
	var dst = group
	if unicast {
		dst = src
	}
	if _, err := r.pc.WriteTo(msg, &ipv4.ControlMessage{IfIndex: ifIndex}, dst); err != nil {
		r.log.Debug("mdns: send", "err", err)
	}
	r.log.Debug("mdns: answered", "from", src.String(), "ip", ip.String(), "unicast", unicast)
}

// announce sends an unsolicited response on every interface (ttl 0 = goodbye).
func (r *responder) announce(ttl uint32) {
	for _, ifi := range r.interfaces() {
		ip := ifaceIPv4(&ifi, nil)
		msg, err := r.build(0, false, nil, wanted{ptr: true, srv: true, txt: true, a: true}, ip, ttl)
		if err != nil {
			continue
		}
		_, _ = r.pc.WriteTo(msg, &ipv4.ControlMessage{IfIndex: ifi.Index}, group)
	}
}

// build writes the response. The records not asked for but useful to the
// querier (SRV, TXT, A after a PTR) go to the additional section.
func (r *responder) build(id uint16, legacy bool, questions []dnsmessage.Question, w wanted, ip net.IP, ttl uint32) ([]byte, error) {
	shared, unique := uint32(ttlShared), ttl
	if ttl == 0 {
		shared = 0
	} else if legacy {
		shared, unique = ttlLegacy, ttlLegacy
	}
	uniqueClass := dnsmessage.ClassINET | cacheFlush
	if legacy {
		uniqueClass = dnsmessage.ClassINET
		questions = questions[:min(len(questions), 1)]
	} else {
		id = 0
		questions = nil
	}

	b := dnsmessage.NewBuilder(make([]byte, 0, 512), dnsmessage.Header{ID: id, Response: true, Authoritative: true})
	b.EnableCompression()
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	for _, q := range questions {
		if err := b.Question(q); err != nil {
			return nil, err
		}
	}

	var a4 [4]byte
	copy(a4[:], ip.To4())
	txt := r.cfg.TXT
	if len(txt) == 0 {
		txt = []string{""}
	}
	hdr := func(name dnsmessage.Name, class dnsmessage.Class, ttl uint32) dnsmessage.ResourceHeader {
		return dnsmessage.ResourceHeader{Name: name, Class: class, TTL: ttl}
	}
	add := func(section map[string]bool, key string, fn func() error) error {
		if section[key] {
			return nil
		}
		section[key] = true
		return fn()
	}
	done := map[string]bool{}
	ptr := func() error {
		return b.PTRResource(hdr(r.svc, dnsmessage.ClassINET, shared), dnsmessage.PTRResource{PTR: r.inst})
	}
	srv := func() error {
		return b.SRVResource(hdr(r.inst, uniqueClass, unique), dnsmessage.SRVResource{Target: r.host, Port: r.cfg.Port})
	}
	txtRR := func() error {
		return b.TXTResource(hdr(r.inst, uniqueClass, unique), dnsmessage.TXTResource{TXT: txt})
	}
	aRR := func() error {
		return b.AResource(hdr(r.host, uniqueClass, unique), dnsmessage.AResource{A: a4})
	}

	if err := b.StartAnswers(); err != nil {
		return nil, err
	}
	if w.services {
		if err := b.PTRResource(hdr(r.services, dnsmessage.ClassINET, shared), dnsmessage.PTRResource{PTR: r.svc}); err != nil {
			return nil, err
		}
	}
	for _, step := range []struct {
		on  bool
		key string
		fn  func() error
	}{{w.ptr, "ptr", ptr}, {w.srv, "srv", srv}, {w.txt, "txt", txtRR}, {w.a, "a", aRR}} {
		if step.on {
			if err := add(done, step.key, step.fn); err != nil {
				return nil, err
			}
		}
	}

	if err := b.StartAdditionals(); err != nil {
		return nil, err
	}
	if w.ptr || w.srv {
		for _, step := range []struct {
			key string
			fn  func() error
		}{{"srv", srv}, {"txt", txtRR}, {"a", aRR}} {
			if err := add(done, step.key, step.fn); err != nil {
				return nil, err
			}
		}
	}
	return b.Finish()
}
