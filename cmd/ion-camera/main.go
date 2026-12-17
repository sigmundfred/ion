// ion-camera turns RTSP/ONVIF cameras into Ion devices and serves their video
// to the core without transcoding: the H.264/H.265 stream is repackaged as
// fragmented MP4 (played by browsers with Media Source Extensions), and only
// while someone watches. Cameras are given with -cameras or added from Ion
// (device camera.cameras, command x-camera.cameras.add); ONVIF cameras of the
// LAN are listed for that.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/sigmundfred/ion/internal/camera"
	"github.com/sigmundfred/ion/pkg/connector"
)

var version = "dev"

func main() {
	broker := flag.String("broker", envOr("ION_BROKER", "tcp://127.0.0.1:1883"), "MQTT broker URL of the core (env ION_BROKER)")
	node := flag.String("node", "camera", "node id")
	pass := flag.String("password", os.Getenv("ION_PASSWORD"), "node password if the core uses an auth file (env ION_PASSWORD)")
	prefix := flag.String("prefix", "ion", "MQTT topic prefix")
	cams := flag.String("cameras", os.Getenv("CAMERAS"), `cameras, separated by ';': "Name=rtsp://user:pass@host/path" (env CAMERAS)`)
	store := flag.String("store", envOr("CAMERA_STORE", "camera-store.json"), "file keeping the cameras added from Ion (holds their passwords, mode 0600); empty = not kept (env CAMERA_STORE)")
	httpAddr := flag.String("http", envOr("CAMERA_HTTP", ":8091"), "listen address of the video server the core reads (env CAMERA_HTTP)")
	public := flag.String("public-url", os.Getenv("CAMERA_PUBLIC_URL"), "URL the core uses to reach this video server; default http://<address towards the broker>:<port> (env CAMERA_PUBLIC_URL)")
	token := flag.String("token", os.Getenv("CAMERA_TOKEN"), "key required by the video server; random at each start if empty (env CAMERA_TOKEN)")
	discover := flag.Bool("discover", true, "list the ONVIF cameras of the LAN (WS-Discovery)")
	ffmpeg := flag.String("ffmpeg", envOr("CAMERA_FFMPEG", "auto"), `ffmpeg for the snapshots of cameras without a snapshot URL: path, "auto" (looked up in PATH) or "off" (env CAMERA_FFMPEG)`)
	snapCache := flag.Duration("snapshot-cache", 5*time.Second, "a snapshot is reused for this long")
	check := flag.Duration("check", 5*time.Minute, "how often idle cameras are checked (RTSP DESCRIBE, no video read)")
	grace := flag.Duration("grace", 10*time.Second, "the camera is still read this long after the last viewer leaves")
	probe := flag.String("probe", "", `check a camera and exit: rtsp://… URL, or ONVIF address with -user/-pass`)
	user := flag.String("user", "", "with -probe: ONVIF user")
	pw := flag.String("pass", "", "with -probe: ONVIF password")
	listFound := flag.Bool("find", false, "list the ONVIF cameras of the LAN and exit")
	debug := flag.Bool("debug", false, "debug logs")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("ion-camera", version)
		return
	}
	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))

	if *listFound {
		found, err := camera.Discover(context.Background(), 4*time.Second)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		for _, f := range found {
			fmt.Printf("%s\t%s %s\t%s\n", f.Host, f.Name, f.Hardware, f.XAddr)
		}
		if len(found) == 0 {
			fmt.Println("aucune caméra ONVIF n'a répondu")
		}
		return
	}
	if *probe != "" {
		os.Exit(runProbe(*probe, *user, *pw))
	}

	conf, err := camera.ParseCameras(*cams)
	if err != nil {
		log.Error("-cameras", "err", err)
		os.Exit(2)
	}
	st, err := camera.OpenStore(*store)
	if err != nil {
		log.Error("store", "err", err)
		os.Exit(1)
	}
	snap := &camera.Snapshotter{Cache: *snapCache}
	switch *ffmpeg {
	case "off", "":
	case "auto":
		snap.FFmpeg, _ = exec.LookPath("ffmpeg")
	default:
		snap.FFmpeg = *ffmpeg
	}

	ln, err := net.Listen("tcp", *httpAddr)
	if err != nil {
		log.Error("video server", "err", err)
		os.Exit(1)
	}
	base := *public
	if base == "" {
		base = "http://" + net.JoinHostPort(addrTowards(*broker), strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	}

	var br *camera.Bridge
	n, err := connector.New(connector.Config{
		Broker: *broker, NodeID: *node, Password: *pass, Prefix: *prefix, Kind: "camera", Version: version,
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
	br = camera.NewBridge(n, st, camera.Options{BaseURL: base, Token: *token, Check: *check, Grace: *grace,
		Discover: *discover, Cameras: conf, Snap: snap, Logger: log})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Handler: br.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			log.Error("video server", "err", err)
			stop()
		}
	}()
	if err := n.Start(ctx); err != nil {
		log.Error("connect", "err", err)
		os.Exit(1)
	}
	defer n.Stop()
	log.Info("camera connector running", "node", *node, "broker", *broker, "cameras", len(st.All()),
		"video", base, "snapshots_ffmpeg", snap.FFmpeg != "")
	br.Run(ctx)
	sh, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(sh)
}

// addrTowards returns this machine's address on the route to the broker,
// which is the address the core (next to its broker) can reach us at.
func addrTowards(broker string) string {
	host := "127.0.0.1"
	if u, err := url.Parse(broker); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	c, err := net.Dial("udp", net.JoinHostPort(host, "1883")) // no packet is sent
	if err != nil {
		return "127.0.0.1"
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

func runProbe(where, user, pass string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rtsp := where
	if u, err := url.Parse(where); err != nil || (u.Scheme != "rtsp" && u.Scheme != "rtsps") {
		o := &camera.ONVIF{XAddr: camera.DeviceURL(where), User: user, Pass: pass}
		info, err := o.Resolve(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ONVIF :", err)
			return 1
		}
		fmt.Printf("ONVIF     %s\nmodèle    %s %s\nMAC       %s\nflux      %s\ninstantané %s\n", o.XAddr, info.Vendor, info.Model, info.MAC, info.Stream, info.Snapshot)
		c, err := camera.FromURL("probe", info.Stream)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if c.User == "" {
			c.User, c.Password = user, pass
		}
		rtsp = c.RTSPURL()
	}
	st, err := camera.Probe(ctx, rtsp)
	if err != nil {
		fmt.Fprintln(os.Stderr, "RTSP :", err)
		return 1
	}
	fmt.Printf("RTSP      %s\ncodec     %s %dx%d\n", camera.Redacted(rtsp), st.Codec, st.Width, st.Height)
	if st.Codec == "" {
		fmt.Println("(codec annoncé seulement dans le flux : il sera connu à la première lecture)")
	}
	return 0
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
