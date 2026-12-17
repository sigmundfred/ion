package api

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/sigmundfred/ion/internal/history"
	"github.com/sigmundfred/ion/internal/home"
	"github.com/sigmundfred/ion/pkg/protocol"
)

func (s *Server) homeRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/rooms", s.getRooms)
	m.HandleFunc("PUT /api/rooms", s.putRooms)
	m.HandleFunc("POST /api/devices/{id}/room", s.setDeviceRoom)
	m.HandleFunc("GET /api/dashboard", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, s.Home.Dashboard()) })
	m.HandleFunc("PUT /api/dashboard", s.putDashboard)
	m.HandleFunc("GET /api/history/config", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, s.Home.History()) })
	m.HandleFunc("POST /api/history/config", s.setHistorised)
	m.HandleFunc("GET /api/history/status", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, s.History.Status()) })
	m.HandleFunc("GET /api/history/{dev}", s.queryHistory)
}

// roomView is a room as returned by the API: configured rooms first, then rooms
// that devices declare but that are not configured yet.
type roomView struct {
	home.Room
	Devices    int  `json:"devices"`
	Discovered bool `json:"discovered,omitempty"`
}

func (s *Server) getRooms(w http.ResponseWriter, _ *http.Request) { reply(w, 200, s.roomViews()) }

func (s *Server) roomViews() []roomView {
	count := map[string]int{}
	var order []string
	for _, d := range s.Core.Registry.Devices() {
		if d.Room == "" {
			continue
		}
		k := strings.ToLower(d.Room)
		if count[k] == 0 {
			order = append(order, d.Room)
		}
		count[k]++
	}
	out := []roomView{}
	known := map[string]bool{}
	for _, r := range s.Home.Rooms() {
		k := strings.ToLower(r.Name)
		known[k] = true
		out = append(out, roomView{Room: r, Devices: count[k]})
	}
	slices.Sort(order)
	for _, name := range order {
		k := strings.ToLower(name)
		if !known[k] {
			known[k] = true
			out = append(out, roomView{Room: home.Room{ID: home.Slug(name), Name: name}, Devices: count[k], Discovered: true})
		}
	}
	return out
}

// putRooms replaces the room list (order included). Rooms are matched by id,
// so a renamed room keeps its devices. Devices of a removed room end up
// without a room.
func (s *Server) putRooms(w http.ResponseWriter, r *http.Request) {
	var rooms []home.Room
	if err := decode(r, &rooms); err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	if rooms == nil {
		rooms = []home.Room{}
	}
	idOf := map[string]string{} // room name (lower) -> id, as the client saw them
	for _, d := range s.Core.Registry.Devices() {
		if d.Room != "" {
			idOf[strings.ToLower(d.Room)] = home.Slug(d.Room)
		}
	}
	for _, p := range s.Home.Rooms() {
		idOf[strings.ToLower(p.Name)] = p.ID
	}
	before := s.Core.Registry.Devices()
	if _, err := s.Home.SetRooms(rooms); err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	kept := map[string]bool{}
	for _, nr := range rooms {
		kept[nr.ID] = true
	}
	var orphans []string
	for _, d := range before {
		if d.Room != "" && !kept[idOf[strings.ToLower(d.Room)]] {
			orphans = append(orphans, d.ID)
		}
	}
	if err := s.Home.AssignAll(orphans, home.NoRoom); err != nil {
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
		return
	}
	reply(w, 200, rooms)
}

// setDeviceRoom: POST /api/devices/{id}/room {"room":"<room id>"}; "" puts the
// device out of every room.
func (s *Server) setDeviceRoom(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Room string `json:"room"`
	}
	if err := decode(r, &body); err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	id := s.Core.Registry.Canonical(r.PathValue("id"))
	if _, ok := s.Core.Registry.Device(id); !ok {
		reply(w, 404, errBody(protocol.CodeUnknownDevice, id))
		return
	}
	room := body.Room
	if room == "" {
		room = home.NoRoom
	}
	if room != home.NoRoom && !slices.ContainsFunc(s.Home.Rooms(), func(x home.Room) bool { return x.ID == room }) {
		// A room only declared by connectors: store it first.
		rv := s.roomViews()
		i := slices.IndexFunc(rv, func(x roomView) bool { return x.ID == room })
		if i < 0 {
			reply(w, 400, errBody("invalid", "unknown room "+room))
			return
		}
		if _, err := s.Home.SetRooms(append(s.Home.Rooms(), rv[i].Room)); err != nil {
			reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
			return
		}
	}
	if err := s.Home.SetDeviceRoom(id, room); err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	d, _ := s.Core.Registry.Device(id)
	reply(w, 200, d)
}

func (s *Server) putDashboard(w http.ResponseWriter, r *http.Request) {
	var d home.Dashboard
	if err := decode(r, &d); err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	if d.Widgets == nil {
		d.Widgets = []home.Widget{}
	}
	if err := s.Home.SetDashboard(d); err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	reply(w, 200, d)
}

func (s *Server) setHistorised(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dev     string `json:"dev"`
		Attr    string `json:"attr"`
		Enabled bool   `json:"enabled"`
	}
	if err := decode(r, &body); err != nil {
		reply(w, 400, errBody("invalid", err.Error()))
		return
	}
	body.Dev = s.Core.Registry.Canonical(body.Dev)
	d, ok := s.Core.Registry.Device(body.Dev)
	if !ok {
		reply(w, 404, errBody(protocol.CodeUnknownDevice, body.Dev))
		return
	}
	if _, _, ok := attrDecl(d.Caps, body.Attr); !ok {
		if _, has := d.State[body.Attr]; !has {
			reply(w, 400, errBody("invalid", "unknown attribute "+body.Attr))
			return
		}
	}
	changed, err := s.Home.SetHistorised(home.Point{Dev: body.Dev, Attr: body.Attr}, body.Enabled)
	if err != nil {
		reply(w, 500, errBody(protocol.CodeInternal, err.Error()))
		return
	}
	// Start the series with the current value so that charts are not empty.
	if changed && body.Enabled {
		if v, ok := d.State[body.Attr]; ok {
			s.History.Record(body.Dev, body.Attr, v, 0)
		}
	}
	reply(w, 200, s.Home.History())
}

func attrDecl(caps map[string]protocol.CapDecl, attr string) (protocol.TypeDecl, string, bool) {
	c, a, ok := protocol.SplitPath(attr)
	if !ok {
		return protocol.TypeDecl{}, "", false
	}
	t, ok := caps[c].Attrs[a]
	return t, c, ok
}

// queryHistory: GET /api/history/{dev}?attr=temperature.value&range=24h
// (or from/to in Unix ms) -> {"points":[{"t":…,"v":…}]}.
func (s *Server) queryHistory(w http.ResponseWriter, r *http.Request) {
	dev, attr := r.PathValue("dev"), r.URL.Query().Get("attr")
	if attr == "" {
		reply(w, 400, errBody("invalid", "attr is required"))
		return
	}
	to := time.Now()
	from := to.Add(-24 * time.Hour)
	q := r.URL.Query()
	if v := q.Get("range"); v != "" {
		d, err := parseRange(v)
		if err != nil {
			reply(w, 400, errBody("invalid", err.Error()))
			return
		}
		from = to.Add(-d)
	}
	if v, err := parseMs(q.Get("from")); err == nil {
		from = v
	}
	if v, err := parseMs(q.Get("to")); err == nil {
		to = v
	}
	if !from.Before(to) {
		reply(w, 400, errBody("invalid", "from must be before to"))
		return
	}
	numeric := true
	if d, ok := s.Core.Registry.Device(dev); ok {
		if t, _, ok := attrDecl(d.Caps, attr); ok {
			switch t.Type {
			case "int", "float", "duration":
			default:
				numeric = false
			}
		} else if _, isNum := d.State[attr].(float64); !isNum {
			numeric = false
		}
	}
	pts, err := s.History.Query(r.Context(), dev, attr, from, to, numeric, 300)
	switch {
	case errors.Is(err, history.ErrDisabled):
		reply(w, 503, errBody("history_disabled", err.Error()))
	case err != nil:
		reply(w, 502, errBody("history_error", err.Error()))
	default:
		if pts == nil {
			pts = []history.Sample{}
		}
		reply(w, 200, map[string]any{"dev": dev, "attr": attr, "from": from.UnixMilli(), "to": to.UnixMilli(), "numeric": numeric, "points": pts})
	}
}

// parseRange accepts Go durations plus days and weeks: "6h", "7d", "2w".
func parseRange(v string) (time.Duration, error) {
	if n, unit := strings.TrimRight(v, "dw"), strings.TrimLeft(v, "0123456789"); n != v && (unit == "d" || unit == "w") {
		d, err := time.ParseDuration(n + "h")
		if err != nil {
			return 0, err
		}
		if unit == "d" {
			return d * 24, nil
		}
		return d * 24 * 7, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, errors.New("bad range " + v)
	}
	return d, nil
}

func parseMs(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, errors.New("empty")
	}
	var n int64
	for _, c := range v {
		if c < '0' || c > '9' {
			return time.Time{}, errors.New("bad time")
		}
		n = n*10 + int64(c-'0')
	}
	return time.UnixMilli(n), nil
}
