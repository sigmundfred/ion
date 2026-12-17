package esphome

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/flynn/noise"
	"github.com/sigmundfred/ion/pkg/connector"
)

// fakeDevice is an ESPHome device: native API server, plaintext or Noise.
type fakeDevice struct {
	t        *testing.T
	ln       net.Listener
	psk      []byte
	info     DeviceInfoResponse
	entities []any
	states   []any
	cmds     chan any

	mu    sync.Mutex
	conns []framer
	wmu   sync.Mutex
}

const testKey = "px7tsbK3C7bpXHr2OevEV2ZMg/FXNYHQs5Mr5pmZJlU="

func newFake(t *testing.T, key string) *fakeDevice {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDevice{t: t, ln: ln, cmds: make(chan any, 64),
		info: DeviceInfoResponse{Name: "atelier", FriendlyName: "Atelier", MACAddress: "AA:BB:CC:DD:EE:FF",
			ESPHomeVersion: "2026.11.0", Model: "esp32dev", Manufacturer: "Espressif", SuggestedArea: "Atelier"}}
	if key != "" {
		f.psk, _ = base64.StdEncoding.DecodeString(key)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeDevice) addr() string { return f.ln.Addr().String() }

func (f *fakeDevice) send(fr framer, m any) {
	id, b := encodeMsg(m)
	f.wmu.Lock()
	defer f.wmu.Unlock()
	_ = fr.write(id, b)
}

// push sends m to every connected client.
func (f *fakeDevice) push(m any) {
	f.mu.Lock()
	conns := append([]framer(nil), f.conns...)
	f.mu.Unlock()
	for _, c := range conns {
		f.send(c, m)
	}
}

// dropAll closes every client connection.
func (f *fakeDevice) dropAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		switch x := c.(type) {
		case *plainFramer:
			x.w.(net.Conn).Close()
		case *noiseFramer:
			x.w.(net.Conn).Close()
		}
	}
	f.conns = nil
}

func (f *fakeDevice) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	var fr framer
	if f.psk != nil {
		pre, err := r.Peek(1)
		if err != nil {
			return
		}
		if pre[0] != 0x01 { // plaintext client on an encrypted device: ESPHome answers in Noise and closes
			_ = writeNoiseFrame(c, []byte{1}, []byte("atelier\x00"))
			return
		}
		if _, err := readNoiseFrame(r); err != nil { // empty hello
			return
		}
		hsFrame, err := readNoiseFrame(r)
		if err != nil || len(hsFrame) == 0 {
			return
		}
		hs, _ := noise.NewHandshakeState(noise.Config{CipherSuite: noiseSuite, Pattern: noise.HandshakeNN, Initiator: false,
			Prologue: []byte(noisePrologue), PresharedKey: f.psk, PresharedKeyPlacement: 0})
		_ = writeNoiseFrame(c, []byte{1}, []byte(f.info.Name+"\x00"+f.info.MACAddress+"\x00"))
		if _, _, _, err := hs.ReadMessage(nil, hsFrame[1:]); err != nil {
			_ = writeNoiseFrame(c, []byte{1}, []byte("Handshake MAC failure"))
			return
		}
		msg, cs1, cs2, err := hs.WriteMessage(nil, nil)
		if err != nil {
			return
		}
		_ = writeNoiseFrame(c, []byte{0}, msg)
		fr = &noiseFramer{w: c, r: r, enc: cs2, dec: cs1}
	} else {
		pre, err := r.Peek(1)
		if err != nil {
			return
		}
		if pre[0] != 0x00 { // Noise client on a plaintext device
			_, _ = c.Write([]byte{0x00, 0x00, 0x00})
			return
		}
		fr = &plainFramer{w: c, r: r}
	}
	f.mu.Lock()
	f.conns = append(f.conns, fr)
	f.mu.Unlock()
	for {
		id, b, err := fr.read()
		if err != nil {
			return
		}
		m, err := decodeMsg(id, b)
		if err != nil || m == nil {
			continue
		}
		switch m := m.(type) {
		case *HelloRequest:
			f.send(fr, &HelloResponse{APIVersionMajor: 1, APIVersionMinor: 12, ServerInfo: "fake", Name: f.info.Name})
		case *AuthenticationRequest:
		case *DeviceInfoRequest:
			info := f.info
			f.send(fr, &info)
		case *ListEntitiesRequest:
			for _, e := range f.entities {
				f.send(fr, e)
			}
			f.send(fr, &ListEntitiesDoneResponse{})
		case *SubscribeStatesRequest:
			for _, s := range f.states {
				f.send(fr, s)
			}
		case *PingRequest:
			f.send(fr, &PingResponse{})
		case *DisconnectRequest:
			f.send(fr, &DisconnectResponse{})
			return
		case *SubscribeHomeassistantServicesRequest, *SubscribeHomeAssistantStatesRequest, *SubscribeLogsRequest:
		default:
			f.cmds <- m
			f.echo(fr, m)
		}
	}
}

// echo answers a command with the new state, like a device would.
func (f *fakeDevice) echo(fr framer, m any) {
	switch c := m.(type) {
	case *SwitchCommandRequest:
		f.send(fr, &SwitchStateResponse{Key: c.Key, State: c.State})
	case *LightCommandRequest:
		f.send(fr, &LightStateResponse{Key: c.Key, State: c.State, Brightness: c.Brightness, Red: c.Red, Green: c.Green, Blue: c.Blue,
			ColorMode: ColorModeRGB, ColorTemp: c.ColorTemp})
	case *CoverCommandRequest:
		f.send(fr, &CoverStateResponse{Key: c.Key, Position: c.Position})
	}
}

// next returns the next command received by the device.
func (f *fakeDevice) next(t *testing.T) any {
	t.Helper()
	select {
	case m := <-f.cmds:
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("no command received by the device")
		return nil
	}
}

// memSink records what the bridge publishes.
type memSink struct {
	mu      sync.Mutex
	devs    map[string]connector.Device
	attrs   map[string]map[string]any
	signals []string
	sigData []map[string]any
}

func newSink() *memSink {
	return &memSink{devs: map[string]connector.Device{}, attrs: map[string]map[string]any{}}
}

func (s *memSink) AddDevice(d connector.Device) {
	s.mu.Lock()
	s.devs[d.Local] = d
	s.mu.Unlock()
}

func (s *memSink) RemoveDevice(local string) {
	s.mu.Lock()
	delete(s.devs, local)
	s.mu.Unlock()
}

func (s *memSink) SetAttrs(local string, set map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attrs[local] == nil {
		s.attrs[local] = map[string]any{}
	}
	for k, v := range set {
		s.attrs[local][k] = v
	}
}

func (s *memSink) Signal(local, sig string, data map[string]any) {
	s.mu.Lock()
	s.signals = append(s.signals, local+" "+sig)
	s.sigData = append(s.sigData, data)
	s.mu.Unlock()
}

func (s *memSink) attr(local, k string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attrs[local][k]
}

func (s *memSink) device(local string) (connector.Device, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.devs[local]
	return d, ok
}

func (s *memSink) hasSignal(sig string) (map[string]any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, x := range s.signals {
		if x == sig {
			return s.sigData[i], true
		}
	}
	return nil, false
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var _ = io.EOF
var _ = context.Background
