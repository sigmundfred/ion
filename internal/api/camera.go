package api

import (
	"io"
	"net/http"
	"net/url"
	"path"
	"time"

	"github.com/sigmundfred/ion/pkg/protocol"
)

// Cameras: the video does not go through MQTT. A camera connector serves it
// over HTTP at the device's camera.endpoint, and the core relays it as is, so
// that API clients only ever talk to the core:
//
//	GET /api/devices/{id}/camera/live.mp4      fragmented MP4 (header X-Codec: MSE codec string)
//	GET /api/devices/{id}/camera/snapshot.jpg  JPEG still
//
// The relay copies bytes, nothing is decoded. A browser can pass the API
// token as ?access_token= (an <img> cannot set headers).

var cameraFiles = map[string]bool{"live.mp4": true, "snapshot.jpg": true}

// cameraClient has no overall timeout: a live stream lasts as long as it is watched.
var cameraClient = &http.Client{Transport: &http.Transport{
	Proxy:                 nil, // the connector is on the LAN
	ResponseHeaderTimeout: 25 * time.Second,
	IdleConnTimeout:       90 * time.Second,
}}

func (s *Server) cameraRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/devices/{id}/camera/{file}", s.cameraProxy)
}

func (s *Server) cameraProxy(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	if !cameraFiles[file] {
		reply(w, 404, errBody("not_found", file))
		return
	}
	d, ok := s.Core.Registry.Device(r.PathValue("id"))
	if !ok {
		reply(w, 404, errBody(protocol.CodeUnknownDevice, r.PathValue("id")))
		return
	}
	ep, _ := d.State["camera.endpoint"].(string)
	u, err := url.Parse(ep)
	if ep == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		reply(w, 404, errBody("not_a_camera", d.ID))
		return
	}
	u.Path = path.Join(u.Path, file)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
		return
	}
	res, err := cameraClient.Do(req)
	if err != nil {
		reply(w, 502, errBody(protocol.CodeUnreachable, "camera connector: "+err.Error()))
		return
	}
	defer res.Body.Close()
	h := w.Header()
	for _, k := range []string{"Content-Type", "Content-Length", "X-Codec"} {
		if v := res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	h.Set("Cache-Control", "no-store")
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		h.Del("Content-Length")
		reply(w, 502, errBody(protocol.CodeUnreachable, string(msg)))
		return
	}
	w.WriteHeader(http.StatusOK)
	if file != "live.mp4" {
		_, _ = io.Copy(w, res.Body)
		return
	}
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if err != nil {
			return
		}
	}
}
