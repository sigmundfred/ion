// Package esphome is a client of the ESPHome native API (TCP port 6053,
// plaintext or Noise encrypted) and the bridge that exposes ESPHome devices
// as Ion devices.
package esphome

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/flynn/noise"
)

// DefaultPort is the TCP port of the native API.
const DefaultPort = 6053

// Errors a caller may want to tell apart.
var (
	ErrInvalidKey         = errors.New("invalid encryption key")
	ErrRequiresEncryption = errors.New("the device requires an encryption key (api: encryption: key in its YAML)")
	ErrNotEncrypted       = errors.New("the device does not use encryption: remove its key")
	ErrInvalidPassword    = errors.New("invalid API password")
)

// DialOptions configures a connection.
type DialOptions struct {
	Key          string        // base64 pre-shared key (api: encryption: key); empty = plaintext
	Password     string        // legacy API password
	ClientInfo   string        // shown in the device logs
	ExpectedName string        // optional: refuse a device with another name (IP reused by another node)
	Keepalive    time.Duration // ping interval, default 20 s
	Timeout      time.Duration // connection and handshake timeout, default 10 s
}

// Conn is an open API connection, after hello and device info.
type Conn struct {
	nc    net.Conn
	fr    framer
	wmu   sync.Mutex
	alive time.Duration
	done  chan struct{}
	once  sync.Once

	Hello HelloResponse
	Info  DeviceInfoResponse
	// ServerName and ServerMAC come from the Noise hello (empty in plaintext).
	ServerName, ServerMAC string
}

type framer interface {
	read() (uint32, []byte, error)
	write(id uint32, data []byte) error
}

// DecodeKey decodes a base64 32-byte pre-shared key.
func DecodeKey(s string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(k) != 32 {
		return nil, fmt.Errorf("%w: expected 32 bytes in base64 (api: encryption: key)", ErrInvalidKey)
	}
	return k, nil
}

// Dial connects to addr ("host:port"), runs the handshake, hello, login and
// device info, and starts the keepalive.
func Dial(ctx context.Context, addr string, opt DialOptions) (*Conn, error) {
	if opt.Keepalive <= 0 {
		opt.Keepalive = 20 * time.Second
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 10 * time.Second
	}
	if opt.ClientInfo == "" {
		opt.ClientInfo = "Ion"
	}
	var psk []byte
	if opt.Key != "" {
		var err error
		if psk, err = DecodeKey(opt.Key); err != nil {
			return nil, err
		}
	}
	d := net.Dialer{Timeout: opt.Timeout, KeepAlive: 30 * time.Second}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if tc, ok := nc.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	c := &Conn{nc: nc, alive: opt.Keepalive, done: make(chan struct{})}
	stop := context.AfterFunc(ctx, func() { nc.Close() })
	defer stop()
	_ = nc.SetDeadline(time.Now().Add(opt.Timeout))
	if err := c.setup(psk, opt); err != nil {
		nc.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	_ = nc.SetDeadline(time.Time{})
	go c.keepalive()
	return c, nil
}

func (c *Conn) setup(psk []byte, opt DialOptions) error {
	r := bufio.NewReaderSize(c.nc, 4096)
	if psk != nil {
		nf, err := noiseHandshake(c.nc, r, psk)
		if err != nil {
			return err
		}
		c.fr = nf
		c.ServerName, c.ServerMAC = nf.name, nf.mac
		if opt.ExpectedName != "" && nf.name != "" && nf.name != opt.ExpectedName {
			return fmt.Errorf("the device at this address is %q, not %q", nf.name, opt.ExpectedName)
		}
	} else {
		c.fr = &plainFramer{w: c.nc, r: r}
	}
	if err := c.Send(&HelloRequest{ClientInfo: opt.ClientInfo, APIVersionMajor: 1, APIVersionMinor: 14}); err != nil {
		return err
	}
	// Like aioesphomeapi: always log in, never wait for the answer (recent
	// devices without a password do not send any).
	if err := c.Send(&AuthenticationRequest{Password: opt.Password}); err != nil {
		return err
	}
	if err := c.Send(&DeviceInfoRequest{}); err != nil {
		return err
	}
	gotHello := false
	for {
		m, err := c.recvRaw()
		if err != nil {
			if !gotHello && psk == nil && errors.Is(err, io.EOF) {
				return fmt.Errorf("connection closed during hello (%w?)", ErrRequiresEncryption)
			}
			return err
		}
		switch m := m.(type) {
		case *HelloResponse:
			c.Hello, gotHello = *m, true
			if opt.ExpectedName != "" && m.Name != "" && m.Name != opt.ExpectedName {
				return fmt.Errorf("the device at this address is %q, not %q", m.Name, opt.ExpectedName)
			}
			if m.KeepaliveInterval > 0 && time.Duration(m.KeepaliveInterval)*time.Second > c.alive {
				c.alive = time.Duration(m.KeepaliveInterval) * time.Second
			}
		case *AuthenticationResponse:
			if m.InvalidPassword {
				return ErrInvalidPassword
			}
		case *DeviceInfoResponse:
			c.Info = *m
			return nil
		case *PingRequest:
			_ = c.Send(&PingResponse{})
		case *DisconnectRequest:
			_ = c.Send(&DisconnectResponse{})
			return errors.New("the device closed the connection during setup")
		}
	}
}

// Send writes one message (a pointer to a message type of msgs.go).
func (c *Conn) Send(m any) error {
	id, b := encodeMsg(m)
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.nc.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.fr.write(id, b)
}

func (c *Conn) recvRaw() (any, error) {
	for {
		id, b, err := c.fr.read()
		if err != nil {
			return nil, err
		}
		m, err := decodeMsg(id, b)
		if err != nil {
			return nil, fmt.Errorf("message %d: %w", id, err)
		}
		if m != nil {
			return m, nil
		}
	}
}

// Recv returns the next message. Pings and disconnect requests are answered
// here; a silent device is dropped after 4.5 keepalive intervals.
func (c *Conn) Recv() (any, error) {
	for {
		_ = c.nc.SetReadDeadline(time.Now().Add(c.alive * 9 / 2))
		m, err := c.recvRaw()
		if err != nil {
			return nil, err
		}
		switch m.(type) {
		case *PingRequest:
			if err := c.Send(&PingResponse{}); err != nil {
				return nil, err
			}
		case *PingResponse:
		case *DisconnectRequest:
			_ = c.Send(&DisconnectResponse{})
			c.Close()
			return nil, io.EOF
		default:
			return m, nil
		}
	}
}

func (c *Conn) keepalive() {
	t := time.NewTicker(c.alive)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			if c.Send(&PingRequest{}) != nil {
				c.nc.Close()
				return
			}
		}
	}
}

// Close says goodbye and closes the connection.
func (c *Conn) Close() {
	c.once.Do(func() {
		close(c.done)
		c.wmu.Lock()
		_ = c.nc.SetWriteDeadline(time.Now().Add(time.Second))
		id, b := encodeMsg(&DisconnectRequest{})
		_ = c.fr.write(id, b)
		c.wmu.Unlock()
		c.nc.Close()
	})
}

// --- plaintext frames: 0x00, varint length, varint type, payload ---

type plainFramer struct {
	w io.Writer
	r *bufio.Reader
}

func (f *plainFramer) read() (uint32, []byte, error) {
	pre, err := f.r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	if pre != 0x00 {
		if pre == 0x01 {
			return 0, nil, ErrRequiresEncryption
		}
		return 0, nil, fmt.Errorf("bad frame marker 0x%02x", pre)
	}
	l, err := binary.ReadUvarint(f.r)
	if err != nil {
		return 0, nil, err
	}
	t, err := binary.ReadUvarint(f.r)
	if err != nil {
		return 0, nil, err
	}
	if l > 1<<20 {
		return 0, nil, fmt.Errorf("frame too large (%d bytes)", l)
	}
	b := make([]byte, l)
	if _, err := io.ReadFull(f.r, b); err != nil {
		return 0, nil, err
	}
	return uint32(t), b, nil
}

func (f *plainFramer) write(id uint32, data []byte) error {
	b := make([]byte, 0, len(data)+12)
	b = append(b, 0)
	b = binary.AppendUvarint(b, uint64(len(data)))
	b = binary.AppendUvarint(b, uint64(id))
	b = append(b, data...)
	_, err := f.w.Write(b)
	return err
}

// --- Noise frames: 0x01, uint16 BE length, payload ---

var noiseSuite = noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)

const noisePrologue = "NoiseAPIInit\x00\x00"

type noiseFramer struct {
	w        io.Writer
	r        *bufio.Reader
	enc, dec *noise.CipherState
	name     string
	mac      string
}

func readNoiseFrame(r *bufio.Reader) ([]byte, error) {
	var h [3]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	if h[0] != 0x01 {
		if h[0] == 0x00 {
			return nil, ErrNotEncrypted
		}
		return nil, fmt.Errorf("bad frame marker 0x%02x", h[0])
	}
	b := make([]byte, int(h[1])<<8|int(h[2]))
	_, err := io.ReadFull(r, b)
	return b, err
}

func writeNoiseFrame(w io.Writer, payload ...[]byte) error {
	n := 0
	for _, p := range payload {
		n += len(p)
	}
	if n > 0xffff {
		return errors.New("frame too large")
	}
	b := make([]byte, 0, n+3)
	b = append(b, 0x01, byte(n>>8), byte(n))
	for _, p := range payload {
		b = append(b, p...)
	}
	_, err := w.Write(b)
	return err
}

func noiseHandshake(w io.Writer, r *bufio.Reader, psk []byte) (*noiseFramer, error) {
	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite: noiseSuite, Pattern: noise.HandshakeNN, Initiator: true,
		Prologue: []byte(noisePrologue), PresharedKey: psk, PresharedKeyPlacement: 0,
	})
	if err != nil {
		return nil, err
	}
	msg, _, _, err := hs.WriteMessage(nil, nil)
	if err != nil {
		return nil, err
	}
	// Empty "hello" frame, then the handshake frame (0x00 = no error + noise message).
	if _, err := w.Write([]byte{0x01, 0x00, 0x00}); err != nil {
		return nil, err
	}
	if err := writeNoiseFrame(w, []byte{0}, msg); err != nil {
		return nil, err
	}
	hello, err := readNoiseFrame(r)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("connection closed after the encrypted hello (%w?)", ErrNotEncrypted)
		}
		return nil, err
	}
	if len(hello) == 0 || hello[0] != 0x01 {
		return nil, errors.New("noise: unsupported protocol chosen by the device")
	}
	f := &noiseFramer{w: w, r: r}
	rest := hello[1:]
	if i := strings.IndexByte(string(rest), 0); i >= 0 { // name\0 (2022.2+), then mac\0 (2025.4+)
		f.name = string(rest[:i])
		rest = rest[i+1:]
		if j := strings.IndexByte(string(rest), 0); j >= 0 {
			f.mac = string(rest[:j])
		}
	}
	resp, err := readNoiseFrame(r)
	if err != nil {
		return nil, err
	}
	if len(resp) == 0 {
		return nil, errors.New("noise: empty handshake frame")
	}
	if resp[0] != 0 {
		if string(resp[1:]) == "Handshake MAC failure" {
			return nil, ErrInvalidKey
		}
		return nil, fmt.Errorf("noise: handshake refused: %s", resp[1:])
	}
	_, cs1, cs2, err := hs.ReadMessage(nil, resp[1:])
	if err != nil {
		return nil, ErrInvalidKey
	}
	f.enc, f.dec = cs1, cs2
	return f, nil
}

func (f *noiseFramer) read() (uint32, []byte, error) {
	b, err := readNoiseFrame(f.r)
	if err != nil {
		return 0, nil, err
	}
	p, err := f.dec.Decrypt(nil, nil, b)
	if err != nil {
		return 0, nil, fmt.Errorf("noise: %w", err)
	}
	if len(p) < 4 {
		return 0, nil, errors.New("noise: short frame")
	}
	id := uint32(p[0])<<8 | uint32(p[1])
	l := int(p[2])<<8 | int(p[3])
	if l > len(p)-4 {
		return 0, nil, errors.New("noise: bad inner length")
	}
	return id, p[4 : 4+l], nil
}

func (f *noiseFramer) write(id uint32, data []byte) error {
	p := make([]byte, 0, len(data)+4)
	p = append(p, byte(id>>8), byte(id), byte(len(data)>>8), byte(len(data)))
	p = append(p, data...)
	ct, err := f.enc.Encrypt(nil, nil, p)
	if err != nil {
		return err
	}
	return writeNoiseFrame(f.w, ct)
}
