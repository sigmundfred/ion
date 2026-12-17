package meteo

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// Place is a configured location.
type Place struct {
	ID     string  `json:"id"` // local device id
	Name   string  `json:"name"`
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
	Label  string  `json:"label,omitempty"` // town found by the geocoder
	Config bool    `json:"-"`               // from -places: not removable, not saved
}

// Slug turns a name into a device local id: lowercase ASCII, digits and '-'.
func Slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if a, ok := fold[r]; ok {
			b.WriteString(a)
			dash = false
			continue
		}
		switch {
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(unicode.ToLower(r))
			dash = false
		default:
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}

// fold drops the accents of Latin letters (no golang.org/x/text for so little).
var fold = map[rune]string{
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a", 'æ': "ae", 'ç': "c",
	'è': "e", 'é': "e", 'ê': "e", 'ë': "e", 'ì': "i", 'í': "i", 'î': "i", 'ï': "i",
	'ñ': "n", 'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o", 'œ': "oe",
	'ù': "u", 'ú': "u", 'û': "u", 'ü': "u", 'ý': "y", 'ÿ': "y", 'ß': "ss",
}

// ParsePlaces reads "Name=lat,lon;Other town;Third=Lyon": a name alone or
// name=town is looked up by the geocoder later (Lat and Lon left at 0 with Label = town).
func ParsePlaces(s string) ([]Place, error) {
	var out []Place
	for _, item := range strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == '\n' }) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, where, ok := strings.Cut(item, "=")
		name, where = strings.TrimSpace(name), strings.TrimSpace(where)
		if !ok {
			where = name
		}
		p := Place{Name: name, Config: true}
		if lat, lon, ok := parseCoords(where); ok {
			p.Lat, p.Lon = lat, lon
		} else {
			p.Label = where // to geocode
		}
		if Slug(name) == "" {
			return nil, fmt.Errorf("nom de lieu invalide : %q", item)
		}
		out = append(out, p)
	}
	return out, nil
}

func parseCoords(s string) (float64, float64, bool) {
	a, b, ok := strings.Cut(s, ",")
	if !ok {
		return 0, 0, false
	}
	lat, err1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
	lon, err2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
	if err1 != nil || err2 != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return 0, 0, false
	}
	return lat, lon, true
}

// Store keeps the places added at run time in a JSON file.
type Store struct {
	path string
	mu   sync.Mutex
	list map[string]Place
}

// OpenStore loads the file ("" = keep places in memory only).
func OpenStore(path string) (*Store, error) {
	s := &Store{path: path, list: map[string]Place{}}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var l []Place
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, p := range l {
		if p.ID == "" {
			p.ID = Slug(p.Name)
		}
		s.list[p.ID] = p
	}
	return s, nil
}

// All returns the places sorted by name.
func (s *Store) All() []Place {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Place, 0, len(s.list))
	for _, p := range s.list {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns a place by id.
func (s *Store) Get(id string) (Place, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.list[id]
	return p, ok
}

// Put adds or replaces a place and saves the file.
func (s *Store) Put(p Place) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list[p.ID] = p
	return s.save()
}

// Delete forgets a place and saves the file.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.list, id)
	return s.save()
}

func (s *Store) save() error {
	if s.path == "" {
		return nil
	}
	l := make([]Place, 0, len(s.list))
	for _, p := range s.list {
		if !p.Config {
			l = append(l, p)
		}
	}
	sort.Slice(l, func(i, j int) bool { return l[i].ID < l[j].ID })
	b, _ := json.MarshalIndent(l, "", "  ")
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
