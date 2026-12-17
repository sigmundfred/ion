// Package protocol implements the Ion v1 core <-> connector protocol:
// message envelope, JSON/CBOR codecs and MQTT topic layout.
// See docs/protocole-v1.schema.json for the normative schema.
package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/rs/xid"
)

// Version is the minor schema version this implementation writes.
const Version = 1

// Message types (field "t").
const (
	TManifest = "manifest"
	TMeta     = "meta"
	TState    = "state"
	TAttr     = "attr"
	TSignal   = "signal"
	TAction   = "action"
	TAck      = "ack"
	TSync     = "sync"
	TPair     = "pair"
	TRename   = "rename"
	TRemove   = "remove"
	TLog      = "log"
	// TStop asks a node to exit cleanly (core -> node, on sys). Nodes that
	// handle it declare the "stop" feature in their manifest.
	TStop = "stop"
)

// Ack statuses.
const (
	StatusOK      = "ok"
	StatusError   = "error"
	StatusExpired = "expired"
)

// Error codes carried by acks (plus "timeout", produced by the core itself).
const (
	CodeUnknownDevice  = "unknown_device"
	CodeUnknownCommand = "unknown_command"
	CodeBadArgs        = "bad_args"
	CodeUnreachable    = "unreachable"
	CodeBusy           = "busy"
	CodeInternal       = "internal"
	CodeTimeout        = "timeout"
)

// DefaultTTL is applied to actions that do not set one.
const DefaultTTL = 5 * time.Second

// ID is a message identifier. Nodes may send strings or integers (ESP32 counters);
// both are normalised to a string.
type ID string

func (id *ID) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*id = ID(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return fmt.Errorf("id: %w", err)
	}
	*id = ID(n.String())
	return nil
}

func (id *ID) UnmarshalCBOR(b []byte) error {
	var v any
	if err := cbor.Unmarshal(b, &v); err != nil {
		return err
	}
	switch x := v.(type) {
	case string:
		*id = ID(x)
	case uint64:
		*id = ID(strconv.FormatUint(x, 10))
	case int64:
		*id = ID(strconv.FormatInt(x, 10))
	default:
		return fmt.Errorf("id: unsupported type %T", v)
	}
	return nil
}

// NewID returns a new sortable unique identifier.
func NewID() ID { return ID(xid.New().String()) }

// Host describes the machine a node runs on.
type Host struct {
	OS   string `json:"os,omitempty"`
	Arch string `json:"arch,omitempty"`
}

// TypeDecl declares the type of an attribute, argument or signal field.
type TypeDecl struct {
	Type   string   `json:"type"`
	Unit   string   `json:"unit,omitempty"`
	Min    *float64 `json:"min,omitempty"`
	Max    *float64 `json:"max,omitempty"`
	Step   *float64 `json:"step,omitempty"`
	Values []string `json:"values,omitempty"`
}

// CmdDecl declares a command of a capability.
type CmdDecl struct {
	Args     map[string]TypeDecl `json:"args,omitempty"`
	Required []string            `json:"required,omitempty"`
}

// SignalDecl declares a signal of a capability.
type SignalDecl struct {
	Data map[string]TypeDecl `json:"data,omitempty"`
}

// CapDecl describes a capability. Empty for catalogue capabilities.
type CapDecl struct {
	Attrs   map[string]TypeDecl   `json:"attrs,omitempty"`
	Cmds    map[string]CmdDecl    `json:"cmds,omitempty"`
	Signals map[string]SignalDecl `json:"signals,omitempty"`
}

// Message is the union of every v1 message. Only the fields relevant to T are set.
type Message struct {
	V   int    `json:"v"`
	T   string `json:"t"`
	ID  ID     `json:"id"`
	TS  int64  `json:"ts"`
	Src string `json:"src"`

	// manifest
	Kind     string   `json:"kind,omitempty"`
	Ver      string   `json:"version,omitempty"`
	Proto    []int    `json:"proto,omitempty"`
	Host     *Host    `json:"host,omitempty"`
	Features []string `json:"features,omitempty"`

	// meta / state / attr / signal / action / sys
	Dev    string             `json:"dev,omitempty"`
	Name   string             `json:"name,omitempty"`
	Room   string             `json:"room,omitempty"`
	Vendor string             `json:"vendor,omitempty"`
	Model  string             `json:"model,omitempty"`
	MAC    string             `json:"mac,omitempty"` // meta: network address, lets the core merge views of one device
	Caps   map[string]CapDecl `json:"caps,omitempty"`
	State  map[string]any     `json:"state,omitempty"`
	// Seen (state) is when the connector last received a message from the
	// device, Unix ms, even one that changed nothing. Sent by nodes whose
	// manifest declares the "seen" feature.
	Seen int64          `json:"seen,omitempty"`
	Set  map[string]any `json:"set,omitempty"`
	Sig  string         `json:"sig,omitempty"`
	Data map[string]any `json:"data,omitempty"`
	Cmd  string         `json:"cmd,omitempty"`
	Args map[string]any `json:"args,omitempty"`
	TTL  *int64         `json:"ttl,omitempty"`

	// ack
	Re     ID     `json:"re,omitempty"`
	Status string `json:"status,omitempty"`
	Code   string `json:"code,omitempty"`
	Msg    string `json:"msg,omitempty"`
	// Result is an optional answer to the action (e.g. the client configuration
	// of a new VPN tunnel). The core hands it to the caller only: it is never
	// stored, historised or broadcast to the event stream.
	Result map[string]any `json:"result,omitempty"`

	// sys
	Duration *int64 `json:"duration,omitempty"` // ms; pointer so that pair 0 (close) is sent
	Level    string `json:"level,omitempty"`
}

// New returns a message with the envelope filled in.
func New(t, src string) *Message {
	return &Message{V: Version, T: t, ID: NewID(), TS: time.Now().UnixMilli(), Src: src}
}

// ErrEmpty is returned by Decode for an empty payload (retained message cleared).
var ErrEmpty = errors.New("empty payload")

var cborDec, _ = cbor.DecOptions{DefaultMapType: mapStringAny}.DecMode()

// Decode parses a JSON or CBOR payload, detected on its first byte.
func Decode(payload []byte) (*Message, error) {
	if len(payload) == 0 {
		return nil, ErrEmpty
	}
	m := &Message{}
	switch b := payload[0]; {
	case b == '{' || b == ' ' || b == '\n' || b == '\t' || b == '\r':
		d := json.NewDecoder(bytes.NewReader(payload))
		d.UseNumber()
		if err := d.Decode(m); err != nil {
			return nil, fmt.Errorf("json: %w", err)
		}
		normaliseNumbers(m)
	case b >= 0xA0 && b <= 0xBF:
		if err := cborDec.Unmarshal(payload, m); err != nil {
			return nil, fmt.Errorf("cbor: %w", err)
		}
		normaliseNumbers(m)
	default:
		return nil, fmt.Errorf("unknown encoding (first byte 0x%02x)", b)
	}
	if m.T == "" {
		return nil, errors.New("missing field t")
	}
	if m.TS == 0 {
		m.TS = time.Now().UnixMilli()
	}
	return m, nil
}

// Encode serialises a message as JSON.
func Encode(m *Message) []byte {
	b, _ := json.Marshal(m)
	return b
}

// EncodeCBOR serialises a message as CBOR (constrained profile).
func EncodeCBOR(m *Message) ([]byte, error) { return cbor.Marshal(m) }

// TTLDuration returns the action TTL or the default.
func (m *Message) TTLDuration() time.Duration {
	if m.TTL == nil {
		return DefaultTTL
	}
	return time.Duration(*m.TTL) * time.Millisecond
}

// normaliseNumbers converts json.Number and CBOR integers to float64 or int64
// so the rest of the core sees a single representation.
func normaliseNumbers(m *Message) {
	for _, mp := range []map[string]any{m.State, m.Set, m.Data, m.Args} {
		for k, v := range mp {
			mp[k] = NormaliseValue(v)
		}
	}
}

// NormaliseValue maps decoded numbers to int64 when integral, float64 otherwise,
// and recurses into maps (colour values).
func NormaliseValue(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		f, _ := x.Float64()
		return f
	case uint64:
		return int64(x)
	case int:
		return int64(x)
	case float32:
		return float64(x)
	case map[string]any:
		for k, e := range x {
			x[k] = NormaliseValue(e)
		}
		return x
	}
	return v
}
