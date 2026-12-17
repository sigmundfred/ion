// ion-zwave exposes a Z-Wave network to Ion. The USB stick is driven by
// Z-Wave JS Server (zwave-js), on this machine or another one; ion-zwave
// follows it over its websocket API: devices and values, commands, inclusion
// (S2 included), exclusion and SmartStart. See docs/zwave.md.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sigmundfred/ion/internal/zwave"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "zwave", "node id")
	pass := flag.String("password", os.Getenv("ION_PASSWORD"), "node password if the core uses an auth file (env ION_PASSWORD)")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	url := flag.String("url", envOr("ZWAVE_URL", "ws://127.0.0.1:3000"), "websocket address of Z-Wave JS Server (env ZWAVE_URL)")
	dump := flag.Bool("dump", false, "print the state sent by Z-Wave JS Server (nodes and values) and exit")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-zwave", version)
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

	if *dump {
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		cli, err := zwave.Dial(c, *url)
		if err != nil {
			log.Error("connect", "url", *url, "err", err)
			os.Exit(1)
		}
		defer cli.Close()
		raw, err := cli.Call(c, "start_listening", nil)
		if err != nil {
			log.Error("start_listening", "err", err)
			os.Exit(1)
		}
		var v any
		json.Unmarshal(raw, &v)
		out, _ := json.MarshalIndent(map[string]any{"version": cli.Version, "schema": cli.Schema, "result": v}, "", "  ")
		fmt.Println(string(out))
		return
	}

	var br *zwave.Bridge
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Prefix: *prefix, Kind: "zwave", Version: version,
		Features: []string{"pairing", "exclusion"},
		Logger:   log,
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		},
		OnPair: func(d time.Duration) {
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := br.Pair(c, d); err != nil {
				log.Warn("inclusion", "err", err)
			}
		},
		OnRemove: func(local string) { br.Remove(local) },
		OnRename: func(local, name, room string) { br.Rename(local, name, room) },
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	br = zwave.NewBridge(n, zwave.Options{URL: *url, Logger: log})
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	defer n.Stop()
	log.Info("Z-Wave connector running", "node", *node, "broker", *broker, "zwave-js", *url)
	br.Run(ctx)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
