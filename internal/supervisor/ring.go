package supervisor

import (
	"bytes"
	"sync"
)

// ring keeps the last lines written to it (a connector's stdout and stderr).
type ring struct {
	mu      sync.Mutex
	max     int
	buf     []string
	partial []byte
}

func newRing(max int) *ring { return &ring{max: max} }

func (r *ring) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(b)
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			r.partial = append(r.partial, b...)
			if len(r.partial) > 4096 { // a line that never ends
				r.addLocked(string(r.partial))
				r.partial = nil
			}
			break
		}
		r.addLocked(string(append(r.partial, b[:i]...)))
		r.partial = nil
		b = b[i+1:]
	}
	return n, nil
}

// mark adds a line written by the supervisor itself.
func (r *ring) mark(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.partial) > 0 {
		r.addLocked(string(r.partial))
		r.partial = nil
	}
	r.addLocked(line)
}

func (r *ring) addLocked(line string) {
	r.buf = append(r.buf, line)
	if len(r.buf) > r.max {
		r.buf = append(r.buf[:0], r.buf[len(r.buf)-r.max:]...)
	}
}

func (r *ring) lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.buf), len(r.buf)+1)
	copy(out, r.buf)
	if len(r.partial) > 0 {
		out = append(out, string(r.partial))
	}
	return out
}
