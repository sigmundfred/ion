// Package tuya talks to the Tuya cloud (Tuya Developer Platform "cloud project"
// linked to a Smart Life or Tuya Smart account): signed OpenAPI requests,
// device list, specifications, status and commands, plus the real-time message
// service (Pulsar over websocket). It also maps Tuya data points to Ion
// capabilities.
package tuya

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Region gives the OpenAPI and message-service addresses of a Tuya data centre.
type Region struct{ API, MQ string }

// Regions are the Tuya data centres. A Smart Life account created in France is in "eu".
var Regions = map[string]Region{
	"eu":      {"https://openapi.tuyaeu.com", "wss://mqe.tuyaeu.com:8285/"},
	"eu-west": {"https://openapi-weaz.tuyaeu.com", "wss://mqe.tuyaeu.com:8285/"},
	"us":      {"https://openapi.tuyaus.com", "wss://mqe.tuyaus.com:8285/"},
	"us-east": {"https://openapi-ueaz.tuyaus.com", "wss://mqe.tuyaus.com:8285/"},
	"cn":      {"https://openapi.tuyacn.com", "wss://mqe.tuyacn.com:8285/"},
	"in":      {"https://openapi.tuyain.com", "wss://mqe.tuyain.com:8285/"},
}

// Tuya error codes the client reacts to.
const (
	errTokenInvalid = 1010
	errTokenExpired = 1011
)

// APIError is an error returned by the Tuya cloud.
type APIError struct {
	Code int
	Msg  string
}

func (e *APIError) Error() string { return fmt.Sprintf("tuya: %d %s", e.Code, e.Msg) }

// Client is a Tuya OpenAPI client. It is safe for concurrent use.
type Client struct {
	Endpoint string // e.g. https://openapi.tuyaeu.com
	ID       string // Access ID / Client ID of the cloud project
	Secret   string // Access Secret / Client Secret
	HTTP     *http.Client
	Now      func() time.Time

	calls atomic.Int64

	mu      sync.Mutex
	token   string
	refresh string
	expires time.Time
}

// NewClient returns a client for the given endpoint and credentials.
func NewClient(endpoint, id, secret string) *Client {
	return &Client{Endpoint: strings.TrimRight(endpoint, "/"), ID: id, Secret: secret,
		HTTP: &http.Client{Timeout: 15 * time.Second}, Now: time.Now}
}

// Calls returns the number of API calls made so far (the trial plan allows
// about 26 000 a month).
func (c *Client) Calls() int64 { return c.calls.Load() }

type envelope struct {
	Success bool            `json:"success"`
	Code    int             `json:"code"`
	Msg     string          `json:"msg"`
	Result  json.RawMessage `json:"result"`
	T       int64           `json:"t"`
}

// sign computes the HMAC-SHA256 signature of a request (Tuya "new" algorithm,
// no signed headers, empty nonce).
func sign(id, secret, token string, t int64, method, pathQuery string, body []byte) string {
	sum := sha256.Sum256(body)
	str := method + "\n" + hex.EncodeToString(sum[:]) + "\n\n" + pathQuery
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(id + token + strconv.FormatInt(t, 10) + str))
	return strings.ToUpper(hex.EncodeToString(m.Sum(nil)))
}

// signedPath returns the path and query as signed: keys sorted, values not encoded.
func signedPath(path string, q url.Values) string {
	if len(q) == 0 {
		return path
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+q.Get(k))
	}
	return path + "?" + strings.Join(parts, "&")
}

func (c *Client) raw(ctx context.Context, method, path string, q url.Values, body any, token string) (*envelope, error) {
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	u := c.Endpoint + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	t := c.Now().UnixMilli()
	req.Header.Set("client_id", c.ID)
	req.Header.Set("t", strconv.FormatInt(t, 10))
	req.Header.Set("sign_method", "HMAC-SHA256")
	req.Header.Set("sign", sign(c.ID, c.Secret, token, t, method, signedPath(path, q), b))
	if token != "" {
		req.Header.Set("access_token", token)
	}
	if b != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.calls.Add(1)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tuya: HTTP %d, unreadable answer: %w", resp.StatusCode, err)
	}
	if !env.Success {
		return &env, &APIError{Code: env.Code, Msg: env.Msg}
	}
	return &env, nil
}

type tokenResult struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpireTime   int64  `json:"expire_time"` // seconds
	UID          string `json:"uid"`
}

// Token returns a valid access token, getting or refreshing it when needed.
func (c *Client) Token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.Now().Before(c.expires) {
		return c.token, nil
	}
	var env *envelope
	var err error
	if c.refresh != "" {
		env, err = c.raw(ctx, http.MethodGet, "/v1.0/token/"+c.refresh, nil, nil, "")
	}
	if c.refresh == "" || err != nil {
		env, err = c.raw(ctx, http.MethodGet, "/v1.0/token", url.Values{"grant_type": {"1"}}, nil, "")
	}
	if err != nil {
		c.token, c.refresh = "", ""
		return "", err
	}
	var tr tokenResult
	if err := json.Unmarshal(env.Result, &tr); err != nil || tr.AccessToken == "" {
		return "", fmt.Errorf("tuya: bad token answer: %v", err)
	}
	c.token, c.refresh = tr.AccessToken, tr.RefreshToken
	life := time.Duration(tr.ExpireTime) * time.Second
	if life <= 0 {
		life = time.Hour
	}
	c.expires = c.Now().Add(life - time.Minute)
	return c.token, nil
}

func (c *Client) dropToken(tok string) {
	c.mu.Lock()
	if c.token == tok {
		c.token = ""
	}
	c.mu.Unlock()
}

// Do sends an authenticated request and decodes "result" into out (if not nil).
func (c *Client) Do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	for attempt := 0; ; attempt++ {
		tok, err := c.Token(ctx)
		if err != nil {
			return err
		}
		env, err := c.raw(ctx, method, path, q, body, tok)
		var ae *APIError
		if errors.As(err, &ae) && (ae.Code == errTokenInvalid || ae.Code == errTokenExpired) && attempt == 0 {
			c.dropToken(tok)
			continue
		}
		if err != nil {
			return err
		}
		if out != nil && len(env.Result) > 0 {
			return json.Unmarshal(env.Result, out)
		}
		return nil
	}
}

// StatusDP is a data point value.
type StatusDP struct {
	Code  string `json:"code"`
	Value any    `json:"value"`
}

// Device is a device as listed by the cloud.
type Device struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Category    string     `json:"category"`
	ProductID   string     `json:"product_id"`
	ProductName string     `json:"product_name"`
	Model       string     `json:"model"`
	Online      bool       `json:"online"`
	Sub         bool       `json:"sub"`
	Status      []StatusDP `json:"status"`
}

// FactoryMACs gives the MAC address of devices (Wi-Fi ones; Zigbee
// sub-devices have none), by Tuya id, from their factory information.
func (c *Client) FactoryMACs(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	for i := 0; i < len(ids); i += 20 {
		var res []struct {
			ID  string `json:"id"`
			MAC string `json:"mac"`
		}
		q := url.Values{"device_ids": {strings.Join(ids[i:min(i+20, len(ids))], ",")}}
		if err := c.Do(ctx, http.MethodGet, "/v1.0/iot-03/devices/factory-infos", q, nil, &res); err != nil {
			return out, err
		}
		for _, r := range res {
			if r.MAC != "" {
				out[r.ID] = r.MAC
			}
		}
	}
	return out, nil
}

// Devices lists every device of the Smart Life / Tuya Smart accounts linked to
// the cloud project, with their current status.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	var all []Device
	q := url.Values{"size": {"100"}}
	for page := 0; page < 50; page++ {
		var res struct {
			Devices    []Device `json:"devices"`
			HasMore    bool     `json:"has_more"`
			LastRowKey string   `json:"last_row_key"`
		}
		if err := c.Do(ctx, http.MethodGet, "/v1.0/iot-01/associated-users/devices", q, nil, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Devices...)
		if !res.HasMore || res.LastRowKey == "" {
			break
		}
		q.Set("last_row_key", res.LastRowKey)
	}
	return all, nil
}

// Statuses returns the status of several devices (20 per call).
func (c *Client) Statuses(ctx context.Context, ids []string) (map[string][]StatusDP, error) {
	out := map[string][]StatusDP{}
	for len(ids) > 0 {
		n := min(20, len(ids))
		var res []struct {
			ID     string     `json:"id"`
			Status []StatusDP `json:"status"`
		}
		q := url.Values{"device_ids": {strings.Join(ids[:n], ",")}}
		if err := c.Do(ctx, http.MethodGet, "/v1.0/iot-03/devices/status", q, nil, &res); err != nil {
			return out, err
		}
		for _, r := range res {
			out[r.ID] = r.Status
		}
		ids = ids[n:]
	}
	return out, nil
}

// Specification returns the data points a device accepts (functions) and reports (status).
func (c *Client) Specification(ctx context.Context, id string) (*Spec, error) {
	var s Spec
	err := c.Do(ctx, http.MethodGet, "/v1.0/iot-03/devices/"+url.PathEscape(id)+"/specification", nil, nil, &s)
	if err != nil {
		// older projects only have the v1.0 device API
		if err2 := c.Do(ctx, http.MethodGet, "/v1.0/devices/"+url.PathEscape(id)+"/specifications", nil, nil, &s); err2 != nil {
			return nil, err
		}
	}
	return &s, nil
}

// Command is a data point to set.
type Command struct {
	Code  string `json:"code"`
	Value any    `json:"value"`
}

// Send sends commands to a device.
func (c *Client) Send(ctx context.Context, id string, cmds []Command) error {
	body := map[string]any{"commands": cmds}
	return c.Do(ctx, http.MethodPost, "/v1.0/iot-03/devices/"+url.PathEscape(id)+"/commands", nil, body, nil)
}
