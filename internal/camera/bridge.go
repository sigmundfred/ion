package camera

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// HubID is the local id of the device that lists the cameras and adds or removes them.
const HubID = "cameras"

// Sink is the part of connector.Node the bridge uses (an interface for tests).
type Sink interface {
	AddDevice(d connector.Device)
	RemoveDevice(local string)
	SetAttrs(local string, set map[string]any)
}

// Options configures a Bridge.
type Options struct {
	BaseURL  string        // how the core reaches this connector's HTTP server, e.g. http://192.168.1.5:8091
	Token    string        // required in the URLs the core uses; random if empty
	Check    time.Duration // how often idle cameras are checked (RTSP DESCRIBE); 0 = default 5 min
	Grace    time.Duration // reading goes on this long after the last viewer leaves; default 10 s
	Discover bool          // look for ONVIF cameras on the LAN
	Cameras  []Camera      // from the command line
	Snap     *Snapshotter
	Logger   *slog.Logger
}

// Bridge exposes each camera as a device and serves its video.
type Bridge struct {
	opt   Options
	sink  Sink
	store *Store
	log   *slog.Logger

	mu      sync.Mutex
	sources map[string]*Source
	found   []Found
	last    map[string]map[string]any
}

// NewBridge returns a bridge publishing to sink; cameras added from Ion are kept in store.
func NewBridge(sink Sink, store *Store, opt Options) *Bridge {
	if opt.Check <= 0 {
		opt.Check = 5 * time.Minute
	}
	if opt.Grace <= 0 {
		opt.Grace = 10 * time.Second
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if opt.Snap == nil {
		opt.Snap = &Snapshotter{}
	}
	if opt.Token == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		opt.Token = hex.EncodeToString(b)
	}
	for _, c := range opt.Cameras {
		_ = store.Put(c)
	}
	return &Bridge{opt: opt, sink: sink, store: store, log: opt.Logger,
		sources: map[string]*Source{}, last: map[string]map[string]any{}}
}

// Run publishes the devices and checks the cameras until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	b.sink.AddDevice(connector.Device{Local: HubID, Name: "Caméras", Vendor: "Ion", Model: "cameras", Caps: HubCaps()})
	for _, c := range b.store.All() {
		b.publish(c)
	}
	b.publishHub()
	if b.opt.Discover {
		go b.discover(ctx)
	}
	t := time.NewTicker(b.opt.Check)
	defer t.Stop()
	b.checkAll(ctx)
	for {
		select {
		case <-ctx.Done():
			b.mu.Lock()
			for _, s := range b.sources {
				s.Close()
			}
			b.mu.Unlock()
			return
		case <-t.C:
			b.checkAll(ctx)
		}
	}
}

// checkAll asks every idle camera for its description, to keep "online" true to life.
func (b *Bridge) checkAll(ctx context.Context) {
	for _, c := range b.store.All() {
		src := b.source(c)
		if src.Status().Streaming {
			connector.MarkSeen(b.sink, c.ID) // frames are flowing
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		st, err := Probe(pctx, c.RTSPURL())
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			b.log.Warn("camera unreachable", "camera", c.ID, "url", Redacted(c.URL), "err", err)
		} else {
			connector.MarkSeen(b.sink, c.ID)
		}
		set := map[string]any{"camera.online": st.Online}
		if st.Codec != "" {
			set["camera.codec"], set["camera.width"], set["camera.height"] = st.Codec, int64(st.Width), int64(st.Height)
		}
		b.setAttrs(c.ID, set)
	}
}

func (b *Bridge) discover(ctx context.Context) {
	for ctx.Err() == nil {
		found, err := Discover(ctx, 3*time.Second)
		if err != nil {
			b.log.Debug("onvif discovery", "err", err)
		}
		b.mu.Lock()
		b.found = found
		b.mu.Unlock()
		b.publishHub()
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Minute):
		}
	}
}

// source returns the stream reader of a camera, created on first use.
func (b *Bridge) source(c Camera) *Source {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.sources[c.ID]; s != nil {
		return s
	}
	id := c.ID
	s := NewSource(c.RTSPURL(), b.opt.Grace, b.log.With("camera", id), func(st Status) {
		set := map[string]any{"camera.online": st.Online, "camera.streaming": st.Streaming, "camera.viewers": int64(st.Viewers)}
		if st.Codec != "" {
			set["camera.codec"], set["camera.width"], set["camera.height"] = st.Codec, int64(st.Width), int64(st.Height)
		}
		b.setAttrs(id, set)
	})
	b.sources[c.ID] = s
	return s
}

// setAttrs publishes only what changed.
func (b *Bridge) setAttrs(local string, set map[string]any) {
	b.mu.Lock()
	last := b.last[local]
	if last == nil {
		last = map[string]any{}
		b.last[local] = last
	}
	diff := map[string]any{}
	for k, v := range set {
		if old, ok := last[k]; !ok || old != v {
			diff[k] = v
			last[k] = v
		}
	}
	b.mu.Unlock()
	if len(diff) > 0 {
		b.sink.SetAttrs(local, diff)
	}
}

// Endpoint is the URL the core uses for a camera (it adds /live.mp4 or /snapshot.jpg).
func (b *Bridge) Endpoint(id string) string {
	return strings.TrimRight(b.opt.BaseURL, "/") + "/cam/" + url.PathEscape(id) + "?k=" + b.opt.Token
}

func (b *Bridge) publish(c Camera) {
	b.sink.AddDevice(connector.Device{Local: c.ID, Name: c.Name, Vendor: c.Vendor, Model: c.Model, MAC: c.MAC,
		Caps: map[string]protocol.CapDecl{"camera": {}}})
	b.mu.Lock()
	delete(b.last, c.ID)
	b.mu.Unlock()
	b.setAttrs(c.ID, map[string]any{
		"camera.endpoint": b.Endpoint(c.ID), "camera.snapshot": b.opt.Snap.CanSnapshot(c),
		"camera.online": false, "camera.streaming": false, "camera.viewers": int64(0),
	})
}

func (b *Bridge) publishHub() {
	cams := b.store.All()
	names := make([]string, 0, len(cams))
	for _, c := range cams {
		names = append(names, c.Name)
	}
	b.mu.Lock()
	var found []string
	for _, f := range b.found {
		known := slices.ContainsFunc(cams, func(c Camera) bool { return c.Host() == f.Host })
		if known {
			continue
		}
		label := f.Host
		if f.Name != "" || f.Hardware != "" {
			label += " (" + strings.TrimSpace(f.Name+" "+f.Hardware) + ")"
		}
		found = append(found, label)
	}
	b.mu.Unlock()
	b.setAttrs(HubID, map[string]any{
		"x-camera.cameras.count": int64(len(cams)),
		"x-camera.cameras.list":  strings.Join(names, "\n"),
		"x-camera.cameras.found": strings.Join(found, "\n"),
	})
}

// Action runs a command from Ion.
func (b *Bridge) Action(ctx context.Context, local, cmd string, args map[string]any) error {
	if local != HubID {
		return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
	}
	str := func(k string) string { s, _ := args[k].(string); return strings.TrimSpace(s) }
	switch cmd {
	case "x-camera.cameras.add":
		c, err := b.Add(ctx, str("name"), str("url"), str("user"), str("password"))
		if err != nil {
			return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: err.Error()}
		}
		b.log.Info("camera added", "camera", c.ID, "url", Redacted(c.URL))
		return nil
	case "x-camera.cameras.remove":
		id := Slug(str("name"))
		if c, ok := b.store.Get(id); ok && c.Fixed {
			return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: "camera given on the command line (-cameras)"}
		}
		if !b.Forget(id) {
			return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: "unknown camera " + str("name")}
		}
		b.sink.RemoveDevice(id)
		return nil
	case "x-camera.cameras.discover":
		found, err := Discover(ctx, 3*time.Second)
		if err != nil {
			return err
		}
		b.mu.Lock()
		b.found = found
		b.mu.Unlock()
		b.publishHub()
		return nil
	}
	return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
}

// Add adds a camera given by its RTSP URL, or by its ONVIF address (an IP,
// host:port or http URL), and publishes it.
func (b *Bridge) Add(ctx context.Context, name, where, user, pass string) (Camera, error) {
	if name == "" || where == "" {
		return Camera{}, errors.New("name and url are required")
	}
	var c Camera
	if strings.HasPrefix(where, "rtsp://") || strings.HasPrefix(where, "rtsps://") {
		var err error
		if c, err = FromURL(name, where); err != nil {
			return c, err
		}
		if user != "" {
			c.User, c.Password = user, pass
		}
	} else {
		o := &ONVIF{XAddr: DeviceURL(where), User: user, Pass: pass}
		rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		info, err := o.Resolve(rctx)
		cancel()
		if err != nil {
			return c, fmt.Errorf("%s: %w", o.XAddr, err)
		}
		if c, err = FromURL(name, info.Stream); err != nil {
			return c, err
		}
		if c.User == "" {
			c.User, c.Password = user, pass
		}
		c.ONVIF, c.Snapshot, c.Vendor, c.Model, c.MAC = o.XAddr, info.Snapshot, info.Vendor, info.Model, info.MAC
	}
	if old, ok := b.store.Get(c.ID); ok && old.Fixed {
		return c, errors.New("a camera of the command line has this name")
	}
	b.Forget(c.ID) // replaced: its reader uses the old URL
	if err := b.store.Put(c); err != nil {
		return c, err
	}
	b.publish(c)
	b.publishHub()
	go func() {
		pctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		st, err := Probe(pctx, c.RTSPURL())
		set := map[string]any{"camera.online": err == nil}
		if st.Codec != "" {
			set["camera.codec"], set["camera.width"], set["camera.height"] = st.Codec, int64(st.Width), int64(st.Height)
		}
		b.setAttrs(c.ID, set)
	}()
	return c, nil
}

// Forget drops a camera (removed from Ion, or replaced). It reports whether it was known.
func (b *Bridge) Forget(id string) bool {
	b.mu.Lock()
	if s := b.sources[id]; s != nil {
		s.Close()
		delete(b.sources, id)
	}
	delete(b.last, id)
	b.mu.Unlock()
	b.opt.Snap.Forget(id)
	ok, err := b.store.Delete(id)
	if err != nil {
		b.log.Error("camera store", "err", err)
	}
	if ok {
		b.publishHub()
	}
	return ok
}

// Handler serves /cam/{id}/live.mp4 and /cam/{id}/snapshot.jpg, for the core.
func (b *Bridge) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /cam/{id}/live.mp4", b.live)
	m.HandleFunc("GET /cam/{id}/snapshot.jpg", b.snapshot)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("k")), []byte(b.opt.Token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		m.ServeHTTP(w, r)
	})
}

func (b *Bridge) camera(w http.ResponseWriter, r *http.Request) (Camera, bool) {
	c, ok := b.store.Get(r.PathValue("id"))
	if !ok {
		http.Error(w, "unknown camera", http.StatusNotFound)
	}
	return c, ok
}

func (b *Bridge) snapshot(w http.ResponseWriter, r *http.Request) {
	c, ok := b.camera(w, r)
	if !ok {
		return
	}
	img, err := b.opt.Snap.Get(r.Context(), c)
	if err != nil {
		b.log.Debug("snapshot", "camera", c.ID, "err", err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	connector.MarkSeen(b.sink, c.ID)
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(img)))
	_, _ = w.Write(img)
}

// live streams fragmented MP4 until the client leaves or the stream ends.
func (b *Bridge) live(w http.ResponseWriter, r *http.Request) {
	c, ok := b.camera(w, r)
	if !ok {
		return
	}
	wctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	v, leave, err := b.source(c).Watch(wctx)
	cancel()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer leave()
	h := w.Header()
	h.Set("Content-Type", "video/mp4")
	h.Set("X-Codec", v.Codec)
	h.Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	w.WriteHeader(http.StatusOK)
	for {
		select {
		case <-r.Context().Done():
			return
		case frag, ok := <-v.C:
			if !ok {
				return
			}
			_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := w.Write(frag); err != nil {
				return
			}
			if len(v.C) == 0 {
				_ = rc.Flush()
			}
		}
	}
}
