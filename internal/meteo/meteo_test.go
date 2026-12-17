package meteo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// now is 2026-12-16 10:00 in Paris (UTC+1).
var now = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

type fakeAPI struct {
	mu       sync.Mutex
	requests int
	down     bool
}

func newFakeAPI(t *testing.T) (*fakeAPI, *httptest.Server) {
	f := &fakeAPI{}
	t0 := now.Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests++
		down := f.down
		f.mu.Unlock()
		if down {
			w.WriteHeader(http.StatusTooManyRequests)
			w.Write([]byte(`{"error":true,"reason":"Daily API request limit exceeded"}`))
			return
		}
		switch r.URL.Path {
		case "/v1/search":
			name := r.URL.Query().Get("name")
			if name == "Nulle-Part" {
				w.Write([]byte(`{"generationtime_ms":0.1}`))
				return
			}
			w.Write([]byte(`{"results":[{"name":"Lyon","latitude":45.7485,"longitude":4.8467,"country":"France","admin1":"Auvergne-Rhône-Alpes"}]}`))
		case "/v1/forecast":
			q := r.URL.Query()
			if q.Get("timeformat") != "unixtime" || !strings.Contains(q.Get("current"), "weather_code") || q.Get("timezone") != "auto" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			midnight := t0 - 10*3600
			body := map[string]any{
				"latitude": 48.86, "longitude": 2.34, "utc_offset_seconds": 3600, "timezone": "Europe/Paris",
				"current": map[string]any{"time": t0, "interval": 900, "temperature_2m": 6.43, "relative_humidity_2m": 87,
					"apparent_temperature": 3.1, "is_day": 1, "precipitation": 0.0, "weather_code": 3, "cloud_cover": 100,
					"pressure_msl": 1021.4, "wind_speed_10m": 12.2, "wind_direction_10m": 225, "wind_gusts_10m": 28.8, "uv_index": 0.4},
				"hourly": map[string]any{"time": []int64{t0, t0 + 3600, t0 + 7200}, "precipitation_probability": []any{20, 65, 80}},
				"minutely_15": map[string]any{
					"time":          []int64{t0, t0 + 900, t0 + 1800, t0 + 2700, t0 + 3600, t0 + 4500},
					"precipitation": []any{0.0, 0.0, 0.3, 0.8, 1.1, 2.0},
				},
				"daily": map[string]any{
					"time": []int64{midnight, midnight + 86400}, "weather_code": []any{61, 0},
					"temperature_2m_max": []any{8.1, 4.2}, "temperature_2m_min": []any{2.3, -1.5},
					"precipitation_sum": []any{3.4, 0}, "precipitation_probability_max": []any{85, 5},
					"wind_speed_10m_max": []any{22.0, 10.1}, "wind_gusts_10m_max": []any{45.0, 20.2}, "uv_index_max": []any{0.9, 1.2},
					"sunrise": []int64{midnight + 8*3600 + 40*60, midnight + 86400 + 8*3600 + 41*60},
					"sunset":  []int64{midnight + 16*3600 + 55*60, midnight + 86400 + 16*3600 + 55*60},
				},
			}
			json.NewEncoder(w).Encode(body)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func testClient(srv *httptest.Server) *Client {
	return NewClient(srv.URL+"/v1/forecast", srv.URL+"/v1/search")
}

type fakeSink struct {
	mu      sync.Mutex
	devices map[string]connector.Device
	state   map[string]map[string]any
	signals []string
}

func newSink() *fakeSink {
	return &fakeSink{devices: map[string]connector.Device{}, state: map[string]map[string]any{}}
}
func (s *fakeSink) AddDevice(d connector.Device) { s.mu.Lock(); s.devices[d.Local] = d; s.mu.Unlock() }
func (s *fakeSink) RemoveDevice(l string) {
	s.mu.Lock()
	delete(s.devices, l)
	delete(s.state, l)
	s.mu.Unlock()
}
func (s *fakeSink) SetAttrs(l string, set map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state[l] == nil {
		s.state[l] = map[string]any{}
	}
	for k, v := range set {
		s.state[l][k] = v
	}
}
func (s *fakeSink) Signal(l, sig string, _ map[string]any) {
	s.mu.Lock()
	s.signals = append(s.signals, l+" "+sig)
	s.mu.Unlock()
}
func (s *fakeSink) get(l, k string) any { s.mu.Lock(); defer s.mu.Unlock(); return s.state[l][k] }

func TestAttrs(t *testing.T) {
	_, srv := newFakeAPI(t)
	f, err := testClient(srv).Forecast(context.Background(), 48.86, 2.34)
	if err != nil {
		t.Fatal(err)
	}
	a := Attrs(f, now)
	want := map[string]any{
		"temperature.value": 6.4, "humidity.value": 87.0, "x-meteo.now.feels_like": 3.1,
		"x-meteo.now.condition": "cloudy", "x-meteo.now.label": "Couvert", "x-meteo.now.code": int64(3),
		"x-meteo.now.raining": false, "x-meteo.now.day": true, "x-meteo.now.clouds": int64(100),
		"x-meteo.now.wind": 12.2, "x-meteo.now.gusts": 28.8, "x-meteo.now.wind_dir": int64(225), "x-meteo.now.pressure": 1021.4,
		"x-meteo.rain.next_hour": true, "x-meteo.rain.next_hour_mm": 2.2, "x-meteo.rain.starts_in": int64(15),
		"x-meteo.rain.probability": int64(65),
		"x-meteo.today.condition":  "rain", "x-meteo.today.label": "Pluie faible", "x-meteo.today.min": 2.3, "x-meteo.today.max": 8.1,
		"x-meteo.today.probability": int64(85), "x-meteo.tomorrow.condition": "clear", "x-meteo.tomorrow.min": -1.5,
		"x-meteo.sun.sunrise": "08:40", "x-meteo.sun.sunset": "16:55", "x-meteo.sun.up": true,
	}
	for k, v := range want {
		if a[k] != v {
			t.Errorf("%s = %#v, want %#v", k, a[k], v)
		}
	}
	// Every value must match the declared capabilities.
	caps := PlaceCaps()
	for k, v := range a {
		c, n, _ := protocol.SplitPath(k)
		decl, ok := protocol.ResolveCap(c, caps[c]).Attrs[n]
		if !ok {
			t.Errorf("%s not declared", k)
			continue
		}
		if err := protocol.CheckValue(decl, v); err != nil {
			t.Errorf("%s: %v", k, err)
		}
	}
	// Before sunrise and after sunset.
	if up, _ := sunUp(f, now.Add(-3*time.Hour)); up {
		t.Error("sun up at 07:00")
	}
	if up, _ := sunUp(f, now.Add(8*time.Hour)); up {
		t.Error("sun up at 18:00")
	}
}

func TestSlugAndParse(t *testing.T) {
	for in, want := range map[string]string{"Maison": "maison", "Résidence d'été": "residence-d-ete", "  Saint-Étienne 42 ": "saint-etienne-42", "東京": ""} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
	ps, err := ParsePlaces("Maison=48.85,2.35; Lyon ;Chalet=Chamonix")
	if err != nil || len(ps) != 3 {
		t.Fatal(ps, err)
	}
	if ps[0].Lat != 48.85 || ps[0].Lon != 2.35 || ps[0].Label != "" {
		t.Errorf("%+v", ps[0])
	}
	if ps[1].Name != "Lyon" || ps[1].Label != "Lyon" || ps[2].Label != "Chamonix" {
		t.Errorf("%+v %+v", ps[1], ps[2])
	}
}

func TestAddRemoveAndStore(t *testing.T) {
	api, srv := newFakeAPI(t)
	path := filepath.Join(t.TempDir(), "places.json")
	st, _ := OpenStore(path)
	sink := newSink()
	conf, _ := ParsePlaces("Maison=48.85,2.35;Bureau=Lyon")
	b := NewBridge(testClient(srv), sink, st, Options{Places: conf, Now: func() time.Time { return now }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(3 * time.Second)
	for sink.get("bureau", "temperature.value") == nil {
		if time.Now().After(deadline) {
			t.Fatal("places not polled")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := sink.get(HubID, "x-meteo.places.list"); got != "Bureau, Maison" {
		t.Fatalf("list = %v", got)
	}
	if got := sink.get("bureau", "x-meteo.place.label"); got != "Lyon (Auvergne-Rhône-Alpes, France)" {
		t.Fatalf("label = %v", got)
	}

	// Add from Ion: by town, by coordinates, errors.
	if err := b.Action(ctx, HubID, "x-meteo.places.add", map[string]any{"name": "Chez Mamie", "where": "Lyon"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Action(ctx, HubID, "x-meteo.places.add", map[string]any{"name": "Bateau", "lat": 43.3, "lon": 5.4}); err != nil {
		t.Fatal(err)
	}
	var ae *connector.ActionError
	if err := b.Action(ctx, HubID, "x-meteo.places.add", map[string]any{"name": "Nulle-Part"}); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("unknown town: %v", err)
	}
	if err := b.Action(ctx, HubID, "x-meteo.places.add", map[string]any{"name": "Maison", "where": "Lyon"}); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("config place overwritten: %v", err)
	}
	if _, ok := sink.devices["chez-mamie"]; !ok || sink.get("chez-mamie", "x-meteo.now.condition") != "cloudy" {
		t.Fatal("added place not published")
	}
	if got := sink.get(HubID, "x-meteo.places.count"); got != int64(4) {
		t.Fatalf("count = %v", got)
	}

	// Only places added from Ion are saved; they come back after a restart.
	st2, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if l := st2.All(); len(l) != 2 || l[0].ID != "bateau" || l[1].ID != "chez-mamie" {
		t.Fatalf("saved %+v", l)
	}

	if err := b.Action(ctx, HubID, "x-meteo.places.remove", map[string]any{"name": "Maison"}); !errors.As(err, &ae) {
		t.Fatal("config place removed")
	}
	if err := b.Action(ctx, HubID, "x-meteo.places.remove", map[string]any{"name": "Chez Mamie"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := sink.devices["chez-mamie"]; ok {
		t.Fatal("device still there")
	}
	b.Forget("bateau") // object deleted in Ion
	if st3, _ := OpenStore(path); len(st3.All()) != 0 {
		t.Fatalf("still saved: %+v", st3.All())
	}

	// Open-Meteo down: the place reports it, refresh fails as unreachable.
	api.mu.Lock()
	api.down = true
	api.mu.Unlock()
	if err := b.Action(ctx, "maison", "x-meteo.place.refresh", nil); !errors.As(err, &ae) || ae.Code != protocol.CodeUnreachable || !strings.Contains(ae.Msg, "limit") {
		t.Fatalf("refresh while down: %v", err)
	}
	if sink.get("maison", "x-meteo.place.ok") != false {
		t.Fatal("ok not false")
	}
}

func TestSunSignals(t *testing.T) {
	_, srv := newFakeAPI(t)
	clock := now.Add(-2 * time.Hour) // 08:00, night
	sink := newSink()
	st, _ := OpenStore("")
	b := NewBridge(testClient(srv), sink, st, Options{Now: func() time.Time { return clock }})
	p := Place{ID: "maison", Name: "Maison", Lat: 48.85, Lon: 2.35}
	st.Put(p)
	if err := b.Poll(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if sink.get("maison", "x-meteo.sun.up") != false {
		t.Fatal("sun up at 08:00")
	}
	b.Tick()
	clock = now // 10:00
	b.Tick()
	clock = now.Add(7 * time.Hour) // 17:00
	b.Tick()
	b.Tick()
	if got := strings.Join(sink.signals, ","); got != "maison x-meteo.sun.rise,maison x-meteo.sun.set" {
		t.Fatalf("signals %q", got)
	}
	if sink.get("maison", "x-meteo.sun.up") != false {
		t.Fatal("sun up after sunset")
	}
}
