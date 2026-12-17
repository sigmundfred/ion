// ion-sim is a simulated connector: a dimmable lamp, a plug with power
// metering, a motion sensor with illuminance and a button. It is used to try
// the core and automations without hardware, and by the end-to-end tests.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "sim", "node id")
	pass := flag.String("password", "", "node password (if the core uses an auth file)")
	motionEvery := flag.Duration("motion-every", 30*time.Second, "simulate a motion every … (0 = never)")
	buttonEvery := flag.Duration("button-every", 0, "simulate a button press every … (0 = never)")
	debug := flag.Bool("debug", false, "debug logs")
	flag.Parse()

	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))

	var n *connector.Node
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Kind: "sim", Version: "0.1.0",
		Logger:   log,
		OnAction: func(_ context.Context, local, cmd string, args map[string]any) error { return act(n, local, cmd, args) },
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	Declare(n)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	defer n.Stop()
	log.Info("simulator running", "node", *node, "broker", *broker)

	var motionC, buttonC <-chan time.Time
	if *motionEvery > 0 {
		motionC = time.NewTicker(*motionEvery).C
	}
	if *buttonEvery > 0 {
		buttonC = time.NewTicker(*buttonEvery).C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-motionC:
			Motion(n, float64(rand.IntN(200)))
			time.AfterFunc(5*time.Second, func() { n.SetAttrs("motion", map[string]any{"motion.detected": false}) })
		case <-buttonC:
			kinds := []string{"single", "double", "long"}
			n.Seen("button")
			n.Signal("button", "button.press", map[string]any{"button": 1, "kind": kinds[rand.IntN(3)]})
		}
	}
}

// Declare adds the simulated devices with their initial state.
func Declare(n *connector.Node) {
	n.AddDevice(connector.Device{Local: "lamp", Name: "Lampe simulée", Room: "Salon", Vendor: "Ion", Model: "sim-lamp",
		Caps: map[string]protocol.CapDecl{"onoff": {}, "level": {}}})
	n.AddDevice(connector.Device{Local: "plug", Name: "Prise simulée", Room: "Salon", Vendor: "Ion", Model: "sim-plug",
		Caps: map[string]protocol.CapDecl{"onoff": {}, "power": {}}})
	n.AddDevice(connector.Device{Local: "motion", Name: "Détecteur simulé", Room: "Couloir", Vendor: "Ion", Model: "sim-motion",
		Caps: map[string]protocol.CapDecl{"motion": {}, "illuminance": {}, "battery": {}}})
	n.AddDevice(connector.Device{Local: "button", Name: "Bouton simulé", Room: "Entrée", Vendor: "Ion", Model: "sim-button",
		Caps: map[string]protocol.CapDecl{"button": {}, "battery": {}}})
	for _, l := range []string{"lamp", "plug", "motion", "button"} {
		n.Seen(l)
	}
	n.SetAttrs("lamp", map[string]any{"onoff.on": false, "level.value": 100})
	n.SetAttrs("plug", map[string]any{"onoff.on": false, "power.watts": 0.0, "power.energy": 0.0})
	n.SetAttrs("motion", map[string]any{"motion.detected": false, "illuminance.value": 120.0, "battery.level": 87})
	n.SetAttrs("button", map[string]any{"battery.level": 64})
}

// Motion simulates a detection with the given illuminance.
func Motion(n *connector.Node, lux float64) {
	n.Seen("motion")
	n.SetAttrs("motion", map[string]any{"illuminance.value": lux})
	n.SetAttrs("motion", map[string]any{"motion.detected": true})
}

func act(n *connector.Node, local, cmd string, args map[string]any) error {
	switch local + " " + cmd {
	case "lamp onoff.on", "plug onoff.on":
		set(n, local, true)
	case "lamp onoff.off", "plug onoff.off":
		set(n, local, false)
	case "lamp onoff.toggle", "plug onoff.toggle":
		mu.Lock()
		cur := on[local]
		mu.Unlock()
		set(n, local, !cur)
	case "lamp level.set":
		v, _ := args["value"].(int64)
		mu.Lock()
		on["lamp"] = v > 0
		mu.Unlock()
		n.Seen("lamp")
		n.SetAttrs("lamp", map[string]any{"level.value": v, "onoff.on": v > 0})
	default:
		return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: fmt.Sprintf("%s on %s", cmd, local)}
	}
	return nil
}

var (
	mu sync.Mutex
	on = map[string]bool{}
)

func set(n *connector.Node, local string, v bool) {
	mu.Lock()
	on[local] = v
	mu.Unlock()
	attrs := map[string]any{"onoff.on": v}
	if local == "plug" {
		w := 0.0
		if v {
			w = 42.5
		}
		attrs["power.watts"] = w
	}
	n.Seen(local)
	n.SetAttrs(local, attrs)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
