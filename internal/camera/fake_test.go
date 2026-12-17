package camera

import (
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
)

// fakeCamera is an RTSP server playing testdata/cam.h264 (160x120, 10 fps,
// key frame every 10 frames) in a loop, faster than real time.
type fakeCamera struct {
	URL    string
	server *gortsplib.Server
	stream *gortsplib.ServerStream

	mu       sync.Mutex
	sessions int // PLAY sessions open
	plays    int // PLAY requests so far
}

func (f *fakeCamera) OnDescribe(*gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, f.stream, nil
}

func (f *fakeCamera) OnSetup(*gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, f.stream, nil
}

func (f *fakeCamera) OnPlay(*gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	f.mu.Lock()
	f.plays++
	f.mu.Unlock()
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func (f *fakeCamera) OnSessionOpen(*gortsplib.ServerHandlerOnSessionOpenCtx) {
	f.mu.Lock()
	f.sessions++
	f.mu.Unlock()
}

func (f *fakeCamera) OnSessionClose(*gortsplib.ServerHandlerOnSessionCloseCtx) {
	f.mu.Lock()
	f.sessions--
	f.mu.Unlock()
}

func (f *fakeCamera) counts() (sessions, plays int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions, f.plays
}

// newFakeCamera starts the server; inSDP puts SPS/PPS in the description
// (some cameras only send them in the stream).
func newFakeCamera(t *testing.T, inSDP bool) *fakeCamera {
	t.Helper()
	raw, err := os.ReadFile("testdata/cam.h264")
	if err != nil {
		t.Fatal(err)
	}
	var nalus h264.AnnexB
	if err := nalus.Unmarshal(raw); err != nil {
		t.Fatal(err)
	}
	// group NAL units into access units: a new one starts at each SPS or slice after a slice
	var aus [][][]byte
	var cur [][]byte
	var sps, pps []byte
	slice := false
	for _, n := range nalus {
		typ := h264.NALUType(n[0] & 0x1f)
		switch typ {
		case h264.NALUTypeSPS:
			sps = n
		case h264.NALUTypePPS:
			pps = n
		}
		isSlice := typ == h264.NALUTypeIDR || typ == h264.NALUTypeNonIDR
		if (typ == h264.NALUTypeSPS || isSlice) && slice {
			aus = append(aus, cur)
			cur, slice = nil, false
		}
		cur = append(cur, n)
		slice = slice || isSlice
	}
	aus = append(aus, cur)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	f := &fakeCamera{URL: "rtsp://" + addr + "/stream"}
	forma := &format.H264{PayloadTyp: 96, PacketizationMode: 1}
	if inSDP {
		forma.SPS, forma.PPS = sps, pps
	}
	f.server = &gortsplib.Server{Handler: f, RTSPAddress: addr}
	if err := f.server.Start(); err != nil {
		t.Fatal(err)
	}
	desc := &description.Session{Medias: []*description.Media{{Type: description.MediaTypeVideo, Formats: []format.Format{forma}}}}
	f.stream = &gortsplib.ServerStream{Server: f.server, Desc: desc}
	if err := f.stream.Initialize(); err != nil {
		t.Fatal(err)
	}
	enc, err := forma.CreateEncoder()
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var ts uint32
		tick := time.NewTicker(10 * time.Millisecond) // 100 frames/s of a 10 fps stream
		defer tick.Stop()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			pkts, err := enc.Encode(aus[i%len(aus)])
			if err != nil {
				return
			}
			for _, p := range pkts {
				p.Timestamp = ts
				_ = f.stream.WritePacketRTP(desc.Medias[0], p)
			}
			ts += clockRate / 10
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
		f.stream.Close()
		f.server.Close()
	})
	return f
}
