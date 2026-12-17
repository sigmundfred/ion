package bbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// fakeBox mimics the Bbox API: answers wrapped in one-element arrays, hosts and
// writes behind the BBOX_ID cookie, btoken required for POST.
type fakeBox struct {
	mu       sync.Mutex
	password string
	hosts    []string // JSON host objects
	online   bool
	reboots  int
	logins   int
}

func newFakeBox(t *testing.T, password string) (*fakeBox, *httptest.Server) {
	f := &fakeBox{password: password, online: true, hosts: []string{
		`{"id":1,"hostname":"nas","macaddress":"AA:BB:CC:00:00:01","ipaddress":"192.168.1.20","link":"Ethernet","active":1}`,
		`{"id":2,"hostname":"iphone-fred","macaddress":"aa:bb:cc:00:00:02","ipaddress":"192.168.1.30","link":"Wifi 5","active":1}`,
		`{"id":3,"hostname":"vieux-pc","macaddress":"aa:bb:cc:00:00:03","ipaddress":"","link":"Ethernet","active":0}`,
	}}
	authed := func(r *http.Request) bool {
		c, err := r.Cookie("BBOX_ID")
		return err == nil && c.Value == "session-ok"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/device", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"device":{"now":"2026-12-15T11:00:00+0100","status":1,"numberofboots":7,"modelname":"F@st5696b","serialnumber":"AN2030000123","main":{"version":"25.2.10","date":"2025-11-01"},"uptime":"86400","temperature":{"current":56,"status":""}}}]`)
	})
	mux.HandleFunc("GET /api/v1/device/mem", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"device":{"mem":{"total":1000,"free":250,"cached":100}}}]`)
	})
	mux.HandleFunc("GET /api/v1/wan/ip", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		st, ip := 2, "Up"
		if !f.online {
			st, ip = 0, "Down"
		}
		f.mu.Unlock()
		fmt.Fprintf(w, `[{"wan":{"internet":{"state":%d},"interface":{"id":1,"default":1,"state":1},"ip":{"address":"89.1.2.3","state":"%s"},"link":{"state":"Up","type":"FTTH"}}}]`, st, ip)
	})
	mux.HandleFunc("GET /api/v1/wan/ip/stats", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"wan":{"ip":{"stats":{"rx":{"bytes":"123","bandwidth":12345,"maxBandwidth":1000000},"tx":{"bytes":"45","bandwidth":678,"maxBandwidth":700000}}}}}]`)
	})
	mux.HandleFunc("GET /api/v1/hosts", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"exception":{"code":"401"}}`)
			return
		}
		f.mu.Lock()
		list := ""
		for i, h := range f.hosts {
			if i > 0 {
				list += ","
			}
			list += h
		}
		f.mu.Unlock()
		fmt.Fprintf(w, `[{"hosts":{"list":[%s]}}]`, list)
	})
	mux.HandleFunc("POST /api/v1/login", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.PostForm.Get("password") != f.password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		f.logins++
		f.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "BBOX_ID", Value: "session-ok", Path: "/"})
	})
	mux.HandleFunc("GET /api/v1/device/token", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `[{"device":{"token":"tok123","now":"x","expires":"y"}}]`)
	})
	mux.HandleFunc("POST /api/v1/device/reboot", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) || r.URL.Query().Get("btoken") != "tok123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		f.reboots++
		f.mu.Unlock()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeBox) setHosts(h ...string) {
	f.mu.Lock()
	f.hosts = h
	f.mu.Unlock()
}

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

func (s *fakeSink) AddDevice(d connector.Device) {
	s.mu.Lock()
	s.devices[d.Local] = d
	s.mu.Unlock()
}

func (s *fakeSink) SetAttrs(local string, set map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state[local] == nil {
		s.state[local] = map[string]any{}
	}
	for k, v := range set {
		s.state[local][k] = v
	}
}

func (s *fakeSink) Signal(local, name string, data map[string]any) {
	s.mu.Lock()
	s.signals = append(s.signals, sig{local, name, data})
	s.mu.Unlock()
}

func (s *fakeSink) attr(local, k string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state[local][k]
}

func TestBoxState(t *testing.T) {
	f, srv := newFakeBox(t, "secret")
	sink := newSink()
	b := NewBridge(NewClient(srv.URL, "secret", false), sink, Options{})
	ctx := context.Background()
	b.Poll(ctx)
	b.PollHosts(ctx)

	const box = "AN2030000123"
	d, ok := sink.devices[box]
	if !ok || d.Model != "F@st5696b" {
		t.Fatalf("box not declared: %+v", sink.devices)
	}
	if _, ok := d.Caps["temperature"]; !ok {
		t.Fatal("temperature capability missing")
	}
	want := map[string]any{
		"x-bbox.device.reachable": true,
		"x-bbox.device.model":     "F@st5696b",
		"x-bbox.device.firmware":  "25.2.10",
		"x-bbox.device.uptime":    int64(86400),
		"x-bbox.device.boots":     int64(7),
		"x-bbox.device.memory":    int64(75),
		"temperature.value":       56.0,
		"x-bbox.wan.online":       true,
		"x-bbox.wan.ip":           "89.1.2.3",
		"x-bbox.wan.link":         "ftth",
		"x-bbox.wan.rx":           12.35,
		"x-bbox.wan.tx":           0.68,
		"x-bbox.wan.rx_max":       1000.0,
		"x-bbox.lan.hosts":        int64(2),
		"x-bbox.lan.wifi":         int64(1),
		"x-bbox.lan.ethernet":     int64(1),
	}
	for k, v := range want {
		if got := sink.attr(box, k); got != v {
			t.Errorf("%s = %#v, want %#v", k, got, v)
		}
	}
	if len(sink.devices) != 4 {
		t.Errorf("want the box and its 3 hosts, got %d devices", len(sink.devices))
	}
	phone := map[string]any{
		"x-bbox.presence.home": true, "x-bbox.presence.connected": true, "x-bbox.presence.ip": "192.168.1.30",
		"x-bbox.presence.wifi": true, "x-bbox.presence.link": "Wifi 5", "x-bbox.presence.mac": "aa:bb:cc:00:00:02",
		"x-bbox.presence.hostname": "iphone-fred",
	}
	for k, v := range phone {
		if got := sink.attr("aabbcc000002", k); got != v {
			t.Errorf("phone %s = %#v, want %#v", k, got, v)
		}
	}
	if sink.attr("aabbcc000003", "x-bbox.presence.home") != false {
		t.Errorf("inactive host should be away: %v", sink.state["aabbcc000003"])
	}
	if sink.devices["aabbcc000002"].Name != "iphone-fred" {
		t.Errorf("host name: %+v", sink.devices["aabbcc000002"])
	}
	if len(sink.signals) != 0 {
		t.Fatalf("no join signal expected on the first poll: %v", sink.signals)
	}

	// The phone leaves, the old PC comes back, the Internet link goes down.
	f.setHosts(
		`{"hostname":"nas","macaddress":"AA:BB:CC:00:00:01","ipaddress":"192.168.1.20","link":"Ethernet","active":1}`,
		`{"hostname":"iphone-fred","macaddress":"aa:bb:cc:00:00:02","ipaddress":"192.168.1.30","link":"Wifi 5","active":0}`,
		`{"hostname":"vieux-pc","macaddress":"aa:bb:cc:00:00:03","ipaddress":"192.168.1.40","link":"Ethernet","active":"1"}`,
	)
	f.mu.Lock()
	f.online = false
	f.mu.Unlock()
	b.Poll(ctx)
	b.PollHosts(ctx)
	if sink.attr("aabbcc000002", "x-bbox.presence.home") != false {
		t.Error("phone should be away")
	}
	if sink.attr(box, "x-bbox.wan.online") != false {
		t.Error("WAN should be offline")
	}
	got := map[string]string{}
	for _, s := range sink.signals {
		got[s.name] = s.data["name"].(string)
	}
	if got["x-bbox.lan.left"] != "iphone-fred" || got["x-bbox.lan.joined"] != "vieux-pc" {
		t.Errorf("signals: %+v", sink.signals)
	}
	if f.logins != 1 {
		t.Errorf("logins = %d, want 1 (session cookie reused)", f.logins)
	}
}

func TestNoPassword(t *testing.T) {
	_, srv := newFakeBox(t, "secret")
	sink := newSink()
	b := NewBridge(NewClient(srv.URL, "", false), sink, Options{})
	ctx := context.Background()
	b.Poll(ctx)
	b.PollHosts(ctx)
	b.PollHosts(ctx)
	if sink.attr("AN2030000123", "x-bbox.wan.online") != true {
		t.Fatal("public endpoints should work without password")
	}
	if sink.attr("AN2030000123", "x-bbox.lan.hosts") != nil {
		t.Fatal("hosts should not be reported without password")
	}
	err := b.Action(ctx, "AN2030000123", "x-bbox.device.reboot", nil)
	var ae *connector.ActionError
	if !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("reboot without password: %v", err)
	}
}

func TestReboot(t *testing.T) {
	f, srv := newFakeBox(t, "secret")
	sink := newSink()
	b := NewBridge(NewClient(srv.URL, "secret", false), sink, Options{})
	ctx := context.Background()
	b.Poll(ctx)
	if err := b.Action(ctx, "AN2030000123", "x-bbox.device.reboot", nil); err != nil {
		t.Fatal(err)
	}
	if f.reboots != 1 {
		t.Fatalf("reboots = %d", f.reboots)
	}
	var ae *connector.ActionError
	if err := b.Action(ctx, "AN2030000123", "x-bbox.device.nope", nil); !errors.As(err, &ae) || ae.Code != protocol.CodeUnknownCommand {
		t.Fatalf("unknown command: %v", err)
	}
	if err := b.Action(ctx, "other", "x-bbox.device.reboot", nil); !errors.As(err, &ae) || ae.Code != protocol.CodeUnknownDevice {
		t.Fatalf("unknown device: %v", err)
	}

	bad := NewBridge(NewClient(srv.URL, "wrong", false), newSink(), Options{})
	bad.Poll(ctx)
	if err := bad.Action(ctx, "AN2030000123", "x-bbox.device.reboot", nil); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("wrong password: %v", err)
	}
}

func TestUnreachable(t *testing.T) {
	_, srv := newFakeBox(t, "")
	sink := newSink()
	b := NewBridge(NewClient(srv.URL, "", false), sink, Options{})
	b.Poll(context.Background())
	srv.Close()
	b.Poll(context.Background())
	if sink.attr("AN2030000123", "x-bbox.device.reachable") != false {
		t.Fatal("box should be unreachable")
	}
}

func TestNormMAC(t *testing.T) {
	for in, want := range map[string]string{
		"AA:BB:CC:DD:EE:FF": "aa:bb:cc:dd:ee:ff",
		"aa-bb-cc-dd-ee-ff": "aa:bb:cc:dd:ee:ff",
		"aabbccddeeff":      "aa:bb:cc:dd:ee:ff",
		"aabbcc":            "",
	} {
		if got := NormMAC(in); got != want {
			t.Errorf("NormMAC(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCapsValid(t *testing.T) {
	for name, c := range Caps(true) {
		r := protocol.ResolveCap(name, c)
		if len(r.Attrs) == 0 {
			t.Errorf("%s has no attributes", name)
		}
	}
	if err := protocol.CheckValue(Caps(false)["x-bbox.device"].Attrs["memory"], int64(75)); err != nil {
		t.Fatal(err)
	}
}

func TestTrackAndAwayDelay(t *testing.T) {
	f, srv := newFakeBox(t, "secret")
	sink := newSink()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	b := NewBridge(NewClient(srv.URL, "secret", false), sink, Options{
		Track: []string{"AA-BB-CC-00-00-02", "aabbcc000009"}, AwayDelay: 3 * time.Minute,
		Now: func() time.Time { return now },
	})
	ctx := context.Background()
	b.Poll(ctx)
	b.PollHosts(ctx)
	if len(sink.devices) != 3 {
		t.Fatalf("want the box and the 2 tracked hosts, got %v", sink.devices)
	}
	if sink.attr("aabbcc000009", "x-bbox.presence.home") != false {
		t.Errorf("tracked host unknown to the box should be away: %v", sink.state["aabbcc000009"])
	}
	if sink.attr(AN, "x-bbox.lan.hosts") != int64(2) {
		t.Errorf("counters must include untracked hosts: %v", sink.attr(AN, "x-bbox.lan.hosts"))
	}

	// The phone falls asleep: still home within the delay, away after.
	f.setHosts(`{"hostname":"iphone-fred","macaddress":"aa:bb:cc:00:00:02","link":"Wifi 5","active":0}`)
	now = now.Add(time.Minute)
	b.PollHosts(ctx)
	if sink.attr("aabbcc000002", "x-bbox.presence.home") != true || sink.attr("aabbcc000002", "x-bbox.presence.connected") != false {
		t.Errorf("within the delay: %v", sink.state["aabbcc000002"])
	}
	now = now.Add(2 * time.Minute)
	b.PollHosts(ctx)
	if sink.attr("aabbcc000002", "x-bbox.presence.home") != false {
		t.Errorf("after the delay: %v", sink.state["aabbcc000002"])
	}
	if len(sink.signals) != 1 || sink.signals[0].name != "x-bbox.lan.left" {
		t.Errorf("signals: %+v", sink.signals)
	}
	// Back on the Wi-Fi.
	f.setHosts(`{"hostname":"iphone-fred","macaddress":"aa:bb:cc:00:00:02","link":"Wifi 5","active":1}`)
	now = now.Add(time.Minute)
	b.PollHosts(ctx)
	if sink.attr("aabbcc000002", "x-bbox.presence.home") != true || len(sink.signals) != 2 || sink.signals[1].name != "x-bbox.lan.joined" {
		t.Errorf("back home: %v %+v", sink.state["aabbcc000002"], sink.signals)
	}
	var ae *connector.ActionError
	if err := b.Action(ctx, "aabbcc000002", "x-bbox.device.reboot", nil); !errors.As(err, &ae) || ae.Code != protocol.CodeUnknownCommand {
		t.Fatalf("command on a host: %v", err)
	}
}

const AN = "AN2030000123"
