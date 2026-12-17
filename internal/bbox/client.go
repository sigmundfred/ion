// Package bbox supervises a Bouygues Telecom Bbox through its local REST API
// (https://mabbox.bytel.fr/api/v1/...): box state, Internet link, bandwidth and
// the hosts connected to the LAN.
package bbox

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DefaultURL is the address of the box from its own LAN (resolved by the box's DNS).
const DefaultURL = "https://mabbox.bytel.fr"

// ErrAuth means the endpoint needs the box admin password and none (or a wrong one) was given.
var ErrAuth = errors.New("bbox: authentication required")

// Client talks to the Bbox API. It logs in with the admin password when an
// endpoint answers 401, and keeps the BBOX_ID session cookie.
type Client struct {
	base     string
	password string
	http     *http.Client

	mu       sync.Mutex
	loggedIn bool
}

// NewClient returns a client for base (e.g. https://mabbox.bytel.fr or
// http://192.168.1.254). insecure skips the TLS certificate check, needed when
// base is an IP address over https.
func NewClient(base, password string, insecure bool) *Client {
	base = strings.TrimRight(base, "/")
	if base == "" {
		base = DefaultURL
	}
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	jar, _ := cookiejar.New(nil)
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &Client{base: base, password: password,
		http: &http.Client{Timeout: 10 * time.Second, Jar: jar, Transport: tr}}
}

// HasPassword tells whether the client can log in.
func (c *Client) HasPassword() bool { return c.password != "" }

// Base returns the API address.
func (c *Client) Base() string { return c.base }

// Get reads /api/v1/<path> and returns its JSON object. The API wraps every
// answer in a one-element array; it is unwrapped.
func (c *Client) Get(ctx context.Context, path string) (map[string]any, error) {
	body, err := c.do(ctx, http.MethodGet, path, nil, true)
	if err != nil {
		return nil, err
	}
	return decode(body)
}

// Raw returns the undecoded answer of a GET (for -dump).
func (c *Client) Raw(ctx context.Context, path string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, path, nil, true)
}

// Post sends a write request. The API wants a btoken, read from /device/token
// after login, in the query string.
func (c *Client) Post(ctx context.Context, path string, form url.Values) error {
	if !c.HasPassword() {
		return ErrAuth
	}
	if err := c.ensureLogin(ctx); err != nil {
		return err
	}
	tok, err := c.Get(ctx, "device/token")
	if err != nil {
		return fmt.Errorf("token: %w", err)
	}
	token := Str(tok, "device", "token")
	if token == "" {
		return errors.New("bbox: empty btoken")
	}
	_, err = c.do(ctx, http.MethodPost, path+"?btoken="+url.QueryEscape(token), form, true)
	return err
}

func (c *Client) ensureLogin(ctx context.Context) error {
	c.mu.Lock()
	ok := c.loggedIn
	c.mu.Unlock()
	if ok {
		return nil
	}
	return c.login(ctx)
}

func (c *Client) login(ctx context.Context) error {
	if !c.HasPassword() {
		return ErrAuth
	}
	form := url.Values{"password": {c.password}, "remember": {"1"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/login", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode/100 != 2 {
		c.mu.Lock()
		c.loggedIn = false
		c.mu.Unlock()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("%w: login refused (HTTP %d), check the password", ErrAuth, resp.StatusCode)
		}
		return fmt.Errorf("bbox: login: HTTP %d", resp.StatusCode)
	}
	c.mu.Lock()
	c.loggedIn = true
	c.mu.Unlock()
	return nil
}

func (c *Client) do(ctx context.Context, method, path string, form url.Values, retry bool) ([]byte, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/api/v1/"+strings.TrimLeft(path, "/"), body)
	if err != nil {
		return nil, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		c.mu.Lock()
		c.loggedIn = false
		c.mu.Unlock()
		if retry && c.HasPassword() {
			if err := c.login(ctx); err != nil {
				return nil, err
			}
			return c.do(ctx, method, path, form, false)
		}
		return nil, ErrAuth
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("bbox: %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(data[:min(len(data), 200)])))
	}
	return data, nil
}

func decode(data []byte) (map[string]any, error) {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("bbox: bad JSON: %w", err)
	}
	if a, ok := v.([]any); ok {
		if len(a) == 0 {
			return map[string]any{}, nil
		}
		v = a[0]
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("bbox: unexpected JSON %T", v)
	}
	return m, nil
}

// Get walks a decoded JSON object.
func Get(m any, path ...string) any {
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
	switch v := Get(m, path...).(type) {
	case string:
		return v
	case float64:
		return fmt.Sprint(v)
	}
	return ""
}

// Num returns the number at path. The Bbox sometimes sends numbers as strings.
func Num(m any, path ...string) (float64, bool) {
	switch v := Get(m, path...).(type) {
	case float64:
		return v, true
	case string:
		var f float64
		if _, err := fmt.Sscan(strings.TrimSpace(v), &f); err == nil {
			return f, true
		}
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}
