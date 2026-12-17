// Package api exposes the core over HTTP/JSON for tools and the future editor.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/sigmundfred/ion/internal/automation"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/internal/history"
	"github.com/sigmundfred/ion/internal/home"
	"github.com/sigmundfred/ion/internal/supervisor"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// Server serves the HTTP API.
type Server struct {
	Core    *core.Core
	Engine  *automation.Engine
	Home    *home.Store
	History *history.Writer
	// Supervisor runs the connectors of the core's machine (nil: none).
	Supervisor *supervisor.Supervisor
	Token      string // optional bearer token
	// AllowOrigins lists the browser origins allowed to call the API (CORS),
	// e.g. "http://localhost:5173". "*" allows any origin.
	AllowOrigins []string
}

func (s *Server) cors(next http.Handler) http.Handler {
	if len(s.AllowOrigins) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && (slices.Contains(s.AllowOrigins, "*") || slices.Contains(s.AllowOrigins, origin)) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Vary", "Origin")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			h.Set("Access-Control-Max-Age", "600")
			h.Set("Access-Control-Expose-Headers", "X-Codec") // codec of a camera stream
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Handler returns the API routes.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/nodes", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, s.Core.Registry.Nodes()) })
	m.HandleFunc("POST /api/nodes/{id}/sync", s.sync)
	m.HandleFunc("POST /api/nodes/{id}/pair", s.pair)
	m.HandleFunc("GET /api/devices", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, s.Core.Registry.Devices()) })
	m.HandleFunc("GET /api/devices/{id}", s.device)
	m.HandleFunc("POST /api/devices/{id}/actions", s.action)
	m.HandleFunc("POST /api/devices/{id}/rename", s.rename)
	m.HandleFunc("DELETE /api/devices/{id}", s.remove)
	m.HandleFunc("GET /api/automations", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, s.Engine.List()) })
	m.HandleFunc("POST /api/automations/check", s.checkAutomation)
	m.HandleFunc("GET /api/automations/{id}", s.getAutomation)
	m.HandleFunc("PUT /api/automations/{id}", s.putAutomation)
	m.HandleFunc("DELETE /api/automations/{id}", s.deleteAutomation)
	m.HandleFunc("GET /api/node-types", s.nodeTypes)
	m.HandleFunc("GET /api/catalog", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, protocol.Catalog) })
	m.HandleFunc("GET /api/events", s.events)
	s.homeRoutes(m)
	s.linkRoutes(m)
	s.cameraRoutes(m)
	s.connectorRoutes(m)
	return s.cors(s.auth(m))
}

func (s *Server) auth(next http.Handler) http.Handler {
	if s.Token == "" {
		return next
	}
	want := []byte("Bearer " + s.Token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization")
		if t := r.URL.Query().Get("access_token"); got == "" && t != "" {
			got = "Bearer " + t // EventSource cannot set headers
		}
		if subtle.ConstantTimeCompare([]byte(got), want) != 1 {
			reply(w, 401, errBody("unauthorized", ""))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func errBody(code, msg string) map[string]string {
	return map[string]string{"code": code, "msg": msg}
}

func decode(r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	d.UseNumber()
	return d.Decode(v)
}

func (s *Server) device(w http.ResponseWriter, r *http.Request) {
	d, ok := s.Core.Registry.Device(r.PathValue("id"))
	if !ok {
		reply(w, 404, errBody(protocol.CodeUnknownDevice, r.PathValue("id")))
		return
	}
	reply(w, 200, d)
}

func (s *Server) action(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cmd  string         `json:"cmd"`
		Args map[string]any `json:"args"`
		TTL  int64          `json:"ttl"`
	}
	if err := decode(r, &body); err != nil {
		reply(w, 400, errBody(protocol.CodeBadArgs, err.Error()))
		return
	}
	if body.Args == nil {
		body.Args = map[string]any{}
	}
	res, err := s.Core.SendResult(r.Context(), r.PathValue("id"), body.Cmd, body.Args, time.Duration(body.TTL)*time.Millisecond)
	var ae *core.ActionError
	switch {
	case err == nil:
		out := map[string]any{"status": protocol.StatusOK}
		if res != nil {
			out["result"] = res
		}
		reply(w, 200, out)
	case errors.As(err, &ae):
		status := 502
		switch ae.Code {
		case protocol.CodeUnknownDevice:
			status = 404
		case protocol.CodeUnknownCommand, protocol.CodeBadArgs:
			status = 400
		case protocol.CodeTimeout:
			status = 504
		}
		reply(w, status, errBody(ae.Code, ae.Msg))
	default:
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
	}
}

// rename: POST /api/devices/{id}/rename {"name":"..."}. The name belongs to the
// core (home.json): connectors only know their technical names. "" goes back
// to the connector's name.
func (s *Server) rename(w http.ResponseWriter, r *http.Request) {
	var body struct{ Name string }
	if err := decode(r, &body); err != nil {
		reply(w, 400, errBody(protocol.CodeBadArgs, err.Error()))
		return
	}
	id := s.Core.Registry.Canonical(r.PathValue("id"))
	if _, ok := s.Core.Registry.Device(id); !ok {
		reply(w, 404, errBody(protocol.CodeUnknownDevice, id))
		return
	}
	if s.Home == nil {
		reply(w, 503, errBody(protocol.CodeInternal, "no home store"))
		return
	}
	if err := s.Home.SetDeviceName(id, body.Name); err != nil {
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
		return
	}
	s.Core.Touch(id)
	d, _ := s.Core.Registry.Device(id)
	reply(w, 200, d)
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	if err := s.Core.Remove(r.PathValue("id")); err != nil {
		reply(w, 400, errBody(protocol.CodeUnknownDevice, err.Error()))
		return
	}
	reply(w, 202, map[string]string{"status": "sent"})
}

func (s *Server) sync(w http.ResponseWriter, r *http.Request) {
	if err := s.Core.Sync(r.PathValue("id")); err != nil {
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
		return
	}
	reply(w, 202, map[string]string{"status": "sent"})
}

func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	// duration in ms: absent = 60 s, 0 = close the network.
	var body struct {
		Duration *int64 `json:"duration"`
	}
	_ = decode(r, &body)
	d := int64(60000)
	if body.Duration != nil {
		d = max(*body.Duration, 0)
	}
	id := r.PathValue("id")
	if err := s.Core.Pair(id, time.Duration(d)*time.Millisecond); err != nil {
		var ae *core.ActionError
		if errors.As(err, &ae) {
			status := 409
			if ae.Code == core.CodeUnknownNode {
				status = 404
			}
			reply(w, status, errBody(ae.Code, ae.Msg))
			return
		}
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
		return
	}
	n, _ := s.Core.Registry.Node(id)
	reply(w, 202, n)
}

func (s *Server) getAutomation(w http.ResponseWriter, r *http.Request) {
	g, ok := s.Engine.Get(r.PathValue("id"))
	if !ok {
		reply(w, 404, errBody("not_found", r.PathValue("id")))
		return
	}
	reply(w, 200, g)
}

func (s *Server) putAutomation(w http.ResponseWriter, r *http.Request) {
	var g automation.Graph
	if err := decode(r, &g); err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	normaliseGraph(&g)
	if g.ID == "" {
		g.ID = r.PathValue("id")
	}
	if g.ID != r.PathValue("id") {
		reply(w, 400, errBody("invalid", "id in body differs from URL"))
		return
	}
	if err := s.Engine.Put(&g); err != nil {
		reply(w, 400, map[string]any{"code": "invalid", "errors": strings.Split(err.Error(), "\n")})
		return
	}
	reply(w, 200, g)
}

// checkAutomation: POST /api/automations/check with a graph. It saves nothing and
// returns the references that do not match the devices known now.
func (s *Server) checkAutomation(w http.ResponseWriter, r *http.Request) {
	var g automation.Graph
	if err := decode(r, &g); err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	normaliseGraph(&g)
	reply(w, 200, automation.Check(&g, s.Core.Registry))
}

func normaliseGraph(g *automation.Graph) {
	for i := range g.Nodes {
		for k, v := range g.Nodes[i].Params {
			g.Nodes[i].Params[k] = normaliseDeep(v)
		}
	}
}

func normaliseDeep(v any) any {
	switch x := v.(type) {
	case []any:
		for i := range x {
			x[i] = normaliseDeep(x[i])
		}
		return x
	case map[string]any:
		for k := range x {
			x[k] = normaliseDeep(x[k])
		}
		return x
	}
	return protocol.NormaliseValue(v)
}

func (s *Server) deleteAutomation(w http.ResponseWriter, r *http.Request) {
	if err := s.Engine.Delete(r.PathValue("id")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			reply(w, 404, errBody("not_found", r.PathValue("id")))
			return
		}
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
		return
	}
	w.WriteHeader(204)
}

func (s *Server) nodeTypes(w http.ResponseWriter, _ *http.Request) {
	out := make([]*automation.NodeType, 0, len(automation.Types))
	for _, t := range automation.Types {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b *automation.NodeType) int { return strings.Compare(a.Type, b.Type) })
	reply(w, 200, out)
}

// events streams core events as Server-Sent Events.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		reply(w, 500, errBody(protocol.CodeInternal, "streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch, cancel := s.Core.Subscribe(256)
	defer cancel()
	fmt.Fprint(w, ": ion events\n\n")
	fl.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			b, _ := json.Marshal(ev)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, b)
			fl.Flush()
		}
	}
}

// Serve runs the HTTP server until ctx ends.
func (s *Server) Serve(ctx context.Context, addr string) error {
	srv := &http.Server{Addr: addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sh, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(sh)
	}()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
