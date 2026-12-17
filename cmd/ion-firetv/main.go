// ion-firetv is the Amazon Fire TV connector: it drives the Fire TV Sticks
// and Cubes given with -hosts over ADB on the local network (no Amazon account,
// no cloud) and exposes each one as a device with the onoff, media,
// x-firetv.app, x-firetv.remote and x-firetv.adb capabilities.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sigmundfred/ion/internal/firetv"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "firetv", "node id")
	pass := flag.String("password", os.Getenv("ION_PASSWORD"), "node password if the core uses an auth file (env ION_PASSWORD)")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	hosts := flag.String("hosts", os.Getenv("FIRETV_HOSTS"), "comma-separated Fire TV addresses, ip or ip:port (env FIRETV_HOSTS)")
	dir := flag.String("data", defaultDir(), "directory of the ADB key and of the TV cache")
	poll := flag.Duration("poll", 3*time.Second, "state polling interval")
	authWait := flag.Duration("auth-wait", 60*time.Second, "time left to accept the ADB prompt on the TV")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-firetv", version)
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
	if len(hostList) == 0 {
		log.Error("give the Fire TV addresses with -hosts (or FIRETV_HOSTS)")
		os.Exit(2)
	}

	key, created, err := firetv.LoadOrCreateKey(filepath.Join(*dir, "adbkey"))
	if err != nil {
		log.Error("ADB key", "err", err)
		os.Exit(1)
	}
	if created {
		log.Info("new ADB key created: accept the \"Allow USB debugging\" prompt on each TV and tick \"Always allow\"", "file", filepath.Join(*dir, "adbkey"))
	}

	var br *firetv.Bridge
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Prefix: *prefix, Kind: "firetv", Version: version,
		Logger: log,
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		},
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	br = firetv.NewBridge(n, firetv.Options{
		Hosts: hostList, Key: key, CacheFile: filepath.Join(*dir, "tvs.json"),
		Poll: *poll, AuthWait: *authWait, Logger: log,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	defer n.Stop()
	log.Info("Fire TV connector running", "node", *node, "broker", *broker, "tvs", len(hostList), "key", firetv.Fingerprint(&key.PublicKey))
	br.Run(ctx)
}

func defaultDir() string {
	if d := os.Getenv("FIRETV_DATA"); d != "" {
		return d
	}
	if d, err := os.UserConfigDir(); err == nil {
		dir := filepath.Join(d, "ion-firetv")
		// The project was named Cocoon before Ion: keep the ADB key that the TVs
		// already accepted.
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			_ = os.Rename(filepath.Join(d, "cocoon-firetv"), dir)
		}
		return dir
	}
	return "."
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
