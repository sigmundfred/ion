// Package sonos talks to Sonos speakers on the local network through their
// UPnP/SOAP interface (port 1400): discovery, zone groups, transport, volume
// and favourites. It only uses the standard library and golang.org/x/net.
package sonos

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"time"
)

// UPnP services used by the connector.
const (
	svcAVTransport = "AVTransport"
	svcRendering   = "RenderingControl"
	svcTopology    = "ZoneGroupTopology"
	svcContent     = "ContentDirectory"
)

var controlURL = map[string]string{
	svcAVTransport: "/MediaRenderer/AVTransport/Control",
	svcRendering:   "/MediaRenderer/RenderingControl/Control",
	svcTopology:    "/ZoneGroupTopology/Control",
	svcContent:     "/MediaServer/ContentDirectory/Control",
}

// ErrUnreachable wraps network errors (speaker off or gone).
var ErrUnreachable = errors.New("speaker unreachable")

// UPnPError is a SOAP fault returned by a speaker (e.g. 701 "transition not available").
type UPnPError struct {
	Action string
	Code   string
}

func (e *UPnPError) Error() string { return fmt.Sprintf("%s: UPnP error %s", e.Action, e.Code) }

// Client sends SOAP requests. The zero value is not usable; use NewClient.
type Client struct {
	HTTP *http.Client
}

// NewClient returns a client with short timeouts suited to a LAN.
func NewClient() *Client {
	return &Client{HTTP: &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{
		MaxIdleConnsPerHost: 1,
		IdleConnTimeout:     60 * time.Second,
	}}}
}

// Arg is one SOAP argument; order matters for some Sonos actions.
type Arg struct{ Name, Value string }

// Call invokes action on service at base ("http://ip:1400") and returns the
// response arguments (already XML-unescaped once).
func (c *Client) Call(ctx context.Context, base, service, action string, args ...Arg) (map[string]string, error) {
	urn := "urn:schemas-upnp-org:service:" + service + ":1"
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>`)
	fmt.Fprintf(&b, `<u:%s xmlns:u="%s">`, action, urn)
	for _, a := range args {
		fmt.Fprintf(&b, "<%s>", a.Name)
		xml.EscapeText(&b, []byte(a.Value))
		fmt.Fprintf(&b, "</%s>", a.Name)
	}
	fmt.Fprintf(&b, `</u:%s></s:Body></s:Envelope>`, action)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+controlURL[service], &b)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPACTION", `"`+urn+"#"+action+`"`)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if resp.StatusCode != http.StatusOK {
		code := between(string(body), "<errorCode>", "</errorCode>")
		if code == "" {
			code = resp.Status
		}
		return nil, &UPnPError{Action: action, Code: code}
	}
	return parseResponse(body)
}

// parseResponse returns the child elements of the <u:xxxResponse> element.
func parseResponse(body []byte) (map[string]string, error) {
	d := xml.NewDecoder(bytes.NewReader(body))
	out := map[string]string{}
	depth := 0 // Envelope=1, Body=2, Response=3, args=4
	var name string
	var text strings.Builder
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("bad SOAP response: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 4 {
				name = t.Name.Local
				text.Reset()
			}
		case xml.CharData:
			if depth == 4 {
				text.Write(t)
			}
		case xml.EndElement:
			if depth == 4 {
				out[name] = text.String()
			}
			depth--
		}
	}
}

func between(s, a, b string) string {
	i := strings.Index(s, a)
	if i < 0 {
		return ""
	}
	s = s[i+len(a):]
	j := strings.Index(s, b)
	if j < 0 {
		return ""
	}
	return s[:j]
}

// Description is the part of /xml/device_description.xml the connector uses.
type Description struct {
	UDN         string `xml:"device>UDN"` // "uuid:RINCON_..."
	RoomName    string `xml:"device>roomName"`
	ModelName   string `xml:"device>modelName"`
	ModelNumber string `xml:"device>modelNumber"`
	DisplayName string `xml:"device>displayName"`
	Serial      string `xml:"device>serialNum"`
	SWVersion   string `xml:"device>softwareVersion"`
}

// UUID returns the RINCON id without the "uuid:" prefix.
func (d *Description) UUID() string { return strings.TrimPrefix(d.UDN, "uuid:") }

// Describe fetches the device description of the speaker at base.
func (c *Client) Describe(ctx context.Context, base string) (*Description, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/xml/device_description.xml", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("device description: %s", resp.Status)
	}
	var d Description
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d); err != nil {
		return nil, fmt.Errorf("device description: %w", err)
	}
	if !strings.HasPrefix(d.UUID(), "RINCON_") {
		return nil, fmt.Errorf("not a Sonos player: %q", d.UDN)
	}
	return &d, nil
}

// Member is a visible speaker (or bonded set) of a zone group.
type Member struct {
	UUID     string
	Name     string // room name
	Base     string // "http://ip:1400"
	Group    string // group id
	Coord    string // coordinator UUID
	IsCoord  bool
	Location string
}

type zgMember struct {
	UUID      string `xml:"UUID,attr"`
	Location  string `xml:"Location,attr"`
	ZoneName  string `xml:"ZoneName,attr"`
	Invisible string `xml:"Invisible,attr"`
}

type zoneGroup struct {
	ID          string     `xml:"ID,attr"`
	Coordinator string     `xml:"Coordinator,attr"`
	Members     []zgMember `xml:"ZoneGroupMember"`
}

// Topology returns the visible members of every zone group known by the speaker at base.
func (c *Client) Topology(ctx context.Context, base string) ([]Member, error) {
	r, err := c.Call(ctx, base, svcTopology, "GetZoneGroupState")
	if err != nil {
		return nil, err
	}
	return ParseTopology(r["ZoneGroupState"])
}

// ParseTopology parses a ZoneGroupState document (S1 and S2 firmware layouts).
func ParseTopology(state string) ([]Member, error) {
	var doc struct {
		Groups []zoneGroup `xml:"ZoneGroups>ZoneGroup"` // S2: <ZoneGroupState><ZoneGroups>
		Flat   []zoneGroup `xml:"ZoneGroup"`            // S1: <ZoneGroups><ZoneGroup>
	}
	if err := xml.Unmarshal([]byte(state), &doc); err != nil {
		return nil, fmt.Errorf("zone group state: %w", err)
	}
	groups := append(doc.Groups, doc.Flat...)
	var out []Member
	for _, g := range groups {
		for _, m := range g.Members {
			if m.Invisible == "1" || m.Location == "" { // bonded sub, surrounds, Boost/Bridge
				continue
			}
			base := m.Location
			if i := strings.Index(base, "/xml/"); i > 0 {
				base = base[:i]
			}
			out = append(out, Member{UUID: m.UUID, Name: m.ZoneName, Base: base, Group: g.ID,
				Coord: g.Coordinator, IsCoord: m.UUID == g.Coordinator, Location: m.Location})
		}
	}
	return out, nil
}

// Transport states reported by GetTransportInfo, mapped to Ion's media.state.
func mapState(s string) string {
	switch s {
	case "PLAYING":
		return "playing"
	case "PAUSED_PLAYBACK":
		return "paused"
	case "TRANSITIONING":
		return "transitioning"
	default:
		return "stopped"
	}
}

// Track is what is playing.
type Track struct {
	Title, Artist, Album, Art, URI string
}

// didl is enough of DIDL-Lite for track metadata and favourites.
type didl struct {
	Items      []didlObj `xml:"item"`
	Containers []didlObj `xml:"container"`
}

type didlObj struct {
	ID        string `xml:"id,attr"`
	Title     string `xml:"title"`
	Creator   string `xml:"creator"`
	Artist    string `xml:"artist"`
	Album     string `xml:"album"`
	Art       string `xml:"albumArtURI"`
	Res       string `xml:"res"`
	ResMD     string `xml:"resMD"`
	Class     string `xml:"class"`
	StreamCnt string `xml:"streamContent"` // radio: "Artist - Title"
}

func parseDIDL(s string) (*didl, error) {
	if strings.TrimSpace(s) == "" || s == "NOT_IMPLEMENTED" {
		return &didl{}, nil
	}
	var d didl
	if err := xml.Unmarshal([]byte(s), &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// Status is the playback state of a group coordinator.
type Status struct {
	State string // playing, paused, stopped, transitioning
	Track Track
}

// Status reads transport state and current track of the coordinator at base.
func (c *Client) Status(ctx context.Context, base string) (*Status, error) {
	ti, err := c.Call(ctx, base, svcAVTransport, "GetTransportInfo", Arg{"InstanceID", "0"})
	if err != nil {
		return nil, err
	}
	st := &Status{State: mapState(ti["CurrentTransportState"])}
	pi, err := c.Call(ctx, base, svcAVTransport, "GetPositionInfo", Arg{"InstanceID", "0"})
	if err != nil {
		return nil, err
	}
	st.Track.URI = pi["TrackURI"]
	if d, err := parseDIDL(pi["TrackMetaData"]); err == nil && len(d.Items) > 0 {
		it := d.Items[0]
		st.Track.Title, st.Track.Album = it.Title, it.Album
		st.Track.Artist = it.Creator
		if st.Track.Artist == "" {
			st.Track.Artist = it.Artist
		}
		if it.StreamCnt != "" && !strings.HasPrefix(it.StreamCnt, "ZPSTR_") { // radio "Artist - Title"
			if a, t, ok := strings.Cut(it.StreamCnt, " - "); ok {
				st.Track.Artist, st.Track.Title = a, t
			} else {
				st.Track.Title = it.StreamCnt
			}
		}
		st.Track.Art = absURL(base, it.Art)
	}
	return st, nil
}

func absURL(base, u string) string {
	u = html.UnescapeString(u)
	if strings.HasPrefix(u, "/") {
		return base + u
	}
	return u
}

// Source guesses the audio source from a track or transport URI.
func Source(uri string) string {
	switch {
	case uri == "":
		return ""
	case strings.HasPrefix(uri, "x-sonos-htastream:"):
		return "tv"
	case strings.HasPrefix(uri, "x-rincon-stream:"):
		return "line-in"
	case strings.HasPrefix(uri, "x-sonos-vli:"), strings.HasPrefix(uri, "x-sonos-vanished:"):
		return "airplay"
	case strings.HasPrefix(uri, "x-sonos-spotify:"), strings.Contains(uri, "spotify"):
		return "spotify"
	case strings.HasPrefix(uri, "x-rincon-mp3radio:"), strings.HasPrefix(uri, "x-sonosapi-stream:"),
		strings.HasPrefix(uri, "x-sonosapi-radio:"), strings.HasPrefix(uri, "aac:"), strings.HasPrefix(uri, "hls-radio:"):
		return "radio"
	case strings.HasPrefix(uri, "x-file-cifs:"), strings.HasPrefix(uri, "x-smb:"):
		return "library"
	default:
		return "stream"
	}
}

// Volume reads volume (0-100) and mute of the speaker at base.
func (c *Client) Volume(ctx context.Context, base string) (int, bool, error) {
	v, err := c.Call(ctx, base, svcRendering, "GetVolume", Arg{"InstanceID", "0"}, Arg{"Channel", "Master"})
	if err != nil {
		return 0, false, err
	}
	m, err := c.Call(ctx, base, svcRendering, "GetMute", Arg{"InstanceID", "0"}, Arg{"Channel", "Master"})
	if err != nil {
		return 0, false, err
	}
	var vol int
	fmt.Sscan(v["CurrentVolume"], &vol)
	return vol, m["CurrentMute"] == "1", nil
}

// SetVolume sets the volume (0-100).
func (c *Client) SetVolume(ctx context.Context, base string, v int) error {
	_, err := c.Call(ctx, base, svcRendering, "SetVolume", Arg{"InstanceID", "0"}, Arg{"Channel", "Master"},
		Arg{"DesiredVolume", fmt.Sprint(clamp(v, 0, 100))})
	return err
}

// StepVolume changes the volume by delta and returns the new volume.
func (c *Client) StepVolume(ctx context.Context, base string, delta int) (int, error) {
	r, err := c.Call(ctx, base, svcRendering, "SetRelativeVolume", Arg{"InstanceID", "0"}, Arg{"Channel", "Master"},
		Arg{"Adjustment", fmt.Sprint(delta)})
	if err != nil {
		return 0, err
	}
	var v int
	fmt.Sscan(r["NewVolume"], &v)
	return v, nil
}

// SetMute mutes or unmutes.
func (c *Client) SetMute(ctx context.Context, base string, mute bool) error {
	_, err := c.Call(ctx, base, svcRendering, "SetMute", Arg{"InstanceID", "0"}, Arg{"Channel", "Master"},
		Arg{"DesiredMute", b01(mute)})
	return err
}

// Transport sends Play, Pause, Stop, Next or Previous to a coordinator.
func (c *Client) Transport(ctx context.Context, base, action string) error {
	args := []Arg{{"InstanceID", "0"}}
	if action == "Play" {
		args = append(args, Arg{"Speed", "1"})
	}
	_, err := c.Call(ctx, base, svcAVTransport, action, args...)
	return err
}

// SetURI replaces what the coordinator plays (stream, radio, x-rincon: group join...).
func (c *Client) SetURI(ctx context.Context, base, uri, meta string) error {
	_, err := c.Call(ctx, base, svcAVTransport, "SetAVTransportURI", Arg{"InstanceID", "0"},
		Arg{"CurrentURI", uri}, Arg{"CurrentURIMetaData", meta})
	return err
}

// Join makes the speaker at base a member of the group coordinated by coordUUID.
func (c *Client) Join(ctx context.Context, base, coordUUID string) error {
	return c.SetURI(ctx, base, "x-rincon:"+coordUUID, "")
}

// Leave takes the speaker at base out of its group.
func (c *Client) Leave(ctx context.Context, base string) error {
	_, err := c.Call(ctx, base, svcAVTransport, "BecomeCoordinatorOfStandaloneGroup", Arg{"InstanceID", "0"})
	return err
}

// Favorite is an entry of "My Sonos".
type Favorite struct {
	Title, URI, Meta string
}

// Favorites lists "My Sonos" favourites (household-wide, any speaker answers).
func (c *Client) Favorites(ctx context.Context, base string) ([]Favorite, error) {
	r, err := c.Call(ctx, base, svcContent, "Browse", Arg{"ObjectID", "FV:2"}, Arg{"BrowseFlag", "BrowseDirectChildren"},
		Arg{"Filter", "dc:title,res,r:resMD"}, Arg{"StartingIndex", "0"}, Arg{"RequestedCount", "200"}, Arg{"SortCriteria", ""})
	if err != nil {
		return nil, err
	}
	d, err := parseDIDL(r["Result"])
	if err != nil {
		return nil, fmt.Errorf("favourites: %w", err)
	}
	var out []Favorite
	for _, it := range append(d.Items, d.Containers...) {
		out = append(out, Favorite{Title: it.Title, URI: html.UnescapeString(it.Res), Meta: it.ResMD})
	}
	return out, nil
}

// PlayFavorite starts a favourite on the coordinator at base (uuid = its RINCON id).
// Playlists and albums go through the queue; streams and radios are set directly.
func (c *Client) PlayFavorite(ctx context.Context, base, uuid string, f Favorite) error {
	if isContainer(f) {
		if _, err := c.Call(ctx, base, svcAVTransport, "RemoveAllTracksFromQueue", Arg{"InstanceID", "0"}); err != nil {
			return err
		}
		if _, err := c.Call(ctx, base, svcAVTransport, "AddURIToQueue", Arg{"InstanceID", "0"},
			Arg{"EnqueuedURI", f.URI}, Arg{"EnqueuedURIMetaData", f.Meta},
			Arg{"DesiredFirstTrackNumberEnqueued", "0"}, Arg{"EnqueueAsNext", "0"}); err != nil {
			return err
		}
		if err := c.SetURI(ctx, base, "x-rincon-queue:"+uuid+"#0", ""); err != nil {
			return err
		}
	} else if err := c.SetURI(ctx, base, f.URI, f.Meta); err != nil {
		return err
	}
	return c.Transport(ctx, base, "Play")
}

func isContainer(f Favorite) bool {
	if strings.HasPrefix(f.URI, "x-rincon-cpcontainer:") || strings.HasPrefix(f.URI, "file:///jffs/settings/savedqueues") {
		return true
	}
	if d, err := parseDIDL(f.Meta); err == nil {
		for _, o := range append(d.Items, d.Containers...) {
			if strings.Contains(o.Class, "container") {
				return true
			}
		}
		return len(d.Containers) > 0
	}
	return false
}

func clamp(v, lo, hi int) int { return max(lo, min(hi, v)) }

func b01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
