package home

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

// Groups returns the merged objects: object id -> other technical devices.
func (s *Store) Groups() map[string][]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string][]string, len(s.d.Groups))
	for k, v := range s.d.Groups {
		out[k] = slices.Clone(v)
	}
	return out
}

// objectOf gives the object a device belongs to. Caller holds mu.
func (s *Store) objectOf(dev string) string {
	for obj, ms := range s.d.Groups {
		if slices.Contains(ms, dev) {
			return obj
		}
	}
	return dev
}

// ObjectOf gives the object a technical device is merged into (itself if none).
func (s *Store) ObjectOf(dev string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.objectOf(dev)
}

// Link merges dev into the object obj (or into the object obj already
// belongs to). If dev is itself an object, its members follow it. What the
// user set on dev (name, room, dashboard tiles, history) moves to the object
// unless the object already has it. It returns the object id.
func (s *Store) Link(obj, dev string) (string, error) {
	if obj == "" || dev == "" {
		return "", errors.New("two devices are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	obj = s.objectOf(obj)
	if s.objectOf(dev) == obj || dev == obj {
		return "", fmt.Errorf("%s is already part of %s", dev, obj)
	}
	prev := s.snapshot()
	moved := append([]string{dev}, s.d.Groups[dev]...)
	if s.d.Groups == nil {
		s.d.Groups = map[string][]string{}
	}
	delete(s.d.Groups, dev)
	for o, ms := range s.d.Groups { // dev leaves the object it was in
		if i := slices.Index(ms, dev); i >= 0 {
			if ms = slices.Delete(ms, i, i+1); len(ms) == 0 {
				delete(s.d.Groups, o)
			} else {
				s.d.Groups[o] = ms
			}
		}
	}
	s.d.Groups[obj] = append(s.d.Groups[obj], moved...)
	for _, m := range moved {
		s.moveRefs(m, obj)
	}
	s.d.NotSame = slices.DeleteFunc(s.d.NotSame, func(p [2]string) bool {
		return slices.Contains(moved, p[0]) && p[1] == obj || slices.Contains(moved, p[1]) && p[0] == obj
	})
	if err := s.save(); err != nil {
		s.restore(prev)
		return "", err
	}
	return obj, nil
}

// Unlink takes dev out of the object it was merged into; dev becomes a device
// of its own again and is no longer proposed for that object. It returns the
// object id. Unlinking the object itself dissolves it: every member goes back
// to being a device of its own.
func (s *Store) Unlink(dev string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	obj := s.objectOf(dev)
	ms, ok := s.d.Groups[obj]
	if !ok {
		return "", fmt.Errorf("%s is not merged with another device", dev)
	}
	prev := s.snapshot()
	var apart []string
	if dev == obj {
		apart = ms
		delete(s.d.Groups, obj)
	} else {
		apart = []string{dev}
		ms = slices.DeleteFunc(slices.Clone(ms), func(m string) bool { return m == dev })
		if len(ms) == 0 {
			delete(s.d.Groups, obj)
		} else {
			s.d.Groups[obj] = ms
		}
	}
	for _, m := range apart {
		s.notSame(obj, m)
	}
	if err := s.save(); err != nil {
		s.restore(prev)
		return "", err
	}
	return obj, nil
}

// SetNotSame records that two devices are different (a refused suggestion).
func (s *Store) SetNotSame(a, b string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.snapshot()
	s.notSame(a, b)
	if err := s.save(); err != nil {
		s.restore(prev)
		return err
	}
	return nil
}

// NotSame reports whether the user said two devices are different.
func (s *Store) NotSame(a, b string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Contains(s.d.NotSame, pair(a, b))
}

func pair(a, b string) [2]string {
	if b < a {
		a, b = b, a
	}
	return [2]string{a, b}
}

func (s *Store) notSame(a, b string) {
	if p := pair(a, b); !slices.Contains(s.d.NotSame, p) {
		s.d.NotSame = append(s.d.NotSame, p)
	}
}

// moveRefs gives obj what the user set on dev. Caller holds mu.
func (s *Store) moveRefs(dev, obj string) {
	if n, ok := s.d.Names[dev]; ok {
		if _, has := s.d.Names[obj]; !has {
			s.d.Names[obj] = n
		}
		delete(s.d.Names, dev)
	}
	if r, ok := s.d.Devices[dev]; ok {
		if _, has := s.d.Devices[obj]; !has {
			s.d.Devices[obj] = r
		}
		delete(s.d.Devices, dev)
	}
	for i := range s.d.Dashboard.Widgets {
		if s.d.Dashboard.Widgets[i].Dev == dev {
			s.d.Dashboard.Widgets[i].Dev = obj
		}
	}
	for p := range s.hist {
		if p.Dev == dev {
			delete(s.hist, p)
			s.hist[Point{obj, p.Attr}] = struct{}{}
		}
	}
}

type snap struct {
	d    doc
	hist map[Point]struct{}
}

// snapshot copies what Link and Unlink change, to undo a failed save. Caller holds mu.
func (s *Store) snapshot() snap {
	c := s.d
	c.Names, c.Devices = maps.Clone(s.d.Names), maps.Clone(s.d.Devices)
	c.Dashboard.Widgets = slices.Clone(s.d.Dashboard.Widgets)
	c.NotSame = slices.Clone(s.d.NotSame)
	c.Groups = map[string][]string{}
	for k, v := range s.d.Groups {
		c.Groups[k] = slices.Clone(v)
	}
	return snap{c, maps.Clone(s.hist)}
}

func (s *Store) restore(p snap) { s.d, s.hist = p.d, p.hist }
