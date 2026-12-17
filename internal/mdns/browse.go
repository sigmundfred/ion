package mdns

import (
	"context"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
)

// Service is a DNS-SD service instance found on the LAN.
type Service struct {
	Instance string            // e.g. "salon-capteur"
	Host     string            // e.g. "salon-capteur.local"
	Port     uint16            // from the SRV record
	IP       net.IP            // from the A record, else the sender of the answer
	TXT      map[string]string // key=value entries
	Goodbye  bool              // TTL 0: the instance is leaving
}

// Browse looks for instances of service (e.g. "_esphomelib._tcp") until ctx
// ends and calls found for every answer, repeated ones included. It listens to
// the announcements on 224.0.0.251:5353 (a device that boots announces itself)
// and sends one-shot queries from every interface, at once, after 3 s, then
// every interval.
func Browse(ctx context.Context, service string, every time.Duration, found func(Service), log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	if every <= 0 {
		every = time.Minute
	}
	svc := strings.ToLower(strings.TrimSuffix(service, ".") + ".local.")
	go listen(ctx, svc, found, log)
	delays := []time.Duration{0, 3 * time.Second}
	for i := 0; ; i++ {
		d := every
		if i < len(delays) {
			d = delays[i]
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(d):
		}
		Query(ctx, service, 2*time.Second, found)
	}
}

// Query sends one query for service from every multicast interface and reports
// the answers received within wait.
func Query(ctx context.Context, service string, wait time.Duration, found func(Service)) {
	svc := strings.ToLower(strings.TrimSuffix(service, ".") + ".local.")
	name, err := dnsmessage.NewName(svc)
	if err != nil {
		return
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{})
	b.EnableCompression()
	_ = b.StartQuestions()
	_ = b.Question(dnsmessage.Question{Name: name, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET})
	q, err := b.Finish()
	if err != nil {
		return
	}
	deadline := time.Now().Add(wait)
	var wg sync.WaitGroup
	ask := func(ifi *net.Interface, local net.IP) {
		defer wg.Done()
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: local})
		if err != nil {
			return
		}
		defer c.Close()
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
		_ = c.SetDeadline(deadline)
		pc := ipv4.NewPacketConn(c)
		_ = pc.SetMulticastTTL(255)
		if ifi != nil && pc.SetMulticastInterface(ifi) != nil {
			return
		}
		if _, err := c.WriteTo(q, group); err != nil {
			return
		}
		buf := make([]byte, 9000)
		for {
			n, src, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			for _, s := range ParseServices(buf[:n], svc, src.IP) {
				found(s)
			}
		}
	}
	n := 0
	ifs, _ := net.Interfaces()
	for i := range ifs {
		ifi := &ifs[i]
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		ip := ifaceIPv4(ifi, nil)
		if ip == nil || ip.IsLinkLocalUnicast() {
			continue
		}
		n++
		wg.Add(1)
		go ask(ifi, ip)
	}
	if n == 0 {
		wg.Add(1)
		go ask(nil, nil)
	}
	wg.Wait()
}

// listen reports the answers multicast on the LAN (announcements, answers to
// other queriers). It shares port 5353 with the system responder.
func listen(ctx context.Context, svc string, found func(Service), log *slog.Logger) {
	conn, err := net.ListenMulticastUDP("udp4", nil, group)
	if err != nil {
		log.Debug("mdns: cannot listen to announcements, queries only", "err", err)
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	pc := ipv4.NewPacketConn(conn)
	all, _ := net.Interfaces()
	for _, ifi := range all {
		if ifi.Flags&net.FlagUp != 0 && ifi.Flags&net.FlagMulticast != 0 && ifi.Flags&net.FlagLoopback == 0 {
			_ = pc.JoinGroup(&ifi, group)
		}
	}
	buf := make([]byte, 9000)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		for _, s := range ParseServices(buf[:n], svc, src.IP) {
			found(s)
		}
	}
}

// ParseServices extracts the instances of svc ("_x._tcp.local.") from an mDNS
// response. from is the sender, used when the answer has no A record.
func ParseServices(pkt []byte, svc string, from net.IP) []Service {
	var p dnsmessage.Parser
	hdr, err := p.Start(pkt)
	if err != nil || !hdr.Response {
		return nil
	}
	if err := p.SkipAllQuestions(); err != nil {
		return nil
	}
	var rrs []dnsmessage.Resource
	for _, f := range []func() ([]dnsmessage.Resource, error){p.AllAnswers, p.AllAuthorities, p.AllAdditionals} {
		r, err := f()
		rrs = append(rrs, r...)
		if err != nil {
			break
		}
	}
	svc = strings.ToLower(svc)
	type inst struct {
		s       Service
		host    string
		hasSRV  bool
		goodbye bool
	}
	byName := map[string]*inst{}
	get := func(name string) *inst {
		i := byName[name]
		if i == nil {
			label := strings.TrimSuffix(name, "."+svc)
			i = &inst{s: Service{Instance: unescape(label), TXT: map[string]string{}}}
			byName[name] = i
		}
		return i
	}
	addrs := map[string]net.IP{}
	var order []string
	for _, rr := range rrs {
		name := strings.ToLower(rr.Header.Name.String())
		switch b := rr.Body.(type) {
		case *dnsmessage.PTRResource:
			if name == svc {
				target := strings.ToLower(b.PTR.String())
				if _, ok := byName[target]; !ok {
					order = append(order, target)
				}
				i := get(target)
				i.goodbye = rr.Header.TTL == 0
			}
		case *dnsmessage.SRVResource:
			if strings.HasSuffix(name, "."+svc) {
				if _, ok := byName[name]; !ok {
					order = append(order, name)
				}
				i := get(name)
				i.s.Port = b.Port
				i.host = strings.ToLower(b.Target.String())
				i.hasSRV = true
			}
		case *dnsmessage.TXTResource:
			if strings.HasSuffix(name, "."+svc) {
				if _, ok := byName[name]; !ok {
					order = append(order, name)
				}
				i := get(name)
				for _, t := range b.TXT {
					k, v, _ := strings.Cut(t, "=")
					i.s.TXT[strings.ToLower(k)] = v
				}
			}
		case *dnsmessage.AResource:
			addrs[name] = net.IP(b.A[:])
		}
	}
	var out []Service
	for _, name := range order {
		i := byName[name]
		if !i.hasSRV && !i.goodbye {
			continue // a bare PTR: the next query will bring the rest
		}
		i.s.Goodbye = i.goodbye
		i.s.Host = strings.TrimSuffix(i.host, ".")
		if ip := addrs[i.host]; ip != nil {
			i.s.IP = ip
		} else if from != nil {
			i.s.IP = from
		}
		out = append(out, i.s)
	}
	return out
}

// unescape removes the DNS escapes of a label ("\032" for a space, "\." ...).
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			if i+3 < len(s) && isDigit(s[i+1]) && isDigit(s[i+2]) && isDigit(s[i+3]) {
				b.WriteByte(byte((s[i+1]-'0')*100 + (s[i+2]-'0')*10 + (s[i+3] - '0')))
				i += 3
				continue
			}
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
