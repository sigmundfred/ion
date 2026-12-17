package meteo

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/broker"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// TestThroughCore runs the connector against a real core: the core must accept
// the declared capabilities and values, and route the add command.
func TestThroughCore(t *testing.T) {
	_, srv := newFakeAPI(t)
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
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "meteo", Kind: "meteo", Version: "test",
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		},
		OnRemove: func(local string) { br.Forget(local) }})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := OpenStore("")
	conf, _ := ParsePlaces("Maison=48.85,2.35")
	br = NewBridge(testClient(srv), n, st, Options{Places: conf, Now: func() time.Time { return now }})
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
	wait("temperature", func() bool { v, _ := reg.Attr("meteo.maison", "temperature.value"); return v == 6.4 })
	wait("condition", func() bool { v, _ := reg.Attr("meteo.maison", "x-meteo.now.condition"); return v == "cloudy" })
	wait("rain next hour", func() bool { v, _ := reg.Attr("meteo.maison", "x-meteo.rain.next_hour"); return v == true })
	if err := c.Send(ctx, "meteo.lieux", "x-meteo.places.add", map[string]any{"name": "Bureau", "where": "Lyon"}, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	wait("added place", func() bool { v, _ := reg.Attr("meteo.bureau", "x-meteo.today.max"); return v == 8.1 })
	wait("count", func() bool { v, _ := reg.Attr("meteo.lieux", "x-meteo.places.count"); return v == int64(2) })
	if err := c.Send(ctx, "meteo.lieux", "x-meteo.places.add", map[string]any{"name": "X", "lat": 100.0, "lon": 0.0}, 3*time.Second); err == nil {
		t.Fatal("latitude 100 accepted")
	}
}
