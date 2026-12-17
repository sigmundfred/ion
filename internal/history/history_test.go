package history

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/registry"
)

func TestLine(t *testing.T) {
	cases := []struct {
		v    any
		want string
	}{
		{21.5, `temperature.value,dev=n.t,name=Salon\ T,room=Salon value=21.5 1000`},
		{int64(30), `temperature.value,dev=n.t,name=Salon\ T,room=Salon value=30.0 1000`},
		{true, `temperature.value,dev=n.t,name=Salon\ T,room=Salon value=true 1000`},
		{`a"b`, `temperature.value,dev=n.t,name=Salon\ T,room=Salon value="a\"b" 1000`},
	}
	for _, c := range cases {
		got, ok := Line("temperature.value", map[string]string{"dev": "n.t", "name": "Salon T", "room": "Salon"}, c.v, 1000)
		if !ok || got != c.want {
			t.Errorf("%v: got %q", c.v, got)
		}
	}
	if _, ok := Line("x", nil, []any{1}, 0); ok {
		t.Error("list accepted")
	}
}

type fakeInflux struct {
	mu    sync.Mutex
	lines []string
	auth  string
	query string
	fail  bool
}

func (f *fakeInflux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = r.Header.Get("Authorization")
	b, _ := io.ReadAll(r.Body)
	switch r.URL.Path {
	case "/api/v2/orgs":
		io.WriteString(w, `{"orgs":[{"id":"1","name":"maison"}]}`)
	case "/api/v2/write":
		if f.fail {
			w.WriteHeader(503)
			return
		}
		if r.URL.Query().Get("bucket") != "home" || r.URL.Query().Get("precision") != "ms" {
			w.WriteHeader(400)
			return
		}
		f.lines = append(f.lines, strings.Split(string(b), "\n")...)
		w.WriteHeader(204)
	case "/api/v2/query":
		var q struct{ Query string }
		_ = json.Unmarshal(b, &q)
		f.query = q.Query
		io.WriteString(w, ",result,table,_time,_value\r\n,_result,0,2026-12-14T10:00:00Z,20.5\r\n,_result,0,2026-12-14T10:05:00Z,21\r\n\r\n")
	case "/api/v3/query_sql":
		var q struct{ Q string }
		_ = json.Unmarshal(b, &q)
		f.query = q.Q
		io.WriteString(w, `[{"time":"2026-12-14T10:05:00","value":true},{"time":"2026-12-14T10:00:00","value":false}]`)
	default:
		w.WriteHeader(404)
	}
}

func TestWriterFlushAndRetry(t *testing.T) {
	f := &fakeInflux{fail: true}
	srv := httptest.NewServer(f)
	defer srv.Close()
	reg := registry.New()
	w := New(Config{URL: srv.URL, Token: "tok", Bucket: "home", FlushEvery: 20 * time.Millisecond}, reg,
		func(dev, attr string) bool { return attr == "temperature.value" }, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ev := make(chan registry.Event, 4)
	go w.Run(ctx, ev)
	ev <- registry.Event{Type: registry.EvAttrChanged, Dev: "n.t", Attr: "temperature.value", Value: 19.0, TS: 5}
	ev <- registry.Event{Type: registry.EvAttrChanged, Dev: "n.t", Attr: "humidity.value", Value: 50.0, TS: 5}
	time.Sleep(100 * time.Millisecond)
	if st := w.Status(); st.Buffered != 1 || st.LastError == "" {
		t.Fatalf("expected 1 buffered point and an error, got %+v", st)
	}
	// The server comes back: the buffer is written after the backoff. Force it.
	f.mu.Lock()
	f.fail = false
	f.mu.Unlock()
	if err := w.flush(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.lines) != 1 || !strings.HasPrefix(f.lines[0], "temperature.value,dev=n.t value=19.0 5") || f.auth != "Token tok" {
		t.Fatalf("lines %q auth %q", f.lines, f.auth)
	}
	if st := w.Status(); st.Written != 1 || st.Buffered != 0 || st.LastError != "" {
		t.Fatalf("status %+v", st)
	}
}

func TestQueryFluxAndSQL(t *testing.T) {
	f := &fakeInflux{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	from, to := time.Unix(0, 0), time.Unix(3600, 0)

	w := New(Config{URL: srv.URL, Bucket: "home", Org: "o"}, registry.New(), nil, nil)
	pts, err := w.Query(context.Background(), "n.t", "temperature.value", from, to, true, 60)
	if err != nil || len(pts) != 2 || pts[1].V != 21.0 {
		t.Fatalf("flux: %v %+v", err, pts)
	}
	if !strings.Contains(f.query, `aggregateWindow(every: 60s`) || !strings.Contains(f.query, `r.dev == "n.t"`) {
		t.Fatalf("flux query %s", f.query)
	}

	w3 := New(Config{URL: srv.URL, Bucket: "home", Version: 3, Token: "t3"}, registry.New(), nil, nil)
	pts, err = w3.Query(context.Background(), "n.m", "motion.detected", from, to, false, 60)
	if err != nil || len(pts) != 2 || pts[0].V != false || pts[0].T > pts[1].T {
		t.Fatalf("sql: %v %+v", err, pts)
	}
	if !strings.Contains(f.query, `FROM "motion.detected" WHERE dev = 'n.m'`) || f.auth != "Bearer t3" {
		t.Fatalf("sql query %s auth %s", f.query, f.auth)
	}
}

func TestPrepareFindsOrg(t *testing.T) {
	srv := httptest.NewServer(&fakeInflux{})
	defer srv.Close()
	w := New(Config{URL: srv.URL, Bucket: "home"}, registry.New(), nil, nil)
	if err := w.Prepare(context.Background()); err != nil || w.cfg.Org != "maison" {
		t.Fatalf("org %q err %v", w.cfg.Org, err)
	}
}
