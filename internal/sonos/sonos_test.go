package sonos

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

type fakeSink struct {
	mu      sync.Mutex
	devices map[string]connector.Device
	state   map[string]map[string]any
}

func newSink() *fakeSink {
	return &fakeSink{devices: map[string]connector.Device{}, state: map[string]map[string]any{}}
}

func (s *fakeSink) AddDevice(d connector.Device) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices[d.Local] = d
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

func (s *fakeSink) get(local, k string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state[local][k]
}

func setup(t *testing.T) (*fakeHousehold, *fakeSink, *Bridge) {
	h := newHousehold(t)
	sink := newSink()
	b := NewBridge(NewClient(), sink, Options{NodeID: "sonos", Hosts: []string{h.base("RINCON_C")}, NoDiscovery: true})
	ctx := context.Background()
	b.Refresh(ctx)
	b.Poll(ctx)
	return h, sink, b
}

func TestDiscoveryAndState(t *testing.T) {
	_, sink, b := setup(t)
	if len(sink.devices) != 3 {
		t.Fatalf("want 3 speakers (sub hidden), got %v", sink.devices)
	}
	d := sink.devices["RINCON_B"]
	if d.Name != "Cuisine" || d.Room != "Cuisine" || d.Vendor != "Sonos" || d.Model != "One" {
		t.Fatalf("device %+v", d)
	}
	if v := d.Caps["x-sonos.favorite"].Cmds["play"].Args["name"].Values; len(v) != 2 || v[0] != "Jazz" {
		t.Fatalf("favourites enum %v", v)
	}
	// Cuisine follows its coordinator Salon.
	want := map[string]any{
		"media.state": "playing", "media.title": "Ma chanson", "media.artist": "Un artiste", "media.album": "Un album",
		"media.source": "spotify", "volume.value": 20, "volume.muted": false, "x-sonos.group.coordinator": "sonos.RINCON_A",
	}
	for k, v := range want {
		if got := sink.get("RINCON_B", k); got != v {
			t.Errorf("%s = %v, want %v", k, got, v)
		}
	}
	if art, _ := sink.get("RINCON_A", "media.art").(string); !strings.HasPrefix(art, "http://127.0.0.1:") || !strings.HasSuffix(art, "/getaa?s=1&u=x") {
		t.Errorf("art %q", art)
	}
	if sink.get("RINCON_C", "media.state") != "stopped" {
		t.Errorf("Bureau state %v", sink.get("RINCON_C", "media.state"))
	}
	if len(b.Speakers()) != 3 {
		t.Fatal(b.Speakers())
	}
}

func TestActions(t *testing.T) {
	h, sink, b := setup(t)
	ctx := context.Background()

	// Transport on a member goes to the coordinator; volume stays on the speaker.
	if err := b.Action(ctx, "RINCON_B", "media.pause", nil); err != nil {
		t.Fatal(err)
	}
	if !h.called("RINCON_A Pause") || h.speakers["RINCON_A"].state != "PAUSED_PLAYBACK" {
		t.Fatal("pause not sent to coordinator")
	}
	if err := b.Action(ctx, "RINCON_B", "media.toggle", nil); err != nil || h.speakers["RINCON_A"].state != "PLAYING" {
		t.Fatalf("toggle: %v", err)
	}
	if err := b.Action(ctx, "RINCON_B", "volume.set", map[string]any{"value": int64(35)}); err != nil {
		t.Fatal(err)
	}
	if h.speakers["RINCON_B"].volume != 35 || h.speakers["RINCON_A"].volume != 20 || sink.get("RINCON_B", "volume.value") != 35 {
		t.Fatal("volume.set")
	}
	if err := b.Action(ctx, "RINCON_B", "volume.step", map[string]any{"delta": float64(-5)}); err != nil || h.speakers["RINCON_B"].volume != 30 {
		t.Fatalf("volume.step: %v", err)
	}
	if err := b.Action(ctx, "RINCON_C", "volume.mute", nil); err != nil || !h.speakers["RINCON_C"].mute || sink.get("RINCON_C", "volume.muted") != true {
		t.Fatalf("mute: %v", err)
	}

	// A playlist favourite goes through the queue, a radio is set directly.
	if err := b.Action(ctx, "RINCON_C", "x-sonos.favorite.play", map[string]any{"name": "jazz"}); err != nil {
		t.Fatal(err)
	}
	bc := h.speakers["RINCON_C"]
	if len(bc.queue) != 1 || bc.uri != "x-rincon-queue:RINCON_C#0" || bc.state != "PLAYING" {
		t.Fatalf("playlist: queue %v uri %s state %s", bc.queue, bc.uri, bc.state)
	}
	if err := b.Action(ctx, "RINCON_C", "x-sonos.favorite.play", map[string]any{"name": "FIP"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(bc.uri, "x-sonosapi-stream:s24940") {
		t.Fatalf("radio uri %s", bc.uri)
	}
	// A radio cannot pause: fall back to stop.
	if err := b.Action(ctx, "RINCON_C", "media.pause", nil); err != nil || bc.state != "STOPPED" {
		t.Fatalf("pause radio: %v state %s", err, bc.state)
	}

	// Grouping by room name, then leaving.
	if err := b.Action(ctx, "RINCON_C", "x-sonos.group.join", map[string]any{"target": "cuisine"}); err != nil {
		t.Fatal(err)
	}
	if h.coord["RINCON_C"] != "RINCON_A" {
		t.Fatal("join should target Cuisine's coordinator")
	}
	b.Refresh(ctx)
	if sink.get("RINCON_C", "x-sonos.group.coordinator") != "sonos.RINCON_A" {
		t.Fatal("coordinator not updated")
	}
	if err := b.Action(ctx, "RINCON_C", "x-sonos.group.leave", nil); err != nil || h.coord["RINCON_C"] != "RINCON_C" {
		t.Fatalf("leave: %v", err)
	}

	b.Refresh(ctx)

	// Errors.
	var ae *connector.ActionError
	if err := b.Action(ctx, "RINCON_C", "x-sonos.favorite.play", map[string]any{"name": "Nope"}); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("unknown favourite: %v", err)
	}
	if err := b.Action(ctx, "RINCON_X", "media.play", nil); !errors.As(err, &ae) || ae.Code != protocol.CodeUnknownDevice {
		t.Fatalf("unknown device: %v", err)
	}
	h.speakers["RINCON_C"].srv.Close()
	ctx2, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := b.Action(ctx2, "RINCON_C", "media.play", nil); !errors.As(err, &ae) || ae.Code != protocol.CodeUnreachable {
		t.Fatalf("unreachable: %v", err)
	}
}

func TestParseTopologyS1(t *testing.T) {
	m, err := ParseTopology(`<ZoneGroups><ZoneGroup Coordinator="RINCON_1" ID="RINCON_1:5"><ZoneGroupMember UUID="RINCON_1" Location="http://192.168.1.20:1400/xml/device_description.xml" ZoneName="Chambre"/></ZoneGroup></ZoneGroups>`)
	if err != nil || len(m) != 1 || m[0].Base != "http://192.168.1.20:1400" || !m[0].IsCoord {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestParseSSDP(t *testing.T) {
	resp := "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age = 1800\r\nEXT:\r\nLOCATION: http://192.168.1.21:1400/xml/device_description.xml\r\nSERVER: Linux UPnP/1.0 Sonos/80.1-55014 (ZPS9)\r\nST: urn:schemas-upnp-org:device:ZonePlayer:1\r\nUSN: uuid:RINCON_1::urn:schemas-upnp-org:device:ZonePlayer:1\r\n\r\n"
	if got := parseSSDP([]byte(resp)); got != "http://192.168.1.21:1400" {
		t.Fatal(got)
	}
	if got := parseSSDP([]byte("HTTP/1.1 200 OK\r\nLOCATION: http://x/desc.xml\r\nSERVER: hue\r\n\r\n")); got != "" {
		t.Fatal(got)
	}
	if BaseURL("192.168.1.5") != "http://192.168.1.5:1400" || BaseURL("10.0.0.2:1401") != "http://10.0.0.2:1401" {
		t.Fatal("BaseURL")
	}
}

func TestSource(t *testing.T) {
	for uri, want := range map[string]string{
		"x-sonos-htastream:RINCON_1:spdif": "tv", "x-rincon-mp3radio:http://x": "radio", "x-sonosapi-stream:s1?sid=254": "radio",
		"x-rincon-stream:RINCON_1": "line-in", "x-sonos-vli:RINCON_1:1": "airplay", "": "",
	} {
		if got := Source(uri); got != want {
			t.Errorf("Source(%q) = %q, want %q", uri, got, want)
		}
	}
}

func TestSameRoomName(t *testing.T) {
	h := newHousehold(t)
	h.speakers["RINCON_C"].room = "Salon"
	h.coord["RINCON_B"] = "RINCON_B"
	sink := newSink()
	b := NewBridge(NewClient(), sink, Options{NodeID: "sonos", Hosts: []string{h.base("RINCON_A")}, NoDiscovery: true})
	b.Refresh(context.Background())
	if a, c := sink.devices["RINCON_A"], sink.devices["RINCON_C"]; a.Name != "Salon (One)" || c.Name != "Salon (One)" || a.Room != "Salon" {
		t.Fatalf("names %q %q room %q", a.Name, c.Name, a.Room)
	}
	if sink.devices["RINCON_B"].Name != "Cuisine" {
		t.Fatal(sink.devices["RINCON_B"].Name)
	}
}

func TestDiscoverReturns(t *testing.T) {
	start := time.Now()
	if _, err := Discover(context.Background(), 300*time.Millisecond); err != nil {
		t.Log(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Discover took %v", d)
	}
}
