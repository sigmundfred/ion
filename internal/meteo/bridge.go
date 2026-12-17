package meteo

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// HubID is the local id of the device that lists the places and adds or removes them.
const HubID = "lieux"

// Sink is the part of connector.Node the bridge uses (an interface for tests).
type Sink interface {
	AddDevice(d connector.Device)
	RemoveDevice(local string)
	SetAttrs(local string, set map[string]any)
	Signal(local, sig string, data map[string]any)
}

// Options configures a Bridge.
type Options struct {
	Poll   time.Duration // forecast refresh, default 10 min (Open-Meteo updates every 15 min)
	Places []Place       // places from the command line (-places / METEO_PLACES)
	Logger *slog.Logger
	Now    func() time.Time // for tests
}

// Bridge exposes each place as a weather device.
type Bridge struct {
	opt   Options
	cli   *Client
	sink  Sink
	store *Store
	log   *slog.Logger

	mu      sync.Mutex
	pending []Place                   // config places still to geocode
	fc      map[string]*Forecast      // last forecast by place id
	sunUp   map[string]bool           // last sun state, for the rise/set signals
	last    map[string]map[string]any // last values sent, by place id
}

// NewBridge returns a bridge publishing to sink. Places added at run time are kept in store.
func NewBridge(cli *Client, sink Sink, store *Store, opt Options) *Bridge {
	if opt.Poll <= 0 {
		opt.Poll = 10 * time.Minute
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	b := &Bridge{opt: opt, cli: cli, sink: sink, store: store, log: opt.Logger,
		fc: map[string]*Forecast{}, sunUp: map[string]bool{}, last: map[string]map[string]any{}}
	for _, p := range opt.Places {
		p.ID = Slug(p.Name)
		if p.Lat == 0 && p.Lon == 0 {
			b.pending = append(b.pending, p)
			continue
		}
		store.Put(p)
	}
	return b
}

// Run publishes the devices and refreshes them until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	b.sink.AddDevice(connector.Device{Local: HubID, Name: "Lieux météo", Vendor: "Open-Meteo", Model: "lieux", Caps: HubCaps()})
	b.geocodePending(ctx)
	for _, p := range b.store.All() {
		b.sink.AddDevice(b.device(p))
	}
	b.publishHub()
	b.PollAll(ctx)
	poll := time.NewTicker(b.opt.Poll)
	sun := time.NewTicker(30 * time.Second)
	defer poll.Stop()
	defer sun.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			if b.geocodePending(ctx) {
				b.publishHub()
			}
			b.PollAll(ctx)
		case <-sun.C:
			b.Tick()
		}
	}
}

// geocodePending looks up the config places given by town name; true if some were added.
func (b *Bridge) geocodePending(ctx context.Context) bool {
	b.mu.Lock()
	pend := b.pending
	b.pending = nil
	b.mu.Unlock()
	added := false
	for _, p := range pend {
		g, err := b.cli.Geocode(ctx, p.Label)
		if err != nil {
			b.log.Warn("place not found yet", "place", p.Name, "town", p.Label, "err", err)
			b.mu.Lock()
			b.pending = append(b.pending, p)
			b.mu.Unlock()
			continue
		}
		p.Lat, p.Lon, p.Label = g.Latitude, g.Longitude, g.Label()
		b.store.Put(p)
		b.sink.AddDevice(b.device(p))
		added = true
	}
	return added
}

// PollAll refreshes every place.
func (b *Bridge) PollAll(ctx context.Context) {
	for _, p := range b.store.All() {
		if ctx.Err() != nil {
			return
		}
		b.Poll(ctx, p)
	}
}

// Poll refreshes one place.
func (b *Bridge) Poll(ctx context.Context, p Place) error {
	f, err := b.cli.Forecast(ctx, p.Lat, p.Lon)
	if err != nil {
		b.log.Warn("forecast", "place", p.ID, "err", err)
		b.report(p.ID, map[string]any{"x-meteo.place.ok": false})
		return err
	}
	b.mu.Lock()
	b.fc[p.ID] = f
	b.mu.Unlock()
	set := Attrs(f, b.opt.Now())
	set["x-meteo.place.ok"] = true
	set["x-meteo.place.updated"] = b.opt.Now().UnixMilli()
	b.mu.Lock()
	b.sunUp[p.ID] = set["x-meteo.sun.up"] == true
	b.mu.Unlock()
	connector.MarkSeen(b.sink, p.ID) // forecast received from Open-Meteo
	b.report(p.ID, set)
	return nil
}

// Tick follows the sun between two polls and signals sunrise and sunset.
func (b *Bridge) Tick() {
	now := b.opt.Now()
	b.mu.Lock()
	type change struct {
		id string
		up bool
	}
	var changes []change
	for id, f := range b.fc {
		up, ok := sunUp(f, now)
		if !ok {
			continue
		}
		if prev, known := b.sunUp[id]; known && prev != up {
			changes = append(changes, change{id, up})
		}
		b.sunUp[id] = up
	}
	b.mu.Unlock()
	for _, c := range changes {
		sig := "x-meteo.sun.set"
		if c.up {
			sig = "x-meteo.sun.rise"
		}
		b.sink.Signal(c.id, sig, nil)
		b.report(c.id, map[string]any{"x-meteo.sun.up": c.up})
	}
}

// report sends the values that changed since the last report.
func (b *Bridge) report(id string, set map[string]any) {
	b.mu.Lock()
	last := b.last[id]
	if last == nil {
		last = map[string]any{}
		b.last[id] = last
	}
	diff := map[string]any{}
	for k, v := range set {
		if old, ok := last[k]; ok && old == v {
			continue
		}
		last[k] = v
		diff[k] = v
	}
	b.mu.Unlock()
	if len(diff) > 0 {
		b.sink.SetAttrs(id, diff)
	}
}

func (b *Bridge) device(p Place) connector.Device {
	return connector.Device{Local: p.ID, Name: p.Name, Vendor: "Open-Meteo", Model: "météo", Caps: PlaceCaps()}
}

func (b *Bridge) publishHub() {
	var names []string
	for _, p := range b.store.All() {
		names = append(names, p.Name)
	}
	b.report(HubID, map[string]any{"x-meteo.places.count": int64(len(names)), "x-meteo.places.list": strings.Join(names, ", ")})
	for _, p := range b.store.All() {
		b.report(p.ID, map[string]any{"x-meteo.place.lat": p.Lat, "x-meteo.place.lon": p.Lon, "x-meteo.place.label": p.Label})
	}
}

func bad(format string, a ...any) error {
	return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: fmt.Sprintf(format, a...)}
}

// Action runs a command.
func (b *Bridge) Action(ctx context.Context, local, cmd string, args map[string]any) error {
	if local == HubID {
		switch cmd {
		case "x-meteo.places.add":
			return b.add(ctx, args)
		case "x-meteo.places.remove":
			name, _ := args["name"].(string)
			return b.Remove(name)
		}
		return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
	}
	p, ok := b.store.Get(local)
	if !ok {
		return &connector.ActionError{Code: protocol.CodeUnknownDevice, Msg: local}
	}
	if cmd != "x-meteo.place.refresh" {
		return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
	}
	if err := b.Poll(ctx, p); err != nil {
		return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: err.Error()}
	}
	return nil
}

// add creates a place from {name, where?, lat?, lon?}. Without coordinates,
// `where` (or the name) is a town looked up by Open-Meteo's geocoder, or "lat,lon".
func (b *Bridge) add(ctx context.Context, args map[string]any) error {
	name, _ := args["name"].(string)
	name = strings.TrimSpace(name)
	where, _ := args["where"].(string)
	where = strings.TrimSpace(where)
	if name == "" {
		name = where
	}
	id := Slug(name)
	if id == "" || id == HubID {
		return bad("nom de lieu invalide : %q", name)
	}
	if old, ok := b.store.Get(id); ok && old.Config {
		return bad("%q est défini par -places / METEO_PLACES", old.Name)
	}
	p := Place{ID: id, Name: name}
	lat, hasLat := num(args["lat"])
	lon, hasLon := num(args["lon"])
	switch {
	case hasLat && hasLon:
		p.Lat, p.Lon = lat, lon
	case hasLat || hasLon:
		return bad("lat et lon vont ensemble")
	default:
		if where == "" {
			where = name
		}
		if lat, lon, ok := parseCoords(where); ok {
			p.Lat, p.Lon = lat, lon
			break
		}
		g, err := b.cli.Geocode(ctx, where)
		if err != nil {
			if strings.Contains(err.Error(), "introuvable") {
				return bad("%v", err)
			}
			return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: err.Error()}
		}
		p.Lat, p.Lon, p.Label = g.Latitude, g.Longitude, g.Label()
	}
	if p.Lat < -90 || p.Lat > 90 || p.Lon < -180 || p.Lon > 180 {
		return bad("coordonnées hors limites")
	}
	if err := b.store.Put(p); err != nil {
		return err
	}
	b.log.Info("place added", "id", id, "lat", p.Lat, "lon", p.Lon, "label", p.Label)
	b.sink.AddDevice(b.device(p))
	b.publishHub()
	b.Poll(ctx, p) // an unreachable Open-Meteo leaves place.ok false until the next poll
	return nil
}

// Remove forgets a place by name or id (also called when the object is deleted in Ion).
func (b *Bridge) Remove(name string) error {
	id := Slug(name)
	p, ok := b.store.Get(id)
	if !ok {
		for _, q := range b.store.All() {
			if q.Name == name || q.ID == name {
				p, ok = q, true
			}
		}
	}
	if !ok {
		return bad("lieu %q inconnu", name)
	}
	if p.Config {
		return bad("%q est défini par -places / METEO_PLACES : retirez-le de là", p.Name)
	}
	if err := b.store.Delete(p.ID); err != nil {
		return err
	}
	b.mu.Lock()
	delete(b.fc, p.ID)
	delete(b.sunUp, p.ID)
	delete(b.last, p.ID)
	b.mu.Unlock()
	b.sink.RemoveDevice(p.ID)
	b.publishHub()
	b.log.Info("place removed", "id", p.ID)
	return nil
}

// Forget is the connector's OnRemove: the object was deleted in Ion.
func (b *Bridge) Forget(local string) {
	if local == HubID {
		return
	}
	if p, ok := b.store.Get(local); ok && !p.Config {
		b.store.Delete(local)
		b.mu.Lock()
		delete(b.fc, local)
		delete(b.sunUp, local)
		delete(b.last, local)
		b.mu.Unlock()
		b.publishHub()
	}
}

// Attrs computes the device state from a forecast.
func Attrs(f *Forecast, now time.Time) map[string]any {
	set := map[string]any{}
	c := f.Current
	if v, ok := num(c["temperature_2m"]); ok {
		set["temperature.value"] = round(v, 1)
	}
	if v, ok := num(c["relative_humidity_2m"]); ok {
		set["humidity.value"] = math.Max(0, math.Min(100, round(v, 0)))
	}
	if v, ok := num(c["apparent_temperature"]); ok {
		set["x-meteo.now.feels_like"] = round(v, 1)
	}
	code := -1
	if v, ok := num(c["weather_code"]); ok {
		code = int(v)
	}
	name, label := Condition(code)
	set["x-meteo.now.condition"], set["x-meteo.now.label"], set["x-meteo.now.code"] = name, label, int64(code)
	precip, _ := num(c["precipitation"])
	set["x-meteo.now.precipitation"] = round(precip, 1)
	set["x-meteo.now.raining"] = precip >= 0.1 || (code >= 0 && wet(code))
	if v, ok := num(c["is_day"]); ok {
		set["x-meteo.now.day"] = v == 1
	}
	for src, dst := range map[string]string{"cloud_cover": "clouds", "wind_direction_10m": "wind_dir"} {
		if v, ok := num(c[src]); ok {
			set["x-meteo.now."+dst] = int64(math.Round(v))
		}
	}
	for src, dst := range map[string]string{"pressure_msl": "pressure", "wind_speed_10m": "wind", "wind_gusts_10m": "gusts", "uv_index": "uv"} {
		if v, ok := num(c[src]); ok {
			set["x-meteo.now."+dst] = round(v, 1)
		}
	}

	// Rain in the coming hour: each 15-minute value is the precipitation of the
	// quarter ending at its time.
	t0 := now.Unix()
	sum, startsIn := 0.0, int64(-1)
	times, vals := f.Minutely["time"], f.Minutely["precipitation"]
	for i := range times {
		t, ok1 := num(times[i])
		var v float64
		ok2 := false
		if i < len(vals) {
			v, ok2 = num(vals[i])
		}
		if !ok1 || !ok2 || int64(t) <= t0 || int64(t) > t0+3600 {
			continue
		}
		sum += v
		if v >= 0.1 && startsIn < 0 {
			startsIn = max(0, (int64(t)-900-t0)/60)
		}
	}
	set["x-meteo.rain.next_hour"] = sum >= 0.1
	set["x-meteo.rain.next_hour_mm"] = round(sum, 1)
	set["x-meteo.rain.starts_in"] = startsIn
	prob := int64(-1)
	ht, hp := f.Hourly["time"], f.Hourly["precipitation_probability"]
	for i := range ht {
		t, ok1 := num(ht[i])
		if !ok1 || i >= len(hp) || int64(t)+3600 <= t0 || int64(t) > t0+3600 {
			continue
		}
		if v, ok := num(hp[i]); ok && int64(v) > prob {
			prob = int64(v)
		}
	}
	if prob >= 0 {
		set["x-meteo.rain.probability"] = prob
	}

	for i, day := range []string{"today", "tomorrow"} {
		d := func(k string) (float64, bool) {
			a := f.Daily[k]
			if i >= len(a) {
				return 0, false
			}
			return num(a[i])
		}
		if v, ok := d("weather_code"); ok {
			n, l := Condition(int(v))
			set["x-meteo."+day+".condition"], set["x-meteo."+day+".label"] = n, l
		}
		for src, dst := range map[string]string{"temperature_2m_min": "min", "temperature_2m_max": "max", "precipitation_sum": "precipitation",
			"wind_speed_10m_max": "wind", "wind_gusts_10m_max": "gusts", "uv_index_max": "uv"} {
			if v, ok := d(src); ok {
				set["x-meteo."+day+"."+dst] = round(v, 1)
			}
		}
		if v, ok := d("precipitation_probability_max"); ok {
			set["x-meteo."+day+".probability"] = int64(v)
		}
	}

	zone := time.FixedZone(f.Timezone, int(f.UTCOffset))
	for _, k := range []string{"sunrise", "sunset"} {
		if a := f.Daily[k]; len(a) > 0 {
			if v, ok := num(a[0]); ok {
				set["x-meteo.sun."+k] = time.Unix(int64(v), 0).In(zone).Format("15:04")
			}
		}
	}
	if up, ok := sunUp(f, now); ok {
		set["x-meteo.sun.up"] = up
	}
	return set
}

// sunUp says whether the sun is up, from today's sunrise and sunset; after
// sunset it stays down until the next forecast brings tomorrow's times.
func sunUp(f *Forecast, now time.Time) (bool, bool) {
	rise, sets := f.Daily["sunrise"], f.Daily["sunset"]
	t := now.Unix()
	for i := range rise {
		r, ok1 := num(rise[i])
		if i >= len(sets) || !ok1 {
			continue
		}
		s, ok2 := num(sets[i])
		if !ok2 {
			continue
		}
		if t < int64(r) {
			return false, true
		}
		if t < int64(s) {
			return true, true
		}
	}
	if len(rise) == 0 {
		return false, false
	}
	return false, true
}

func round(v float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(v*p) / p
}
