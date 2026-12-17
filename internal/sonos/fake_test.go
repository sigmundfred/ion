package sonos

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeHousehold emulates three rooms: Salon (coordinator) + Cuisine grouped,
// Bureau alone, and a bonded Sub that must stay invisible.
type fakeHousehold struct {
	mu       sync.Mutex
	speakers map[string]*fakeSpeaker // by UUID
	coord    map[string]string       // member UUID -> coordinator UUID
	calls    []string                // "UUID Action k=v,..."
}

type fakeSpeaker struct {
	uuid, room string
	srv        *httptest.Server
	state      string // PLAYING, PAUSED_PLAYBACK, STOPPED
	uri        string
	volume     int
	mute       bool
	queue      []string
}

func newHousehold(t *testing.T) *fakeHousehold {
	h := &fakeHousehold{speakers: map[string]*fakeSpeaker{}, coord: map[string]string{}}
	for _, s := range []struct{ uuid, room string }{{"RINCON_A", "Salon"}, {"RINCON_B", "Cuisine"}, {"RINCON_C", "Bureau"}} {
		sp := &fakeSpeaker{uuid: s.uuid, room: s.room, state: "STOPPED", volume: 20}
		sp.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.serve(sp, w, r) }))
		t.Cleanup(sp.srv.Close)
		h.speakers[s.uuid] = sp
	}
	h.coord = map[string]string{"RINCON_A": "RINCON_A", "RINCON_B": "RINCON_A", "RINCON_C": "RINCON_C"}
	sa := h.speakers["RINCON_A"]
	sa.state, sa.uri = "PLAYING", "x-sonos-spotify:spotify%3atrack%3a1?sid=9"
	return h
}

func (h *fakeHousehold) base(uuid string) string { return h.speakers[uuid].srv.URL }

func (h *fakeHousehold) called(prefix string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (h *fakeHousehold) topology() string {
	var b strings.Builder
	b.WriteString(`<ZoneGroupState><ZoneGroups>`)
	for _, c := range []string{"RINCON_A", "RINCON_B", "RINCON_C"} {
		if h.coord[c] != c {
			continue
		}
		fmt.Fprintf(&b, `<ZoneGroup Coordinator="%s" ID="%s:1">`, c, c)
		for _, m := range []string{"RINCON_A", "RINCON_B", "RINCON_C"} {
			if h.coord[m] == c {
				fmt.Fprintf(&b, `<ZoneGroupMember UUID="%s" Location="%s/xml/device_description.xml" ZoneName="%s"/>`,
					m, h.base(m), h.speakers[m].room)
			}
		}
		if c == "RINCON_A" {
			b.WriteString(`<ZoneGroupMember UUID="RINCON_SUB" Location="http://10.0.0.99:1400/xml/device_description.xml" ZoneName="Salon" Invisible="1"/>`)
		}
		b.WriteString(`</ZoneGroup>`)
	}
	b.WriteString(`</ZoneGroups><VanishedDevices/></ZoneGroupState>`)
	return b.String()
}

const trackDIDL = `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"><item id="-1" parentID="-1"><res>x-sonos-spotify:spotify%3atrack%3a1?sid=9</res><upnp:albumArtURI>/getaa?s=1&amp;u=x</upnp:albumArtURI><dc:title>Ma chanson</dc:title><upnp:class>object.item.audioItem.musicTrack</upnp:class><dc:creator>Un artiste</dc:creator><upnp:album>Un album</upnp:album></item></DIDL-Lite>`

func favoritesDIDL() string {
	playlistMD := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"><item id="1006206cspotify%3aplaylist%3ax"><dc:title>Jazz</dc:title><upnp:class>object.container.playlistContainer</upnp:class></item></DIDL-Lite>`
	radioMD := `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/"><item id="F00092020s24940"><dc:title>FIP</dc:title><upnp:class>object.item.audioItem.audioBroadcast</upnp:class></item></DIDL-Lite>`
	esc := func(s string) string { var b bytes.Buffer; xml.EscapeText(&b, []byte(s)); return b.String() }
	return `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/" xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/">` +
		`<item id="FV:2/1"><dc:title>Jazz</dc:title><upnp:class>object.itemobject.item.sonos-favorite</upnp:class><res>x-rincon-cpcontainer:1006206cspotify%3aplaylist%3ax?sid=9</res><r:resMD>` + esc(playlistMD) + `</r:resMD></item>` +
		`<item id="FV:2/2"><dc:title>FIP</dc:title><upnp:class>object.itemobject.item.sonos-favorite</upnp:class><res>x-sonosapi-stream:s24940?sid=254&amp;flags=8224</res><r:resMD>` + esc(radioMD) + `</r:resMD></item>` +
		`</DIDL-Lite>`
}

func (h *fakeHousehold) serve(sp *fakeSpeaker, w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/xml/device_description.xml" {
		fmt.Fprintf(w, `<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device><UDN>uuid:%s</UDN><roomName>%s</roomName><modelName>Sonos One</modelName><displayName>One</displayName></device></root>`, sp.uuid, sp.room)
		return
	}
	body, _ := io.ReadAll(r.Body)
	args, err := parseResponse(body) // same layout as a response: Envelope > Body > Action > args
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	soap := r.Header.Get("SOAPACTION")
	action := strings.Trim(soap[strings.LastIndex(soap, "#")+1:], `"`)

	h.mu.Lock()
	defer h.mu.Unlock()
	var kv []string
	for _, k := range []string{"CurrentURI", "DesiredVolume", "DesiredMute", "Adjustment", "EnqueuedURI", "ObjectID"} {
		if v, ok := args[k]; ok {
			kv = append(kv, k+"="+v)
		}
	}
	h.calls = append(h.calls, sp.uuid+" "+action+" "+strings.Join(kv, ","))

	out := map[string]string{}
	switch action {
	case "GetZoneGroupState":
		out["ZoneGroupState"] = h.topology()
	case "GetTransportInfo":
		out["CurrentTransportState"] = sp.state
	case "GetPositionInfo":
		out["TrackURI"] = sp.uri
		if sp.uri != "" {
			out["TrackMetaData"] = trackDIDL
		} else {
			out["TrackMetaData"] = "NOT_IMPLEMENTED"
		}
	case "Play":
		sp.state = "PLAYING"
	case "Pause":
		if strings.HasPrefix(sp.uri, "x-sonosapi-stream:") {
			w.WriteHeader(500)
			io.WriteString(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><s:Fault><detail><UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>701</errorCode></UPnPError></detail></s:Fault></s:Body></s:Envelope>`)
			return
		}
		sp.state = "PAUSED_PLAYBACK"
	case "Stop":
		sp.state = "STOPPED"
	case "Next", "Previous", "RemoveAllTracksFromQueue":
		if action == "RemoveAllTracksFromQueue" {
			sp.queue = nil
		}
	case "AddURIToQueue":
		sp.queue = append(sp.queue, args["EnqueuedURI"])
	case "SetAVTransportURI":
		u := args["CurrentURI"]
		if c, ok := strings.CutPrefix(u, "x-rincon:"); ok {
			h.coord[sp.uuid] = c
		} else {
			sp.uri = u
		}
	case "BecomeCoordinatorOfStandaloneGroup":
		h.coord[sp.uuid] = sp.uuid
	case "GetVolume":
		out["CurrentVolume"] = fmt.Sprint(sp.volume)
	case "GetMute":
		out["CurrentMute"] = b01(sp.mute)
	case "SetVolume":
		fmt.Sscan(args["DesiredVolume"], &sp.volume)
	case "SetRelativeVolume":
		var d int
		fmt.Sscan(args["Adjustment"], &d)
		sp.volume = clamp(sp.volume+d, 0, 100)
		out["NewVolume"] = fmt.Sprint(sp.volume)
	case "SetMute":
		sp.mute = args["DesiredMute"] == "1"
	case "Browse":
		out["Result"] = favoritesDIDL()
		out["NumberReturned"] = "2"
	default:
		w.WriteHeader(500)
		io.WriteString(w, `<errorCode>401</errorCode>`)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="urn:x">`, action)
	for k, v := range out {
		fmt.Fprintf(&b, "<%s>", k)
		xml.EscapeText(&b, []byte(v))
		fmt.Fprintf(&b, "</%s>", k)
	}
	fmt.Fprintf(&b, `</u:%sResponse></s:Body></s:Envelope>`, action)
	io.WriteString(w, b.String())
}
