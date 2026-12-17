package firetv

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Section separator printed between the commands of the polling shell line.
const sep = "@@ion@@"

// pollCmd reads in one shell round trip the power state, the focused app and the
// media sessions.
const pollCmd = "dumpsys power | grep -E 'mWakefulness=|Display Power: state='; echo " + sep +
	"; dumpsys window windows | grep -E 'mCurrentFocus|mFocusedApp'; echo " + sep +
	"; dumpsys media_session"

// identCmd reads what identifies the device.
const identCmd = "getprop ro.serialno; echo " + sep + "; getprop ro.product.model; echo " + sep +
	"; settings get global device_name; echo " + sep + "; cat /sys/class/net/wlan0/address 2>/dev/null"

// appsCmd lists every package, then the third-party ones.
const appsCmd = "pm list packages; echo " + sep + "; pm list packages -3"

// Status is what a poll reads.
type Status struct {
	Awake  bool   // screen on (awake or screensaver)
	App    string // package of the focused app
	State  string // media.state
	Title  string
	Artist string
	Player string // package of the media session used
}

func sections(out string, n int) []string {
	parts := strings.Split(out, sep)
	for len(parts) < n {
		parts = append(parts, "")
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

var (
	reWake    = regexp.MustCompile(`mWakefulness=(\w+)`)
	reDisplay = regexp.MustCompile(`Display Power: state=(\w+)`)
	reFocus   = regexp.MustCompile(`(?:u\d+|ActivityRecord\{\S+ \S+) ([A-Za-z0-9_.]+)/`)
)

// ParseStatus parses the output of pollCmd.
func ParseStatus(out string) Status {
	p := sections(out, 3)
	var st Status
	if m := reWake.FindStringSubmatch(p[0]); m != nil {
		st.Awake = m[1] == "Awake" || m[1] == "Dreaming"
	} else if m := reDisplay.FindStringSubmatch(p[0]); m != nil {
		st.Awake = m[1] == "ON"
	}
	for _, line := range strings.Split(p[1], "\n") {
		if strings.Contains(line, "=null") {
			continue
		}
		if m := reFocus.FindStringSubmatch(line); m != nil {
			st.App = m[1]
			break // mCurrentFocus comes first and is the most precise
		}
	}
	st.State = "stopped"
	if !st.Awake {
		return st
	}
	// The session of the focused app wins; otherwise a session that is playing
	// (music app in the background).
	var best *session
	for _, s := range parseSessions(p[2]) {
		mine := st.App != "" && s.pkg == st.App
		bestMine := best != nil && best.pkg == st.App && st.App != ""
		switch {
		case best == nil, mine && !bestMine, mine == bestMine && s.rank() > best.rank():
			best = &s
		}
	}
	if best != nil && (best.pkg == st.App || best.state == "playing") {
		st.State, st.Title, st.Artist, st.Player = best.state, best.title, best.artist, best.pkg
	}
	return st
}

type session struct {
	pkg, state, title, artist string
	active                    bool
}

func (s *session) rank() int {
	r := 0
	if s.active {
		r++
	}
	switch s.state {
	case "playing":
		r += 4
	case "transitioning", "paused":
		r += 2
	}
	return r
}

var (
	rePkg   = regexp.MustCompile(`^\s*package=(\S+)`)
	reState = regexp.MustCompile(`state=PlaybackState \{state=(\d+)`)
	reDesc  = regexp.MustCompile(`description=(.*)$`)
)

// parseSessions reads the "Sessions Stack" of dumpsys media_session.
func parseSessions(out string) []session {
	var list []session
	var cur *session
	for _, line := range strings.Split(out, "\n") {
		if m := rePkg.FindStringSubmatch(line); m != nil {
			list = append(list, session{pkg: m[1], state: "stopped"})
			cur = &list[len(list)-1]
			continue
		}
		if cur == nil {
			continue
		}
		t := strings.TrimSpace(line)
		switch {
		case t == "active=true":
			cur.active = true
		case reState.MatchString(t):
			n, _ := strconv.Atoi(reState.FindStringSubmatch(t)[1])
			cur.state = playbackState(n)
		case strings.HasPrefix(t, "metadata"):
			if m := reDesc.FindStringSubmatch(t); m != nil {
				f := strings.SplitN(m[1], ", ", 3)
				cur.title = clean(f[0])
				if len(f) > 1 {
					cur.artist = clean(f[1])
				}
			}
		}
	}
	return list
}

func clean(s string) string {
	s = strings.TrimSpace(s)
	if s == "null" {
		return ""
	}
	return s
}

// playbackState maps android.media.session.PlaybackState to media.state.
func playbackState(n int) string {
	switch n {
	case 3, 4, 5: // playing, fast forwarding, rewinding
		return "playing"
	case 2:
		return "paused"
	case 6, 8, 9, 10, 11: // buffering, connecting, skipping
		return "transitioning"
	default: // none, stopped, error
		return "stopped"
	}
}

// Ident is what identifies a device.
type Ident struct {
	Serial, Model, Name string
}

// ParseIdent parses the output of identCmd. The serial falls back to the Wi-Fi MAC.
func ParseIdent(out string) Ident {
	p := sections(out, 4)
	id := Ident{Serial: safeID(p[0]), Model: p[1], Name: p[2]}
	if id.Name == "null" {
		id.Name = ""
	}
	if id.Serial == "" || id.Serial == "unknown" {
		id.Serial = safeID(strings.ReplaceAll(p[3], ":", ""))
	}
	return id
}

func safeID(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ParseApps parses the output of appsCmd and returns the launchable apps worth
// offering: known apps that are installed and every third-party app.
func ParseApps(out string) []string {
	p := sections(out, 2)
	all, third := pkgList(p[0]), pkgList(p[1])
	set := map[string]bool{}
	for _, pk := range third {
		set[pk] = true
	}
	for _, pk := range all {
		if _, ok := knownApps[pk]; ok {
			set[pk] = true
		}
	}
	out2 := make([]string, 0, len(set))
	for pk := range set {
		out2 = append(out2, pk)
	}
	sort.Slice(out2, func(i, j int) bool { return AppName(out2[i]) < AppName(out2[j]) })
	return out2
}

func pkgList(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if pk, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"); ok && pk != "" {
			out = append(out, pk)
		}
	}
	return out
}

// knownApps names the common apps; other packages are shown by package name.
var knownApps = map[string]string{
	"com.amazon.firebat":            "Prime Video",
	"com.amazon.avod":               "Prime Video",
	"com.netflix.ninja":             "Netflix",
	"com.amazon.firetv.youtube":     "YouTube",
	"com.google.android.youtube.tv": "YouTube",
	"com.disney.disneyplus":         "Disney+",
	"com.canal.android.canal":       "Canal+",
	"com.apple.atve.amazon.appletv": "Apple TV",
	"com.wbd.stream":                "Max",
	"com.spotify.tv.android":        "Spotify",
	"deezer.android.tv":             "Deezer",
	"com.amazon.bueller.music":      "Amazon Music",
	"com.amazon.music.tv":           "Amazon Music",
	"tv.molotov.app":                "Molotov",
	"fr.francetv.pluzz":             "france.tv",
	"fr.tf1.mytf1":                  "TF1+",
	"fr.m6.m6replay":                "M6+",
	"tv.arte.plus7":                 "Arte",
	"com.plexapp.android":           "Plex",
	"org.xbmc.kodi":                 "Kodi",
	"tv.twitch.android.app":         "Twitch",
	"tv.twitch.android.viewer":      "Twitch",
	"com.amazon.tv.launcher":        "Accueil",
	"com.amazon.tv.settings.v2":     "Paramètres",
	"com.amazon.cloud9":             "Silk",
	"org.mozilla.tv.firefox":        "Firefox",
	"com.mxtech.videoplayer.ad":     "MX Player",
	"org.videolan.vlc":              "VLC",
}

// AppName returns a display name for a package.
func AppName(pkg string) string {
	if n, ok := knownApps[pkg]; ok {
		return n
	}
	return pkg
}

// appLabels returns the names offered for x-firetv.app.launch and their packages.
// Two packages with the same name (old and new Prime Video) keep the first.
func appLabels(pkgs []string) ([]string, map[string]string) {
	m := map[string]string{}
	var labels []string
	for _, pk := range pkgs {
		l := AppName(pk)
		if _, dup := m[l]; dup {
			continue
		}
		m[l] = pk
		labels = append(labels, l)
	}
	return labels, m
}

// models maps ro.product.model to a product name.
var models = map[string]string{
	"AFTM":    "Fire TV Stick (1re gén.)",
	"AFTT":    "Fire TV Stick (2e gén.)",
	"AFTMM":   "Fire TV Stick 4K",
	"AFTSSS":  "Fire TV Stick (3e gén.)",
	"AFTSS":   "Fire TV Stick Lite",
	"AFTKA":   "Fire TV Stick 4K Max",
	"AFTKM":   "Fire TV Stick 4K (2e gén.)",
	"AFTKRT":  "Fire TV Stick 4K Max (2e gén.)",
	"AFTA":    "Fire TV Cube (1re gén.)",
	"AFTR":    "Fire TV Cube (2e gén.)",
	"AFTGAZL": "Fire TV Cube (3e gén.)",
	"AFTN":    "Fire TV (3e gén.)",
}

// ModelName returns the product name for a model code.
func ModelName(code string) string {
	if n, ok := models[code]; ok {
		return n
	}
	if code == "" {
		return "Fire TV"
	}
	return code
}

// shellQuote quotes s for the Android shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
