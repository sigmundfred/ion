// Package zwave bridges a Z-Wave network to Ion through Z-Wave JS Server
// (https://github.com/zwave-js/zwave-js-server), the websocket front end of
// the zwave-js driver that drives the USB stick. Ion only speaks the server's
// JSON API: no serial protocol, no S2 crypto and no device database here.
package zwave

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// SchemaVersion is the API schema this client is written for. The client asks
// for it, or for the server's maximum if that is lower (servers since 2023).
const SchemaVersion = 44

// MinSchemaVersion is the oldest schema whose messages the client understands.
const MinSchemaVersion = 32

// Version is the first message sent by the server.
type Version struct {
	DriverVersion string `json:"driverVersion"`
	ServerVersion string `json:"serverVersion"`
	HomeID        uint32 `json:"homeId"`
	MinSchema     int    `json:"minSchemaVersion"`
	MaxSchema     int    `json:"maxSchemaVersion"`
}

// Event is an event pushed by the server after start_listening.
type Event struct {
	Source string          `json:"source"` // driver, controller, node
	Event  string          `json:"event"`
	NodeID int             `json:"nodeId"`
	Raw    json.RawMessage `json:"-"`
}

// ServerError is a failed command.
type ServerError struct {
	Code    string `json:"errorCode"`
	Message string `json:"message"`
	ZWave   int    `json:"zwaveErrorCode"`
	ZMsg    string `json:"zwaveErrorMessage"`
}

func (e *ServerError) Error() string {
	switch {
	case e.ZMsg != "":
		return e.Code + ": " + e.ZMsg
	case e.Message != "":
		return e.Code + ": " + e.Message
	}
	return e.Code
}

type inMsg struct {
	Type      string          `json:"type"`
	MessageID string          `json:"messageId"`
	Success   bool            `json:"success"`
	Result    json.RawMessage `json:"result"`
	Event     json.RawMessage `json:"event"`
	ServerError
}

type reply struct {
	res json.RawMessage
	err error
}

// Client is one websocket session with the server.
type Client struct {
	ws      *websocket.Conn
	Version Version
	Schema  int

	wmu     sync.Mutex
	next    atomic.Int64
	mu      sync.Mutex
	pending map[string]chan reply
	events  chan Event
	done    chan struct{}
	err     error
}

// Dial connects, negotiates the schema and returns once the server answered.
// Events are delivered on Events() only after StartListening.
func Dial(ctx context.Context, url string) (*Client, error) {
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	ws, _, err := d.DialContext(ctx, url, nil)
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(64 << 20) // the full state of a big network is a few MB
	c := &Client{ws: ws, pending: map[string]chan reply{}, events: make(chan Event, 256), done: make(chan struct{})}
	ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	if err := ws.ReadJSON(&c.Version); err != nil {
		ws.Close()
		var ce *websocket.CloseError
		if errors.As(err, &ce) && ce.Code == 1013 {
			return nil, errors.New("Z-Wave JS driver not ready yet")
		}
		return nil, fmt.Errorf("version message: %w", err)
	}
	ws.SetReadDeadline(time.Time{})
	if c.Version.MaxSchema < MinSchemaVersion {
		ws.Close()
		return nil, fmt.Errorf("server schema %d too old (need %d+): update zwave-js-server", c.Version.MaxSchema, MinSchemaVersion)
	}
	c.Schema = min(SchemaVersion, c.Version.MaxSchema)
	go c.readLoop()
	if _, err := c.Call(ctx, "initialize", map[string]any{"schemaVersion": c.Schema,
		"additionalUserAgentComponents": map[string]string{"ion": "1"}}); err != nil {
		// Older servers only know set_api_schema.
		if _, err2 := c.Call(ctx, "set_api_schema", map[string]any{"schemaVersion": c.Schema}); err2 != nil {
			c.Close()
			return nil, fmt.Errorf("schema negotiation: %w", err)
		}
	}
	return c, nil
}

// Events delivers the server's events; it is closed with the connection.
func (c *Client) Events() <-chan Event { return c.events }

// Done is closed when the connection is lost.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err tells why the connection ended.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the session.
func (c *Client) Close() { c.ws.Close() }

func (c *Client) readLoop() {
	defer func() {
		c.mu.Lock()
		for id, ch := range c.pending {
			ch <- reply{err: errors.New("connection closed")}
			delete(c.pending, id)
		}
		c.mu.Unlock()
		close(c.events)
		close(c.done)
	}()
	for {
		_, data, err := c.ws.ReadMessage()
		if err != nil {
			c.mu.Lock()
			c.err = err
			c.mu.Unlock()
			return
		}
		var m inMsg
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		switch m.Type {
		case "result":
			c.mu.Lock()
			ch := c.pending[m.MessageID]
			delete(c.pending, m.MessageID)
			c.mu.Unlock()
			if ch == nil {
				continue
			}
			if m.Success {
				ch <- reply{res: m.Result}
			} else {
				se := m.ServerError
				ch <- reply{err: &se}
			}
		case "event":
			var e Event
			if json.Unmarshal(m.Event, &e) != nil {
				continue
			}
			e.Raw = m.Event
			select {
			case c.events <- e:
			case <-time.After(5 * time.Second):
				// The bridge is stuck: dropping is better than blocking acks.
			}
		}
	}
}

// Call sends a command and waits for its result.
func (c *Client) Call(ctx context.Context, command string, args map[string]any) (json.RawMessage, error) {
	id := strconv.FormatInt(c.next.Add(1), 10)
	msg := map[string]any{}
	for k, v := range args {
		msg[k] = v
	}
	msg["messageId"], msg["command"] = id, command
	ch := make(chan reply, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	c.wmu.Lock()
	c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err := c.ws.WriteJSON(msg)
	c.wmu.Unlock()
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case r := <-ch:
		return r.res, r.err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	case <-c.done:
		return nil, errors.New("connection closed")
	}
}
