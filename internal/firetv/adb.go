// Package firetv drives Amazon Fire TV devices (Fire TV Stick, Cube) over the
// local network with the ADB protocol (port 5555, "ADB debugging" enabled in the
// developer options). It contains a minimal pure-Go ADB client, the parsing of
// the Android shell outputs and the bridge to an Ion connector.
package firetv

import (
	"context"
	"crypto"
	"crypto/rsa"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// ADB wire commands (little-endian ASCII).
const (
	cmdCNXN = 0x4e584e43
	cmdAUTH = 0x48545541
	cmdOPEN = 0x4e45504f
	cmdOKAY = 0x59414b4f
	cmdCLSE = 0x45534c43
	cmdWRTE = 0x45545257
	cmdSTLS = 0x534c5453

	authToken     = 1
	authSignature = 2
	authPublicKey = 3

	adbVersion = 0x01000001 // checksums optional, but we still send them for old daemons
	maxPayload = 256 * 1024
)

var (
	// ErrUnreachable wraps network errors (device off, asleep without network or gone).
	ErrUnreachable = errors.New("Fire TV unreachable")
	// ErrUnauthorized means the device did not accept our key: the "Allow USB debugging?"
	// prompt was not confirmed on the TV in time.
	ErrUnauthorized = errors.New("ADB key not accepted on the TV (confirm the \"Allow USB debugging\" prompt)")
)

type packet struct {
	cmd, arg0, arg1 uint32
	data            []byte
}

// Conn is an authenticated ADB connection. Shell runs one command at a time.
type Conn struct {
	c       net.Conn
	maxData uint32
	Banner  string // device banner, e.g. "device::ro.product.name=...;"

	mu     sync.Mutex
	nextID uint32
	broken bool
}

// Dial connects to addr ("ip:5555") and authenticates with key. If the device does
// not know the key yet, it sends the public key, which makes the TV show the
// "Allow USB debugging?" prompt, and waits up to authWait for the user to accept.
func Dial(ctx context.Context, addr string, key *rsa.PrivateKey, authWait time.Duration) (*Conn, error) {
	d := net.Dialer{Timeout: 4 * time.Second}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	c := &Conn{c: nc, maxData: 4096, nextID: 1}
	if err := c.handshake(ctx, key, authWait); err != nil {
		nc.Close()
		return nil, err
	}
	return c, nil
}

func (c *Conn) handshake(ctx context.Context, key *rsa.PrivateKey, authWait time.Duration) error {
	deadline := time.Now().Add(6 * time.Second)
	c.c.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { c.c.SetDeadline(time.Now()) })
	defer stop()
	if err := c.write(packet{cmdCNXN, adbVersion, maxPayload, []byte("host::features=cmd\x00")}); err != nil {
		return err
	}
	sentSig, sentKey := false, false
	for {
		p, err := c.read()
		if err != nil {
			if sentKey && isTimeout(err) {
				return ErrUnauthorized
			}
			return err
		}
		switch p.cmd {
		case cmdCNXN:
			c.maxData = p.arg1
			if c.maxData == 0 || c.maxData > maxPayload {
				c.maxData = maxPayload
			}
			c.Banner = strings.TrimRight(string(p.data), "\x00")
			c.c.SetDeadline(time.Time{})
			return nil
		case cmdSTLS:
			return errors.New("the device asks for TLS (wireless debugging pairing), use the classic ADB port 5555")
		case cmdAUTH:
			if p.arg0 != authToken {
				continue
			}
			switch {
			case !sentSig:
				sig, err := rsa.SignPKCS1v15(nil, key, crypto.SHA1, p.data)
				if err != nil {
					return err
				}
				sentSig = true
				err = c.write(packet{cmdAUTH, authSignature, 0, sig})
				if err != nil {
					return err
				}
			case !sentKey:
				pub, err := AndroidPublicKey(&key.PublicKey, "ion@ion-firetv")
				if err != nil {
					return err
				}
				sentKey = true
				if err := c.write(packet{cmdAUTH, authPublicKey, 0, pub}); err != nil {
					return err
				}
				c.c.SetDeadline(time.Now().Add(authWait))
			default:
				return ErrUnauthorized
			}
		}
	}
}

// Close closes the connection.
func (c *Conn) Close() error { return c.c.Close() }

// Broken reports whether a network error made the connection unusable.
func (c *Conn) Broken() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.broken
}

// Shell runs "shell:cmd" and returns its output (stdout and stderr, \r removed).
func (c *Conn) Shell(ctx context.Context, cmd string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken {
		return "", fmt.Errorf("%w: connection closed", ErrUnreachable)
	}
	dl := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}
	c.c.SetDeadline(dl)
	stop := context.AfterFunc(ctx, func() { c.c.SetDeadline(time.Now()) })
	defer stop()
	out, err := c.shell(cmd)
	if err != nil {
		c.broken = true
		c.c.Close()
		return "", fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	return strings.ReplaceAll(out, "\r", ""), nil
}

func (c *Conn) shell(cmd string) (string, error) {
	local := c.nextID
	c.nextID++
	if err := c.write(packet{cmdOPEN, local, 0, []byte("shell:" + cmd + "\x00")}); err != nil {
		return "", err
	}
	var out strings.Builder
	var remote uint32
	for {
		p, err := c.read()
		if err != nil {
			return "", err
		}
		if p.arg1 != local { // late message of an earlier stream
			continue
		}
		switch p.cmd {
		case cmdOKAY:
			remote = p.arg0
		case cmdWRTE:
			remote = p.arg0
			out.Write(p.data)
			if err := c.write(packet{cmdOKAY, local, remote, nil}); err != nil {
				return "", err
			}
		case cmdCLSE:
			if p.arg0 == 0 { // the service could not be opened
				return "", errors.New("shell refused by the device")
			}
			_ = c.write(packet{cmdCLSE, local, p.arg0, nil})
			return out.String(), nil
		}
	}
}

func (c *Conn) write(p packet) error {
	var h [24]byte
	binary.LittleEndian.PutUint32(h[0:], p.cmd)
	binary.LittleEndian.PutUint32(h[4:], p.arg0)
	binary.LittleEndian.PutUint32(h[8:], p.arg1)
	binary.LittleEndian.PutUint32(h[12:], uint32(len(p.data)))
	binary.LittleEndian.PutUint32(h[16:], checksum(p.data))
	binary.LittleEndian.PutUint32(h[20:], p.cmd^0xffffffff)
	if _, err := c.c.Write(append(h[:], p.data...)); err != nil {
		return err
	}
	return nil
}

func (c *Conn) read() (packet, error) { return readPacket(c.c) }

func readPacket(r io.Reader) (packet, error) {
	var h [24]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return packet{}, err
	}
	p := packet{
		cmd:  binary.LittleEndian.Uint32(h[0:]),
		arg0: binary.LittleEndian.Uint32(h[4:]),
		arg1: binary.LittleEndian.Uint32(h[8:]),
	}
	if binary.LittleEndian.Uint32(h[20:]) != p.cmd^0xffffffff {
		return packet{}, errors.New("adb: bad packet magic")
	}
	n := binary.LittleEndian.Uint32(h[12:])
	if n > 1<<20 {
		return packet{}, fmt.Errorf("adb: payload too large (%d)", n)
	}
	if n > 0 {
		p.data = make([]byte, n)
		if _, err := io.ReadFull(r, p.data); err != nil {
			return packet{}, err
		}
	}
	return p, nil
}

func checksum(b []byte) uint32 {
	var s uint32
	for _, x := range b {
		s += uint32(x)
	}
	return s
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
