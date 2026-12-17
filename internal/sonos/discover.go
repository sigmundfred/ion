package sonos

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
)

var ssdpGroup = &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}

const searchMsg = "M-SEARCH * HTTP/1.1\r\n" +
	"HOST: 239.255.255.250:1900\r\n" +
	"MAN: \"ssdp:discover\"\r\n" +
	"MX: 1\r\n" +
	"ST: urn:schemas-upnp-org:device:ZonePlayer:1\r\n\r\n"

// Discover sends an SSDP search from every up, multicast-capable interface that
// has an IPv4 address, one socket per interface in parallel, and returns the base
// URLs ("http://ip:1400") of the speakers that answered within wait.
// One answer is enough: the zone group topology of any speaker lists the others.
//
// One socket per interface matters on macOS: a send on a virtual interface
// (vmenet, bridge100 of a VM) can block, and sharing the socket with it can make
// the replies received on en0 disappear.
func Discover(ctx context.Context, wait time.Duration) ([]string, error) {
	deadline := time.Now().Add(wait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	var (
		mu   sync.Mutex
		seen = map[string]bool{}
		out  []string
		wg   sync.WaitGroup
		errs []error
	)
	add := func(base string) {
		mu.Lock()
		defer mu.Unlock()
		if !seen[base] {
			seen[base] = true
			out = append(out, base)
		}
	}
	search := func(ifi *net.Interface, local net.IP) {
		defer wg.Done()
		err := searchOn(ctx, ifi, local, deadline, add)
		if err != nil {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		}
	}
	n := 0
	ifs, _ := net.Interfaces()
	for i := range ifs {
		ifi := &ifs[i]
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		ip := ifaceIPv4(ifi)
		if ip == nil {
			continue
		}
		n++
		wg.Add(1)
		go search(ifi, ip)
	}
	if n == 0 { // let the system pick the interface
		n++
		wg.Add(1)
		go search(nil, nil)
	}
	wg.Wait()
	if len(out) == 0 && len(errs) == n {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// ifaceIPv4 returns the first IPv4 address of ifi, or nil.
func ifaceIPv4(ifi *net.Interface) net.IP {
	addrs, err := ifi.Addrs()
	if err != nil {
		return nil
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip4 := n.IP.To4(); ip4 != nil && !ip4.IsLinkLocalUnicast() {
				return ip4
			}
		}
	}
	return nil
}

// searchOn sends one M-SEARCH from local on ifi (nil = system choice) and reports
// the speakers that answer before deadline. It never blocks past deadline or ctx.
func searchOn(ctx context.Context, ifi *net.Interface, local net.IP, deadline time.Time, add func(string)) error {
	laddr := &net.UDPAddr{IP: local}
	c, err := net.ListenUDP("udp4", laddr)
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	_ = c.SetDeadline(deadline)
	pc := ipv4.NewPacketConn(c)
	_ = pc.SetMulticastTTL(2)
	if ifi != nil {
		if err := pc.SetMulticastInterface(ifi); err != nil {
			return err
		}
	}
	if _, err := c.WriteTo([]byte(searchMsg), ssdpGroup); err != nil {
		return err
	}
	buf := make([]byte, 2048)
	for {
		n, _, err := c.ReadFrom(buf)
		if err != nil {
			return nil // deadline or closed
		}
		if base := parseSSDP(buf[:n]); base != "" {
			add(base)
		}
	}
}

// parseSSDP returns the base URL of a Sonos search response, or "".
func parseSSDP(b []byte) string {
	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(b)), nil)
	if err != nil {
		return ""
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if !strings.Contains(resp.Header.Get("Server"), "Sonos") && !strings.Contains(resp.Header.Get("St"), "ZonePlayer") {
		return ""
	}
	if i := strings.Index(loc, "/xml/"); i > 0 {
		return loc[:i]
	}
	return ""
}

// BaseURL turns "192.168.1.20" or "192.168.1.20:1400" into "http://192.168.1.20:1400".
func BaseURL(host string) string {
	if strings.HasPrefix(host, "http://") {
		return strings.TrimSuffix(host, "/")
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "1400")
	}
	return "http://" + host
}
