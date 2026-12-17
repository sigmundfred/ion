// Package meteo turns places into Ion weather devices, from Open-Meteo
// (https://open-meteo.com): free, no account or API key, data from national
// weather services (Météo-France AROME/ARPEGE for France among others).
package meteo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Default Open-Meteo endpoints.
const (
	DefaultForecastURL = "https://api.open-meteo.com/v1/forecast"
	DefaultGeocodeURL  = "https://geocoding-api.open-meteo.com/v1/search"
)

// Client reads Open-Meteo.
type Client struct {
	ForecastURL string
	GeocodeURL  string
	Model       string // weather model, "" = Open-Meteo's best match for the place
	HTTP        *http.Client
}

// NewClient returns a client on the given endpoints ("" = defaults).
func NewClient(forecastURL, geocodeURL string) *Client {
	if forecastURL == "" {
		forecastURL = DefaultForecastURL
	}
	if geocodeURL == "" {
		geocodeURL = DefaultGeocodeURL
	}
	return &Client{ForecastURL: forecastURL, GeocodeURL: geocodeURL, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

// Variables asked for. Their order does not matter: the answer is keyed by name.
var (
	currentVars = []string{"temperature_2m", "relative_humidity_2m", "apparent_temperature", "is_day", "precipitation",
		"weather_code", "cloud_cover", "pressure_msl", "wind_speed_10m", "wind_direction_10m", "wind_gusts_10m", "uv_index"}
	hourlyVars = []string{"precipitation_probability"}
	dailyVars  = []string{"weather_code", "temperature_2m_max", "temperature_2m_min", "precipitation_sum",
		"precipitation_probability_max", "wind_speed_10m_max", "wind_gusts_10m_max", "uv_index_max", "sunrise", "sunset"}
)

// Forecast is the part of an Open-Meteo answer the bridge uses. Times are unix seconds.
type Forecast struct {
	UTCOffset int64            `json:"utc_offset_seconds"`
	Timezone  string           `json:"timezone"`
	Current   map[string]any   `json:"current"`
	Hourly    map[string][]any `json:"hourly"`
	Minutely  map[string][]any `json:"minutely_15"`
	Daily     map[string][]any `json:"daily"`
	Error     bool             `json:"error"`
	Reason    string           `json:"reason"`
}

func (c *Client) get(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ion-meteo")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(body, &e) == nil && e.Reason != "" {
			return fmt.Errorf("open-meteo: %s", e.Reason)
		}
		return fmt.Errorf("open-meteo: HTTP %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if raw, ok := out.(*[]byte); ok {
		*raw = body
		return nil
	}
	return json.Unmarshal(body, out)
}

// ForecastQuery returns the forecast request URL for a place.
func (c *Client) ForecastQuery(lat, lon float64) string {
	q := url.Values{}
	q.Set("latitude", strconv.FormatFloat(lat, 'f', 4, 64))
	q.Set("longitude", strconv.FormatFloat(lon, 'f', 4, 64))
	q.Set("current", strings.Join(currentVars, ","))
	q.Set("hourly", strings.Join(hourlyVars, ","))
	q.Set("minutely_15", "precipitation")
	q.Set("daily", strings.Join(dailyVars, ","))
	q.Set("timezone", "auto")
	q.Set("timeformat", "unixtime")
	q.Set("forecast_days", "2")
	q.Set("forecast_hours", "3")
	q.Set("forecast_minutely_15", "6")
	q.Set("past_minutely_15", "1")
	q.Set("wind_speed_unit", "kmh")
	if c.Model != "" {
		q.Set("models", c.Model)
	}
	return c.ForecastURL + "?" + q.Encode()
}

// Forecast reads the current conditions and the forecast of a place.
func (c *Client) Forecast(ctx context.Context, lat, lon float64) (*Forecast, error) {
	var f Forecast
	if err := c.get(ctx, c.ForecastQuery(lat, lon), &f); err != nil {
		return nil, err
	}
	if f.Error {
		return nil, fmt.Errorf("open-meteo: %s", f.Reason)
	}
	if f.Current == nil || f.Daily == nil {
		return nil, fmt.Errorf("open-meteo: answer without current or daily data")
	}
	return &f, nil
}

// Raw returns the raw forecast answer (for -dump).
func (c *Client) Raw(ctx context.Context, lat, lon float64) ([]byte, error) {
	var b []byte
	err := c.get(ctx, c.ForecastQuery(lat, lon), &b)
	return b, err
}

// GeoResult is a place found by name.
type GeoResult struct {
	Name      string   `json:"name"`
	Latitude  float64  `json:"latitude"`
	Longitude float64  `json:"longitude"`
	Country   string   `json:"country"`
	Admin1    string   `json:"admin1"`
	Postcodes []string `json:"postcodes"`
}

// Label is "Name (region, country)".
func (g GeoResult) Label() string {
	var parts []string
	for _, p := range []string{g.Admin1, g.Country} {
		if p != "" && p != g.Name {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return g.Name
	}
	return g.Name + " (" + strings.Join(parts, ", ") + ")"
}

// Geocode finds a town by name (or postcode), French names first.
func (c *Client) Geocode(ctx context.Context, name string) (GeoResult, error) {
	q := url.Values{}
	q.Set("name", name)
	q.Set("count", "1")
	q.Set("language", "fr")
	q.Set("format", "json")
	var r struct {
		Results []GeoResult `json:"results"`
	}
	if err := c.get(ctx, c.GeocodeURL+"?"+q.Encode(), &r); err != nil {
		return GeoResult{}, err
	}
	if len(r.Results) == 0 {
		return GeoResult{}, fmt.Errorf("lieu %q introuvable", name)
	}
	return r.Results[0], nil
}

// num reads a JSON number (or null) as float64.
func num(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case int:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}
