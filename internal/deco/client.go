// Package deco supervises TP-Link Deco mesh routers through the local API of
// the main unit (/cgi-bin/luci/;stok=.../admin/...), the one its web page uses.
//
// Requests are encrypted: an AES-128-CBC body whose key is sent in an RSA
// "sign" field, after a login with the owner password. The protocol follows the
// open source clients ha-tplink-deco (amosyuen, MIT) and tplinkrouterc6u.
package deco

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DefaultURL is the usual address of the main Deco on its own LAN.
const DefaultURL = "http://192.168.68.1"

var (
	// ErrPassword means the Deco refused the password. The client does not try
	// again: the Deco locks logins after a few failures.
	ErrPassword = errors.New("deco: password refused (the owner password of the Deco app is needed)")
	// ErrBusy means another owner session (the Deco app) took over: the client
	// leaves it alone for a while before it logs in again.
	ErrBusy = errors.New("deco: session taken by another login (Deco app or web page)")
	// ErrNoPassword means no password was given.
	ErrNoPassword = errors.New("deco: no password")

	errSession = errors.New("deco: session lost")
)

// Client talks to the main Deco. Calls are serialized: the Deco keeps a single
// owner session and answers slowly.
type Client struct {
	base     string
	password string
	yield    time.Duration
	http     *http.Client
	now      func() time.Time

	mu     sync.Mutex
	stok   string // "" = not logged in
	cookie string
	seq    int64
	aesKey string
	aesIV  string
	sign   pubKey
	lostAt time.Time // when an open session was refused
	denied error     // wrong password, kept until restart
}

// NewClient returns a client for base (e.g. http://192.168.68.1). insecure
// accepts the self-signed certificate of an https address. yield is how long to
// wait before logging in again after another login closed our session.
func NewClient(base, password string, insecure bool, yield time.Duration) *Client {
	base = strings.TrimRight(base, "/")
	if base == "" {
		base = DefaultURL
	}
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	if insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &Client{base: base, password: password, yield: yield, now: time.Now,
		http: &http.Client{Timeout: 30 * time.Second, Transport: tr}}
}

// Base returns the address of the Deco.
func (c *Client) Base() string { return c.base }

// Probe checks, without logging in, that the address is a Deco speaking the
// supported protocol.
func (c *Client) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _, _, err := c.handshake(ctx)
	return err
}

// Call runs an operation on an admin endpoint, such as "device?form=device_list",
// and returns its "result" object. force logs in even if another session just
// took over (for commands asked by the user).
func (c *Client) Call(ctx context.Context, path, operation string, params any, force bool) (map[string]any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stok == "" {
		if !force && !c.lostAt.IsZero() && c.now().Sub(c.lostAt) < c.yield {
			return nil, ErrBusy
		}
		if err := c.login(ctx); err != nil {
			return nil, err
		}
	}
	res, err := c.call(ctx, path, operation, params)
	if !errors.Is(err, errSession) {
		return res, err
	}
	c.stok, c.cookie = "", ""
	c.lostAt = c.now()
	if !force && c.yield > 0 {
		return nil, ErrBusy
	}
	if err := c.login(ctx); err != nil {
		return nil, err
	}
	return c.call(ctx, path, operation, params)
}

// Logout closes the session, if any.
func (c *Client) Logout(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stok != "" {
		c.call(ctx, "system?form=logout", "logout", nil)
		c.stok, c.cookie = "", ""
	}
}

func (c *Client) call(ctx context.Context, path, operation string, params any) (map[string]any, error) {
	m, err := c.encrypted(ctx, ";stok="+c.stok+"/admin/"+path, operation, params)
	if err != nil {
		return nil, err
	}
	code := Str(m, "error_code")
	if code == "" {
		code = Str(m, "errorcode")
	}
	switch code {
	case "", "0":
	case "-5002", "timeout":
		return nil, errSession
	default:
		return nil, fmt.Errorf("deco: %s: error_code %s", path, code)
	}
	res, _ := m["result"].(map[string]any)
	return res, nil
}

// handshake reads the RSA keys (password and signature) and the sequence number.
func (c *Client) handshake(ctx context.Context) (pass, sign pubKey, seq int64, err error) {
	read := func(form string) (map[string]any, error) {
		data, err := c.post(ctx, ";stok=/login?form="+form, []byte(`{"operation":"read"}`))
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, fmt.Errorf("deco: login?form=%s: not a Deco answer: %w", form, err)
		}
		return m, nil
	}
	keys, err := read("keys")
	if err != nil {
		return
	}
	if pass, err = parseKey(get(keys, "result", "password")); err != nil {
		return
	}
	auth, err := read("auth")
	if err != nil {
		return
	}
	if sign, err = parseKey(get(auth, "result", "key")); err != nil {
		return
	}
	s, ok := Num(auth, "result", "seq")
	if !ok {
		err = errors.New("deco: no sequence number in the login answer")
	}
	return pass, sign, int64(s), err
}

func (c *Client) login(ctx context.Context) error {
	if c.password == "" {
		return ErrNoPassword
	}
	if c.denied != nil {
		return c.denied
	}
	passKey, signKey, seq, err := c.handshake(ctx)
	if err != nil {
		return err
	}
	c.cookie, c.sign, c.seq = "", signKey, seq
	if c.aesKey, err = digits16(); err != nil {
		return err
	}
	if c.aesIV, err = digits16(); err != nil {
		return err
	}
	pw, err := passKey.encrypt([]byte(c.password))
	if err != nil {
		return err
	}
	m, err := c.encrypted(ctx, ";stok=/login?form=login", "login", map[string]any{"password": pw})
	if err != nil {
		if errors.Is(err, errSession) {
			c.lostAt = c.now()
			return fmt.Errorf("%w: login forbidden", ErrBusy)
		}
		return fmt.Errorf("login: %w", err)
	}
	switch code := Str(m, "error_code"); code {
	case "0":
	case "-5002":
		c.denied = ErrPassword
		if n := Str(m, "result", "attemptsAllowed"); n != "" {
			c.denied = fmt.Errorf("%w, %s attempts left", ErrPassword, n)
		}
		return c.denied
	default:
		return fmt.Errorf("deco: login: error_code %s", code)
	}
	stok := Str(m, "result", "stok")
	if stok == "" || c.cookie == "" {
		return errors.New("deco: login answer without session")
	}
	c.stok, c.lostAt = stok, time.Time{}
	return nil
}

// encrypted posts {"operation","params"} in the encrypted envelope and decodes the answer.
func (c *Client) encrypted(ctx context.Context, path, operation string, params any) (map[string]any, error) {
	req := map[string]any{"operation": operation}
	if params != nil {
		req["params"] = params
	}
	plain, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	enc, err := aesEncrypt(c.aesKey, c.aesIV, plain)
	if err != nil {
		return nil, err
	}
	data := base64.StdEncoding.EncodeToString(enc)
	hash := md5.Sum([]byte("admin" + c.password))
	sign, err := c.sign.encrypt(fmt.Appendf(nil, "k=%s&i=%s&h=%x&s=%d", c.aesKey, c.aesIV, hash, c.seq+int64(len(data))))
	if err != nil {
		return nil, err
	}
	raw, err := c.post(ctx, path, []byte("sign="+sign+"&data="+url.QueryEscape(data)))
	if err != nil {
		return nil, err
	}
	var env map[string]any
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errSession
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("deco: bad JSON: %w", err)
	}
	body, ok := env["data"].(string)
	if !ok {
		return env, nil // errors may come unencrypted
	}
	if body == "" {
		return nil, errSession
	}
	enc, err = base64.StdEncoding.DecodeString(body)
	if err != nil {
		return nil, fmt.Errorf("deco: bad answer: %w", err)
	}
	if plain, err = aesDecrypt(c.aesKey, c.aesIV, enc); err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(plain, &m); err != nil {
		return nil, fmt.Errorf("deco: bad decrypted JSON: %w", err)
	}
	return m, nil
}

func (c *Client) post(ctx context.Context, path string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/cgi-bin/luci/"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// The URL holds the session token: keep it out of the logs.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("deco: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("deco: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return nil, errSession
	case resp.StatusCode/100 != 2:
		return nil, fmt.Errorf("deco: HTTP %d", resp.StatusCode)
	}
	for _, ck := range resp.Cookies() {
		if strings.HasPrefix(ck.Name, "sysauth") && ck.Value != "" {
			c.cookie = ck.Name + "=" + ck.Value
		}
	}
	return data, nil
}

// pubKey is an RSA public key. crypto/rsa refuses the 512-bit signature key of
// the Deco, hence the few lines of PKCS#1 v1.5 below.
type pubKey struct{ n, e *big.Int }

func parseKey(v any) (pubKey, error) {
	a, _ := v.([]any)
	if len(a) < 2 {
		return pubKey{}, errors.New("deco: no RSA key in the login answer (unsupported firmware?)")
	}
	ns, _ := a[0].(string)
	es, _ := a[1].(string)
	n, ok1 := new(big.Int).SetString(ns, 16)
	e, ok2 := new(big.Int).SetString(es, 16)
	if !ok1 || !ok2 || n.BitLen() < 256 || e.Sign() <= 0 {
		return pubKey{}, errors.New("deco: bad RSA key in the login answer")
	}
	return pubKey{n, e}, nil
}

// encrypt returns the hex of msg, encrypted block by block as TP-Link does.
func (k pubKey) encrypt(msg []byte) (string, error) {
	size := (k.n.BitLen() + 7) / 8
	var out strings.Builder
	for len(msg) > 0 {
		part := msg[:min(len(msg), size-11)]
		msg = msg[len(part):]
		block := make([]byte, size) // 00 02 <non-zero random> 00 <part>
		block[1] = 2
		pad := block[2 : size-len(part)-1]
		if _, err := rand.Read(pad); err != nil {
			return "", err
		}
		for i := range pad {
			for pad[i] == 0 {
				if _, err := rand.Read(pad[i : i+1]); err != nil {
					return "", err
				}
			}
		}
		copy(block[size-len(part):], part)
		x := new(big.Int).Exp(new(big.Int).SetBytes(block), k.e, k.n)
		out.WriteString(hex.EncodeToString(x.FillBytes(block)))
	}
	return out.String(), nil
}

// digits16 returns a random 16-digit number without leading zero: the AES keys
// the Deco accepts.
func digits16() (string, error) {
	low := big.NewInt(1e15)
	n, err := rand.Int(rand.Reader, big.NewInt(9e15))
	if err != nil {
		return "", err
	}
	return n.Add(n, low).String(), nil
}

func aesEncrypt(key, iv string, plain []byte) ([]byte, error) {
	b, err := aes.NewCipher([]byte(key))
	if err != nil {
		return nil, err
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	out := append(bytes.Clone(plain), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(b, []byte(iv)).CryptBlocks(out, out)
	return out, nil
}

func aesDecrypt(key, iv string, enc []byte) ([]byte, error) {
	b, err := aes.NewCipher([]byte(key))
	if err != nil {
		return nil, err
	}
	if len(enc) == 0 || len(enc)%aes.BlockSize != 0 {
		return nil, errors.New("deco: bad encrypted length")
	}
	out := make([]byte, len(enc))
	cipher.NewCBCDecrypter(b, []byte(iv)).CryptBlocks(out, enc)
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize {
		return nil, errors.New("deco: bad padding in the answer")
	}
	return out[:len(out)-pad], nil
}

// get walks a decoded JSON object.
func get(m any, path ...string) any {
	for _, p := range path {
		o, ok := m.(map[string]any)
		if !ok {
			return nil
		}
		m = o[p]
	}
	return m
}

// Str returns the string at path ("" if absent; numbers are formatted).
func Str(m any, path ...string) string {
	switch v := get(m, path...).(type) {
	case string:
		return v
	case float64:
		return big.NewFloat(v).Text('f', -1)
	}
	return ""
}

// Num returns the number at path: the firmware mixes numbers and numeric strings.
func Num(m any, path ...string) (float64, bool) {
	switch v := get(m, path...).(type) {
	case float64:
		return v, true
	case string:
		var f float64
		if _, err := fmt.Sscan(v, &f); err == nil {
			return f, true
		}
	}
	return 0, false
}
