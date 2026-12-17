package sonos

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
// the declared capabilities, validate arguments and route actions to the speakers.
func TestThroughCore(t *testing.T) {
	h := newHousehold(t)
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
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "sonos", Kind: "sonos", Version: "test",
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		}})
	if err != nil {
		t.Fatal(err)
	}
	br = NewBridge(NewClient(), n, Options{NodeID: "sonos", Hosts: []string{h.base("RINCON_A")}, NoDiscovery: true,
		Poll: 100 * time.Millisecond})
	if err := n.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	go br.Run(ctx)

	reg := c.Registry
	wait := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timeout waiting for %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	wait("Cuisine playing", func() bool { v, _ := reg.Attr("sonos.RINCON_B", "media.state"); return v == "playing" })
	d, _ := reg.Device("sonos.RINCON_B")
	if len(d.Caps["media"].Cmds) != 6 || len(d.Caps["volume"].Cmds) != 4 {
		t.Fatalf("caps not resolved from the catalogue: %+v", d.Caps)
	}

	if err := c.Send(ctx, "sonos.RINCON_B", "media.pause", nil, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	wait("Cuisine paused", func() bool { v, _ := reg.Attr("sonos.RINCON_B", "media.state"); return v == "paused" })
	if err := c.Send(ctx, "sonos.RINCON_B", "volume.set", map[string]any{"value": 42}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	wait("volume 42", func() bool { v, _ := reg.Attr("sonos.RINCON_B", "volume.value"); return v == int64(42) })

	var ae *core.ActionError
	if err := c.Send(ctx, "sonos.RINCON_B", "volume.set", map[string]any{"value": 150}, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("volume 150: want bad_args from the core, got %v", err)
	}
	if err := c.Send(ctx, "sonos.RINCON_C", "x-sonos.favorite.play", map[string]any{"name": "Inconnu"}, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("unknown favourite: want bad_args from the core, got %v", err)
	}
	if err := c.Send(ctx, "sonos.RINCON_C", "x-sonos.favorite.play", map[string]any{"name": "FIP"}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	wait("Bureau on the radio", func() bool { v, _ := reg.Attr("sonos.RINCON_C", "media.source"); return v == "radio" })
}
