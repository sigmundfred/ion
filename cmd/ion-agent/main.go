// ion-agent exposes the machine it runs on as an Ion device, for homelab
// supervision: CPU, memory, disks, temperature, network traffic and uptime.
// Run one on each server (MXQ Pro, Raspberry Pi, Mac mini...). It publishes the
// MAC address of the interface with the default route, so that the core
// proposes to merge the machine with what the Bbox and the Deco see of it.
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

	"github.com/sigmundfred/ion/internal/hostagent"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", envOr("AGENT_NODE", ""), "node id, default host-<hostname> (env AGENT_NODE)")
	pass := flag.String("password", os.Getenv("ION_PASSWORD"), "node password if the core uses an auth file (env ION_PASSWORD)")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	name := flag.String("name", os.Getenv("AGENT_NAME"), "device name, default the host name (env AGENT_NAME)")
	poll := flag.Duration("poll", 30*time.Second, "sampling interval")
	disks := flag.String("disks", envOr("AGENT_DISKS", "/"), `watched mount points, comma separated, "path" or "path=label" (env AGENT_DISKS), e.g. "/,/srv/nas=nas"`)
	iface := flag.String("iface", os.Getenv("AGENT_IFACE"), "interface whose MAC and IP are published; empty = the one with the default route (env AGENT_IFACE)")
	hot := flag.Float64("hot", 0, "temperature (°C) above which the x-host.alert.hot signal fires; 0 = never")
	dump := flag.Bool("dump", false, "print one sample and exit")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-agent", version)
		return
	}
	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))

	ds, err := parseDisks(*disks)
	if err != nil {
		log.Error("-disks", "err", err)
		os.Exit(2)
	}
	sys := hostagent.NewSystem()
	opt := hostagent.Options{Name: *name, Poll: *poll, Disks: ds, Iface: *iface, HighTemp: *hot, Logger: log}

	if *dump {
		p := &printer{}
		a := hostagent.New(sys, p, opt)
		a.Sample()
		time.Sleep(2 * time.Second) // CPU usage and traffic need two samples
		a.Sample()
		return
	}

	if *node == "" {
		*node = "host-" + nodeID(sys.Info().Hostname)
	}
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Prefix: *prefix, Kind: "host", Version: version, Logger: log,
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("connecting to the core's broker", "broker", *broker)
	connected := make(chan struct{})
	go func() {
		select {
		case <-connected:
		case <-time.After(10 * time.Second):
			log.Warn("still not connected to the broker: check -broker (IP of the machine running the core, port 1883), the firewall, and -password if the core uses an auth file", "broker", *broker)
		}
	}()
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	close(connected)
	defer n.Stop()
	log.Info("host agent running", "node", *node, "broker", *broker, "poll", *poll)
	hostagent.New(sys, n, opt).Run(ctx)
}

func parseDisks(s string) ([]hostagent.Disk, error) {
	var out []hostagent.Disk
	seen := map[string]bool{}
	for i, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		path, label, _ := strings.Cut(part, "=")
		if i > 0 && label == "" {
			label = nodeID(strings.Trim(path, "/"))
			if label == "" {
				label = "root"
			}
		}
		if i == 0 {
			label = "" // the first disk is x-host.disk
		}
		if strings.ContainsAny(label, ".+#/ ") {
			return nil, fmt.Errorf("label %q: letters, digits, - and _ only", label)
		}
		if seen[label] {
			return nil, fmt.Errorf("label %q used twice", label)
		}
		seen[label] = true
		out = append(out, hostagent.Disk{Path: path, Label: label})
	}
	return out, nil
}

// nodeID turns a host name into a node id: lower case letters, digits and '-'.
func nodeID(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

type printer struct{}

func (printer) AddDevice(d connector.Device) {
	fmt.Printf("== %s  mac=%s  vendor=%q model=%q\n", d.Name, d.MAC, d.Vendor, d.Model)
}
func (printer) SetAttrs(_ string, set map[string]any) {
	for k, v := range set {
		fmt.Printf("%s = %v\n", k, v)
	}
	fmt.Println("--")
}
func (printer) Signal(_ string, sig string, data map[string]any) { fmt.Println("signal", sig, data) }

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
