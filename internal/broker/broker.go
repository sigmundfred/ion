// Package broker embeds the MQTT broker (mochi-mqtt) in the core process
// and enforces the per-node ACL of the Ion protocol.
package broker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
)

// Config configures the embedded broker.
type Config struct {
	TCPAddr  string // e.g. ":1883"; empty disables TCP
	WSAddr   string // e.g. ":1884"; empty disables websocket
	AuthFile string // JSON credentials file; empty = allow every client (development)
	Root     string // topic root, e.g. "ion/v1"
	Logger   *slog.Logger
}

// Credentials is the content of the auth file.
//
//	{"nodes": {"mxq-salon": "secret"}, "admins": {"outil": "secret"}}
//
// A node logs in with username = nodeId and may only publish/subscribe
// to its own topics. Admins have full access (debug tools, future UI bridge).
type Credentials struct {
	Nodes  map[string]string `json:"nodes"`
	Admins map[string]string `json:"admins"`
}

// Start creates and starts the broker. The returned server has its inline client enabled.
func Start(cfg Config) (*mqtt.Server, error) {
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	s := mqtt.New(&mqtt.Options{InlineClient: true, Logger: log.With("component", "broker")})

	if cfg.AuthFile == "" {
		log.Warn("broker: no auth file, every client is accepted (development mode)")
		if err := s.AddHook(new(auth.AllowHook), nil); err != nil {
			return nil, err
		}
	} else {
		b, err := os.ReadFile(cfg.AuthFile)
		if err != nil {
			return nil, err
		}
		var c Credentials
		if err := json.Unmarshal(b, &c); err != nil {
			return nil, fmt.Errorf("auth file: %w", err)
		}
		if err := s.AddHook(&ACLHook{Creds: c, Root: cfg.Root}, nil); err != nil {
			return nil, err
		}
	}
	if cfg.TCPAddr != "" {
		if err := s.AddListener(listeners.NewTCP(listeners.Config{ID: "tcp", Address: cfg.TCPAddr})); err != nil {
			return nil, err
		}
	}
	if cfg.WSAddr != "" {
		if err := s.AddListener(listeners.NewWebsocket(listeners.Config{ID: "ws", Address: cfg.WSAddr})); err != nil {
			return nil, err
		}
	}
	if err := s.Serve(); err != nil {
		return nil, err
	}
	return s, nil
}

// ACLHook authenticates nodes and restricts them to their own topics.
type ACLHook struct {
	mqtt.HookBase
	Creds Credentials
	Root  string
}

func (h *ACLHook) ID() string { return "ion-acl" }

func (h *ACLHook) Provides(b byte) bool {
	return bytes.Contains([]byte{mqtt.OnConnectAuthenticate, mqtt.OnACLCheck}, []byte{b})
}

func (h *ACLHook) OnConnectAuthenticate(cl *mqtt.Client, pk packets.Packet) bool {
	user, pass := string(pk.Connect.Username), string(pk.Connect.Password)
	if p, ok := h.Creds.Admins[user]; ok && p == pass {
		return true
	}
	p, ok := h.Creds.Nodes[user]
	return ok && p == pass
}

func (h *ACLHook) OnACLCheck(cl *mqtt.Client, topic string, write bool) bool {
	if cl.Net.Inline {
		return true
	}
	user := string(cl.Properties.Username)
	if _, ok := h.Creds.Admins[user]; ok {
		return true
	}
	return NodeAllowed(h.Root, user, topic, write)
}

// NodeAllowed applies the node ACL of the spec (section "Sécurité").
func NodeAllowed(root, node, topic string, write bool) bool {
	if node == "" || strings.ContainsAny(node, "/+#") {
		return false
	}
	if write {
		for _, p := range []string{"/node/", "/dev/", "/evt/"} {
			if strings.HasPrefix(topic, root+p+node+"/") {
				return true
			}
		}
		return topic == root+"/ack/"+node || topic == root+"/sys/"+node
	}
	return topic == root+"/act/"+node || topic == root+"/sys/"+node
}
