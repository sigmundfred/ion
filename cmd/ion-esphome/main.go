// ion-esphome connects to the ESPHome devices of the local network through
// their native API (TCP 6053, plaintext or Noise encrypted, found by mDNS
// _esphomelib._tcp or given by address) and exposes their entities as Ion
// devices: states in real time, commands, user-defined actions and the
// Home Assistant actions and events the devices send. No Home Assistant needed.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sigmundfred/ion/internal/esphome"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "esphome", "node id")
	pass := flag.String("password", os.Getenv("ION_PASSWORD"), "node password if the core uses an auth file (env ION_PASSWORD)")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	hosts := flag.String("hosts", os.Getenv("ESPHOME_HOSTS"), "devices given by address, comma-separated: host[:port][=key] (env ESPHOME_HOSTS)")
	keys := flag.String("keys", os.Getenv("ESPHOME_KEYS"), "encryption keys by device name: name=key,name2=key2 (env ESPHOME_KEYS)")
	key := flag.String("key", os.Getenv("ESPHOME_KEY"), "encryption key shared by the devices that have none in -keys (env ESPHOME_KEY)")
	apiPass := flag.String("api-password", os.Getenv("ESPHOME_PASSWORD"), "legacy API password (api: password:) (env ESPHOME_PASSWORD)")
	ignore := flag.String("ignore", os.Getenv("ESPHOME_IGNORE"), "device names to leave alone, comma-separated (env ESPHOME_IGNORE)")
	noDisc := flag.Bool("no-discovery", false, "do not search devices by mDNS (use -hosts only)")
	every := flag.Duration("discover-every", time.Minute, "mDNS query interval (announcements are heard at once anyway)")
	disabled := flag.Bool("include-disabled", false, "also expose the entities disabled by default (diagnostics)")
	devLogs := flag.String("device-logs", "", "forward the logs of the devices: error, warn, info or debug (empty = off)")
	tz := flag.String("timezone", "", "POSIX time zone sent to devices that ask the time (default: the local one)")
	list := flag.Duration("list", 0, "find the devices for this long (e.g. 10s), print their Ion devices and capabilities, and exit; the core is not needed")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-esphome", version)
		return
	}
	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
	slog.SetDefault(log)

	opt := esphome.Options{
		Keys: map[string]string{}, DefaultKey: strings.TrimSpace(*key), Password: *apiPass,
		NoDiscovery: *noDisc, DiscoverEvery: *every, IncludeDisabled: *disabled, Timezone: *tz,
		ClientInfo: "Ion " + version, Logger: log,
	}
	for _, h := range split(*hosts) {
		addr, k, _ := strings.Cut(h, "=") // the key keeps its own trailing "=" (base64 padding)
		opt.Hosts = append(opt.Hosts, esphome.Host{Addr: strings.TrimSpace(addr), Key: strings.TrimSpace(k)})
	}
	for _, kv := range split(*keys) {
		name, k, ok := strings.Cut(kv, "=")
		if !ok {
			log.Error("bad -keys entry, expected name=key", "entry", kv)
			os.Exit(2)
		}
		opt.Keys[strings.TrimSpace(name)] = strings.TrimSpace(k)
	}
	for name, k := range opt.Keys {
		if _, err := esphome.DecodeKey(k); err != nil {
			log.Error("bad key", "device", name, "err", err)
			os.Exit(2)
		}
	}
	if opt.DefaultKey != "" {
		if _, err := esphome.DecodeKey(opt.DefaultKey); err != nil {
			log.Error("bad -key", "err", err)
			os.Exit(2)
		}
	}
	opt.Ignore = split(*ignore)
	switch *devLogs {
	case "":
	case "error":
		opt.DeviceLogs = 1
	case "warn":
		opt.DeviceLogs = 2
	case "info":
		opt.DeviceLogs = 3
	case "debug":
		opt.DeviceLogs = 5
	default:
		log.Error("-device-logs: error, warn, info or debug")
		os.Exit(2)
	}
	if *noDisc && len(opt.Hosts) == 0 {
		log.Error("-no-discovery needs -hosts")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *list > 0 {
		sink := &printSink{devs: map[string]connector.Device{}, attrs: map[string]map[string]any{}}
		br := esphome.NewBridge(sink, opt)
		lctx, cancel := context.WithTimeout(ctx, *list)
		defer cancel()
		br.Run(lctx)
		sink.print()
		return
	}

	var br *esphome.Bridge
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Prefix: *prefix, Kind: "esphome", Version: version,
		Logger: log,
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		},
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	br = esphome.NewBridge(n, opt)
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	defer n.Stop()
	log.Info("ESPHome connector running", "node", *node, "broker", *broker, "hosts", len(opt.Hosts), "mdns", !*noDisc)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		for _, d := range br.Devices() {
			log.Info("device", "summary", d)
		}
	}()
	br.Run(ctx)
}

func split(s string) []string {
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

// printSink collects what the bridge would publish, for -list.
type printSink struct {
	mu    sync.Mutex
	devs  map[string]connector.Device
	attrs map[string]map[string]any
}

func (s *printSink) AddDevice(d connector.Device) {
	s.mu.Lock()
	s.devs[d.Local] = d
	s.mu.Unlock()
}

func (s *printSink) RemoveDevice(local string) {
	s.mu.Lock()
	delete(s.devs, local)
	s.mu.Unlock()
}

func (s *printSink) SetAttrs(local string, set map[string]any) {
	s.mu.Lock()
	if s.attrs[local] == nil {
		s.attrs[local] = map[string]any{}
	}
	for k, v := range set {
		s.attrs[local][k] = v
	}
	s.mu.Unlock()
}

func (s *printSink) Signal(string, string, map[string]any) {}

func (s *printSink) print() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.devs) == 0 {
		fmt.Println("No ESPHome device found (check mDNS, or give addresses with -hosts).")
		return
	}
	locals := make([]string, 0, len(s.devs))
	for l := range s.devs {
		locals = append(locals, l)
	}
	sort.Strings(locals)
	for _, l := range locals {
		d := s.devs[l]
		fmt.Printf("esphome.%s  %q", l, d.Name)
		if d.Room != "" {
			fmt.Printf("  pièce %q", d.Room)
		}
		fmt.Printf("  (%s %s)\n", d.Vendor, d.Model)
		caps := make([]string, 0, len(d.Caps))
		for c := range d.Caps {
			caps = append(caps, c)
		}
		sort.Strings(caps)
		for _, c := range caps {
			decl := d.Caps[c]
			var cmds []string
			for k := range decl.Cmds {
				cmds = append(cmds, k)
			}
			slices.Sort(cmds)
			var vals []string
			for k, v := range s.attrs[l] {
				if strings.HasPrefix(k, c+".") && !strings.Contains(strings.TrimPrefix(k, c+"."), ".") {
					vals = append(vals, fmt.Sprintf("%s=%v", strings.TrimPrefix(k, c+"."), v))
				}
			}
			slices.Sort(vals)
			line := "  " + c
			if len(vals) > 0 {
				line += "  " + strings.Join(vals, " ")
			}
			if len(cmds) > 0 {
				line += "  [" + strings.Join(cmds, " ") + "]"
			}
			fmt.Println(line)
		}
	}
}
