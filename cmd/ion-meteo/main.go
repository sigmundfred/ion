// ion-meteo turns places (a town, or coordinates) into Ion weather devices:
// current conditions, rain in the coming hour, today's and tomorrow's
// forecast, sunrise and sunset. Data from Open-Meteo: free, no account or key.
// Places are given with -places or added at run time from Ion (device
// meteo.lieux, command x-meteo.places.add).
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sigmundfred/ion/internal/meteo"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "meteo", "node id")
	pass := flag.String("password", os.Getenv("ION_PASSWORD"), "node password if the core uses an auth file (env ION_PASSWORD)")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	places := flag.String("places", os.Getenv("METEO_PLACES"), `places, separated by ';': "Name=lat,lon", "Name=Town" or "Town" (env METEO_PLACES)`)
	store := flag.String("store", envOr("METEO_STORE", "meteo-places.json"), "file keeping the places added from Ion; empty = not kept (env METEO_STORE)")
	poll := flag.Duration("poll", 10*time.Minute, "forecast refresh interval (Open-Meteo updates every 15 minutes)")
	model := flag.String("model", os.Getenv("METEO_MODEL"), "Open-Meteo weather model, e.g. meteofrance_seamless; empty = best for each place (env METEO_MODEL)")
	forecastURL := flag.String("forecast-url", envOr("METEO_FORECAST_URL", meteo.DefaultForecastURL), "forecast API, e.g. a self-hosted Open-Meteo (env METEO_FORECAST_URL)")
	geocodeURL := flag.String("geocode-url", envOr("METEO_GEOCODE_URL", meteo.DefaultGeocodeURL), "geocoding API (env METEO_GEOCODE_URL)")
	dump := flag.String("dump", "", `print the raw forecast of a place ("Town" or "lat,lon") and exit`)
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-meteo", version)
		return
	}

	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
	cli := meteo.NewClient(*forecastURL, *geocodeURL)
	cli.Model = *model

	if *dump != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ps, err := meteo.ParsePlaces(*dump)
		if err != nil || len(ps) != 1 {
			fmt.Fprintln(os.Stderr, "-dump: un seul lieu")
			os.Exit(2)
		}
		p := ps[0]
		if p.Label != "" {
			g, err := cli.Geocode(ctx, p.Label)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			fmt.Printf("== %s : %.4f, %.4f\n", g.Label(), g.Latitude, g.Longitude)
			p.Lat, p.Lon = g.Latitude, g.Longitude
		}
		fmt.Println("==", cli.ForecastQuery(p.Lat, p.Lon))
		raw, err := cli.Raw(ctx, p.Lat, p.Lon)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(string(raw))
		return
	}

	conf, err := meteo.ParsePlaces(*places)
	if err != nil {
		log.Error("-places", "err", err)
		os.Exit(2)
	}
	st, err := meteo.OpenStore(*store)
	if err != nil {
		log.Error("store", "err", err)
		os.Exit(1)
	}

	var br *meteo.Bridge
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Prefix: *prefix, Kind: "meteo", Version: version,
		Logger: log,
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		},
		OnRemove: func(local string) { br.Forget(local) },
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	br = meteo.NewBridge(cli, n, st, meteo.Options{Poll: *poll, Places: conf, Logger: log})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	defer n.Stop()
	log.Info("weather connector running", "node", *node, "broker", *broker, "places", len(st.All()), "store", *store)
	br.Run(ctx)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
