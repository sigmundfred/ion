package tuya

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// DPSpec describes a data point (its "values" field is a JSON string).
type DPSpec struct {
	Code   string `json:"code"`
	Type   string `json:"type"` // Boolean, Integer, Enum, Json, String, Bitmap, Raw
	Values string `json:"values"`

	parsed bool
	min    float64
	max    float64
	scale  int
	step   float64
	unit   string
	rng    []string
	sMax   float64 // colour data: saturation maximum
	vMax   float64 // colour data: value maximum
}

// Spec is a device specification.
type Spec struct {
	Category  string   `json:"category"`
	Functions []DPSpec `json:"functions"`
	Status    []DPSpec `json:"status"`
}

func (d *DPSpec) parse() *DPSpec {
	if d.parsed {
		return d
	}
	d.parsed = true
	var v struct {
		Min, Max, Step *float64
		Scale          *float64
		Unit           string
		Range          []string
		S, V           *struct{ Max float64 }
	}
	if json.Unmarshal([]byte(d.Values), &v) == nil {
		if v.Min != nil {
			d.min = *v.Min
		}
		if v.Max != nil {
			d.max = *v.Max
		}
		if v.Scale != nil {
			d.scale = int(*v.Scale)
		}
		if v.Step != nil {
			d.step = *v.Step
		}
		d.unit, d.rng = v.Unit, v.Range
		if v.S != nil {
			d.sMax = v.S.Max
		}
		if v.V != nil {
			d.vMax = v.V.Max
		}
	}
	return d
}

func (d *DPSpec) factor() float64 { return math.Pow10(d.parse().scale) }

// real converts a raw Integer value to its real value (raw / 10^scale).
func (d *DPSpec) real(raw any) (float64, bool) {
	n, ok := num(raw)
	if !ok {
		return 0, false
	}
	return n / d.factor(), true
}

// rawInt converts a real value to the raw Integer, clamped to the range.
func (d *DPSpec) rawInt(x float64) int64 {
	d.parse()
	r := math.Round(x * d.factor())
	if d.max > d.min {
		r = math.Max(d.min, math.Min(d.max, r))
	}
	return int64(r)
}

func (d *DPSpec) hasValue(vals ...string) string {
	for _, want := range vals {
		for _, r := range d.parse().rng {
			if strings.EqualFold(r, want) {
				return r
			}
		}
	}
	return ""
}

// num converts JSON numbers (and numeric strings) to float64.
func num(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

func boolOf(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		b, err := strconv.ParseBool(x)
		return b, err == nil
	}
	return false, false
}

func strOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}
