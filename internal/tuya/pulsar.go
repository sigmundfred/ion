package tuya

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

// Event is a real-time message from the Tuya message service.
type Event struct {
	DevID   string     // device concerned
	Status  []StatusDP // protocol 4: data point changes
	BizCode string     // protocol 20: online, offline, nameUpdate, delete, bindUser...
	Name    string     // new name for nameUpdate
}

// Listener receives real-time events from the Tuya message service (Pulsar
// over websocket). The service must be enabled in the cloud project
// ("Message Service"); the trial plan includes 68 000 messages a month.
type Listener struct {
	URL    string // e.g. wss://mqe.tuyaeu.com:8285/
	ID     string // Access ID
	Secret string // Access Secret
	Env    string // "event" (production) or "event-test"
	Log    *slog.Logger
	Dialer *websocket.Dialer
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func (l *Listener) topicURL() string {
	env := l.Env
	if env == "" {
		env = "event"
	}
	return l.URL + "ws/v2/consumer/persistent/" + l.ID + "/out/" + env + "/" + l.ID +
		"-sub?ackTimeoutMillis=3000&subscriptionType=Failover"
}

// Run connects and calls fn for each event until ctx ends, reconnecting with
// backoff. connected is called (if not nil) with true/false on state changes.
func (l *Listener) Run(ctx context.Context, fn func(Event), connected func(bool)) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := l.session(ctx, fn, connected)
		if connected != nil {
			connected(false)
		}
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = 2 * time.Second
		}
		l.Log.Warn("tuya message service disconnected", "err", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 5*time.Minute)
	}
}

type wsMessage struct {
	MessageID  string            `json:"messageId"`
	Payload    string            `json:"payload"`
	Properties map[string]string `json:"properties"`
}

func (l *Listener) session(ctx context.Context, fn func(Event), connected func(bool)) error {
	d := l.Dialer
	if d == nil {
		d = &websocket.Dialer{HandshakeTimeout: 10 * time.Second, Proxy: http.ProxyFromEnvironment}
	}
	h := http.Header{}
	h.Set("username", l.ID)
	h.Set("password", md5hex(l.ID + md5hex(l.Secret))[8:24])
	conn, resp, err := d.DialContext(ctx, l.topicURL(), h)
	if err != nil {
		if resp != nil {
			return fmt.Errorf("%w (HTTP %d: is the message service enabled in the cloud project?)", err, resp.StatusCode)
		}
		return err
	}
	defer conn.Close()
	l.Log.Info("tuya message service connected")
	if connected != nil {
		connected(true)
	}
	const idle = 90 * time.Second
	conn.SetReadDeadline(time.Now().Add(idle))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(idle)) })
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				conn.Close()
				return
			case <-t.C:
				conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
			}
		}
	}()
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		conn.SetReadDeadline(time.Now().Add(idle))
		var m wsMessage
		if err := json.Unmarshal(data, &m); err != nil {
			l.Log.Debug("tuya: unreadable message", "err", err)
			continue
		}
		if ev, err := l.decode(m); err != nil {
			l.Log.Warn("tuya: cannot decode message", "err", err)
		} else if ev != nil {
			fn(*ev)
		}
		if m.MessageID != "" {
			ack, _ := json.Marshal(map[string]string{"messageId": m.MessageID})
			if err := conn.WriteMessage(websocket.TextMessage, ack); err != nil {
				return err
			}
		}
	}
}

func (l *Listener) decode(m wsMessage) (*Event, error) {
	pl, err := base64.StdEncoding.DecodeString(m.Payload)
	if err != nil {
		return nil, fmt.Errorf("payload: %w", err)
	}
	var outer struct {
		Data     string `json:"data"`
		Protocol int    `json:"protocol"`
	}
	if err := json.Unmarshal(pl, &outer); err != nil {
		return nil, fmt.Errorf("payload json: %w", err)
	}
	if outer.Data == "" {
		return nil, nil
	}
	enc, err := base64.StdEncoding.DecodeString(outer.Data)
	if err != nil {
		return nil, fmt.Errorf("data: %w", err)
	}
	plain, err := Decrypt(enc, []byte(l.Secret[8:24]), m.Properties["em"])
	if err != nil {
		return nil, err
	}
	l.Log.Debug("tuya event", "protocol", outer.Protocol, "data", string(plain))
	var in struct {
		DevID   string     `json:"devId"`
		Status  []StatusDP `json:"status"`
		BizCode string     `json:"bizCode"`
		BizData struct {
			Name string `json:"name"`
		} `json:"bizData"`
	}
	if err := json.Unmarshal(plain, &in); err != nil {
		return nil, fmt.Errorf("event json: %w", err)
	}
	return &Event{DevID: in.DevID, Status: in.Status, BizCode: in.BizCode, Name: in.BizData.Name}, nil
}

// Decrypt decrypts message data: AES-GCM when mode is "aes_gcm" (12-byte nonce
// first), else AES-ECB with PKCS#7 padding. If the announced mode fails, the
// other one is tried, so that a change on Tuya's side does not break events.
func Decrypt(data, key []byte, mode string) ([]byte, error) {
	first, second := ecbDecrypt, gcmDecrypt
	if mode == "aes_gcm" {
		first, second = gcmDecrypt, ecbDecrypt
	}
	out, err := first(data, key)
	if err == nil && json.Valid(out) {
		return out, nil
	}
	if out2, err2 := second(data, key); err2 == nil && json.Valid(out2) {
		return out2, nil
	}
	if err == nil {
		err = errors.New("decrypted data is not JSON (wrong Access Secret?)")
	}
	return nil, err
}

func ecbDecrypt(data, key []byte) ([]byte, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	bs := b.BlockSize()
	if len(data) == 0 || len(data)%bs != 0 {
		return nil, errors.New("ecb: bad length")
	}
	out := make([]byte, len(data))
	for i := 0; i < len(data); i += bs {
		b.Decrypt(out[i:i+bs], data[i:i+bs])
	}
	pad := int(out[len(out)-1])
	if pad == 0 || pad > bs || pad > len(out) {
		return nil, errors.New("ecb: bad padding")
	}
	return out[:len(out)-pad], nil
}

func gcmDecrypt(data, key []byte) ([]byte, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCMWithNonceSize(b, 12)
	if err != nil {
		return nil, err
	}
	if len(data) < 12+g.Overhead() {
		return nil, errors.New("gcm: too short")
	}
	return g.Open(nil, data[:12], data[12:], nil)
}
