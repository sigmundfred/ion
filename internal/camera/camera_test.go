package camera

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4"
	"github.com/sigmundfred/ion/pkg/connector"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestProbe(t *testing.T) {
	cam := newFakeCamera(t, true)
	st, err := Probe(context.Background(), cam.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Online || st.Width != 160 || st.Height != 120 || !strings.HasPrefix(st.Codec, "avc1.42") {
		t.Fatalf("probe: %+v", st)
	}
	if s, _ := cam.counts(); s != 0 {
		t.Fatalf("probe opened a session")
	}
}

// readStream collects a viewer's bytes for a number of fragments.
func readStream(t *testing.T, v *Viewer, frags int) []byte {
	t.Helper()
	var buf bytes.Buffer
	timeout := time.After(5 * time.Second)
	for i := 0; i <= frags; i++ {
		select {
		case b, ok := <-v.C:
			if !ok {
				t.Fatalf("stream ended after %d fragments", i)
			}
			buf.Write(b)
		case <-timeout:
			t.Fatalf("timeout after %d fragments", i)
		}
	}
	return buf.Bytes()
}

func checkMP4(t *testing.T, b []byte) {
	t.Helper()
	var in fmp4.Init
	if err := in.Unmarshal(bytes.NewReader(b)); err != nil {
		t.Fatalf("init: %v", err)
	}
	if len(in.Tracks) != 1 {
		t.Fatalf("tracks: %d", len(in.Tracks))
	}
	if _, ok := in.Tracks[0].Codec.(*mp4.CodecH264); !ok {
		t.Fatalf("codec %T", in.Tracks[0].Codec)
	}
	var parts fmp4.Parts
	if err := parts.Unmarshal(b); err != nil {
		t.Fatalf("parts: %v", err)
	}
	if len(parts) < 15 {
		t.Fatalf("%d parts", len(parts))
	}
	first := parts[0].Tracks[0].Samples[0]
	if first.IsNonSyncSample {
		t.Fatal("stream does not start with a key frame")
	}
	keys := 0
	for _, p := range parts {
		s := p.Tracks[0].Samples[0]
		if s.Duration != clockRate/10 {
			t.Fatalf("duration %d", s.Duration)
		}
		if !s.IsNonSyncSample {
			keys++
		}
	}
	if keys < 2 {
		t.Fatalf("%d key frames", keys)
	}
	// ffprobe, when installed, must read it as a 160x120 H.264 video.
	if ff, err := exec.LookPath("ffprobe"); err == nil {
		p := filepath.Join(t.TempDir(), "live.mp4")
		_ = os.WriteFile(p, b, 0o644)
		out, err := exec.Command(ff, "-v", "error", "-count_frames", "-show_entries", "stream=codec_name,width,height,nb_read_frames", "-of", "csv=p=0", p).CombinedOutput()
		if err != nil || !strings.HasPrefix(string(out), "h264,160,120,") {
			t.Fatalf("ffprobe: %v %s", err, out)
		}
	}
}

func TestSourceInBandParams(t *testing.T) {
	for _, inSDP := range []bool{true, false} {
		cam := newFakeCamera(t, inSDP)
		var mu sync.Mutex
		var last Status
		src := NewSource(cam.URL, 200*time.Millisecond, quiet(), func(st Status) { mu.Lock(); last = st; mu.Unlock() })
		v, leave, err := src.Watch(context.Background())
		if err != nil {
			t.Fatalf("inSDP=%v: %v", inSDP, err)
		}
		if !strings.HasPrefix(v.Codec, "avc1.42") {
			t.Fatalf("codec %q", v.Codec)
		}
		checkMP4(t, readStream(t, v, 25))

		// a second viewer shares the same RTSP session and starts at a key frame
		v2, leave2, err := src.Watch(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		checkMP4(t, readStream(t, v2, 25))
		if s, p := cam.counts(); s != 1 || p != 1 {
			t.Fatalf("sessions %d plays %d, want 1 and 1", s, p)
		}
		mu.Lock()
		if !last.Streaming || last.Viewers != 2 || last.Width != 160 {
			t.Fatalf("status %+v", last)
		}
		mu.Unlock()
		leave()
		leave2()
		waitFor(t, "camera released", func() bool { s, _ := cam.counts(); return s == 0 })
		waitFor(t, "not streaming", func() bool { return !src.Status().Streaming })
		src.Close()
	}
}

func TestSourceUnreachable(t *testing.T) {
	src := NewSource("rtsp://127.0.0.1:1/none", time.Second, quiet(), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := src.Watch(ctx); err == nil {
		t.Fatal("no error")
	}
	src.Close()
}

type sink struct {
	mu    sync.Mutex
	devs  map[string]connector.Device
	state map[string]map[string]any
}

func newSink() *sink {
	return &sink{devs: map[string]connector.Device{}, state: map[string]map[string]any{}}
}

func (s *sink) AddDevice(d connector.Device) { s.mu.Lock(); s.devs[d.Local] = d; s.mu.Unlock() }
func (s *sink) RemoveDevice(l string) {
	s.mu.Lock()
	delete(s.devs, l)
	delete(s.state, l)
	s.mu.Unlock()
}
func (s *sink) SetAttrs(l string, set map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state[l] == nil {
		s.state[l] = map[string]any{}
	}
	for k, v := range set {
		s.state[l][k] = v
	}
}
func (s *sink) get(l, k string) any { s.mu.Lock(); defer s.mu.Unlock(); return s.state[l][k] }

func TestBridgeHTTP(t *testing.T) {
	cam := newFakeCamera(t, true)
	snapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "admin" || p != "secret" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte{0xff, 0xd8, 0xff, 0xe0, 1, 2, 3})
	}))
	defer snapSrv.Close()

	sk := newSink()
	st, _ := OpenStore(filepath.Join(t.TempDir(), "cams.json"))
	conf, err := ParseCameras("Entrée=" + strings.Replace(cam.URL, "rtsp://", "rtsp://admin:secret@", 1))
	if err != nil {
		t.Fatal(err)
	}
	conf[0].Snapshot = snapSrv.URL + "/snap.jpg"
	srv := httptest.NewUnstartedServer(nil)
	br := NewBridge(sk, st, Options{BaseURL: "http://" + srv.Listener.Addr().String(), Cameras: conf, Grace: 100 * time.Millisecond, Logger: quiet()})
	srv.Config.Handler = br.Handler()
	srv.Start()
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go br.Run(ctx)

	waitFor(t, "online", func() bool { return sk.get("entree", "camera.online") == true })
	if sk.get("entree", "camera.width") != int64(160) || sk.get("entree", "camera.snapshot") != true {
		t.Fatalf("state %v", sk.state["entree"])
	}
	if sk.get(HubID, "x-camera.cameras.list") != "Entrée" {
		t.Fatalf("hub %v", sk.state[HubID])
	}
	ep := sk.get("entree", "camera.endpoint").(string)
	if !strings.Contains(ep, "/cam/entree?k=") {
		t.Fatalf("endpoint %s", ep)
	}
	if r, _ := http.Get(srv.URL + "/cam/entree/snapshot.jpg"); r.StatusCode != 403 {
		t.Fatalf("no token: %d", r.StatusCode)
	}
	base, q, _ := strings.Cut(ep, "?")
	r, err := http.Get(base + "/snapshot.jpg?" + q)
	if err != nil || r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("snapshot: %v %v", err, r)
	}
	r.Body.Close()

	lctx, lcancel := context.WithCancel(ctx)
	req, _ := http.NewRequestWithContext(lctx, "GET", base+"/live.mp4?"+q, nil)
	r, err = http.DefaultClient.Do(req)
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("live: %v %v", err, r)
	}
	if !strings.HasPrefix(r.Header.Get("X-Codec"), "avc1.") {
		t.Fatalf("X-Codec %q", r.Header.Get("X-Codec"))
	}
	waitFor(t, "streaming", func() bool { return sk.get("entree", "camera.streaming") == true })
	buf := make([]byte, 20000)
	n, _ := io.ReadAtLeast(r.Body, buf, 6000)
	lcancel()
	r.Body.Close()
	var in fmp4.Init
	if err := in.Unmarshal(bytes.NewReader(buf[:n])); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "stopped", func() bool { return sk.get("entree", "camera.streaming") == false })

	// a camera given on the command line cannot be removed from Ion
	if err := br.Action(ctx, HubID, "x-camera.cameras.remove", map[string]any{"name": "Entrée"}); err == nil {
		t.Fatal("fixed camera removed")
	}
	if err := br.Action(ctx, HubID, "x-camera.cameras.add", map[string]any{"name": "Garage", "url": cam.URL}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "garage online", func() bool { return sk.get("garage", "camera.online") == true })
	st2, _ := OpenStore(st.path)
	if got := st2.All(); len(got) != 1 || got[0].ID != "garage" {
		t.Fatalf("store keeps %v", got)
	}
	if err := br.Action(ctx, HubID, "x-camera.cameras.remove", map[string]any{"name": "Garage"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := sk.devs["garage"]; ok {
		t.Fatal("garage still there")
	}
}

func TestDigest(t *testing.T) {
	// RFC 2617 example
	got := digestAuth(`Digest realm="testrealm@host.com", qop="auth,auth-int", nonce="dcd98b7102dd2f0e8b11d0f600bfb0c093", opaque="5ccc069c403ebaf9f0171e9517f40e41"`,
		"Mufasa", "Circle Of Life", "GET", "/dir/index.html")
	for _, want := range []string{`username="Mufasa"`, `qop=auth`, `opaque="5ccc069c403ebaf9f0171e9517f40e41"`, `uri="/dir/index.html"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("%s lacks %s", got, want)
		}
	}
	noQop := digestAuth(`Digest realm="testrealm@host.com", nonce="dcd98b7102dd2f0e8b11d0f600bfb0c093"`, "Mufasa", "Circle Of Life", "GET", "/dir/index.html")
	if !strings.Contains(noQop, `response="670fd8c2df070c60b045671b8b24ff02"`) {
		t.Fatalf("no qop: %s", noQop)
	}
}

func TestHEVCCodec(t *testing.T) {
	var p h265.SPS_ProfileTierLevel
	p.GeneralProfileIdc = 1
	p.GeneralProfileCompatibilityFlag[1] = true
	p.GeneralProfileCompatibilityFlag[2] = true
	p.GeneralLevelIdc = 93
	p.GeneralProgressiveSourceFlag = true
	p.GeneralFrameOnlyConstraintFlag = true
	if got := hevcCodec(p); got != "hvc1.1.6.L93.90" {
		t.Fatal(got)
	}
}

func TestParseCameras(t *testing.T) {
	cs, err := ParseCameras("Salon=rtsp://u:p%40ss@10.0.0.2:554/s1; Jardin = rtsp://10.0.0.3/live")
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].ID != "salon" || cs[0].User != "u" || cs[0].Password != "p@ss" || cs[0].URL != "rtsp://10.0.0.2:554/s1" {
		t.Fatalf("%+v", cs)
	}
	if cs[0].RTSPURL() != "rtsp://u:p%40ss@10.0.0.2:554/s1" || cs[0].Host() != "10.0.0.2" {
		t.Fatal(cs[0].RTSPURL())
	}
	if _, err := ParseCameras("X=http://a"); err == nil {
		t.Fatal("http accepted")
	}
}

func TestSnapshotFFmpeg(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	cam := newFakeCamera(t, true)
	c, _ := FromURL("Cour", cam.URL)
	s := &Snapshotter{FFmpeg: ff}
	img, err := s.Get(context.Background(), c)
	if err != nil || !isJPEG(img) {
		t.Fatalf("%v %d bytes", err, len(img))
	}
	again, _ := s.Get(context.Background(), c)
	if &again[0] != &img[0] {
		t.Fatal("not cached")
	}
}
