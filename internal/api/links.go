package api

import (
	"net/http"
	"slices"
	"strings"

	"github.com/sigmundfred/ion/internal/registry"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// Merged objects: one physical device seen by several connectors (a Tuya
// plug that the Deco and the Bbox also see on the network) becomes one object.
func (s *Server) linkRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/links/suggestions", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, s.suggestions()) })
	m.HandleFunc("POST /api/links/dismiss", s.dismissLink)
	m.HandleFunc("POST /api/devices/{id}/links", s.link)
	m.HandleFunc("POST /api/devices/{id}/unlink", s.unlink)
}

// Suggestion proposes to merge Dev into Obj: they share a MAC address.
type Suggestion struct {
	Obj     string `json:"obj"`
	ObjName string `json:"obj_name"`
	Dev     string `json:"dev"`
	DevName string `json:"dev_name"`
	MAC     string `json:"mac"`
}

func macsOf(d registry.Device) []string {
	var out []string
	add := func(m string) {
		if m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	add(d.MAC)
	for _, m := range d.Members {
		add(m.MAC)
	}
	return out
}

// homeScore ranks which device should stand for the object: the one with
// home-automation capabilities (catalogue ones, commands) rather than a
// network view of it.
func homeScore(d registry.Device) int {
	n := 0
	for name, c := range d.Caps {
		if !strings.HasPrefix(name, "x-") {
			n += 2
		}
		if len(c.Cmds) > 0 {
			n++
		}
	}
	return n
}

func (s *Server) suggestions() []Suggestion {
	byMAC := map[string][]registry.Device{}
	for _, d := range s.Core.Registry.Devices() {
		for _, m := range macsOf(d) {
			byMAC[m] = append(byMAC[m], d)
		}
	}
	out := []Suggestion{}
	seen := map[[2]string]bool{}
	for _, mac := range slices.Sorted(func(yield func(string) bool) {
		for k := range byMAC {
			if !yield(k) {
				return
			}
		}
	}) {
		ds := byMAC[mac]
		if len(ds) < 2 {
			continue
		}
		slices.SortStableFunc(ds, func(a, b registry.Device) int {
			if x, y := homeScore(a), homeScore(b); x != y {
				return y - x
			}
			return strings.Compare(a.ID, b.ID)
		})
		obj := ds[0]
		for _, d := range ds[1:] {
			k := [2]string{obj.ID, d.ID}
			if seen[k] || s.Home.NotSame(obj.ID, d.ID) {
				continue
			}
			seen[k] = true
			out = append(out, Suggestion{Obj: obj.ID, ObjName: obj.Name, Dev: d.ID, DevName: d.Name, MAC: mac})
		}
	}
	return out
}

// link: POST /api/devices/{id}/links {"dev":"<device>"} merges dev into the
// object id. The object answers for both from now on.
func (s *Server) link(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dev string `json:"dev"`
	}
	if err := decode(r, &body); err != nil || body.Dev == "" {
		reply(w, 400, errBody("invalid", "dev is required"))
		return
	}
	id := r.PathValue("id")
	for _, d := range []string{id, body.Dev} {
		if _, ok := s.Core.Registry.Raw(d); !ok {
			if _, ok := s.Core.Registry.Device(d); !ok {
				reply(w, 404, errBody(protocol.CodeUnknownDevice, d))
				return
			}
		}
	}
	obj, err := s.Home.Link(id, body.Dev)
	if err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	s.Core.SetGroups(s.Home.Groups())
	d, _ := s.Core.Registry.Device(obj)
	reply(w, 200, d)
}

// unlink: POST /api/devices/{id}/unlink takes a technical device out of its
// object; on the object itself, it separates every device.
func (s *Server) unlink(w http.ResponseWriter, r *http.Request) {
	obj, err := s.Home.Unlink(r.PathValue("id"))
	if err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	s.Core.SetGroups(s.Home.Groups())
	d, ok := s.Core.Registry.Device(obj)
	if !ok {
		reply(w, 200, map[string]string{"status": "ok"})
		return
	}
	reply(w, 200, d)
}

// dismissLink: POST /api/links/dismiss {"a":"…","b":"…"}: the two devices are
// different, stop proposing to merge them.
func (s *Server) dismissLink(w http.ResponseWriter, r *http.Request) {
	var body struct{ A, B string }
	if err := decode(r, &body); err != nil || body.A == "" || body.B == "" {
		reply(w, 400, errBody("invalid", "a and b are required"))
		return
	}
	if err := s.Home.SetNotSame(body.A, body.B); err != nil {
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
		return
	}
	reply(w, 200, s.suggestions())
}
