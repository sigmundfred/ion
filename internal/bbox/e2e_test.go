package bbox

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
// the declared capabilities and values, and route the reboot to the box.
func TestThroughCore(t *testing.T) {
	f, srv := newFakeBox(t, "secret")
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
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "bbox", Kind: "bbox", Version: "test",
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		}})
	if err != nil {
		t.Fatal(err)
	}
	br = NewBridge(NewClient(srv.URL, "secret", false), n, Options{Track: []string{"aa:bb:cc:00:00:02"},
		Poll: 100 * time.Millisecond, Hosts: 100 * time.Millisecond})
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
	wait("WAN online", func() bool { v, _ := reg.Attr("bbox.AN2030000123", "x-bbox.wan.online"); return v == true })
	wait("2 hosts", func() bool { v, _ := reg.Attr("bbox.AN2030000123", "x-bbox.lan.hosts"); return v == int64(2) })
	wait("phone home", func() bool { v, _ := reg.Attr("bbox.aabbcc000002", "x-bbox.presence.home"); return v == true })
	if v, _ := reg.Attr("bbox.AN2030000123", "temperature.value"); v != 56.0 && v != int64(56) {
		t.Fatalf("temperature = %#v", v)
	}
	if err := c.Send(ctx, "bbox.AN2030000123", "x-bbox.device.reboot", nil, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	r := f.reboots
	f.mu.Unlock()
	if r != 1 {
		t.Fatalf("reboots = %d", r)
	}
}
