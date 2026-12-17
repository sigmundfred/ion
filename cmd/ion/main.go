// ion is the Ion core: embedded MQTT broker, device registry, action
// routing, automation engine and HTTP API, in one binary.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sigmundfred/ion/internal/api"
	"github.com/sigmundfred/ion/internal/automation"
	"github.com/sigmundfred/ion/internal/broker"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/internal/history"
	"github.com/sigmundfred/ion/internal/home"
	"github.com/sigmundfred/ion/internal/mdns"
	"github.com/sigmundfred/ion/internal/registry"
	"github.com/sigmundfred/ion/internal/supervisor"
	"github.com/sigmundfred/ion/pkg/protocol"
)

var version = "dev"

func main() {
	mqttAddr := flag.String("mqtt", ":1883", "MQTT TCP listen address")
	wsAddr := flag.String("mqtt-ws", "", "MQTT websocket listen address, e.g. :1884 (disabled if empty)")
	httpAddr := flag.String("http", ":8080", "HTTP API listen address (disabled if empty)")
	authFile := flag.String("auth", "", "JSON credentials file for nodes (every client accepted if empty)")
	token := flag.String("api-token", os.Getenv("ION_API_TOKEN"), "bearer token required by the HTTP API (env ION_API_TOKEN)")
	autoDir := flag.String("automations", "automations", "automations directory")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	origins := flag.String("cors", "http://localhost:5173", "comma-separated browser origins allowed to call the API (\"*\" = any, empty = none)")
	homeFile := flag.String("home", "home.json", "file holding rooms, dashboard and history settings")
	connFile := flag.String("connectors", "connectors.json", `connectors the core may start and stop, besides the ion-* found next to it ("off" = none; missing file = defaults only)`)
	var hc history.Config
	flag.StringVar(&hc.URL, "influx-url", os.Getenv("ION_INFLUX_URL"), "InfluxDB URL, e.g. http://localhost:8086 (history disabled if empty; env ION_INFLUX_URL)")
	flag.StringVar(&hc.Token, "influx-token", os.Getenv("ION_INFLUX_TOKEN"), "InfluxDB token (env ION_INFLUX_TOKEN)")
	flag.StringVar(&hc.Org, "influx-org", os.Getenv("ION_INFLUX_ORG"), "InfluxDB 2.x organisation (env ION_INFLUX_ORG)")
	flag.StringVar(&hc.Bucket, "influx-bucket", envOr("ION_INFLUX_BUCKET", "ion"), "InfluxDB 2.x bucket or 3.x database (env ION_INFLUX_BUCKET)")
	flag.IntVar(&hc.Version, "influx-version", 2, "InfluxDB major version: 2 (Flux queries) or 3 (SQL queries)")
	flag.DurationVar(&hc.FlushEvery, "influx-flush", 10*time.Second, "history write interval")
	mdnsOn := flag.Bool("mdns", true, "announce the core on the LAN by mDNS (service _ion._tcp, port = MQTT port)")
	mdnsName := flag.String("mdns-name", "", "mDNS instance name (default ion-<hostname>)")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion", version)
		return
	}

	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
	mdnsInstance := ""
	if *mdnsOn {
		mdnsInstance = *mdnsName
		if mdnsInstance == "" {
			mdnsInstance = "ion-" + mdns.DefaultHost()
		}
	}
	if err := run(log, *mqttAddr, *wsAddr, *httpAddr, *authFile, *token, *autoDir, *homeFile, *connFile, hc, *prefix, splitList(*origins), mdnsInstance); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func run(log *slog.Logger, mqttAddr, wsAddr, httpAddr, authFile, token, autoDir, homeFile, connFile string, hc history.Config, prefix string, origins []string, mdnsInstance string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	topics := protocol.NewTopics(prefix)
	srv, err := broker.Start(broker.Config{TCPAddr: mqttAddr, WSAddr: wsAddr, AuthFile: authFile, Root: topics.Root, Logger: log})
	if err != nil {
		return fmt.Errorf("broker: %w", err)
	}
	defer srv.Close()

	c := core.New(srv, topics, log)
	if err := os.MkdirAll(autoDir, 0o755); err != nil {
		return err
	}
	eng := automation.NewEngine(c, c.Registry, autoDir, log)
	if err := eng.LoadDir(); err != nil {
		return err
	}
	events, cancelEvents := c.Subscribe(1024)
	defer cancelEvents()
	hs, err := home.Open(homeFile)
	if err != nil {
		return err
	}
	c.Registry.SetRoomResolver(hs.RoomOf)
	c.Registry.SetNameResolver(hs.NameOf)
	c.Registry.SetGroups(hs.Groups()) // devices merged into one object
	hw := history.New(hc, c.Registry, hs.Historised, log)
	pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
	if err := hw.Prepare(pctx); err != nil {
		log.Error("history: writes will fail until this is fixed", "err", err) // the core keeps running
	}
	pcancel()
	histEvents, cancelHist := c.Subscribe(1024)
	defer cancelHist()

	sup, err := newSupervisor(log, c, connFile, mqttAddr)
	if err != nil {
		return err
	}

	errc := make(chan error, 2)
	go func() { errc <- c.Run(ctx) }()
	supCtx, supCancel := context.WithCancel(ctx)
	supDone := make(chan struct{})
	if sup != nil {
		go func() { sup.Run(supCtx); close(supDone) }()
	} else {
		close(supDone)
	}
	defer func() { supCancel(); <-supDone }() // connectors stopped before the broker closes
	go eng.Run(ctx, events)
	go hw.Run(ctx, histEvents)
	if httpAddr != "" {
		a := &api.Server{Core: c, Engine: eng, Home: hs, History: hw, Supervisor: sup, Token: token, AllowOrigins: origins}
		go func() { errc <- a.Serve(ctx, httpAddr) }()
	}
	if mdnsInstance != "" {
		startMDNS(ctx, log, mqttAddr, mdnsInstance, prefix)
	}
	log.Info("ion started", "version", version, "mqtt", mqttAddr, "http", httpAddr, "automations", len(eng.List()), "history", hw.Enabled())

	select {
	case <-ctx.Done():
		log.Info("stopping")
		return nil
	case err := <-errc:
		return err
	}
}

// newSupervisor prepares the connectors the core can start: the ion-* next
// to its executable, changed by the connectors file. They reach the broker on
// this machine (ION_BROKER, unless the environment already sets it).
func newSupervisor(log *slog.Logger, c *core.Core, file, mqttAddr string) (*supervisor.Supervisor, error) {
	if file == "off" {
		return nil, nil
	}
	dir := "."
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		dir = filepath.Dir(exe)
	}
	services, err := supervisor.Load(file, dir)
	if err != nil {
		return nil, fmt.Errorf("connectors: %w", err)
	}
	var env []string
	if os.Getenv("ION_BROKER") == "" {
		if _, p, err := net.SplitHostPort(mqttAddr); err == nil {
			env = append(env, "ION_BROKER=tcp://127.0.0.1:"+p)
		}
	}
	names := make([]string, 0, len(services))
	for _, s := range services {
		names = append(names, s.Name)
	}
	log.Info("connectors the core can start", "list", strings.Join(names, " "))
	return supervisor.New(services, env, func(st supervisor.Status) {
		c.Notify(registry.Event{Type: registry.EvServiceUpdated, Node: st.Node, Data: map[string]any{"service": st.Name, "state": st.State}})
	}, log), nil
}

// startMDNS announces the MQTT listener so that nodes (ESP32, Zigbee dongle)
// find the core without configuration. A failure only delays the discovery.
func startMDNS(ctx context.Context, log *slog.Logger, mqttAddr, instance, prefix string) {
	_, p, err := net.SplitHostPort(mqttAddr)
	port, err2 := strconv.ParseUint(p, 10, 16)
	if err != nil || err2 != nil || port == 0 {
		log.Warn("mdns: disabled, cannot read the MQTT port", "mqtt", mqttAddr)
		return
	}
	cfg := mdns.Config{
		Service:  "_ion._tcp",
		Instance: instance,
		Port:     uint16(port),
		TXT:      []string{"v=1", "prefix=" + prefix},
		Logger:   log,
	}
	go func() {
		// Retry: the network may not be up yet, or the macOS firewall may still
		// be waiting for an answer about this program.
		for ctx.Err() == nil {
			err := mdns.Run(ctx, cfg)
			if err == nil {
				return
			}
			log.Warn("mdns: failed, retrying in 10 s", "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
			}
		}
	}()
}
