// ion-sonos is the Sonos connector: it finds the speakers of the local
// household (SSDP, or addresses given with -hosts), exposes each room as a
// device with the media, volume, x-sonos.favorite and x-sonos.group
// capabilities, and polls their state over UPnP. No Sonos account or cloud.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/sigmundfred/ion/internal/sonos"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "sonos", "node id")
	pass := flag.String("password", os.Getenv("ION_PASSWORD"), "node password if the core uses an auth file (env ION_PASSWORD)")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	hosts := flag.String("hosts", os.Getenv("SONOS_HOSTS"), "comma-separated speaker addresses, when SSDP multicast does not reach them (env SONOS_HOSTS)")
	noSSDP := flag.Bool("no-discovery", false, "do not search speakers by SSDP (use -hosts only)")
	poll := flag.Duration("poll", 2*time.Second, "state polling interval")
	topo := flag.Duration("refresh", 30*time.Second, "groups and favourites refresh interval")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-sonos", version)
		return
	}

	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))

	var hostList []string
	for _, h := range strings.Split(*hosts, ",") {
		if h = strings.TrimSpace(h); h != "" {
			hostList = append(hostList, h)
		}
	}

	var br *sonos.Bridge
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Prefix: *prefix, Kind: "sonos", Version: version,
		Logger: log,
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		},
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	br = sonos.NewBridge(sonos.NewClient(), n, sonos.Options{
		NodeID: *node, Hosts: hostList, Poll: *poll, Topology: *topo, NoDiscovery: *noSSDP, Logger: log,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	defer n.Stop()
	log.Info("Sonos connector running", "node", *node, "broker", *broker)
	go func() {
		time.Sleep(5 * time.Second)
		for _, s := range br.Speakers() {
			log.Info("speaker", "room", s.Name, "id", *node+"."+s.UUID, "addr", s.Base, "coordinator", s.IsCoord)
		}
	}()
	br.Run(ctx)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
