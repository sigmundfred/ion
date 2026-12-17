// ion-tuya is the Tuya cloud connector: it exposes the devices of a Smart Life
// (or Tuya Smart) account to Ion, through a cloud project of the Tuya
// Developer Platform. States come from the real-time message service and from a
// slow poll; commands go through the Tuya OpenAPI.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/sigmundfred/ion/internal/tuya"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "tuya", "node id")
	pass := flag.String("password", os.Getenv("ION_NODE_PASSWORD"), "node password if the core uses an auth file (env ION_NODE_PASSWORD)")
	region := flag.String("region", envOr("TUYA_REGION", "eu"), "Tuya data centre: eu, eu-west, us, us-east, cn, in (env TUYA_REGION)")
	endpoint := flag.String("endpoint", "", "OpenAPI address, overrides -region")
	mqURL := flag.String("mq", "", "message service address (wss://…), overrides -region")
	accessID := flag.String("access-id", os.Getenv("TUYA_ACCESS_ID"), "Access ID of the cloud project (env TUYA_ACCESS_ID)")
	secret := flag.String("access-secret", os.Getenv("TUYA_ACCESS_SECRET"), "Access Secret of the cloud project (env TUYA_ACCESS_SECRET)")
	realtime := flag.Bool("realtime", true, "receive state changes from the Tuya message service")
	mqEnv := flag.String("mq-env", "event", "message service environment: event (production) or event-test")
	poll := flag.Duration("poll", 0, "full refresh interval (default 30m with the message service, 5m without)")
	stateFile := flag.String("state", "tuya-state.json", "file keeping names, removed devices and the specification cache")
	list := flag.Bool("list", false, "list the Tuya devices and how they are mapped, then exit (no broker needed)")
	restore := flag.Bool("restore", false, "show again the devices removed from Ion")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-tuya", version)
		return
	}
	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))

	if *accessID == "" || len(*secret) < 24 {
		fmt.Fprintln(os.Stderr, "ion-tuya: -access-id and -access-secret (or TUYA_ACCESS_ID and TUYA_ACCESS_SECRET) are required; see docs/tuya.md")
		os.Exit(2)
	}
	reg, ok := tuya.Regions[*region]
	if !ok {
		fmt.Fprintf(os.Stderr, "ion-tuya: unknown region %q\n", *region)
		os.Exit(2)
	}
	if *endpoint != "" {
		reg.API = *endpoint
	}
	if *mqURL != "" {
		reg.MQ = *mqURL
	}
	cli := tuya.NewClient(reg.API, *accessID, *secret)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st := loadState(*stateFile, log)
	if *restore {
		st.update(func(s *state) { s.Removed = map[string]bool{} })
	}
	if *list {
		if err := listDevices(ctx, cli, st); err != nil {
			fmt.Fprintln(os.Stderr, "ion-tuya:", err)
			os.Exit(1)
		}
		return
	}

	a := newApp(cli, st, log)
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Kind: "tuya", Version: version, Logger: log,
		OnAction: a.action,
		OnRemove: a.remove,
		OnRename: a.rename,
	})
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	a.node = n

	// first inventory before announcing the node, so that the core gets every device at once
	if err := a.sync(ctx); err != nil {
		log.Error("tuya: first inventory failed (check credentials, region and linked account)", "err", err)
	}
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	defer n.Stop()
	log.Info("tuya connector running", "node", *node, "broker", *broker, "region", *region)

	every := *poll
	if *realtime {
		l := &tuya.Listener{URL: reg.MQ, ID: *accessID, Secret: *secret, Env: *mqEnv, Log: log}
		go l.Run(ctx, a.event, nil)
		if every == 0 {
			every = 30 * time.Minute
		}
	} else if every == 0 {
		every = 5 * time.Minute
	}
	pages := max(1, (a.count()+99)/100)
	perMonth := int(30*24*time.Hour/every) * pages
	log.Info("polling", "every", every, "api_calls_per_month", perMonth)

	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.refresh:
		}
		if err := a.sync(ctx); err != nil && ctx.Err() == nil {
			log.Warn("tuya: refresh failed", "err", err)
		}
		log.Debug("tuya api calls", "total", cli.Calls())
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// state is kept on disk: user renames, removed devices and specifications (to
// spare API calls on restart).
type state struct {
	mu      sync.Mutex
	path    string
	log     *slog.Logger
	Names   map[string]string     `json:"names"`
	Removed map[string]bool       `json:"removed"`
	Specs   map[string]*tuya.Spec `json:"specs"`
	MACs    map[string]string     `json:"macs,omitempty"` // by Tuya id; "" = answered without one
}

func loadState(path string, log *slog.Logger) *state {
	s := &state{path: path, log: log}
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, s); err != nil {
			log.Warn("tuya: unreadable state file, starting afresh", "file", path, "err", err)
		}
	}
	if s.Names == nil {
		s.Names = map[string]string{}
	}
	if s.Removed == nil {
		s.Removed = map[string]bool{}
	}
	if s.Specs == nil {
		s.Specs = map[string]*tuya.Spec{}
	}
	if s.MACs == nil {
		s.MACs = map[string]string{}
	}
	return s
}

func (s *state) save() {
	s.mu.Lock()
	b, _ := json.MarshalIndent(s, "", "  ")
	s.mu.Unlock()
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		s.log.Warn("tuya: cannot save state", "err", err)
		return
	}
	if err := os.Rename(tmp, s.path); err != nil {
		s.log.Warn("tuya: cannot save state", "err", err)
	}
}

// spec returns the cached specification of a device or fetches it.
func spec(ctx context.Context, cli *tuya.Client, st *state, id string) (*tuya.Spec, error) {
	st.mu.Lock()
	s := st.Specs[id]
	st.mu.Unlock()
	if s != nil {
		return s, nil
	}
	s, err := cli.Specification(ctx, id)
	if err != nil {
		return nil, err
	}
	st.mu.Lock()
	st.Specs[id] = s
	st.mu.Unlock()
	return s, nil
}

func (s *state) name(local string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Names[local]
}

func (s *state) removed(local string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Removed[local]
}

func (s *state) cached(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Specs[id] != nil
}

func (s *state) update(f func(*state)) {
	s.mu.Lock()
	f(s)
	s.mu.Unlock()
	s.save()
}

func listDevices(ctx context.Context, cli *tuya.Client, st *state) error {
	devs, err := cli.Devices(ctx)
	if err != nil {
		return err
	}
	sort.Slice(devs, func(i, j int) bool { return devs[i].Name < devs[j].Name })
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	for _, d := range devs {
		s, err := spec(ctx, cli, st, d.ID)
		if err != nil {
			fmt.Fprintf(w, "%s\t%s\t%s\tspecification: %v\n", d.Name, d.ID, d.Category, err)
			continue
		}
		p := tuya.NewProfile(d, s)
		raw := rawOf(d.Status)
		attrs := p.Decode(raw, d.Online)
		online := "en ligne"
		if !d.Online {
			online = "hors ligne"
		}
		fmt.Fprintf(w, "%s\t%s\t%s (%s)\t%s\n", d.Name, d.ID, d.ProductName, d.Category, online)
		for _, pt := range p.Parts {
			caps := make([]string, 0, len(pt.Caps))
			for c := range pt.Caps {
				caps = append(caps, c)
			}
			sort.Strings(caps)
			fmt.Fprintf(w, "  tuya.%s\t%s\t%s\n", pt.Local, pt.Name, strings.Join(caps, " "))
			keys := make([]string, 0)
			for k := range attrs[pt.Local] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				b, _ := json.Marshal(attrs[pt.Local][k])
				fmt.Fprintf(w, "    %s\t%s\n", k, b)
			}
		}
	}
	w.Flush()
	st.save()
	fmt.Printf("\n%d appareils, %d appels à l'API Tuya\n", len(devs), cli.Calls())
	return nil
}

func rawOf(st []tuya.StatusDP) map[string]any {
	raw := make(map[string]any, len(st))
	for _, s := range st {
		raw[s.Code] = s.Value
	}
	return raw
}
