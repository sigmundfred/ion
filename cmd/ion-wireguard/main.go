// ion-wireguard exposes a WireGuard server as Ion devices: the server, and one
// device per tunnel with its connection state (last handshake, client
// address, traffic). From Ion, tunnels can be created (client configuration
// and QR code returned once), deleted, enabled and disabled.
//
// It runs on the machine of the WireGuard server, e.g. next to the
// linuxserver/wireguard container (network_mode: host) of the MXQ Pro, as
// root or with CAP_NET_ADMIN, and reads and writes the container's /config
// volume: wg_confs/wg0.conf and the peer_<name>/ folders.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/sigmundfred/ion/internal/wireguard"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "wireguard", "node id")
	pass := flag.String("password", os.Getenv("ION_PASSWORD"), "node password if the core uses an auth file (env ION_PASSWORD)")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	iface := flag.String("iface", envOr("WG_IFACE", "wg0"), "WireGuard interface (env WG_IFACE)")
	config := flag.String("config", os.Getenv("WG_CONFIG"), "linuxserver/wireguard config directory (holding wg_confs/ and peer_*/) or path of wg0.conf (env WG_CONFIG)")
	endpoint := flag.String("endpoint", os.Getenv("WG_ENDPOINT"), "public host:port of the server written in new client configurations; empty = read from an existing peer_*/peer_*.conf (env WG_ENDPOINT)")
	dns := flag.String("dns", os.Getenv("WG_DNS"), "DNS of new clients; empty = from an existing client, else the server's tunnel address (env WG_DNS)")
	allowed := flag.String("allowed-ips", os.Getenv("WG_ALLOWED_IPS"), "AllowedIPs of new clients (split tunnel: LAN and tunnel subnets); empty = from an existing client, else 0.0.0.0/0, ::/0 (env WG_ALLOWED_IPS)")
	subnet := flag.String("subnet", os.Getenv("WG_SUBNET"), "tunnel subnet, e.g. 10.13.13.0/24; empty = the server address /24")
	poll := flag.Duration("poll", 10*time.Second, "interface polling interval")
	within := flag.Duration("connected-within", 3*time.Minute, "a tunnel is connected if its last handshake is more recent than this")
	readOnly := flag.Bool("read-only", false, "supervision only: no command to create, delete, enable or disable tunnels")
	simulate := flag.Bool("simulate", false, "no real interface: an in-memory server with a configuration in -config (default ./wireguard-sim), to try Ion without WireGuard")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-wireguard", version)
		return
	}
	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))

	var dev wireguard.Device
	if *simulate {
		if *config == "" {
			*config = "wireguard-sim"
		}
		if *endpoint == "" {
			*endpoint = "vpn.example.org:51820"
		}
		fake, err := simulation(*config, *iface)
		if err != nil {
			log.Error("simulation", "err", err)
			os.Exit(1)
		}
		dev = fake
	} else {
		if *config == "" {
			log.Error("-config is required: the /config volume of the linuxserver/wireguard container, or the path of wg0.conf")
			os.Exit(2)
		}
		d, err := wireguard.OpenDevice()
		if err != nil {
			log.Error("wireguard control interface", "err", err)
			os.Exit(1)
		}
		dev = d
	}
	confPath, err := wireguard.FindConf(*config, *iface)
	if err != nil {
		log.Error("configuration", "err", err)
		os.Exit(2)
	}
	confDir := *config
	if st, err := os.Stat(*config); err == nil && !st.IsDir() {
		confDir = "" // derived from the file by the bridge
	}

	var br *wireguard.Bridge
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Prefix: *prefix, Kind: "wireguard", Version: version, Logger: log,
		OnActionResult: func(ctx context.Context, local, cmd string, args map[string]any) (map[string]any, error) {
			return br.Action(ctx, local, cmd, args)
		},
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	br = wireguard.NewBridge(dev, n, wireguard.Options{
		Iface: *iface, ConfPath: confPath, ConfigDir: confDir, Subnet: *subnet, Poll: *poll, Within: *within, ReadOnly: *readOnly,
		Client: wireguard.ClientTemplate{Endpoint: *endpoint, DNS: *dns, AllowedIPs: *allowed}, Logger: log,
	})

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
	log.Info("wireguard connector running", "node", *node, "iface", *iface, "conf", confPath, "read-only", *readOnly, "simulate", *simulate)
	br.Run(ctx)
}

// simulation prepares a config directory with a server configuration (kept
// between runs) and an in-memory interface where enabled tunnels take turns
// being connected.
func simulation(dir, iface string) (*wireguard.FakeDevice, error) {
	path := filepath.Join(dir, "wg_confs", iface+".conf")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		k, err := wgtypes.GeneratePrivateKey()
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		conf := fmt.Sprintf("[Interface]\nAddress = 10.13.13.1\nListenPort = 51820\nPrivateKey = %s\n", k)
		if err := os.WriteFile(path, []byte(conf), 0o600); err != nil {
			return nil, err
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := wireguard.ParseConf(string(raw))
	k, err := wgtypes.ParseKey(c.PrivateKey())
	if err != nil {
		return nil, fmt.Errorf("%s: private key: %w", path, err)
	}
	fake := wireguard.NewFakeDevice(k, c.ListenPort())
	start := time.Now()
	fake.Live = func(p *wgtypes.Peer) {
		// tunnels take turns: connected 5 minutes, then silent 5 minutes
		on := (int(time.Since(start).Minutes()/5)+int(p.PublicKey[0]))%2 == 0
		if on {
			p.LastHandshakeTime = time.Now().Add(-20 * time.Second)
			p.ReceiveBytes += 150_000
			p.TransmitBytes += 600_000
		}
	}
	if err := wireguard.Apply(fake, iface, c); err != nil {
		return nil, err
	}
	return fake, nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
