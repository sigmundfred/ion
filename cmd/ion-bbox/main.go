// ion-bbox supervises a Bouygues Telecom Bbox through its local API: box
// state, Internet link, bandwidth, and one device per host of the LAN with its
// connection state. No Bouygues account or cloud.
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

	"github.com/sigmundfred/ion/internal/bbox"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "bbox", "node id")
	pass := flag.String("password", os.Getenv("ION_PASSWORD"), "node password if the core uses an auth file (env ION_PASSWORD)")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	addr := flag.String("url", envOr("BBOX_URL", bbox.DefaultURL), "address of the box API (env BBOX_URL), e.g. https://mabbox.bytel.fr or https://192.168.1.254")
	boxPass := flag.String("bbox-password", os.Getenv("BBOX_PASSWORD"), "box admin password, needed for the hosts list and reboot (env BBOX_PASSWORD)")
	insecure := flag.Bool("insecure", false, "do not check the TLS certificate (needed when -url is an IP address over https)")
	track := flag.String("track", os.Getenv("BBOX_TRACK"), "comma-separated MAC addresses of the hosts to expose as devices; empty = every host the box knows (env BBOX_TRACK)")
	away := flag.Duration("away-delay", 3*time.Minute, "how long a host must stay disconnected before it is reported away (phones drop their Wi-Fi while asleep)")
	poll := flag.Duration("poll", 10*time.Second, "box, Internet and bandwidth polling interval")
	hosts := flag.Duration("hosts-poll", 30*time.Second, "connected hosts polling interval")
	dump := flag.Bool("dump", false, "print the raw answers of the main API endpoints and exit")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-bbox", version)
		return
	}

	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
	cli := bbox.NewClient(*addr, *boxPass, *insecure)

	if *dump {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, p := range []string{"device", "device/mem", "wan/ip", "wan/ip/stats", "hosts"} {
			raw, err := cli.Raw(ctx, p)
			fmt.Printf("== /api/v1/%s\n", p)
			if err != nil {
				fmt.Println("error:", err)
				continue
			}
			fmt.Println(string(raw))
		}
		return
	}

	var trackList []string
	for _, m := range strings.Split(*track, ",") {
		if m = strings.TrimSpace(m); m != "" {
			if bbox.NormMAC(m) == "" {
				log.Error("bad MAC address in -track", "mac", m)
				os.Exit(2)
			}
			trackList = append(trackList, m)
		}
	}

	var br *bbox.Bridge
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Prefix: *prefix, Kind: "bbox", Version: version,
		Logger: log,
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		},
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	br = bbox.NewBridge(cli, n, bbox.Options{Poll: *poll, Hosts: *hosts, Track: trackList, AwayDelay: *away, Logger: log})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	defer n.Stop()
	log.Info("Bbox connector running", "node", *node, "broker", *broker, "bbox", cli.Base(), "tracked", len(trackList))
	go func() {
		time.Sleep(3 * time.Second)
		if id := br.BoxID(); id != "" {
			log.Info("box found", "id", *node+"."+id)
		} else {
			log.Warn("box not reachable yet", "url", cli.Base())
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
