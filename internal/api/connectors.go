package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/internal/supervisor"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// Starting and stopping connectors (page Connecteurs).
//
// A connector that runs on the core's machine and is known to the supervisor
// is a child process of the core: it is started, stopped and restarted here.
// Any other connector (another machine, or launched by dev.sh) is stopped
// through the protocol (message "stop") and started where it is installed.
func (s *Server) connectorRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/services", func(w http.ResponseWriter, _ *http.Request) {
		if s.Supervisor == nil {
			reply(w, 200, []supervisor.Status{})
			return
		}
		reply(w, 200, s.Supervisor.List())
	})
	m.HandleFunc("GET /api/services/{name}/logs", s.serviceLogs)
	m.HandleFunc("POST /api/nodes/{id}/start", s.startNode)
	m.HandleFunc("POST /api/nodes/{id}/stop", s.stopNode)
	m.HandleFunc("POST /api/nodes/{id}/restart", s.restartNode)
}

const (
	codeNotLocal         = "not_local"         // no local service for this node: start it where it runs
	codeRunningElsewhere = "running_elsewhere" // online but not started by the core (dev.sh, another machine)
)

func (s *Server) service(node string) (supervisor.Status, bool) {
	if s.Supervisor == nil {
		return supervisor.Status{}, false
	}
	return s.Supervisor.ByNode(node)
}

func (s *Server) online(node string) bool {
	n, ok := s.Core.Registry.Node(node)
	return ok && n.Online
}

func active(st supervisor.Status) bool {
	return st.State == supervisor.Running || st.State == supervisor.Stopping || st.State == supervisor.Restarting
}

func (s *Server) serviceLogs(w http.ResponseWriter, r *http.Request) {
	if s.Supervisor == nil {
		reply(w, 404, errBody("not_found", r.PathValue("name")))
		return
	}
	lines, err := s.Supervisor.Logs(r.PathValue("name"))
	if err != nil {
		reply(w, 404, errBody("not_found", r.PathValue("name")))
		return
	}
	reply(w, 200, lines)
}

func (s *Server) startNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	st, ok := s.service(id)
	switch {
	case !ok:
		reply(w, 409, errBody(codeNotLocal, "ce connecteur n’est pas installé sur la machine du core : démarrez-le là où il tourne"))
		return
	case active(st):
		reply(w, 200, map[string]any{"status": "running", "service": st})
		return
	case s.online(id):
		reply(w, 409, errBody(codeRunningElsewhere, "ce connecteur tourne déjà, lancé hors du core (dev.sh ou autre machine)"))
		return
	}
	if err := s.Supervisor.Start(st.Name); err != nil {
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
		return
	}
	st, _ = s.service(id)
	reply(w, 202, map[string]any{"status": "started", "via": "supervisor", "service": st})
}

func (s *Server) stopNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if st, ok := s.service(id); ok && (active(st) || !s.online(id)) {
		_ = s.Supervisor.Stop(st.Name)
		st, _ = s.service(id)
		reply(w, 202, map[string]any{"status": "stopping", "via": "supervisor", "service": st})
		return
	}
	if err := s.Core.StopNode(id); err != nil {
		nodeError(w, err)
		return
	}
	reply(w, 202, map[string]any{"status": "stopping", "via": "protocol"})
}

// restartNode restarts a local connector. One that the core did not start
// (e.g. launched by dev.sh) is stopped through the protocol first, then
// started by the core, which keeps it from then on.
func (s *Server) restartNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	st, ok := s.service(id)
	if !ok {
		reply(w, 409, errBody(codeNotLocal, "ce connecteur n’est pas installé sur la machine du core : redémarrez-le là où il tourne"))
		return
	}
	if !active(st) && s.online(id) {
		if err := s.Core.StopNode(id); err != nil {
			nodeError(w, err)
			return
		}
		deadline := time.Now().Add(8 * time.Second)
		for s.online(id) {
			if time.Now().After(deadline) {
				reply(w, 504, errBody(protocol.CodeTimeout, "le connecteur ne s’est pas arrêté"))
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	if err := s.Supervisor.Restart(st.Name); err != nil {
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
		return
	}
	st, _ = s.service(id)
	reply(w, 202, map[string]any{"status": "restarting", "via": "supervisor", "service": st})
}

func nodeError(w http.ResponseWriter, err error) {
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
}
