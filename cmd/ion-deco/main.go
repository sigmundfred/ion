// ion-deco supervises TP-Link Deco mesh routers through the local API of the
// main unit: state of each Deco, Internet link, and one device per client of
// the network with its presence. No TP-Link cloud.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/sigmundfred/ion/internal/deco"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "deco", "node id")
	pass := flag.String("password", os.Getenv("ION_PASSWORD"), "node password if the core uses an auth file (env ION_PASSWORD)")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	addr := flag.String("url", envOr("DECO_URL", deco.DefaultURL), "address of the main Deco (env DECO_URL)")
	decoPass := flag.String("deco-password", os.Getenv("DECO_PASSWORD"), "owner password of the Deco network; prefer the environment variable (env DECO_PASSWORD)")
	insecure := flag.Bool("insecure", false, "accept the self-signed certificate of the Deco (needed when -url is https)")
	track := flag.String("track", os.Getenv("DECO_TRACK"), "comma-separated MAC addresses of the clients to expose as devices; empty = all (env DECO_TRACK)")
	away := flag.Duration("away-delay", 3*time.Minute, "how long a client must stay disconnected before it is reported away (phones drop their Wi-Fi while asleep)")
	poll := flag.Duration("poll", 30*time.Second, "polling interval")
	yield := flag.Duration("yield", time.Minute, "how long to leave the Deco alone after the Deco app closed our session")
	probe := flag.Bool("probe", false, "check that the address is a supported Deco, without logging in, and exit")
	dump := flag.Bool("dump", false, "print the decrypted answers of the Deco and exit")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-deco", version)
		return
	}
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cli := deco.NewClient(*addr, *decoPass, *insecure, *yield)
	if *probe {
		if err := cli.Probe(ctx); err != nil {
			log.Error("not usable", "url", cli.Base(), "err", err)
			os.Exit(1)
		}
		fmt.Println(cli.Base(), ": Deco found, supported protocol")
		return
	}
	if *decoPass == "" {
		log.Error("the Deco owner password is needed (DECO_PASSWORD or -deco-password)")
		os.Exit(2)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cli.Logout(c)
	}()

	if *dump {
		for _, e := range []struct {
			path   string
			params any
		}{
			{"device?form=device_list", nil},
			{"network?form=wan_ipv4", nil},
			{"network?form=performance", nil},
			{"client?form=client_list", map[string]any{"device_mac": "default"}},
		} {
			fmt.Printf("== %s\n", e.path)
			res, err := cli.Call(ctx, e.path, "read", e.params, true)
			if err != nil {
				fmt.Println("error:", err)
				continue
			}
			out, _ := json.MarshalIndent(res, "", "  ")
			fmt.Println(string(out))
		}
		return
	}

	var trackList []string
	for _, m := range strings.Split(*track, ",") {
		if m = strings.TrimSpace(m); m != "" {
			if deco.NormMAC(m) == "" {
				log.Error("bad MAC address in -track", "mac", m)
				os.Exit(2)
			}
			trackList = append(trackList, m)
		}
	}

	var br *deco.Bridge
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Prefix: *prefix, Kind: "deco", Version: version,
		Logger: log,
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		},
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	br = deco.NewBridge(cli, n, deco.Options{Poll: *poll, Track: trackList, AwayDelay: *away, Logger: log})
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	defer n.Stop()
	log.Info("Deco connector running", "node", *node, "broker", *broker, "deco", cli.Base(), "tracked", len(trackList))
	br.Run(ctx)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
