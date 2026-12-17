package meteo

// Conditions, from the WMO weather codes Open-Meteo returns.
var conditions = []string{"clear", "mostly-clear", "partly-cloudy", "cloudy", "fog", "drizzle", "freezing-drizzle",
	"rain", "freezing-rain", "snow", "showers", "snow-showers", "thunderstorm", "hail", "unknown"}

type cond struct{ name, label string }

var wmo = map[int]cond{
	0:  {"clear", "Ensoleillé"},
	1:  {"mostly-clear", "Plutôt ensoleillé"},
	2:  {"partly-cloudy", "Éclaircies"},
	3:  {"cloudy", "Couvert"},
	45: {"fog", "Brouillard"},
	48: {"fog", "Brouillard givrant"},
	51: {"drizzle", "Bruine légère"},
	53: {"drizzle", "Bruine"},
	55: {"drizzle", "Bruine forte"},
	56: {"freezing-drizzle", "Bruine verglaçante"},
	57: {"freezing-drizzle", "Bruine verglaçante forte"},
	61: {"rain", "Pluie faible"},
	63: {"rain", "Pluie"},
	65: {"rain", "Pluie forte"},
	66: {"freezing-rain", "Pluie verglaçante"},
	67: {"freezing-rain", "Pluie verglaçante forte"},
	71: {"snow", "Neige faible"},
	73: {"snow", "Neige"},
	75: {"snow", "Neige forte"},
	77: {"snow", "Grains de neige"},
	80: {"showers", "Averses faibles"},
	81: {"showers", "Averses"},
	82: {"showers", "Averses violentes"},
	85: {"snow-showers", "Averses de neige"},
	86: {"snow-showers", "Fortes averses de neige"},
	95: {"thunderstorm", "Orage"},
	96: {"hail", "Orage avec grêle"},
	99: {"hail", "Orage avec forte grêle"},
}

// Condition returns the condition name and French label of a WMO code.
func Condition(code int) (string, string) {
	if c, ok := wmo[code]; ok {
		return c.name, c.label
	}
	return "unknown", "Inconnu"
}

// wet reports whether a condition means falling water or snow.
func wet(code int) bool { return code >= 51 }
