package firetv

import (
	"context"
	"errors"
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
// the declared capabilities, validate arguments and route actions to the TV.
func TestThroughCore(t *testing.T) {
	f := newFakeTV(t, func(cmd string) string {
		switch cmd {
		case identCmd:
			return "G4N0AB12345678\n" + sep + "\nAFTMM\n" + sep + "\nChambre\n" + sep + "\n"
		case appsCmd:
			return "package:com.netflix.ninja\n" + sep + "\npackage:com.netflix.ninja\n"
		case pollCmd:
			return pollOut(dumpPower, dumpWindow, dumpMedia)
		}
		return ""
	})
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
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "firetv", Kind: "firetv", Version: "test",
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		}})
	if err != nil {
		t.Fatal(err)
	}
	br = NewBridge(n, Options{Hosts: []string{f.addr()}, Key: key(t), Poll: 100 * time.Millisecond})
	if err := n.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	go br.Run(ctx)

	const dev = "firetv.G4N0AB12345678"
	reg := c.Registry
	deadline := time.Now().Add(5 * time.Second)
	for {
		if v, _ := reg.Attr(dev, "media.title"); v == "Stranger Things" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout waiting for the TV state")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := c.Send(ctx, dev, "x-firetv.app.launch", map[string]any{"app": "Netflix"}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := c.Send(ctx, dev, "x-firetv.remote.key", map[string]any{"key": "home", "repeat": 2}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := c.Send(ctx, dev, "media.toggle", nil, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	var ae *core.ActionError
	if err := c.Send(ctx, dev, "x-firetv.app.launch", map[string]any{"app": "Inconnue"}, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("unknown app: want bad_args from the core, got %v", err)
	}
	if err := c.Send(ctx, dev, "x-firetv.remote.key", map[string]any{"key": "home", "repeat": 50}, time.Second); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("repeat 50: want bad_args from the core, got %v", err)
	}
	got := strings.Join(f.commands(), "\n")
	for _, want := range []string{"monkey -p 'com.netflix.ninja'", "input keyevent 3 3", "input keyevent 85"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q not sent", want)
		}
	}
}
