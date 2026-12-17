package esphome

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

// A small protobuf (proto3) codec driven by struct tags, enough for the
// ESPHome native API. It avoids the generated code and the runtime of
// google.golang.org/protobuf, which would weigh more than the whole connector.
//
// Tag syntax: `pb:"N"` or `pb:"N,opt"` where opt is
//
//	fixed  uint32 encoded as fixed32 (entity keys, epoch seconds)
//	zigzag int32 encoded as sint32
//
// Supported Go types: bool, int32, uint32, float32, string, []byte, nested
// structs (by value or pointer), and slices of all of these. Repeated scalars
// are written packed and read packed or not.

const (
	wireVarint = 0
	wire64     = 1
	wireBytes  = 2
	wire32     = 5
)

type pbField struct {
	num    uint64
	index  int
	fixed  bool
	zigzag bool
}

var pbCache sync.Map // reflect.Type -> []pbField

func pbFields(t reflect.Type) []pbField {
	if v, ok := pbCache.Load(t); ok {
		return v.([]pbField)
	}
	var out []pbField
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("pb")
		if tag == "" {
			continue
		}
		parts := strings.Split(tag, ",")
		n, err := strconv.ParseUint(parts[0], 10, 32)
		if err != nil {
			panic(fmt.Sprintf("esphome: bad pb tag %q on %s.%s", tag, t.Name(), t.Field(i).Name))
		}
		f := pbField{num: n, index: i}
		for _, o := range parts[1:] {
			switch o {
			case "fixed":
				f.fixed = true
			case "zigzag":
				f.zigzag = true
			}
		}
		out = append(out, f)
	}
	pbCache.Store(t, out)
	return out
}

// Marshal encodes a struct pointer (or struct) to protobuf.
func Marshal(m any) []byte {
	v := reflect.Indirect(reflect.ValueOf(m))
	return appendMessage(nil, v)
}

func appendMessage(b []byte, v reflect.Value) []byte {
	for _, f := range pbFields(v.Type()) {
		b = appendField(b, f, v.Field(f.index))
	}
	return b
}

func appendTag(b []byte, num uint64, wt int) []byte {
	return binary.AppendUvarint(b, num<<3|uint64(wt))
}

func appendField(b []byte, f pbField, fv reflect.Value) []byte {
	switch fv.Kind() {
	case reflect.Bool:
		if fv.Bool() {
			b = appendTag(b, f.num, wireVarint)
			b = append(b, 1)
		}
	case reflect.Int32:
		if x := fv.Int(); x != 0 {
			b = appendTag(b, f.num, wireVarint)
			b = appendInt(b, f, x)
		}
	case reflect.Uint32:
		if x := fv.Uint(); x != 0 {
			if f.fixed {
				b = appendTag(b, f.num, wire32)
				b = binary.LittleEndian.AppendUint32(b, uint32(x))
			} else {
				b = appendTag(b, f.num, wireVarint)
				b = binary.AppendUvarint(b, x)
			}
		}
	case reflect.Float32:
		if x := fv.Float(); x != 0 {
			b = appendTag(b, f.num, wire32)
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(float32(x)))
		}
	case reflect.String:
		if s := fv.String(); s != "" {
			b = appendTag(b, f.num, wireBytes)
			b = binary.AppendUvarint(b, uint64(len(s)))
			b = append(b, s...)
		}
	case reflect.Struct:
		sub := appendMessage(nil, fv)
		b = appendTag(b, f.num, wireBytes)
		b = binary.AppendUvarint(b, uint64(len(sub)))
		b = append(b, sub...)
	case reflect.Pointer:
		if !fv.IsNil() {
			b = appendField(b, f, fv.Elem())
		}
	case reflect.Slice:
		if fv.Len() == 0 {
			return b
		}
		switch fv.Type().Elem().Kind() {
		case reflect.Uint8: // bytes
			b = appendTag(b, f.num, wireBytes)
			b = binary.AppendUvarint(b, uint64(fv.Len()))
			b = append(b, fv.Bytes()...)
		case reflect.String, reflect.Struct:
			for i := 0; i < fv.Len(); i++ {
				e := fv.Index(i)
				if e.Kind() == reflect.String {
					b = appendTag(b, f.num, wireBytes)
					b = binary.AppendUvarint(b, uint64(e.Len()))
					b = append(b, e.String()...)
				} else {
					sub := appendMessage(nil, e)
					b = appendTag(b, f.num, wireBytes)
					b = binary.AppendUvarint(b, uint64(len(sub)))
					b = append(b, sub...)
				}
			}
		default: // packed scalars
			var p []byte
			for i := 0; i < fv.Len(); i++ {
				e := fv.Index(i)
				switch e.Kind() {
				case reflect.Bool:
					if e.Bool() {
						p = append(p, 1)
					} else {
						p = append(p, 0)
					}
				case reflect.Int32:
					p = appendInt(p, f, e.Int())
				case reflect.Uint32:
					if f.fixed {
						p = binary.LittleEndian.AppendUint32(p, uint32(e.Uint()))
					} else {
						p = binary.AppendUvarint(p, e.Uint())
					}
				case reflect.Float32:
					p = binary.LittleEndian.AppendUint32(p, math.Float32bits(float32(e.Float())))
				}
			}
			b = appendTag(b, f.num, wireBytes)
			b = binary.AppendUvarint(b, uint64(len(p)))
			b = append(b, p...)
		}
	}
	return b
}

func appendInt(b []byte, f pbField, x int64) []byte {
	if f.zigzag {
		return binary.AppendUvarint(b, uint64((x<<1)^(x>>63)))
	}
	return binary.AppendUvarint(b, uint64(x)) // negative int32: 10 bytes, sign-extended
}

var errTruncated = errors.New("protobuf: truncated message")

// Unmarshal decodes protobuf into a struct pointer. Unknown fields are skipped.
func Unmarshal(b []byte, m any) error {
	return decodeMessage(b, reflect.ValueOf(m).Elem())
}

func decodeMessage(b []byte, v reflect.Value) error {
	fields := pbFields(v.Type())
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return errTruncated
		}
		b = b[n:]
		num, wt := key>>3, int(key&7)
		var raw []byte    // wireBytes payload
		var scalar uint64 // varint / fixed value
		switch wt {
		case wireVarint:
			scalar, n = binary.Uvarint(b)
			if n <= 0 {
				return errTruncated
			}
			b = b[n:]
		case wire64:
			if len(b) < 8 {
				return errTruncated
			}
			scalar = binary.LittleEndian.Uint64(b)
			b = b[8:]
		case wire32:
			if len(b) < 4 {
				return errTruncated
			}
			scalar = uint64(binary.LittleEndian.Uint32(b))
			b = b[4:]
		case wireBytes:
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return errTruncated
			}
			raw = b[n : n+int(l)]
			b = b[n+int(l):]
		default:
			return fmt.Errorf("protobuf: unsupported wire type %d", wt)
		}
		var f *pbField
		for i := range fields {
			if fields[i].num == num {
				f = &fields[i]
				break
			}
		}
		if f == nil {
			continue
		}
		if err := setField(v.Field(f.index), *f, wt, scalar, raw); err != nil {
			return fmt.Errorf("field %d: %w", num, err)
		}
	}
	return nil
}

func setScalar(fv reflect.Value, f pbField, scalar uint64) {
	switch fv.Kind() {
	case reflect.Bool:
		fv.SetBool(scalar != 0)
	case reflect.Int32:
		if f.zigzag {
			fv.SetInt(int64(int32(uint32(scalar>>1) ^ -uint32(scalar&1))))
		} else {
			fv.SetInt(int64(int32(scalar)))
		}
	case reflect.Uint32:
		fv.SetUint(uint64(uint32(scalar)))
	case reflect.Float32:
		fv.SetFloat(float64(math.Float32frombits(uint32(scalar))))
	}
}

func setField(fv reflect.Value, f pbField, wt int, scalar uint64, raw []byte) error {
	switch fv.Kind() {
	case reflect.Bool, reflect.Int32, reflect.Uint32, reflect.Float32:
		if wt == wireBytes {
			return errors.New("bytes for a scalar field")
		}
		setScalar(fv, f, scalar)
	case reflect.String:
		fv.SetString(string(raw))
	case reflect.Struct:
		return decodeMessage(raw, fv)
	case reflect.Pointer:
		if fv.IsNil() {
			fv.Set(reflect.New(fv.Type().Elem()))
		}
		return setField(fv.Elem(), f, wt, scalar, raw)
	case reflect.Slice:
		et := fv.Type().Elem()
		switch et.Kind() {
		case reflect.Uint8:
			fv.SetBytes(append([]byte(nil), raw...))
		case reflect.String:
			fv.Set(reflect.Append(fv, reflect.ValueOf(string(raw))))
		case reflect.Struct:
			e := reflect.New(et).Elem()
			if err := decodeMessage(raw, e); err != nil {
				return err
			}
			fv.Set(reflect.Append(fv, e))
		default:
			if wt != wireBytes { // unpacked element
				e := reflect.New(et).Elem()
				setScalar(e, f, scalar)
				fv.Set(reflect.Append(fv, e))
				return nil
			}
			for len(raw) > 0 { // packed
				e := reflect.New(et).Elem()
				switch {
				case et.Kind() == reflect.Float32 || (et.Kind() == reflect.Uint32 && f.fixed):
					if len(raw) < 4 {
						return errTruncated
					}
					setScalar(e, f, uint64(binary.LittleEndian.Uint32(raw)))
					raw = raw[4:]
				default:
					x, n := binary.Uvarint(raw)
					if n <= 0 {
						return errTruncated
					}
					setScalar(e, f, x)
					raw = raw[n:]
				}
				fv.Set(reflect.Append(fv, e))
			}
		}
	}
	return nil
}
