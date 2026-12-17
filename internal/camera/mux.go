package camera

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4/seekablebuffer"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4"
)

// clockRate is the RTP clock of H.264/H.265, used as the MP4 time scale.
const clockRate = 90000

// params are the parameter sets of the video track.
type params struct {
	h265          bool
	vps, sps, pps []byte
}

func (p params) ready() bool {
	return len(p.sps) > 0 && len(p.pps) > 0 && (!p.h265 || len(p.vps) > 0)
}

func (p params) equal(o params) bool {
	return p.h265 == o.h265 && bytes.Equal(p.vps, o.vps) && bytes.Equal(p.sps, o.sps) && bytes.Equal(p.pps, o.pps)
}

// update takes the parameter sets carried in the stream; it reports a change.
func (p *params) update(au [][]byte) bool {
	changed := false
	set := func(dst *[]byte, n []byte) {
		if !bytes.Equal(*dst, n) {
			*dst = bytes.Clone(n)
			changed = true
		}
	}
	for _, n := range au {
		if len(n) == 0 {
			continue
		}
		if p.h265 {
			if len(n) < 2 {
				continue
			}
			switch h265.NALUType((n[0] >> 1) & 0x3f) {
			case h265.NALUType_VPS_NUT:
				set(&p.vps, n)
			case h265.NALUType_SPS_NUT:
				set(&p.sps, n)
			case h265.NALUType_PPS_NUT:
				set(&p.pps, n)
			}
			continue
		}
		switch h264.NALUType(n[0] & 0x1f) {
		case h264.NALUTypeSPS:
			set(&p.sps, n)
		case h264.NALUTypePPS:
			set(&p.pps, n)
		}
	}
	return changed
}

// info returns the MSE codec string and the picture size.
func (p params) info() (codec string, w, h int, err error) {
	if p.h265 {
		var s h265.SPS
		if err := s.Unmarshal(p.sps); err != nil {
			return "", 0, 0, err
		}
		return hevcCodec(s.ProfileTierLevel), s.Width(), s.Height(), nil
	}
	var s h264.SPS
	if err := s.Unmarshal(p.sps); err != nil {
		return "", 0, 0, err
	}
	if len(p.sps) < 4 {
		return "", 0, 0, fmt.Errorf("short SPS")
	}
	return fmt.Sprintf("avc1.%02x%02x%02x", p.sps[1], p.sps[2], p.sps[3]), s.Width(), s.Height(), nil
}

// hevcCodec builds the RFC 6381 codec string of an H.265 stream (ISO 14496-15, annex E).
func hevcCodec(t h265.SPS_ProfileTierLevel) string {
	var b strings.Builder
	b.WriteString("hvc1.")
	if t.GeneralProfileSpace > 0 {
		b.WriteByte('A' + t.GeneralProfileSpace - 1)
	}
	fmt.Fprintf(&b, "%d.", t.GeneralProfileIdc)
	var compat uint32
	for i, f := range t.GeneralProfileCompatibilityFlag {
		if f {
			compat |= 1 << i // flag 0 first in the stream: reversed bit order
		}
	}
	fmt.Fprintf(&b, "%X.", compat)
	if t.GeneralTierFlag != 0 {
		b.WriteByte('H')
	} else {
		b.WriteByte('L')
	}
	fmt.Fprintf(&b, "%d", t.GeneralLevelIdc)
	var c byte
	for i, f := range []bool{t.GeneralProgressiveSourceFlag, t.GeneralInterlacedSourceFlag, t.GeneralNonPackedConstraintFlag, t.GeneralFrameOnlyConstraintFlag} {
		if f {
			c |= 0x80 >> i
		}
	}
	if c != 0 {
		fmt.Fprintf(&b, ".%X", c)
	}
	return b.String()
}

// initSegment returns the ftyp+moov of a single video track.
func (p params) initSegment() ([]byte, error) {
	var codec mp4.Codec
	if p.h265 {
		codec = &mp4.CodecH265{VPS: p.vps, SPS: p.sps, PPS: p.pps}
	} else {
		codec = &mp4.CodecH264{SPS: p.sps, PPS: p.pps}
	}
	in := fmp4.Init{Tracks: []*fmp4.InitTrack{{ID: 1, TimeScale: clockRate, Codec: codec}}}
	var buf seekablebuffer.Buffer
	if err := in.Marshal(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// sample is an access unit waiting for the next one, which gives its duration.
type sample struct {
	dts, pts int64
	key      bool
	payload  []byte // AVCC
}

// fragmenter turns access units into one moof+mdat per frame. A frame is
// written when the next one arrives (its duration is the DTS difference),
// which delays the picture by one frame only.
type fragmenter struct {
	seq     uint32
	pending *sample
	base    int64 // DTS of the first frame: MP4 times start at 0
}

func randomAccess(h265Stream bool, au [][]byte) bool {
	if h265Stream {
		return h265.IsRandomAccess(au)
	}
	return h264.IsRandomAccess(au)
}

// push adds an access unit; it returns the fragment of the previous one, if any.
func (f *fragmenter) push(h265Stream bool, au [][]byte, pts, dts int64) (frag []byte, key bool, err error) {
	payload, err := h264.AVCC(au).Marshal() // same length-prefixed layout for H.265
	if err != nil {
		return nil, false, err
	}
	s := &sample{dts: dts, pts: pts, key: randomAccess(h265Stream, au), payload: payload}
	prev := f.pending
	f.pending = s
	if prev == nil {
		f.base = dts
		return nil, false, nil
	}
	d := s.dts - prev.dts
	if d <= 0 || d > 10*clockRate {
		d = clockRate / 25
	}
	f.seq++
	part := fmp4.Part{SequenceNumber: f.seq, Tracks: []*fmp4.PartTrack{{
		ID:       1,
		BaseTime: uint64(max(prev.dts-f.base, 0)),
		Samples: []*fmp4.Sample{{
			Duration:        uint32(d),
			PTSOffset:       int32(prev.pts - prev.dts),
			IsNonSyncSample: !prev.key,
			Payload:         prev.payload,
		}},
	}}}
	var buf seekablebuffer.Buffer
	if err := part.Marshal(&buf); err != nil {
		return nil, false, err
	}
	return buf.Bytes(), prev.key, nil
}
