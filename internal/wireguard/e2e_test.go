package wireguard

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/broker"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// TestThroughCore runs the connector against a real core: the core must accept
// the declared capabilities, and hand the result of create back to the caller.
func TestThroughCore(t *testing.T) {
	f := setup(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	topics := protocol.NewTopics("ion")
	bs, err := broker.Start(broker.Config{TCPAddr: addr, Root: topics.Root})
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(bs, topics, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); bs.Close() })
	go c.Run(ctx)

	var br *Bridge
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "wireguard", Kind: "wireguard", Version: "test",
		OnActionResult: func(ctx context.Context, local, cmd string, args map[string]any) (map[string]any, error) {
			return br.Action(ctx, local, cmd, args)
		}})
	if err != nil {
		t.Fatal(err)
	}
	br = NewBridge(f.dev, n, Options{ConfPath: f.conf})
	if err := n.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	go br.Run(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for {
		v, _ := c.Registry.Attr("wireguard.wg0", "x-wireguard.server.tunnels")
		if v == int64(2) && c.Registry.NodeOnline("wireguard") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("server device not seen by the core")
		}
		time.Sleep(20 * time.Millisecond)
	}
	res, err := c.SendResult(ctx, "wireguard.wg0", "x-wireguard.peers.create", map[string]any{"name": "tablette"}, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if conf, _ := res["config"].(string); !strings.Contains(conf, "PrivateKey = ") || res["ip"] != "10.13.13.4" {
		t.Fatalf("result: %v", res)
	}
	for {
		if _, ok := c.Registry.Device("wireguard.peer-tablette"); ok {
			break
		}
		if time.Now().After(deadline.Add(5 * time.Second)) {
			t.Fatal("tunnel device not seen by the core")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// a bad command is refused by the core before reaching the connector
	if _, err := c.SendResult(ctx, "wireguard.wg0", "x-wireguard.peers.create", map[string]any{}, time.Second); err == nil {
		t.Fatal("missing name accepted")
	}
	if err := c.Send(ctx, "wireguard.wg0", "x-wireguard.peers.delete", map[string]any{"name": "tablette"}, 3*time.Second); err != nil {
		t.Fatal(err)
	}
}
