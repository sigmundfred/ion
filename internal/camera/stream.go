package camera

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph265"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/pion/rtp"
)

// Status is what a Source reports to the bridge.
type Status struct {
	Online    bool
	Streaming bool
	Viewers   int
	Codec     string
	Width     int
	Height    int
	Err       string
}

// maxGOP bounds the frames kept since the last key frame (they let a new
// viewer start at once instead of waiting for the next key frame).
const maxGOP = 3 << 20

// Viewer receives the fragmented MP4 of a camera: the init segment, then
// moof+mdat fragments starting with a key frame. C is closed when the stream
// ends (camera lost, or its parameters changed: the player must start again).
type Viewer struct {
	C       <-chan []byte
	Codec   string
	c       chan []byte
	started bool // has had a key frame: later fragments can be decoded
}

// Source reads one camera over RTSP while it has viewers.
type Source struct {
	url      string
	grace    time.Duration
	log      *slog.Logger
	onChange func(Status)
	// client options; tests use UDP-less defaults
	transport *gortsplib.Protocol

	mu      sync.Mutex
	viewers map[*Viewer]struct{}
	cancel  context.CancelFunc // of the running reader, nil when idle
	idle    *time.Timer
	status  Status
	ready   chan struct{} // closed once the first init segment exists (per run)
	init    []byte
	gop     [][]byte // fragments since the last key frame
	gopSize int
}

// NewSource prepares a source; nothing is read until a viewer comes.
func NewSource(rtspURL string, grace time.Duration, log *slog.Logger, onChange func(Status)) *Source {
	tcp := gortsplib.ProtocolTCP // TCP: no lost packets over Wi-Fi, no UDP ports to open
	return &Source{url: rtspURL, grace: grace, log: log, onChange: onChange, transport: &tcp,
		viewers: map[*Viewer]struct{}{}}
}

// Status returns the last known status.
func (s *Source) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *Source) setStatus(f func(*Status)) {
	s.mu.Lock()
	old := s.status
	f(&s.status)
	s.status.Viewers = len(s.viewers)
	s.status.Streaming = s.cancel != nil
	st := s.status
	s.mu.Unlock()
	if st != old && s.onChange != nil {
		s.onChange(st)
	}
}

// Watch adds a viewer and starts reading the camera if needed. It waits up to
// ctx for the stream to begin. Call the returned function to leave.
func (s *Source) Watch(ctx context.Context) (*Viewer, func(), error) {
	v := &Viewer{c: make(chan []byte, 512)}
	v.C = v.c
	s.mu.Lock()
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	if s.cancel == nil {
		s.start()
	}
	ready := s.ready
	s.viewers[v] = struct{}{}
	s.mu.Unlock()
	s.setStatus(func(*Status) {})
	leave := func() { s.leave(v) }

	select {
	case <-ready:
	case <-ctx.Done():
		leave()
		return nil, nil, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.viewers[v]; !ok || s.init == nil {
		msg := s.status.Err
		if msg == "" {
			msg = "no picture"
		}
		if ok {
			delete(s.viewers, v)
			close(v.c)
		}
		return nil, nil, fmt.Errorf("camera: %s", msg)
	}
	v.Codec = s.status.Codec
	v.c <- s.init
	for _, f := range s.gop { // starts with a key frame
		select {
		case v.c <- f:
			v.started = true
		default: // GOP longer than the queue: the rest is skipped up to the next key frame
			v.started = false
		}
		if !v.started {
			break
		}
	}
	return v, leave, nil
}

func (s *Source) leave(v *Viewer) {
	s.mu.Lock()
	if _, ok := s.viewers[v]; ok {
		delete(s.viewers, v)
		close(v.c)
	}
	if len(s.viewers) == 0 && s.cancel != nil && s.idle == nil {
		s.idle = time.AfterFunc(s.grace, s.stopIfIdle)
	}
	s.mu.Unlock()
	s.setStatus(func(*Status) {})
}

func (s *Source) stopIfIdle() {
	s.mu.Lock()
	if len(s.viewers) == 0 && s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.idle = nil
	s.mu.Unlock()
	s.setStatus(func(*Status) {})
}

// Close stops reading and ends every viewer.
func (s *Source) Close() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	for v := range s.viewers {
		delete(s.viewers, v)
		close(v.c)
	}
	s.mu.Unlock()
}

// start launches the reader; s.mu is held.
func (s *Source) start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.ready = make(chan struct{})
	s.init, s.gop, s.gopSize = nil, nil, 0
	ready := s.ready
	go s.run(ctx, ready)
}

// run reads the camera, reconnecting after errors, until ctx ends.
func (s *Source) run(ctx context.Context, ready chan struct{}) {
	var once sync.Once
	markReady := func() { once.Do(func() { close(ready) }) }
	defer markReady()
	for wait := time.Second; ctx.Err() == nil; wait = min(wait*2, 30*time.Second) {
		err := s.read(ctx, markReady)
		if ctx.Err() != nil {
			return
		}
		s.log.Warn("camera stream lost", "url", Redacted(s.url), "err", err)
		s.setStatus(func(st *Status) { st.Online, st.Err = false, errString(err) })
		markReady() // viewers waiting for the first picture get the error
		s.endViewers()
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		s.mu.Lock()
		empty := len(s.viewers) == 0
		if empty && s.cancel != nil {
			s.cancel()
			s.cancel = nil
		}
		s.mu.Unlock()
		if empty {
			s.setStatus(func(*Status) {})
			return
		}
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// endViewers closes every viewer (stream lost or parameters changed).
func (s *Source) endViewers() {
	s.mu.Lock()
	for v := range s.viewers {
		delete(s.viewers, v)
		close(v.c)
	}
	s.init, s.gop, s.gopSize = nil, nil, 0
	s.mu.Unlock()
}

// broadcast sends a fragment to every viewer; a viewer too slow to follow is dropped.
func (s *Source) broadcast(frag []byte, key bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key {
		s.gop, s.gopSize = s.gop[:0], 0
	}
	switch {
	case !key && len(s.gop) == 0: // no key frame kept: a new viewer waits for the next one
	case s.gopSize+len(frag) > maxGOP:
		s.gop, s.gopSize = nil, 0
	default:
		s.gop = append(s.gop, frag)
		s.gopSize += len(frag)
	}
	for v := range s.viewers {
		if !v.started {
			if !key {
				continue
			}
			v.started = true
		}
		select {
		case v.c <- frag:
		default:
			s.log.Debug("camera viewer too slow, dropped")
			delete(s.viewers, v)
			close(v.c)
		}
	}
}

// track is the video track found in the camera's description.
type track struct {
	medi  *description.Media
	forma format.Format
	p     params
}

func findTrack(desc *description.Session) (*track, error) {
	var f264 *format.H264
	if m := desc.FindFormat(&f264); m != nil {
		sps, pps := f264.SafeParams()
		return &track{medi: m, forma: f264, p: params{sps: sps, pps: pps}}, nil
	}
	var f265 *format.H265
	if m := desc.FindFormat(&f265); m != nil {
		vps, sps, pps := f265.SafeParams()
		return &track{medi: m, forma: f265, p: params{h265: true, vps: vps, sps: sps, pps: pps}}, nil
	}
	return nil, errors.New("no H.264 or H.265 video in the stream (MJPEG and others need transcoding)")
}

// Probe asks the camera for its description without playing it: it tells
// whether the camera answers and, most often, its codec and picture size.
func Probe(ctx context.Context, rtspURL string) (Status, error) {
	u, err := base.ParseURL(rtspURL)
	if err != nil {
		return Status{}, err
	}
	c := gortsplib.Client{Scheme: u.Scheme, Host: u.Host, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	if err := c.Start(); err != nil {
		return Status{}, err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, c.Close)
	defer stop()
	desc, _, err := c.Describe(u)
	if err != nil {
		return Status{}, err
	}
	tr, err := findTrack(desc)
	if err != nil {
		return Status{Online: true, Err: err.Error()}, err
	}
	st := Status{Online: true}
	if tr.p.ready() {
		st.Codec, st.Width, st.Height, _ = tr.p.info()
	}
	return st, nil
}

// read plays the camera once, until an error or ctx ends.
func (s *Source) read(ctx context.Context, markReady func()) error {
	u, err := base.ParseURL(s.url)
	if err != nil {
		return err
	}
	c := gortsplib.Client{Scheme: u.Scheme, Host: u.Host, Protocol: s.transport,
		ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	if err := c.Start(); err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, c.Close)
	defer stop()

	desc, _, err := c.Describe(u)
	if err != nil {
		return err
	}
	tr, err := findTrack(desc)
	if err != nil {
		return err
	}
	if _, err := c.Setup(desc.BaseURL, tr.medi, 0, 0); err != nil {
		return err
	}

	var decode func(*rtp.Packet) ([][]byte, error)
	var dtsOf func([][]byte, int64) (int64, error)
	switch f := tr.forma.(type) {
	case *format.H264:
		d, err := f.CreateDecoder()
		if err != nil {
			return err
		}
		decode = d.Decode
		var ex *h264.DTSExtractor
		dtsOf = func(au [][]byte, pts int64) (int64, error) {
			if ex == nil {
				if !h264.IsRandomAccess(au) {
					return 0, errNotYet
				}
				ex = &h264.DTSExtractor{}
				ex.Initialize()
			}
			return ex.Extract(au, pts)
		}
	case *format.H265:
		d, err := f.CreateDecoder()
		if err != nil {
			return err
		}
		decode = d.Decode
		var ex *h265.DTSExtractor
		dtsOf = func(au [][]byte, pts int64) (int64, error) {
			if ex == nil {
				if !h265.IsRandomAccess(au) {
					return 0, errNotYet
				}
				ex = &h265.DTSExtractor{}
				ex.Initialize()
			}
			return ex.Extract(au, pts)
		}
	}

	p := tr.p
	var fr fragmenter
	fatal := make(chan error, 1)
	fail := func(err error) {
		select {
		case fatal <- err:
		default:
		}
	}
	c.OnPacketRTP(tr.medi, tr.forma, func(pkt *rtp.Packet) {
		pts, ok := c.PacketPTS(tr.medi, pkt)
		if !ok {
			return
		}
		au, err := decode(pkt)
		if err != nil {
			if !errors.Is(err, rtph264.ErrMorePacketsNeeded) && !errors.Is(err, rtph264.ErrNonStartingPacketAndNoPrevious) &&
				!errors.Is(err, rtph265.ErrMorePacketsNeeded) && !errors.Is(err, rtph265.ErrNonStartingPacketAndNoPrevious) {
				s.log.Debug("camera rtp", "err", err)
			}
			return
		}
		had := p.ready()
		if p.update(au) && had {
			fail(errors.New("stream parameters changed"))
			return
		}
		if !p.ready() {
			return
		}
		if !had || s.initMissing() {
			if err := s.publishInit(p); err != nil {
				fail(err)
				return
			}
			markReady()
		}
		dts, err := dtsOf(au, pts)
		if err != nil {
			if !errors.Is(err, errNotYet) {
				s.log.Debug("camera dts", "err", err)
			}
			return
		}
		frag, key, err := fr.push(p.h265, au, pts, dts)
		if err != nil {
			s.log.Debug("camera mux", "err", err)
			return
		}
		if frag != nil {
			s.broadcast(frag, key)
		}
	})
	// p is only touched by the packet callback from here on: the init segment
	// is published with the first access unit.
	if _, err := c.Play(nil); err != nil {
		return err
	}
	s.log.Info("camera streaming", "url", Redacted(s.url))
	go func() { fail(c.Wait()) }()
	select {
	case err := <-fatal:
		return err
	case <-ctx.Done():
		return nil
	}
}

var errNotYet = errors.New("waiting for a key frame")

func (s *Source) initMissing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.init == nil
}

func (s *Source) publishInit(p params) error {
	codec, w, h, err := p.info()
	if err != nil {
		return fmt.Errorf("SPS: %w", err)
	}
	seg, err := p.initSegment()
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.init = seg
	s.mu.Unlock()
	s.setStatus(func(st *Status) {
		st.Online, st.Err, st.Codec, st.Width, st.Height = true, "", codec, w, h
	})
	return nil
}
