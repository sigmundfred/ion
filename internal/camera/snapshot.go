package camera

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// maxJPEG bounds a still image.
const maxJPEG = 8 << 20

// Snapshotter returns a camera's still image, kept for a short while so that
// several dashboards do not each make the camera (or ffmpeg) work.
type Snapshotter struct {
	Cache  time.Duration // default 5 s
	FFmpeg string        // path of ffmpeg, used when the camera has no snapshot URL; empty = none
	HTTP   *http.Client

	mu    sync.Mutex
	cache map[string]cached
	busy  map[string]*call
}

type cached struct {
	at  time.Time
	img []byte
}

type call struct {
	done chan struct{}
	img  []byte
	err  error
}

// CanSnapshot tells whether a still image can be served for c.
func (s *Snapshotter) CanSnapshot(c Camera) bool { return c.Snapshot != "" || s.FFmpeg != "" }

// Get returns a JPEG of c.
func (s *Snapshotter) Get(ctx context.Context, c Camera) ([]byte, error) {
	ttl := s.Cache
	if ttl <= 0 {
		ttl = 5 * time.Second
	}
	s.mu.Lock()
	if s.cache == nil {
		s.cache, s.busy = map[string]cached{}, map[string]*call{}
	}
	if e, ok := s.cache[c.ID]; ok && time.Since(e.at) < ttl {
		s.mu.Unlock()
		return e.img, nil
	}
	if cl, ok := s.busy[c.ID]; ok { // one request to the camera at a time
		s.mu.Unlock()
		select {
		case <-cl.done:
			return cl.img, cl.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	cl := &call{done: make(chan struct{})}
	s.busy[c.ID] = cl
	s.mu.Unlock()

	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	cl.img, cl.err = s.fetch(fctx, c)
	cancel()
	s.mu.Lock()
	delete(s.busy, c.ID)
	if cl.err == nil {
		s.cache[c.ID] = cached{at: time.Now(), img: cl.img}
	}
	s.mu.Unlock()
	close(cl.done)
	return cl.img, cl.err
}

// Forget drops the cached image of a camera.
func (s *Snapshotter) Forget(id string) {
	s.mu.Lock()
	delete(s.cache, id)
	s.mu.Unlock()
}

func (s *Snapshotter) fetch(ctx context.Context, c Camera) ([]byte, error) {
	if c.Snapshot != "" {
		img, err := s.fetchHTTP(ctx, c)
		if err == nil || s.FFmpeg == "" {
			return img, err
		}
	}
	if s.FFmpeg == "" {
		return nil, errors.New("no snapshot URL and no ffmpeg")
	}
	return s.fetchFFmpeg(ctx, c)
}

// fetchHTTP reads the camera's snapshot URL, with basic or digest authentication.
func (s *Snapshotter) fetchHTTP(ctx context.Context, c Camera) ([]byte, error) {
	cli := s.HTTP
	if cli == nil {
		cli = http.DefaultClient
	}
	user, pass := c.User, c.Password
	if u, err := url.Parse(c.Snapshot); err == nil && u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}
	get := func(auth string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Snapshot, nil)
		if err != nil {
			return nil, err
		}
		req.URL.User = nil
		if auth != "" {
			req.Header.Set("Authorization", auth)
		} else if user != "" {
			req.SetBasicAuth(user, pass)
		}
		return cli.Do(req)
	}
	res, err := get("")
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusUnauthorized && user != "" {
		ch := res.Header.Get("WWW-Authenticate")
		res.Body.Close()
		if !strings.HasPrefix(strings.ToLower(ch), "digest ") {
			return nil, errors.New("snapshot: authentication refused")
		}
		req, _ := http.NewRequest(http.MethodGet, c.Snapshot, nil)
		if res, err = get(digestAuth(ch, user, pass, http.MethodGet, req.URL.RequestURI())); err != nil {
			return nil, err
		}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("snapshot: HTTP %d", res.StatusCode)
	}
	img, err := io.ReadAll(io.LimitReader(res.Body, maxJPEG))
	if err != nil {
		return nil, err
	}
	if !isJPEG(img) {
		return nil, errors.New("snapshot: not a JPEG image")
	}
	return img, nil
}

func isJPEG(b []byte) bool { return len(b) > 3 && b[0] == 0xff && b[1] == 0xd8 }

// digestAuth answers an HTTP digest challenge (RFC 7616, MD5, qop=auth or none).
func digestAuth(challenge, user, pass, method, uri string) string {
	p := map[string]string{}
	for _, kv := range splitParams(challenge[len("digest "):]) {
		k, v, _ := strings.Cut(kv, "=")
		p[strings.ToLower(strings.TrimSpace(k))] = strings.Trim(strings.TrimSpace(v), `"`)
	}
	h := func(s string) string { x := md5.Sum([]byte(s)); return hex.EncodeToString(x[:]) }
	ha1 := h(user + ":" + p["realm"] + ":" + pass)
	ha2 := h(method + ":" + uri)
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	cnonce := hex.EncodeToString(b)
	var resp, extra string
	if qop := p["qop"]; qop != "" {
		resp = h(ha1 + ":" + p["nonce"] + ":00000001:" + cnonce + ":auth:" + ha2)
		extra = fmt.Sprintf(`, qop=auth, nc=00000001, cnonce="%s"`, cnonce)
	} else {
		resp = h(ha1 + ":" + p["nonce"] + ":" + ha2)
	}
	out := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s"%s`, user, p["realm"], p["nonce"], uri, resp, extra)
	if p["opaque"] != "" {
		out += fmt.Sprintf(`, opaque="%s"`, p["opaque"])
	}
	if p["algorithm"] != "" {
		out += ", algorithm=" + p["algorithm"]
	}
	return out
}

// splitParams splits a challenge on the commas outside quotes.
func splitParams(s string) []string {
	var out []string
	q, start := false, 0
	for i, r := range s {
		switch r {
		case '"':
			q = !q
		case ',':
			if !q {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// fetchFFmpeg decodes one picture of the stream with ffmpeg. It costs a few
// hundred ms of CPU on a small board, only when a still is asked for.
func (s *Snapshotter) fetchFFmpeg(ctx context.Context, c Camera) ([]byte, error) {
	cmd := exec.CommandContext(ctx, s.FFmpeg, "-nostdin", "-loglevel", "error",
		"-rtsp_transport", "tcp", "-i", c.RTSPURL(),
		"-frames:v", "1", "-q:v", "5", "-f", "image2", "-c:v", "mjpeg", "pipe:1")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if c.Password != "" {
			msg = strings.ReplaceAll(msg, c.Password, "xxxxx")
		}
		return nil, fmt.Errorf("ffmpeg: %v %s", err, msg)
	}
	if !isJPEG(out.Bytes()) {
		return nil, errors.New("ffmpeg: no picture")
	}
	return out.Bytes(), nil
}
