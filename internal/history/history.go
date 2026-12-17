// Package history writes the attributes chosen by the user to InfluxDB and
// reads them back for charts.
//
// Writes use the /api/v2/write endpoint, served by InfluxDB 2.x and 3.x.
// Reads use Flux on 2.x and SQL (/api/v3/query_sql) on 3.x.
//
// One point per change: measurement = attribute path ("temperature.value"),
// tags dev, node, name, room; field "value" (float, bool or string; integers
// are written as floats so that a series never changes type).
package history

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sigmundfred/ion/internal/registry"
)

// Config locates the InfluxDB server.
type Config struct {
	URL     string // e.g. http://localhost:8086 ; empty disables the history
	Token   string
	Org     string // InfluxDB 2.x only
	Bucket  string // bucket (2.x) or database (3.x)
	Version int    // 2 or 3

	FlushEvery time.Duration // default 10s
	MaxBuffer  int           // points kept while the server is unreachable, default 20000
}

// Enabled reports whether a server is configured.
func (c Config) Enabled() bool { return c.URL != "" && c.Bucket != "" }

// Filter tells whether an attribute is historised.
type Filter func(dev, attr string) bool

// Status describes the writer, for the API.
type Status struct {
	Enabled   bool      `json:"enabled"`
	URL       string    `json:"url,omitempty"`
	Bucket    string    `json:"bucket,omitempty"`
	Version   int       `json:"version,omitempty"`
	Buffered  int       `json:"buffered"`
	Written   int64     `json:"written"`
	Dropped   int64     `json:"dropped"`
	LastError string    `json:"last_error,omitempty"`
	LastWrite time.Time `json:"last_write,omitzero"`
}

// Sample is one historical value. T is in Unix milliseconds.
type Sample struct {
	T int64 `json:"t"`
	V any   `json:"v"`
}

// Writer buffers points and flushes them in batches.
type Writer struct {
	cfg    Config
	reg    *registry.Registry
	filter Filter
	log    *slog.Logger
	http   *http.Client

	mu   sync.Mutex
	buf  []string
	st   Status
	kick chan struct{}
}

// New creates a writer. It does nothing until Run is called, and nothing at
// all when cfg is not Enabled.
func New(cfg Config, reg *registry.Registry, filter Filter, log *slog.Logger) *Writer {
	if cfg.FlushEvery <= 0 {
		cfg.FlushEvery = 10 * time.Second
	}
	if cfg.MaxBuffer <= 0 {
		cfg.MaxBuffer = 20000
	}
	if cfg.Version != 3 {
		cfg.Version = 2
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	if log == nil {
		log = slog.Default()
	}
	w := &Writer{cfg: cfg, reg: reg, filter: filter, log: log.With("component", "history"),
		http: &http.Client{Timeout: 15 * time.Second}, kick: make(chan struct{}, 1)}
	w.st = Status{Enabled: cfg.Enabled(), URL: cfg.URL, Bucket: cfg.Bucket, Version: cfg.Version}
	return w
}

// Prepare checks the configuration before Run. With InfluxDB 2.x the
// organisation is mandatory: when it is not given, it is looked up with the
// token, which works when the token sees exactly one organisation.
func (w *Writer) Prepare(ctx context.Context) error {
	if !w.Enabled() || w.cfg.Version != 2 || w.cfg.Org != "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.cfg.URL+"/api/v2/orgs", nil)
	if err != nil {
		return err
	}
	w.auth(req)
	res, err := w.http.Do(req)
	if err != nil {
		return fmt.Errorf("influxdb: cannot find the organisation (%w); give it with -influx-org", err)
	}
	defer res.Body.Close()
	var body struct {
		Orgs []struct{ Name string } `json:"orgs"`
	}
	if res.StatusCode/100 != 2 || json.NewDecoder(res.Body).Decode(&body) != nil {
		return fmt.Errorf("influxdb: cannot list organisations (%s); give it with -influx-org", res.Status)
	}
	switch len(body.Orgs) {
	case 1:
		w.cfg.Org = body.Orgs[0].Name
		w.log.Info("influxdb organisation found", "org", w.cfg.Org)
		return nil
	case 0:
		return errors.New("influxdb: the token sees no organisation; give it with -influx-org")
	}
	names := make([]string, len(body.Orgs))
	for i, o := range body.Orgs {
		names[i] = o.Name
	}
	return fmt.Errorf("influxdb: several organisations (%s): choose one with -influx-org", strings.Join(names, ", "))
}

// Enabled reports whether a server is configured.
func (w *Writer) Enabled() bool { return w.cfg.Enabled() }

// Status returns a snapshot of the writer state.
func (w *Writer) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.st
	s.Buffered = len(w.buf)
	return s
}

// Run consumes core events until ctx ends or events is closed.
func (w *Writer) Run(ctx context.Context, events <-chan registry.Event) {
	if !w.Enabled() {
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-events:
				if !ok {
					return
				}
			}
		}
	}
	w.log.Info("history enabled", "url", w.cfg.URL, "bucket", w.cfg.Bucket, "influxdb", w.cfg.Version)
	tick := time.NewTicker(w.cfg.FlushEvery)
	defer tick.Stop()
	backoff := time.Time{}
	flush := func() {
		if time.Now().Before(backoff) {
			return
		}
		if err := w.flush(ctx); err != nil {
			backoff = time.Now().Add(30 * time.Second)
		} else {
			backoff = time.Time{}
		}
	}
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = w.flush(fctx)
			cancel()
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			if ev.Type == registry.EvAttrChanged && w.filter(ev.Dev, ev.Attr) {
				w.Record(ev.Dev, ev.Attr, ev.Value, ev.TS)
			}
		case <-tick.C:
			flush()
		case <-w.kick:
			flush()
		}
	}
}

// Record queues one value. ts is in Unix milliseconds (0 = now).
func (w *Writer) Record(dev, attr string, v any, ts int64) {
	if !w.Enabled() {
		return
	}
	d, _ := w.reg.Device(dev)
	line, ok := Line(attr, map[string]string{"dev": dev, "node": d.Node, "name": d.Name, "room": d.Room}, v, ts)
	if !ok {
		return
	}
	w.mu.Lock()
	w.buf = append(w.buf, line)
	if over := len(w.buf) - w.cfg.MaxBuffer; over > 0 {
		w.buf = append(w.buf[:0], w.buf[over:]...)
		w.st.Dropped += int64(over)
	}
	full := len(w.buf) >= 500
	w.mu.Unlock()
	if full {
		select {
		case w.kick <- struct{}{}:
		default:
		}
	}
}

func (w *Writer) flush(ctx context.Context) error {
	w.mu.Lock()
	n := min(len(w.buf), 5000)
	if n == 0 {
		w.mu.Unlock()
		return nil
	}
	body := strings.Join(w.buf[:n], "\n")
	w.mu.Unlock()

	q := url.Values{"bucket": {w.cfg.Bucket}, "precision": {"ms"}}
	if w.cfg.Org != "" {
		q.Set("org", w.cfg.Org)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.URL+"/api/v2/write?"+q.Encode(), strings.NewReader(body))
	if err != nil {
		return w.fail(err)
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	w.auth(req)
	res, err := w.http.Do(req)
	if err != nil {
		return w.fail(err)
	}
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
	res.Body.Close()
	if res.StatusCode/100 != 2 {
		err := fmt.Errorf("influxdb: %s: %s", res.Status, bytes.TrimSpace(msg))
		if res.StatusCode == 400 || res.StatusCode == 422 {
			// Malformed or rejected points will never pass: drop them.
			w.mu.Lock()
			w.buf = w.buf[n:]
			w.st.Dropped += int64(n)
			w.mu.Unlock()
		}
		return w.fail(err)
	}
	w.mu.Lock()
	w.buf = w.buf[n:]
	w.st.Written += int64(n)
	w.st.LastError = ""
	w.st.LastWrite = time.Now()
	w.mu.Unlock()
	return nil
}

func (w *Writer) fail(err error) error {
	w.mu.Lock()
	first := w.st.LastError == ""
	w.st.LastError = err.Error()
	w.mu.Unlock()
	if first {
		w.log.Warn("history write failed, points kept in memory", "err", err)
	}
	return err
}

func (w *Writer) auth(req *http.Request) {
	if w.cfg.Token == "" {
		return
	}
	if w.cfg.Version == 3 {
		req.Header.Set("Authorization", "Bearer "+w.cfg.Token)
	} else {
		req.Header.Set("Authorization", "Token "+w.cfg.Token)
	}
}

// Line formats one point in InfluxDB line protocol. It returns false for
// values that cannot be stored (nil, lists, objects).
func Line(measurement string, tags map[string]string, v any, ts int64) (string, bool) {
	var field string
	switch x := v.(type) {
	case bool:
		field = strconv.FormatBool(x)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", false
		}
		field = formatFloat(x)
	case float32:
		field = formatFloat(float64(x))
	case int64:
		field = formatFloat(float64(x))
	case int:
		field = formatFloat(float64(x))
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return "", false
		}
		field = formatFloat(f)
	case string:
		field = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(x) + `"`
	default:
		return "", false
	}
	var b strings.Builder
	b.WriteString(escape(measurement, ", "))
	for _, k := range []string{"dev", "name", "node", "room"} { // sorted, as InfluxDB prefers
		if t := tags[k]; t != "" {
			b.WriteByte(',')
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(escape(t, ",= "))
		}
	}
	b.WriteString(" value=")
	b.WriteString(field)
	if ts <= 0 {
		ts = time.Now().UnixMilli()
	}
	b.WriteByte(' ')
	b.WriteString(strconv.FormatInt(ts, 10))
	return b.String(), true
}

func formatFloat(f float64) string {
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.ContainsAny(s, ".e") {
		s += ".0" // keep the field a float even for whole numbers
	}
	return s
}

func escape(s, chars string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\\' || strings.ContainsRune(chars, r) {
			b.WriteByte('\\')
		}
		if r == '\n' {
			b.WriteString(" ")
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ErrDisabled is returned by Query when no server is configured.
var ErrDisabled = errors.New("history disabled: start the core with -influx-url and -influx-bucket")

// Query returns the values of one attribute between from and to. When numeric
// is true and the range holds many points, values are averaged per window so
// that about maxPoints come back.
func (w *Writer) Query(ctx context.Context, dev, attr string, from, to time.Time, numeric bool, maxPoints int) ([]Sample, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}
	if maxPoints <= 0 {
		maxPoints = 300
	}
	every := max(to.Sub(from)/time.Duration(maxPoints), time.Second).Truncate(time.Second)
	if w.cfg.Version == 3 {
		return w.querySQL(ctx, dev, attr, from, to, numeric, every, maxPoints)
	}
	return w.queryFlux(ctx, dev, attr, from, to, numeric, every, maxPoints)
}

func fluxString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "${", `\${`).Replace(s) + `"`
}

func (w *Writer) queryFlux(ctx context.Context, dev, attr string, from, to time.Time, numeric bool, every time.Duration, limit int) ([]Sample, error) {
	q := fmt.Sprintf(`from(bucket: %s)
  |> range(start: %s, stop: %s)
  |> filter(fn: (r) => r._measurement == %s and r._field == "value" and r.dev == %s)
  |> keep(columns: ["_time", "_value"])`,
		fluxString(w.cfg.Bucket), from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339), fluxString(attr), fluxString(dev))
	if numeric {
		q += fmt.Sprintf("\n  |> aggregateWindow(every: %ds, fn: mean, createEmpty: false)", int64(every/time.Second))
	} else {
		q += fmt.Sprintf("\n  |> tail(n: %d)", limit*4)
	}
	body, _ := json.Marshal(map[string]any{"query": q, "type": "flux",
		"dialect": map[string]any{"header": true, "annotations": []string{}}})
	u := w.cfg.URL + "/api/v2/query"
	if w.cfg.Org != "" {
		u += "?org=" + url.QueryEscape(w.cfg.Org)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/csv")
	w.auth(req)
	res, err := w.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return nil, fmt.Errorf("influxdb: %s: %s", res.Status, bytes.TrimSpace(msg))
	}
	return parseFluxCSV(res.Body)
}

// parseFluxCSV reads Flux CSV results (several tables, each with its header).
func parseFluxCSV(r io.Reader) ([]Sample, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	ti, vi := -1, -1
	var out []Sample
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(rec) <= 1 {
			ti, vi = -1, -1
			continue
		}
		if ti < 0 || rec[ti] == "_time" {
			for i, c := range rec {
				switch c {
				case "_time":
					ti = i
				case "_value":
					vi = i
				}
			}
			continue
		}
		if vi < 0 || ti >= len(rec) || vi >= len(rec) {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, rec[ti])
		if err != nil {
			continue
		}
		out = append(out, Sample{T: t.UnixMilli(), V: parseValue(rec[vi])})
	}
	sortSamples(out)
	return out, nil
}

func parseValue(s string) any {
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	if b, err := strconv.ParseBool(s); err == nil {
		return b
	}
	return s
}

func sqlString(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
func sqlIdent(s string) string  { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func (w *Writer) querySQL(ctx context.Context, dev, attr string, from, to time.Time, numeric bool, every time.Duration, limit int) ([]Sample, error) {
	where := fmt.Sprintf("dev = %s AND time >= %s AND time < %s", sqlString(dev),
		sqlString(from.UTC().Format(time.RFC3339Nano)), sqlString(to.UTC().Format(time.RFC3339Nano)))
	var q string
	if numeric {
		q = fmt.Sprintf("SELECT date_bin(INTERVAL '%d seconds', time) AS time, avg(value) AS value FROM %s WHERE %s GROUP BY 1 ORDER BY 1",
			int64(every/time.Second), sqlIdent(attr), where)
	} else {
		q = fmt.Sprintf("SELECT time, value FROM %s WHERE %s ORDER BY time DESC LIMIT %d", sqlIdent(attr), where, limit*4)
	}
	body, _ := json.Marshal(map[string]string{"db": w.cfg.Bucket, "q": q, "format": "json"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.URL+"/api/v3/query_sql", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	w.auth(req)
	res, err := w.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		// A table that does not exist yet just means "no data".
		if res.StatusCode == 404 || bytes.Contains(msg, []byte("not found")) {
			return []Sample{}, nil
		}
		return nil, fmt.Errorf("influxdb: %s: %s", res.Status, bytes.TrimSpace(msg))
	}
	var rows []struct {
		Time  string `json:"time"`
		Value any    `json:"value"`
	}
	if err := json.NewDecoder(res.Body).Decode(&rows); err != nil {
		return nil, err
	}
	out := make([]Sample, 0, len(rows))
	for _, r := range rows {
		t, err := parseSQLTime(r.Time)
		if err != nil || r.Value == nil {
			continue
		}
		out = append(out, Sample{T: t.UnixMilli(), V: r.Value})
	}
	sortSamples(out)
	return out, nil
}

func parseSQLTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("bad time %q", s)
}

func sortSamples(s []Sample) {
	slices.SortStableFunc(s, func(a, b Sample) int { return cmp.Compare(a.T, b.T) })
}
