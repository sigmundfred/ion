package deco

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/broker"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

const (
	masterMAC = "78-8C-B5-00-00-01"
	slaveMAC  = "78-8C-B5-00-00-02"
	master    = "788cb5000001"
	slave     = "788cb5000002"
	phone     = "aabbcc000002"
)

// rsaKey is a private key of any size (crypto/rsa refuses 512 bits).
type rsaKey struct{ n, d *big.Int }

func newKey(t *testing.T, bits int) rsaKey {
	e := big.NewInt(65537)
	for {
		p, err1 := rand.Prime(rand.Reader, bits/2)
		q, err2 := rand.Prime(rand.Reader, bits/2)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		one := big.NewInt(1)
		phi := new(big.Int).Mul(new(big.Int).Sub(p, one), new(big.Int).Sub(q, one))
		if d := new(big.Int).ModInverse(e, phi); d != nil && p.Cmp(q) != 0 {
			return rsaKey{new(big.Int).Mul(p, q), d}
		}
	}
}

func (k rsaKey) public() string { return fmt.Sprintf(`["%X","010001"]`, k.n) }

func (k rsaKey) decrypt(h string) (string, error) {
	raw, err := hex.DecodeString(h)
	size := (k.n.BitLen() + 7) / 8
	if err != nil || len(raw) == 0 || len(raw)%size != 0 {
		return "", fmt.Errorf("bad RSA length %d", len(raw))
	}
	var out strings.Builder
	for ; len(raw) > 0; raw = raw[size:] {
		b := new(big.Int).Exp(new(big.Int).SetBytes(raw[:size]), k.d, k.n).FillBytes(make([]byte, size))
		end := strings.IndexByte(string(b[2:]), 0)
		if b[0] != 0 || b[1] != 2 || end < 8 {
			return "", errors.New("bad PKCS#1 padding")
		}
		out.Write(b[2+end+1:])
	}
	return out.String(), nil
}

// fakeDeco mimics the API of a main Deco: RSA/AES envelope, sequence number,
// password hash, session cookie and token.
type fakeDeco struct {
	t          *testing.T
	pass, sign rsaKey
	password   string

	mu       sync.Mutex
	session  int // current session number, 0 = none
	logins   int
	failUnit string              // unit whose client_list answers HTTP 500
	clients  map[string][]string // by unit MAC
	slaveUp  bool
	reboots  []string
}

func newFake(t *testing.T) (*fakeDeco, *httptest.Server) {
	f := &fakeDeco{t: t, pass: newKey(t, 1024), sign: newKey(t, 512), password: "s3cret+é", slaveUp: true, clients: map[string][]string{
		masterMAC: {cl("AA-BB-CC-00-00-01", "nas", "wired", "main", 8000)},
		slaveMAC:  {cl("AA-BB-CC-00-00-02", "iPhone de Fred", "band5", "main", 1500)},
	}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func cl(mac, name, conn, iface string, down int) string {
	wire := "wireless"
	if conn == "wired" {
		wire = "wired"
	}
	return fmt.Sprintf(`{"mac":%q,"name":%q,"ip":"192.168.68.%s","online":true,"wire_type":%q,"connection_type":%q,"interface":%q,"down_speed":%d,"up_speed":"500"}`,
		mac, base64.StdEncoding.EncodeToString([]byte(name)), mac[len(mac)-1:], wire, conn, iface, down)
}

var signRe = regexp.MustCompile(`^k=(\d{16})&i=(\d{16})&h=([0-9a-f]{32})&s=(\d+)$`)

func (f *fakeDeco) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const seq = 304255278
	body, _ := io.ReadAll(r.Body)
	form := r.URL.Query().Get("form")
	login := r.URL.Path == "/cgi-bin/luci/;stok=/login"
	if login && form == "keys" {
		fmt.Fprintf(w, `{"result":{"username":"","password":%s},"error_code":0}`, f.pass.public())
		return
	}
	if login && form == "auth" {
		fmt.Fprintf(w, `{"result":{"key":%s,"seq":%d},"error_code":0}`, f.sign.public(), seq)
		return
	}
	q, err := url.ParseQuery(string(body))
	if err != nil {
		f.t.Errorf("body: %v", err)
	}
	sign, err := f.sign.decrypt(q.Get("sign"))
	if err != nil {
		f.t.Errorf("sign: %v", err)
	}
	m := signRe.FindStringSubmatch(sign)
	if m == nil {
		f.t.Errorf("sign = %q", sign)
		return
	}
	if want := fmt.Sprint(seq + len(q.Get("data"))); m[4] != want {
		f.t.Errorf("s = %s, want %s", m[4], want)
	}
	enc, _ := base64.StdEncoding.DecodeString(q.Get("data"))
	plain, err := aesDecrypt(m[1], m[2], enc)
	if err != nil {
		f.t.Errorf("data: %v", err)
	}
	var req struct {
		Operation string
		Params    map[string]any
	}
	if err := json.Unmarshal(plain, &req); err != nil {
		f.t.Errorf("payload %q: %v", plain, err)
	}
	answer := func(s string) {
		out, _ := aesEncrypt(m[1], m[2], []byte(s))
		json.NewEncoder(w).Encode(map[string]string{"data": base64.StdEncoding.EncodeToString(out)})
	}
	if login {
		f.logins++
		if pw, err := f.pass.decrypt(Str(req.Params, "password")); err != nil || pw != f.password {
			answer(`{"error_code":-5002,"result":{"attemptsAllowed":9}}`)
			return
		}
		f.session = f.logins
		http.SetCookie(w, &http.Cookie{Name: "sysauth", Value: fmt.Sprintf("c%d", f.session), Path: "/"})
		answer(fmt.Sprintf(`{"error_code":0,"result":{"stok":"t%d"}}`, f.session))
		return
	}
	if want := fmt.Sprintf("%x", md5.Sum([]byte("admin"+f.password))); m[3] != want {
		f.t.Errorf("hash = %s, want %s", m[3], want)
	}
	ck, _ := r.Cookie("sysauth")
	if f.session == 0 || ck == nil || ck.Value != fmt.Sprintf("c%d", f.session) || !strings.Contains(r.URL.Path, fmt.Sprintf(";stok=t%d/", f.session)) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch r.URL.Path[strings.Index(r.URL.Path, "/admin/"):] + "?" + form {
	case "/admin/device?device_list":
		st := "connected"
		if !f.slaveUp {
			st = "disconnected"
		}
		answer(fmt.Sprintf(`{"error_code":0,"result":{"device_list":[
			{"mac":%q,"role":"master","device_model":"X50","software_ver":"1.2.3","hardware_ver":"1.0","device_ip":"192.168.68.1","nickname":"living_room","inet_status":"online","group_status":"connected"},
			{"mac":%q,"role":"slave","device_model":"X50","software_ver":"1.2.3","device_ip":"192.168.68.2","custom_nickname":"w4l0YWdl","group_status":%q,"signal_level":{"band2_4":"2","band5":3}}]}}`, masterMAC, slaveMAC, st))
	case "/admin/network?wan_ipv4":
		answer(`{"error_code":0,"result":{"wan":{"dial_type":"dynamic_ip","ip_info":{"ip":"192.168.1.50"}}}}`)
	case "/admin/network?performance":
		answer(`{"error_code":0,"result":{"cpu_usage":0.07,"mem_usage":"0.42"}}`)
	case "/admin/client?client_list":
		mac := Str(req.Params, "device_mac")
		if mac == f.failUnit {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		answer(`{"error_code":0,"result":{"client_list":[` + strings.Join(f.clients[mac], ",") + `]}}`)
	case "/admin/device?system":
		for _, e := range req.Params["mac_list"].([]any) {
			f.reboots = append(f.reboots, req.Operation+" "+Str(e, "mac"))
		}
		answer(`{"error_code":0}`)
	case "/admin/system?logout":
		f.session = 0
		answer(`{"error_code":0}`)
	default:
		f.t.Errorf("unexpected %s", r.URL)
	}
}

func (f *fakeDeco) do(fn func()) { f.mu.Lock(); fn(); f.mu.Unlock() }

type sig struct {
	local, name string
	data        map[string]any
}

type fakeSink struct {
	mu      sync.Mutex
	devices map[string]connector.Device
	state   map[string]map[string]any
	signals []sig
}

func newSink() *fakeSink {
	return &fakeSink{devices: map[string]connector.Device{}, state: map[string]map[string]any{}}
}
func (s *fakeSink) AddDevice(d connector.Device) { s.devices[d.Local] = d }
func (s *fakeSink) SetAttrs(local string, set map[string]any) {
	if s.state[local] == nil {
		s.state[local] = map[string]any{}
	}
	for k, v := range set {
		s.state[local][k] = v
	}
}
func (s *fakeSink) Signal(local, name string, data map[string]any) {
	s.signals = append(s.signals, sig{local, name, data})
}

func (s *fakeSink) want(t *testing.T, local string, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if got := s.state[local]["x-deco."+k]; got != v {
			t.Errorf("%s %s = %#v, want %#v", local, k, got, v)
		}
	}
}

func TestState(t *testing.T) {
	f, srv := newFake(t)
	sink := newSink()
	b := NewBridge(NewClient(srv.URL, f.password, false, time.Minute), sink, Options{})
	b.Poll(context.Background())
	b.Poll(context.Background())
	sink.want(t, master, map[string]any{"device.online": true, "device.model": "X50", "device.firmware": "1.2.3",
		"device.cpu": int64(7), "device.memory": int64(42), "device.clients": int64(1), "wan.online": true,
		"wan.ip": "192.168.1.50", "wan.link": "dynamic_ip", "wan.rx": 9.5, "wan.tx": 1.0,
		"lan.hosts": int64(2), "lan.wifi": int64(1), "lan.ethernet": int64(1), "lan.guest": int64(0)})
	sink.want(t, slave, map[string]any{"device.online": true, "device.signal_2g": int64(2), "device.signal_5g": int64(3), "device.clients": int64(1)})
	sink.want(t, phone, map[string]any{"presence.home": true, "presence.connected": true, "presence.wifi": true,
		"presence.link": "Wifi 5", "presence.ip": "192.168.68.2", "presence.mac": "aa:bb:cc:00:00:02",
		"presence.hostname": "iPhone de Fred", "presence.deco": "Deco Étage", "presence.rx": 1.5, "presence.tx": 0.5})
	sink.want(t, "aabbcc000001", map[string]any{"presence.link": "Ethernet", "presence.wifi": false, "presence.deco": "Deco living room"})
	if len(sink.devices) != 4 || sink.devices[phone].Name != "iPhone de Fred" {
		t.Errorf("devices: %+v", sink.devices)
	}
	if len(sink.signals) != 0 || f.logins != 1 {
		t.Errorf("signals %v, logins %d", sink.signals, f.logins)
	}
	// Every published value must fit its declaration.
	for local, st := range sink.state {
		for path, v := range st {
			i := strings.LastIndex(path, ".")
			decl, ok := sink.devices[local].Caps[path[:i]].Attrs[path[i+1:]]
			if !ok {
				t.Errorf("%s: undeclared %s", local, path)
			} else if err := protocol.CheckValue(decl, v); err != nil {
				t.Errorf("%s %s: %v", local, path, err)
			}
		}
	}
}

func TestPresence(t *testing.T) {
	f, srv := newFake(t)
	sink := newSink()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	b := NewBridge(NewClient(srv.URL, f.password, false, 0), sink, Options{AwayDelay: 3 * time.Minute, Now: func() time.Time { return now },
		Track: []string{"AA-BB-CC-00-00-02", "aabbcc000009"}})
	ctx := context.Background()
	b.Poll(ctx)
	if len(sink.devices) != 4 { // 2 units, 2 tracked clients
		t.Fatalf("devices: %v", sink.devices)
	}
	sink.want(t, "aabbcc000009", map[string]any{"presence.home": false})
	sink.want(t, master, map[string]any{"lan.hosts": int64(2)})

	// A unit that does not answer says nothing about its clients.
	f.do(func() { f.failUnit = slaveMAC })
	now = now.Add(time.Hour)
	b.Poll(ctx)
	sink.want(t, phone, map[string]any{"presence.home": true, "presence.connected": true})

	phoneCl := f.clients[slaveMAC]
	f.do(func() { f.failUnit, f.clients[slaveMAC] = "", nil })
	b.Poll(ctx)
	sink.want(t, phone, map[string]any{"presence.home": true, "presence.connected": false})
	now = now.Add(3 * time.Minute)
	b.Poll(ctx)
	sink.want(t, phone, map[string]any{"presence.home": false})
	f.do(func() { f.clients[masterMAC] = phoneCl }) // back, on the other unit
	b.Poll(ctx)
	sink.want(t, phone, map[string]any{"presence.home": true, "presence.deco": "Deco living room"})
	if len(sink.signals) != 2 || sink.signals[0].name != "x-deco.lan.left" || sink.signals[1].name != "x-deco.lan.joined" ||
		sink.signals[1].local != master || sink.signals[1].data["name"] != "iPhone de Fred" {
		t.Errorf("signals: %+v", sink.signals)
	}

	f.do(func() { f.slaveUp = false })
	b.Poll(ctx)
	sink.want(t, slave, map[string]any{"device.online": false})
	srv.Close()
	b.Poll(ctx)
	sink.want(t, master, map[string]any{"device.online": true}) // one failure is not enough
	b.Poll(ctx)
	sink.want(t, master, map[string]any{"device.online": false})
	sink.want(t, phone, map[string]any{"presence.home": true})
}

func TestSessionTaken(t *testing.T) {
	f, srv := newFake(t)
	c := NewClient(srv.URL, f.password, false, time.Minute)
	now := time.Now()
	c.now = func() time.Time { return now }
	ctx := context.Background()
	read := func(force bool) error {
		_, err := c.Call(ctx, "device?form=device_list", "read", nil, force)
		return err
	}
	if err := read(false); err != nil {
		t.Fatal(err)
	}
	f.do(func() { f.session = 99 }) // the app logs in
	for range 2 {
		if err := read(false); !errors.Is(err, ErrBusy) {
			t.Fatalf("want ErrBusy, got %v", err)
		}
	}
	if f.logins != 1 {
		t.Fatalf("logins = %d: the app should be left alone", f.logins)
	}
	now = now.Add(time.Minute)
	if err := read(false); err != nil || f.logins != 2 {
		t.Fatalf("after the delay: %v, %d logins", err, f.logins)
	}
	f.do(func() { f.session = 99 })
	if err := read(true); err != nil || f.logins != 3 {
		t.Fatalf("forced: %v, %d logins", err, f.logins)
	}
	c.Logout(ctx)
	if f.session != 0 {
		t.Error("not logged out")
	}
}

func TestWrongPassword(t *testing.T) {
	f, srv := newFake(t)
	b := NewBridge(NewClient(srv.URL, "wrong", false, 0), newSink(), Options{})
	for range 5 {
		b.Poll(context.Background())
	}
	if f.logins != 1 {
		t.Fatalf("logins = %d: a wrong password must be tried only once", f.logins)
	}
}

func TestNormMAC(t *testing.T) {
	for in, want := range map[string]string{"AA-BB-CC-DD-EE-FF": "aa:bb:cc:dd:ee:ff", "aabbccddeeff": "aa:bb:cc:dd:ee:ff", "aabb": "", "zz": ""} {
		if got := NormMAC(in); got != want {
			t.Errorf("NormMAC(%q) = %q", in, got)
		}
	}
}

// TestThroughCore runs the connector against a real core.
func TestThroughCore(t *testing.T) {
	f, srv := newFake(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	topics := protocol.NewTopics("ion")
	bs, err := broker.Start(broker.Config{TCPAddr: addr, Root: topics.Root})
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(bs, topics, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); bs.Close() })
	go c.Run(ctx)

	var br *Bridge
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "deco", Kind: "deco", Version: "test",
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		}})
	if err != nil {
		t.Fatal(err)
	}
	br = NewBridge(NewClient(srv.URL, f.password, false, 0), n, Options{Poll: 100 * time.Millisecond})
	if err := n.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	go br.Run(ctx)
	wait := func(dev, attr string, want any) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			v, _ := c.Registry.Attr(dev, attr)
			if v == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s %s = %#v, want %#v", dev, attr, v, want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	wait("deco."+master, "x-deco.wan.online", true)
	wait("deco."+phone, "x-deco.presence.home", true)
	if err := c.Send(ctx, "deco."+slave, "x-deco.device.reboot", nil, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reboots) != 1 || f.reboots[0] != "reboot "+slaveMAC {
		t.Fatalf("reboots = %v", f.reboots)
	}
}
