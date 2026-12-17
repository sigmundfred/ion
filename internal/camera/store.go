// Package camera turns RTSP/ONVIF cameras into Ion devices and serves their
// video without transcoding: the H.264/H.265 stream read over RTSP is only
// repackaged as fragmented MP4, which browsers play with Media Source
// Extensions. The camera is read only while someone watches it.
package camera

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/sigmundfred/ion/internal/meteo"
)

// Camera is a configured camera.
type Camera struct {
	ID       string `json:"id"`                 // device local id, from the name
	Name     string `json:"name"`               // name given when added
	URL      string `json:"url"`                // RTSP URL, credentials not included
	Snapshot string `json:"snapshot,omitempty"` // HTTP URL of a JPEG still, if the camera has one
	ONVIF    string `json:"onvif,omitempty"`    // ONVIF device service, if the camera was added by ONVIF
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Vendor   string `json:"vendor,omitempty"`
	Model    string `json:"model,omitempty"`
	MAC      string `json:"mac,omitempty"`
	Fixed    bool   `json:"-"` // from the command line: cannot be removed from Ion
}

// RTSPURL returns the stream URL with the credentials, as the RTSP client wants them.
func (c Camera) RTSPURL() string {
	u, err := url.Parse(c.URL)
	if err != nil || c.User == "" || u.User != nil {
		return c.URL
	}
	u.User = url.UserPassword(c.User, c.Password)
	return u.String()
}

// Host returns the camera's host name or address.
func (c Camera) Host() string {
	for _, s := range []string{c.URL, c.ONVIF, c.Snapshot} {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	}
	return ""
}

// Redacted returns the URL without its password, for logs and the UI.
func Redacted(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	return u.Redacted()
}

// Slug turns a name into a device local id (same rule as the weather places).
func Slug(name string) string { return meteo.Slug(name) }

// ParseCameras reads the -cameras flag: entries separated by ';', each
// "Name=rtsp://user:pass@host/path" (or an http URL for ONVIF, see docs/cameras.md).
func ParseCameras(s string) ([]Camera, error) {
	var out []Camera
	for _, e := range strings.Split(s, ";") {
		if e = strings.TrimSpace(e); e == "" {
			continue
		}
		name, raw, ok := strings.Cut(e, "=")
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("%q: expected Name=rtsp://…", e)
		}
		c, err := FromURL(strings.TrimSpace(name), strings.TrimSpace(raw))
		if err != nil {
			return nil, err
		}
		c.Fixed = true
		out = append(out, c)
	}
	return out, nil
}

// FromURL builds a camera from an RTSP URL, credentials taken out of it.
func FromURL(name, raw string) (Camera, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "rtsp" && u.Scheme != "rtsps") || u.Host == "" {
		return Camera{}, fmt.Errorf("%q: not an rtsp:// URL", Redacted(raw))
	}
	c := Camera{ID: Slug(name), Name: name}
	if c.ID == "" {
		return Camera{}, fmt.Errorf("%q: the name needs letters or digits", name)
	}
	if u.User != nil {
		c.User = u.User.Username()
		c.Password, _ = u.User.Password()
		u.User = nil
	}
	c.URL = u.String()
	return c, nil
}

// Store keeps the cameras added from Ion in a JSON file (mode 0600: it holds passwords).
type Store struct {
	path string
	mu   sync.Mutex
	cams []Camera
}

// OpenStore loads path; an empty path keeps the cameras in memory only.
func OpenStore(path string) (*Store, error) {
	s := &Store{path: path}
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
	if err := json.Unmarshal(b, &s.cams); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// All returns the cameras, in the order they were added.
func (s *Store) All() []Camera {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.cams)
}

// Get returns a camera by id.
func (s *Store) Get(id string) (Camera, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.cams {
		if c.ID == id {
			return c, true
		}
	}
	return Camera{}, false
}

// Put adds or replaces a camera and saves the file.
func (s *Store) Put(c Camera) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.cams, func(o Camera) bool { return o.ID == c.ID }); i >= 0 {
		s.cams[i] = c
	} else {
		s.cams = append(s.cams, c)
	}
	return s.save()
}

// Delete forgets a camera; it reports whether it was known.
func (s *Store) Delete(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.cams)
	s.cams = slices.DeleteFunc(s.cams, func(c Camera) bool { return c.ID == id })
	if len(s.cams) == n {
		return false, nil
	}
	return true, s.save()
}

func (s *Store) save() error {
	if s.path == "" {
		return nil
	}
	var keep []Camera
	for _, c := range s.cams {
		if !c.Fixed {
			keep = append(keep, c)
		}
	}
	b, err := json.MarshalIndent(keep, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
