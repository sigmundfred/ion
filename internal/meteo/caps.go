package meteo

import "github.com/sigmundfred/ion/pkg/protocol"

func ptr(v float64) *float64 { return &v }

var (
	tStr   = protocol.TypeDecl{Type: "string"}
	tBool  = protocol.TypeDecl{Type: "bool"}
	tTemp  = protocol.TypeDecl{Type: "float", Unit: "°C"}
	tMM    = protocol.TypeDecl{Type: "float", Unit: "mm", Min: ptr(0)}
	tKmh   = protocol.TypeDecl{Type: "float", Unit: "km/h", Min: ptr(0)}
	tPct   = protocol.TypeDecl{Type: "int", Unit: "%", Min: ptr(0), Max: ptr(100)}
	tUV    = protocol.TypeDecl{Type: "float", Min: ptr(0)}
	tCond  = protocol.TypeDecl{Type: "enum", Values: conditions}
	tHHMM  = protocol.TypeDecl{Type: "string"}
	tDeg   = protocol.TypeDecl{Type: "float", Unit: "°"}
	tWhen  = protocol.TypeDecl{Type: "time"}
	tCount = protocol.TypeDecl{Type: "int", Min: ptr(0)}
)

func dayCap() protocol.CapDecl {
	return protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{
		"condition": tCond, "label": tStr, "min": tTemp, "max": tTemp, "precipitation": tMM,
		"probability": tPct, "wind": tKmh, "gusts": tKmh, "uv": tUV,
	}}
}

// PlaceCaps returns the capabilities of a place.
func PlaceCaps() map[string]protocol.CapDecl {
	return map[string]protocol.CapDecl{
		"temperature": {},
		"humidity":    {},
		"x-meteo.now": {Attrs: map[string]protocol.TypeDecl{
			"condition": tCond, "label": tStr, "code": {Type: "int"},
			"feels_like": tTemp, "precipitation": tMM, "raining": tBool, "day": tBool,
			"clouds": tPct, "pressure": {Type: "float", Unit: "hPa"},
			"wind": tKmh, "gusts": tKmh, "wind_dir": {Type: "int", Unit: "°", Min: ptr(0), Max: ptr(360)}, "uv": tUV,
		}},
		"x-meteo.rain": {Attrs: map[string]protocol.TypeDecl{
			"next_hour": tBool, "next_hour_mm": tMM, "starts_in": {Type: "int", Unit: "min", Min: ptr(-1)}, "probability": tPct,
		}},
		"x-meteo.today":    dayCap(),
		"x-meteo.tomorrow": dayCap(),
		"x-meteo.sun": {
			Attrs:   map[string]protocol.TypeDecl{"up": tBool, "sunrise": tHHMM, "sunset": tHHMM},
			Signals: map[string]protocol.SignalDecl{"rise": {}, "set": {}},
		},
		"x-meteo.place": {
			Attrs: map[string]protocol.TypeDecl{"ok": tBool, "updated": tWhen, "lat": tDeg, "lon": tDeg, "label": tStr},
			Cmds:  map[string]protocol.CmdDecl{"refresh": {}},
		},
	}
}

// HubCaps returns the capabilities of the places list device.
func HubCaps() map[string]protocol.CapDecl {
	return map[string]protocol.CapDecl{
		"x-meteo.places": {
			Attrs: map[string]protocol.TypeDecl{"count": tCount, "list": tStr},
			Cmds: map[string]protocol.CmdDecl{
				"add":    {Args: map[string]protocol.TypeDecl{"name": tStr, "where": tStr, "lat": tDeg, "lon": tDeg}, Required: []string{"name"}},
				"remove": {Args: map[string]protocol.TypeDecl{"name": tStr}, Required: []string{"name"}},
			},
		},
	}
}
