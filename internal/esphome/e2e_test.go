package esphome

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
// the declared capabilities, validate arguments and route actions to the device.
func TestThroughCore(t *testing.T) {
	f := newFake(t, testKey)
	board(f)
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
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "esphome", Kind: "esphome", Version: "test",
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		}})
	if err != nil {
		t.Fatal(err)
	}
	br = NewBridge(n, Options{Hosts: []Host{{Addr: f.addr(), Key: testKey}}, NoDiscovery: true})
	if err := n.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	go br.Run(ctx)

	reg := c.Registry
	waitFor(t, "relay state in the core", func() bool { v, _ := reg.Attr("esphome.aabbccddeeff-relais_1", "onoff.on"); return v == true })
	waitFor(t, "temperature in the core", func() bool {
		v, _ := reg.Attr("esphome.aabbccddeeff", "temperature.value")
		return v == 21.0 || v == int64(21)
	})

	if err := c.Send(ctx, "esphome.aabbccddeeff-relais_2", "onoff.on", nil, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*SwitchCommandRequest); m.Key != 2 || !m.State {
		t.Fatalf("switch: %+v", m)
	}
	waitFor(t, "relay 2 on", func() bool { v, _ := reg.Attr("esphome.aabbccddeeff-relais_2", "onoff.on"); return v == true })

	var ae *core.ActionError
	if err := c.Send(ctx, "esphome.aabbccddeeff-radiateur", "thermostat.set", map[string]any{"target": 40}, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("target above the device range: want bad_args from the core, got %v", err)
	}
	if err := c.Send(ctx, "esphome.aabbccddeeff", "x-esphome.mode.set", map[string]any{"value": "Inconnu"}, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("unknown option: want bad_args from the core, got %v", err)
	}
	if err := c.Send(ctx, "esphome.aabbccddeeff", "x-esphome.seuil.set", map[string]any{"value": 4.5}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*NumberCommandRequest); m.State != 4.5 {
		t.Fatalf("number: %+v", m)
	}
	if err := c.Send(ctx, "esphome.aabbccddeeff", "x-esphome.action.notifier", map[string]any{"message": "salut", "n": 2}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*ExecuteServiceRequest); m.Args[1].Int != 2 {
		t.Fatalf("action: %+v", m)
	}
	if err := c.Send(ctx, "esphome.aabbccddeeff-ruban", "color.set", map[string]any{"value": map[string]any{"ct": 300}}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if m := f.next(t).(*LightCommandRequest); !m.HasColorTemp || m.ColorTemp != 300 {
		t.Fatalf("ct: %+v", m)
	}
}
