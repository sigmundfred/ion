package zwave

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/broker"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// TestThroughCore runs the connector against a real core: the core must accept
// the declared capabilities, route actions and pairing to the connector.
func TestThroughCore(t *testing.T) {
	f := newFakeServer(t, testNetwork())
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	topics := protocol.NewTopics("ion")
	srv, err := broker.Start(broker.Config{TCPAddr: addr, Root: topics.Root})
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(srv, topics, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); srv.Close() })
	go c.Run(ctx)

	var br *Bridge
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "zwave", Kind: "zwave", Version: "test",
		Features: []string{"pairing", "exclusion"},
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		},
		OnPair: func(d time.Duration) { br.Pair(ctx, d) },
	})
	if err != nil {
		t.Fatal(err)
	}
	br = NewBridge(n, Options{URL: f.url()})
	if err := n.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	go br.Run(ctx)

	reg := c.Registry
	eventually(t, "relay 2 state in the core", func() bool { v, _ := reg.Attr("zwave.n2-e2", "onoff.on"); return v == true })
	eventually(t, "temperature in the core", func() bool { v, _ := reg.Attr("zwave.n3", "temperature.value"); return v == 21.1 })
	eventually(t, "controller in the core", func() bool { v, _ := reg.Attr("zwave.controller", CapController+".connected"); return v == true })

	if err := c.Send(ctx, "zwave.n2-e1", "onoff.on", nil, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if m := f.waitCmd("node.set_value"); m["value"] != true {
		t.Fatalf("set_value %v", m)
	}
	var ae *core.ActionError
	if err := c.Send(ctx, "zwave.n4", "level.set", map[string]any{"value": 140}, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("level above 100: want bad_args from the core, got %v", err)
	}
	if err := c.Send(ctx, "zwave.controller", CapController+".exclude", map[string]any{"seconds": 30}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	f.waitCmd("controller.begin_exclusion")

	if err := c.Pair("zwave", time.Minute); err != nil {
		t.Fatal(err)
	}
	f.waitCmd("controller.begin_inclusion")
}
