package camera

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/sigmundfred/ion/internal/api"
	"github.com/sigmundfred/ion/internal/broker"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// TestThroughCore runs the connector against a real core and reads the video
// the way the UI does: through the core's API relay.
func TestThroughCore(t *testing.T) {
	cam := newFakeCamera(t, false)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	topics := protocol.NewTopics("ion")
	bs, err := broker.Start(broker.Config{TCPAddr: addr, Root: topics.Root})
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(bs, topics, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); bs.Close() })
	go c.Run(ctx)

	var br *Bridge
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "camera", Kind: "camera", Version: "test",
		OnAction: func(ctx context.Context, local, cmd string, args map[string]any) error {
			return br.Action(ctx, local, cmd, args)
		},
		OnRemove: func(local string) { br.Forget(local) }})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := OpenStore("")
	video := httptest.NewUnstartedServer(nil)
	br = NewBridge(n, st, Options{BaseURL: "http://" + video.Listener.Addr().String(), Grace: 100 * time.Millisecond, Logger: quiet()})
	video.Config.Handler = br.Handler()
	video.Start()
	defer video.Close()
	if err := n.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	go br.Run(ctx)

	apiSrv := httptest.NewServer((&api.Server{Core: c, Token: "tok"}).Handler())
	defer apiSrv.Close()

	reg := c.Registry
	waitFor(t, "hub", func() bool { _, ok := reg.Device("camera.cameras"); return ok })
	if err := c.Send(ctx, "camera.cameras", "x-camera.cameras.add", map[string]any{"name": "Portail", "url": cam.URL}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "online", func() bool { v, _ := reg.Attr("camera.portail", "camera.online"); return v == true })

	get := func(path string) *http.Response {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", apiSrv.URL+path, nil)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := get("/api/devices/camera.portail/camera/live.mp4"); r.StatusCode != 401 {
		t.Fatalf("no token: %d", r.StatusCode)
	}
	if r := get("/api/devices/camera.cameras/camera/live.mp4?access_token=tok"); r.StatusCode != 404 {
		t.Fatalf("not a camera: %d", r.StatusCode)
	}
	r := get("/api/devices/camera.portail/camera/live.mp4?access_token=tok")
	if r.StatusCode != 200 || !strings.HasPrefix(r.Header.Get("X-Codec"), "avc1.42") || r.Header.Get("Content-Type") != "video/mp4" {
		t.Fatalf("live: %d %v", r.StatusCode, r.Header)
	}
	buf := make([]byte, 20000)
	nr, _ := io.ReadAtLeast(r.Body, buf, 8000)
	r.Body.Close()
	var in fmp4.Init
	if err := in.Unmarshal(bytes.NewReader(buf[:nr])); err != nil {
		t.Fatal(err)
	}
	var parts fmp4.Parts
	_ = parts.Unmarshal(buf[:nr])
	if len(parts) < 2 {
		t.Fatalf("%d fragments through the core", len(parts))
	}
	waitFor(t, "viewers back to 0", func() bool { v, _ := reg.Attr("camera.portail", "camera.streaming"); return v == false })

	// no snapshot URL, no ffmpeg: a clear error
	br.opt.Snap.FFmpeg = ""
	if r := get("/api/devices/camera.portail/camera/snapshot.jpg?access_token=tok"); r.StatusCode != 502 {
		t.Fatalf("snapshot without source: %d", r.StatusCode)
	}
}
