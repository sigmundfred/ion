package camera

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Found is a camera that answered the ONVIF discovery.
type Found struct {
	XAddr    string `json:"xaddr"` // device service URL
	Host     string `json:"host"`
	Name     string `json:"name,omitempty"`
	Hardware string `json:"hardware,omitempty"`
}

const wsdAddr = "239.255.255.250:3702"

// Discover sends a WS-Discovery probe for ONVIF video devices and gathers the
// answers for wait.
func Discover(ctx context.Context, wait time.Duration) ([]Found, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	dst, _ := net.ResolveUDPAddr("udp4", wsdAddr)
	probe := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery" xmlns:dn="http://www.onvif.org/ver10/network/wsdl">
<e:Header><w:MessageID>uuid:%s</w:MessageID><w:To e:mustUnderstand="true">urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To><w:Action e:mustUnderstand="true">http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action></e:Header>
<e:Body><d:Probe><d:Types>dn:NetworkVideoTransmitter</d:Types></d:Probe></e:Body></e:Envelope>`, uuid())
	for range 2 { // UDP: send twice
		if _, err := conn.WriteToUDP([]byte(probe), dst); err != nil {
			return nil, err
		}
	}
	deadline := time.Now().Add(wait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetReadDeadline(deadline)
	var out []Found
	buf := make([]byte, 65536)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			break // deadline
		}
		for _, f := range parseProbeMatch(buf[:n], from.IP.String()) {
			if !slices.ContainsFunc(out, func(o Found) bool { return o.XAddr == f.XAddr }) {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

func parseProbeMatch(b []byte, from string) []Found {
	var env struct {
		Matches []struct {
			XAddrs string `xml:"XAddrs"`
			Scopes string `xml:"Scopes"`
		} `xml:"Body>ProbeMatches>ProbeMatch"`
	}
	if xml.Unmarshal(b, &env) != nil {
		return nil
	}
	var out []Found
	for _, m := range env.Matches {
		addrs := strings.Fields(m.XAddrs)
		if len(addrs) == 0 {
			continue
		}
		// Prefer the address the answer came from (cameras list IPv6 and link-local ones too).
		x := addrs[0]
		for _, a := range addrs {
			if u, err := url.Parse(a); err == nil && u.Hostname() == from {
				x = a
			}
		}
		f := Found{XAddr: x, Host: from}
		for _, sc := range strings.Fields(m.Scopes) {
			v, _ := url.PathUnescape(sc[strings.LastIndexByte(sc, '/')+1:])
			switch {
			case strings.Contains(sc, "onvif.org/name/"):
				f.Name = v
			case strings.Contains(sc, "onvif.org/hardware/"):
				f.Hardware = v
			}
		}
		out = append(out, f)
	}
	return out
}

func uuid() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// ONVIFInfo is what Resolve learns about a camera.
type ONVIFInfo struct {
	Vendor, Model string
	MAC           string
	Stream        string // RTSP URL of the first (main) profile
	Snapshot      string // HTTP URL of its JPEG still, if any
}

// DeviceURL turns "192.168.1.20", "192.168.1.20:8000" or a full URL into the
// ONVIF device service URL.
func DeviceURL(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		if u, err := url.Parse(s); err == nil && (u.Path == "" || u.Path == "/") {
			u.Path = "/onvif/device_service"
			return u.String()
		}
		return s
	}
	return "http://" + s + "/onvif/device_service"
}

// ONVIF is a minimal ONVIF client: the device and media services, enough to
// find the stream and snapshot URLs.
type ONVIF struct {
	XAddr      string
	User, Pass string
	HTTP       *http.Client
	offset     time.Duration // camera clock minus ours, for the WS-Security timestamp
}

// Resolve asks the camera for its identity and its main stream.
func (o *ONVIF) Resolve(ctx context.Context) (ONVIFInfo, error) {
	var info ONVIFInfo
	o.syncClock(ctx)
	var di struct {
		Manufacturer string `xml:"Body>GetDeviceInformationResponse>Manufacturer"`
		Model        string `xml:"Body>GetDeviceInformationResponse>Model"`
	}
	if err := o.call(ctx, o.XAddr, `<GetDeviceInformation xmlns="http://www.onvif.org/ver10/device/wsdl"/>`, &di); err != nil {
		return info, err
	}
	info.Vendor, info.Model = strings.TrimSpace(di.Manufacturer), strings.TrimSpace(di.Model)

	var caps struct {
		Media string `xml:"Body>GetCapabilitiesResponse>Capabilities>Media>XAddr"`
	}
	if err := o.call(ctx, o.XAddr, `<GetCapabilities xmlns="http://www.onvif.org/ver10/device/wsdl"><Category>Media</Category></GetCapabilities>`, &caps); err != nil {
		return info, err
	}
	media := o.sameHost(strings.TrimSpace(caps.Media))
	if media == "" {
		return info, errors.New("onvif: no media service")
	}
	var prof struct {
		Profiles []struct {
			Token string `xml:"token,attr"`
		} `xml:"Body>GetProfilesResponse>Profiles"`
	}
	if err := o.call(ctx, media, `<GetProfiles xmlns="http://www.onvif.org/ver10/media/wsdl"/>`, &prof); err != nil {
		return info, err
	}
	if len(prof.Profiles) == 0 {
		return info, errors.New("onvif: no media profile")
	}
	tok := xmlEscape(prof.Profiles[0].Token)
	var su struct {
		URI string `xml:"Body>GetStreamUriResponse>MediaUri>Uri"`
	}
	err := o.call(ctx, media, `<GetStreamUri xmlns="http://www.onvif.org/ver10/media/wsdl"><StreamSetup><Stream xmlns="http://www.onvif.org/ver10/schema">RTP-Unicast</Stream><Transport xmlns="http://www.onvif.org/ver10/schema"><Protocol>RTSP</Protocol></Transport></StreamSetup><ProfileToken>`+tok+`</ProfileToken></GetStreamUri>`, &su)
	if err != nil {
		return info, err
	}
	info.Stream = o.sameHost(strings.TrimSpace(su.URI))
	var sn struct {
		URI string `xml:"Body>GetSnapshotUriResponse>MediaUri>Uri"`
	}
	if o.call(ctx, media, `<GetSnapshotUri xmlns="http://www.onvif.org/ver10/media/wsdl"><ProfileToken>`+tok+`</ProfileToken></GetSnapshotUri>`, &sn) == nil {
		info.Snapshot = o.sameHost(strings.TrimSpace(sn.URI))
	}
	var ni struct {
		MAC []string `xml:"Body>GetNetworkInterfacesResponse>NetworkInterfaces>Info>HwAddress"`
	}
	if o.call(ctx, o.XAddr, `<GetNetworkInterfaces xmlns="http://www.onvif.org/ver10/device/wsdl"/>`, &ni) == nil && len(ni.MAC) > 0 {
		info.MAC = strings.ToLower(strings.TrimSpace(ni.MAC[0]))
	}
	if info.Stream == "" {
		return info, errors.New("onvif: no stream URL")
	}
	return info, nil
}

// sameHost replaces the host of a URL given by the camera when it is not the
// one we reached it at (cameras behind NAT, or announcing another interface).
func (o *ONVIF) sameHost(s string) string {
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	base, err2 := url.Parse(o.XAddr)
	if err != nil || err2 != nil {
		return s
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && u.Hostname() != base.Hostname() && (ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
		if p := u.Port(); p != "" {
			u.Host = net.JoinHostPort(base.Hostname(), p)
		} else {
			u.Host = base.Hostname()
		}
	}
	return u.String()
}

// syncClock reads the camera's clock: WS-Security rejects a timestamp too far
// from it, and many cameras are not set to the right time.
func (o *ONVIF) syncClock(ctx context.Context) {
	var t struct {
		Y  int `xml:"Body>GetSystemDateAndTimeResponse>SystemDateAndTime>UTCDateTime>Date>Year"`
		Mo int `xml:"Body>GetSystemDateAndTimeResponse>SystemDateAndTime>UTCDateTime>Date>Month"`
		D  int `xml:"Body>GetSystemDateAndTimeResponse>SystemDateAndTime>UTCDateTime>Date>Day"`
		H  int `xml:"Body>GetSystemDateAndTimeResponse>SystemDateAndTime>UTCDateTime>Time>Hour"`
		Mi int `xml:"Body>GetSystemDateAndTimeResponse>SystemDateAndTime>UTCDateTime>Time>Minute"`
		S  int `xml:"Body>GetSystemDateAndTimeResponse>SystemDateAndTime>UTCDateTime>Time>Second"`
	}
	user := o.User
	o.User = "" // this call needs no authentication
	err := o.call(ctx, o.XAddr, `<GetSystemDateAndTime xmlns="http://www.onvif.org/ver10/device/wsdl"/>`, &t)
	o.User = user
	if err == nil && t.Y > 2000 {
		o.offset = time.Date(t.Y, time.Month(t.Mo), t.D, t.H, t.Mi, t.S, 0, time.UTC).Sub(time.Now())
	}
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// security returns the WS-Security header (UsernameToken, password digest).
func (o *ONVIF) security() string {
	if o.User == "" {
		return ""
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	created := time.Now().Add(o.offset).UTC().Format("2006-01-02T15:04:05.000Z")
	h := sha1.New()
	h.Write(nonce)
	h.Write([]byte(created))
	h.Write([]byte(o.Pass))
	return `<Security s:mustUnderstand="1" xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"><UsernameToken><Username>` +
		xmlEscape(o.User) + `</Username><Password Type="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest">` +
		base64.StdEncoding.EncodeToString(h.Sum(nil)) + `</Password><Nonce EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary">` +
		base64.StdEncoding.EncodeToString(nonce) + `</Nonce><Created xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">` +
		created + `</Created></UsernameToken></Security>`
}

func (o *ONVIF) call(ctx context.Context, endpoint, body string, out any) error {
	env := `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Header>` +
		o.security() + `</s:Header><s:Body>` + body + `</s:Body></s:Envelope>`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(env))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", `application/soap+xml; charset=utf-8`)
	cli := o.HTTP
	if cli == nil {
		cli = &http.Client{Timeout: 10 * time.Second}
	}
	res, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		var f struct {
			Reason string `xml:"Body>Fault>Reason>Text"`
		}
		_ = xml.Unmarshal(b, &f)
		if res.StatusCode == http.StatusUnauthorized || strings.Contains(strings.ToLower(f.Reason), "auth") {
			return errors.New("onvif: wrong user or password")
		}
		return fmt.Errorf("onvif: HTTP %d %s", res.StatusCode, strings.TrimSpace(f.Reason))
	}
	return xml.Unmarshal(b, out)
}
