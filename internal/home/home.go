// Package home keeps the user's house layout: rooms, the dashboard grid and the
// list of attributes to historise. It is stored as one small JSON file.
package home

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// Room is a room of the house. Devices refer to it by name (protocol field "room").
type Room struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon,omitempty"`
}

// Widget is a tile of the dashboard grid. Attr is optional: empty means the
// whole device (main state and quick controls).
type Widget struct {
	ID   string `json:"id"`
	Dev  string `json:"dev"`
	Attr string `json:"attr,omitempty"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
	W    int    `json:"w"`
	H    int    `json:"h"`
}

// Dashboard is the favourites grid.
type Dashboard struct {
	Cols    int      `json:"cols"`
	Widgets []Widget `json:"widgets"`
}

// Point names one attribute of one device ("data" in the UI).
type Point struct {
	Dev  string `json:"dev"`
	Attr string `json:"attr"`
}

// NoRoom is the assignment of a device the user took out of every room.
const NoRoom = "-"

type doc struct {
	Rooms     []Room            `json:"rooms"`
	Devices   map[string]string `json:"devices,omitempty"` // device id -> room id or NoRoom
	Names     map[string]string `json:"names,omitempty"`   // device id -> name given by the user
	Dashboard Dashboard         `json:"dashboard"`
	History   []Point           `json:"history"`
	// Groups merges technical devices seen by several connectors into one
	// object: object id -> the other devices merged into it.
	Groups map[string][]string `json:"groups,omitempty"`
	// NotSame lists pairs of devices the user said are different, so that
	// they are no longer proposed for merging.
	NotSame [][2]string `json:"not_same,omitempty"`
}

// MaxCols bounds the dashboard grid width.
const MaxCols = 24

// Store is safe for concurrent use.
type Store struct {
	path string
	mu   sync.RWMutex
	d    doc
	hist map[Point]struct{}
}

// Open loads path, or starts empty if it does not exist.
func Open(path string) (*Store, error) {
	s := &Store{path: path, d: doc{Dashboard: Dashboard{Cols: 12}}, hist: map[Point]struct{}{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.d); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s.d.Dashboard.Cols <= 0 || s.d.Dashboard.Cols > MaxCols {
		s.d.Dashboard.Cols = 12
	}
	for _, p := range s.d.History {
		s.hist[p] = struct{}{}
	}
	return s, nil
}

// save writes the document atomically. Caller holds mu.
func (s *Store) save() error {
	if s.path == "" {
		return nil
	}
	s.d.History = s.d.History[:0]
	for p := range s.hist {
		s.d.History = append(s.d.History, p)
	}
	slices.SortFunc(s.d.History, func(a, b Point) int {
		if c := strings.Compare(a.Dev, b.Dev); c != 0 {
			return c
		}
		return strings.Compare(a.Attr, b.Attr)
	})
	b, err := json.MarshalIndent(s.d, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Rooms returns the configured rooms, in display order.
func (s *Store) Rooms() []Room {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.d.Rooms)
}

// SetRooms replaces the room list and returns the previous one.
func (s *Store) SetRooms(rooms []Room) ([]Room, error) {
	seenID, seenName := map[string]bool{}, map[string]bool{}
	for i := range rooms {
		r := &rooms[i]
		r.Name = strings.TrimSpace(r.Name)
		if r.Name == "" {
			return nil, fmt.Errorf("room %d: empty name", i+1)
		}
		if r.ID == "" {
			r.ID = Slug(r.Name)
		}
		if seenID[r.ID] {
			return nil, fmt.Errorf("room %q: duplicate id", r.ID)
		}
		if seenName[strings.ToLower(r.Name)] {
			return nil, fmt.Errorf("room %q: duplicate name", r.Name)
		}
		seenID[r.ID], seenName[strings.ToLower(r.Name)] = true, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.d.Rooms
	s.d.Rooms = rooms
	if err := s.save(); err != nil {
		s.d.Rooms = prev
		return nil, err
	}
	return prev, nil
}

// Dashboard returns the favourites grid.
func (s *Store) Dashboard() Dashboard {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d := s.d.Dashboard
	d.Widgets = slices.Clone(d.Widgets)
	if d.Widgets == nil {
		d.Widgets = []Widget{}
	}
	return d
}

// SetDashboard validates and stores the grid.
func (s *Store) SetDashboard(d Dashboard) error {
	if d.Cols <= 0 || d.Cols > MaxCols {
		return fmt.Errorf("cols must be between 1 and %d", MaxCols)
	}
	ids := map[string]bool{}
	for i, w := range d.Widgets {
		switch {
		case w.ID == "" || ids[w.ID]:
			return fmt.Errorf("widget %d: missing or duplicate id", i+1)
		case w.Dev == "":
			return fmt.Errorf("widget %q: missing dev", w.ID)
		case w.W < 1 || w.H < 1 || w.X < 0 || w.Y < 0 || w.X+w.W > d.Cols || w.H > 12:
			return fmt.Errorf("widget %q: outside the grid", w.ID)
		}
		ids[w.ID] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.d.Dashboard
	s.d.Dashboard = d
	if err := s.save(); err != nil {
		s.d.Dashboard = prev
		return err
	}
	return nil
}

// Historised reports whether an attribute must be written to the history database.
func (s *Store) Historised(dev, attr string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.hist[Point{dev, attr}]
	return ok
}

// History returns the historised attributes, sorted.
func (s *Store) History() []Point {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Point, 0, len(s.hist))
	for p := range s.hist {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Point) int {
		if c := strings.Compare(a.Dev, b.Dev); c != 0 {
			return c
		}
		return strings.Compare(a.Attr, b.Attr)
	})
	return out
}

// SetHistorised turns the history of one attribute on or off. It reports
// whether the setting changed.
func (s *Store) SetHistorised(p Point, on bool) (bool, error) {
	if p.Dev == "" || p.Attr == "" {
		return false, errors.New("dev and attr are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, had := s.hist[p]
	if had == on {
		return false, nil
	}
	if on {
		s.hist[p] = struct{}{}
	} else {
		delete(s.hist, p)
	}
	if err := s.save(); err != nil {
		if on {
			delete(s.hist, p)
		} else {
			s.hist[p] = struct{}{}
		}
		return false, err
	}
	return true, nil
}

// Slug derives a room id from its name: "Salle de bain" -> "salle-de-bain".
func Slug(name string) string {
	repl := strings.NewReplacer("à", "a", "â", "a", "ä", "a", "é", "e", "è", "e", "ê", "e", "ë", "e",
		"î", "i", "ï", "i", "ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ç", "c", "œ", "oe")
	var b strings.Builder
	dash := false
	for _, r := range repl.Replace(strings.ToLower(name)) {
		if unicode.IsLetter(r) && r < 128 || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.TrimSuffix(b.String(), "-")
	if s == "" {
		s = "piece"
	}
	return s
}

// SetDeviceRoom assigns a device to a room id; NoRoom takes it out of every
// room and "" returns to the room its connector declares.
func (s *Store) SetDeviceRoom(dev, roomID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if roomID != "" && roomID != NoRoom && !slices.ContainsFunc(s.d.Rooms, func(r Room) bool { return r.ID == roomID }) {
		return fmt.Errorf("unknown room %q", roomID)
	}
	prev, had := s.d.Devices[dev]
	if s.d.Devices == nil {
		s.d.Devices = map[string]string{}
	}
	if roomID == "" {
		delete(s.d.Devices, dev)
	} else {
		s.d.Devices[dev] = roomID
	}
	if err := s.save(); err != nil {
		if had {
			s.d.Devices[dev] = prev
		} else {
			delete(s.d.Devices, dev)
		}
		return err
	}
	return nil
}

// AssignAll sets the room of several devices at once (used when a room is deleted).
func (s *Store) AssignAll(devs []string, roomID string) error {
	if len(devs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.d.Devices == nil {
		s.d.Devices = map[string]string{}
	}
	for _, d := range devs {
		s.d.Devices[d] = roomID
	}
	return s.save()
}

// SetDeviceName gives a device the name shown everywhere in Ion; "" goes
// back to the technical name its connector declares. Connectors never learn it.
func (s *Store) SetDeviceName(dev, name string) error {
	name = strings.TrimSpace(name)
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, had := s.d.Names[dev]
	if s.d.Names == nil {
		s.d.Names = map[string]string{}
	}
	if name == "" {
		delete(s.d.Names, dev)
	} else {
		s.d.Names[dev] = name
	}
	if err := s.save(); err != nil {
		if had {
			s.d.Names[dev] = prev
		} else {
			delete(s.d.Names, dev)
		}
		return err
	}
	return nil
}

// NameOf gives a device's name: the user's if any, else the one its connector declares.
func (s *Store) NameOf(dev, declared string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if n, ok := s.d.Names[dev]; ok {
		return n
	}
	return declared
}

// RoomOf gives a device's room name: the user's assignment if any, else the
// room declared by its connector, matched to a configured room when possible.
func (s *Store) RoomOf(dev, declared string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if id, ok := s.d.Devices[dev]; ok {
		for _, r := range s.d.Rooms {
			if r.ID == id {
				return r.Name
			}
		}
		if id == NoRoom {
			return ""
		}
		// Assigned to a room that no longer exists: fall back to the connector's.
	}
	if declared == "" {
		return ""
	}
	slug := Slug(declared)
	for _, r := range s.d.Rooms {
		if r.ID == slug || strings.EqualFold(r.Name, declared) {
			return r.Name
		}
	}
	return declared
}
