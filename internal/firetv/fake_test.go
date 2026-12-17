package firetv

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
)

// fakeTV is an adbd that accepts keys the "user" approved and answers shell
// commands with a handler.
type fakeTV struct {
	ln      net.Listener
	approve bool // accept a new public key (the user confirms the prompt)

	mu    sync.Mutex
	keys  []*rsa.PublicKey
	cmds  []string
	shell func(cmd string) string
	t     *testing.T
}

func newFakeTV(t *testing.T, shell func(string) string) *fakeTV {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeTV{ln: ln, approve: true, shell: shell, t: t}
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

func (f *fakeTV) setApprove(v bool) {
	f.mu.Lock()
	f.approve = v
	f.mu.Unlock()
}

func (f *fakeTV) addr() string { return f.ln.Addr().String() }

func (f *fakeTV) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cmds...)
}

func (f *fakeTV) serve(nc net.Conn) {
	defer nc.Close()
	c := &Conn{c: nc}
	p, err := c.read()
	if err != nil || p.cmd != cmdCNXN {
		return
	}
	token := make([]byte, 20)
	rand.Read(token)
	c.write(packet{cmdAUTH, authToken, 0, token})
	for authed := false; !authed; {
		p, err := c.read()
		if err != nil {
			return
		}
		switch p.arg0 {
		case authSignature:
			if f.known(token, p.data) {
				authed = true
				continue
			}
			rand.Read(token)
			c.write(packet{cmdAUTH, authToken, 0, token})
		case authPublicKey:
			pub, err := parseAndroidKey(p.data)
			if err != nil {
				f.t.Errorf("public key: %v", err)
				return
			}
			f.mu.Lock()
			if !f.approve {
				f.mu.Unlock()
				continue // the prompt stays on screen
			}
			f.keys = append(f.keys, pub)
			f.mu.Unlock()
			authed = true
		}
	}
	c.write(packet{cmdCNXN, adbVersion, 4096, []byte("device::ro.product.model=AFTKA;\x00")})
	remote := uint32(100)
	for {
		p, err := c.read()
		if err != nil {
			return
		}
		if p.cmd != cmdOPEN {
			continue
		}
		cmd, ok := strings.CutPrefix(strings.TrimRight(string(p.data), "\x00"), "shell:")
		if !ok {
			c.write(packet{cmdCLSE, 0, p.arg0, nil})
			continue
		}
		f.mu.Lock()
		f.cmds = append(f.cmds, cmd)
		f.mu.Unlock()
		remote++
		c.write(packet{cmdOKAY, remote, p.arg0, nil})
		out := []byte(strings.ReplaceAll(f.shell(cmd), "\n", "\r\n"))
		for len(out) > 0 { // split in small writes like a real adbd
			n := min(len(out), 1000)
			c.write(packet{cmdWRTE, remote, p.arg0, out[:n]})
			out = out[n:]
			if ack, err := c.read(); err != nil || ack.cmd != cmdOKAY {
				return
			}
		}
		c.write(packet{cmdCLSE, remote, p.arg0, nil})
		if cl, err := c.read(); err != nil || cl.cmd != cmdCLSE {
			return
		}
	}
}

func (f *fakeTV) known(token, sig []byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.keys {
		// adbd: RSA_verify(NID_sha1, token, ...): the token is used as the digest.
		if rsa.VerifyPKCS1v15(k, crypto.SHA1, token, sig) == nil {
			return true
		}
	}
	return false
}

// parseAndroidKey decodes and checks the mincrypt RSAPublicKey format.
func parseAndroidKey(b []byte) (*rsa.PublicKey, error) {
	s := strings.TrimRight(string(b), "\x00")
	b64, _, _ := strings.Cut(s, " ")
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	if len(raw) != 524 || binary.LittleEndian.Uint32(raw) != 64 {
		return nil, errors.New("bad size")
	}
	le := func(x []byte) *big.Int {
		be := make([]byte, len(x))
		for i := range x {
			be[i] = x[len(x)-1-i]
		}
		return new(big.Int).SetBytes(be)
	}
	n := le(raw[8 : 8+256])
	rr := le(raw[8+256 : 8+512])
	n0inv := binary.LittleEndian.Uint32(raw[4:])
	if uint32(n.Uint64())*n0inv != 0xffffffff { // n[0] * n0inv == -1 mod 2^32
		return nil, errors.New("bad n0inv")
	}
	if rr.Cmp(new(big.Int).Exp(big.NewInt(2), big.NewInt(4096), n)) != 0 {
		return nil, errors.New("bad rr")
	}
	return &rsa.PublicKey{N: n, E: int(binary.LittleEndian.Uint32(raw[520:]))}, nil
}

