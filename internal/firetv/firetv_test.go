package firetv

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

const dumpPower = `  mWakefulness=Awake
  Display Power: state=ON`

const dumpWindow = `  mCurrentFocus=Window{2b1c3e4 u0 com.netflix.ninja/com.netflix.ninja.MainActivity}
  mFocusedApp=AppWindowToken{8f3a1b2 token=Token{55aa ActivityRecord{77bb u0 com.netflix.ninja/.MainActivity t42}}}`

const dumpMedia = `MEDIA SESSION SERVICE (dumpsys media_session)

  Sessions Stack - have 2 sessions:
    SpotifyMediaSession com.spotify.tv.android/spotify-media-session (userId=0)
      ownerPid=3210, ownerUid=10087, userId=0
      package=com.spotify.tv.android
      launchIntent=null
      active=true
      flags=3
      rating type=0
      controllers: 1
      state=PlaybackState {state=2, position=12000, buffered position=0, speed=0.0, updated=123, actions=822, custom actions=[], active item id=-1, error=null}
      audioAttrs=AudioAttributes: usage=USAGE_MEDIA content=CONTENT_TYPE_MUSIC flags=0x800 tags= bundle=null
      metadata: size=7, description=Bohemian Rhapsody, Queen, A Night at the Opera
    NetflixMediaSession com.netflix.ninja/NetflixMediaSession (userId=0)
      ownerPid=4321, ownerUid=10090, userId=0
      package=com.netflix.ninja
      active=true
      state=PlaybackState {state=3, position=60000, buffered position=0, speed=1.0, updated=456, actions=0, custom actions=[], active item id=0, error=null}
      metadata: size=3, description=Stranger Things, null, null
`

func pollOut(power, window, media string) string {
	return power + "\n" + sep + "\n" + window + "\n" + sep + "\n" + media
}

func TestParseStatus(t *testing.T) {
	st := ParseStatus(pollOut(dumpPower, dumpWindow, dumpMedia))
	want := Status{Awake: true, App: "com.netflix.ninja", State: "playing", Title: "Stranger Things", Player: "com.netflix.ninja"}
	if st != want {
		t.Fatalf("got %+v, want %+v", st, want)
	}

	// Launcher focused, music paused in the background: not reported (not playing).
	launcher := "  mCurrentFocus=Window{1 u0 com.amazon.tv.launcher/com.amazon.tv.launcher.ui.HomeActivity}"
	media := strings.Replace(dumpMedia, "state=3", "state=1", 1)
	st = ParseStatus(pollOut(dumpPower, launcher, media))
	if st.App != "com.amazon.tv.launcher" || st.State != "stopped" || st.Title != "" {
		t.Fatalf("launcher: %+v", st)
	}
	// Music playing in the background is reported.
	media = strings.Replace(media, "state=2", "state=3", 1)
	st = ParseStatus(pollOut(dumpPower, launcher, media))
	if st.State != "playing" || st.Title != "Bohemian Rhapsody" || st.Artist != "Queen" || st.Player != "com.spotify.tv.android" {
		t.Fatalf("background music: %+v", st)
	}

	// Asleep: nothing playing.
	st = ParseStatus(pollOut("  mWakefulness=Asleep", "  mCurrentFocus=null\n  mFocusedApp=null", dumpMedia))
	if st.Awake || st.State != "stopped" || st.App != "" {
		t.Fatalf("asleep: %+v", st)
	}
	// Screensaver counts as on; focus read from mFocusedApp.
	st = ParseStatus(pollOut("  mWakefulness=Dreaming", "  mCurrentFocus=null\n"+strings.Split(dumpWindow, "\n")[1], ""))
	if !st.Awake || st.App != "com.netflix.ninja" {
		t.Fatalf("dreaming: %+v", st)
	}
}

func TestParseIdentAndApps(t *testing.T) {
	id := ParseIdent("G4N0AB12345678\n" + sep + "\nAFTKA\n" + sep + "\nFire TV de Fred\n" + sep + "\n44:00:49:aa:bb:cc\n")
	if id != (Ident{Serial: "G4N0AB12345678", Model: "AFTKA", Name: "Fire TV de Fred"}) {
		t.Fatalf("ident: %+v", id)
	}
	if ModelName(id.Model) != "Fire TV Stick 4K Max" {
		t.Fatal(ModelName(id.Model))
	}
	id = ParseIdent("\n" + sep + "\nAFTMM\n" + sep + "\nnull\n" + sep + "\n44:00:49:aa:bb:cc\n")
	if id.Serial != "440049aabbcc" || id.Name != "" {
		t.Fatalf("fallback ident: %+v", id)
	}

	apps := ParseApps("package:com.amazon.tv.launcher\npackage:com.amazon.firebat\npackage:com.amazon.avod\npackage:android\npackage:com.netflix.ninja\n" +
		sep + "\npackage:com.netflix.ninja\npackage:org.example.custom\n")
	labels, byLabel := appLabels(apps)
	if strings.Join(labels, ",") != "Accueil,Netflix,Prime Video,org.example.custom" {
		t.Fatalf("labels: %v", labels)
	}
	if byLabel["Netflix"] != "com.netflix.ninja" || !strings.HasPrefix(byLabel["Prime Video"], "com.amazon.") {
		t.Fatalf("byLabel: %v", byLabel)
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote(`l'été; rm -rf /`); got != `'l'\''été; rm -rf /'` {
		t.Fatal(got)
	}
}

var (
	keyOnce sync.Once
	testKey *rsa.PrivateKey
)

func key(t *testing.T) *rsa.PrivateKey {
	keyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		testKey = k
	})
	return testKey
}

func TestADBAuthAndShell(t *testing.T) {
	ctx := context.Background()
	big := strings.Repeat("x", 5000)
	f := newFakeTV(t, func(cmd string) string {
		if cmd == "big" {
			return big
		}
		return "echo:" + cmd + "\n"
	})
	k := key(t)

	// The prompt is ignored: unauthorized after authWait.
	f.setApprove(false)
	if _, err := Dial(ctx, f.addr(), k, 300*time.Millisecond); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("want unauthorized, got %v", err)
	}
	// The user accepts: the key is sent, then known (signature only).
	f.setApprove(true)
	for i := range 2 {
		c, err := Dial(ctx, f.addr(), k, time.Second)
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		if !strings.Contains(c.Banner, "AFTKA") {
			t.Fatalf("banner %q", c.Banner)
		}
		out, err := c.Shell(ctx, "hello")
		if err != nil || out != "echo:hello\n" {
			t.Fatalf("shell: %q %v", out, err)
		}
		out, err = c.Shell(ctx, "big")
		if err != nil || out != big {
			t.Fatalf("big shell: %d bytes, %v", len(out), err)
		}
		c.Close()
	}
	if len(f.keys) != 1 {
		t.Fatalf("keys stored: %d", len(f.keys))
	}
	if _, err := Dial(ctx, "127.0.0.1:1", k, time.Second); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("want unreachable, got %v", err)
	}
}

func TestKeyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "adbkey")
	k1, created, err := LoadOrCreateKey(p)
	if err != nil || !created {
		t.Fatal(err, created)
	}
	k2, created, err := LoadOrCreateKey(p)
	if err != nil || created || !k1.Equal(k2) {
		t.Fatal("key not reloaded", err, created)
	}
	if _, err := AndroidPublicKey(&k1.PublicKey, "x"); err != nil {
		t.Fatal(err)
	}
}

type fakeSink struct {
	mu    sync.Mutex
	devs  map[string]connector.Device
	state map[string]map[string]any
}

func (s *fakeSink) AddDevice(d connector.Device) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devs[d.Local] = d
}

func (s *fakeSink) SetAttrs(local string, set map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state[local] == nil {
		s.state[local] = map[string]any{}
	}
	for k, v := range set {
		s.state[local][k] = v
	}
}

func (s *fakeSink) attr(local, k string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state[local][k]
}

func TestBridge(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	power := dumpPower
	f := newFakeTV(t, func(cmd string) string {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case identCmd:
			return "G4N0AB12345678\n" + sep + "\nAFTKA\n" + sep + "\nSalon\n" + sep + "\n"
		case appsCmd:
			return "package:com.netflix.ninja\npackage:com.amazon.firebat\n" + sep + "\npackage:com.netflix.ninja\n"
		case pollCmd:
			return pollOut(power, dumpWindow, dumpMedia)
		}
		if cmd == "input keyevent 223" {
			power = "  mWakefulness=Asleep"
		}
		return ""
	})
	sink := &fakeSink{devs: map[string]connector.Device{}, state: map[string]map[string]any{}}
	cache := filepath.Join(t.TempDir(), "tvs.json")
	b := NewBridge(sink, Options{Hosts: []string{f.addr()}, Key: key(t), CacheFile: cache, AuthWait: time.Second})
	tv := b.tvs[0]
	if st := b.PollTV(ctx, tv); st != adbConnected {
		t.Fatalf("poll: %s", st)
	}
	const id = "G4N0AB12345678"
	d, ok := sink.devs[id]
	if !ok || d.Name != "Salon" || d.Model != "Fire TV Stick 4K Max" || d.Vendor != "Amazon" {
		t.Fatalf("device: %+v", sink.devs)
	}
	if v := d.Caps["x-firetv.app"].Cmds["launch"].Args["app"].Values; strings.Join(v, ",") != "Netflix,Prime Video" {
		t.Fatalf("apps enum: %v", v)
	}
	for k, want := range map[string]any{"onoff.on": true, "media.state": "playing", "media.title": "Stranger Things",
		"media.source": "Netflix", "x-firetv.app.current": "Netflix", "x-firetv.adb.status": "connected"} {
		if got := sink.attr(id, k); got != want {
			t.Errorf("%s = %v, want %v", k, got, want)
		}
	}
	if err := protocol.CheckArgs(d.Caps["x-firetv.remote"].Cmds["key"], map[string]any{"key": "home", "repeat": int64(2)}); err != nil {
		t.Fatal(err)
	}

	act := func(cmd string, args map[string]any) error { return b.Action(ctx, id, cmd, args) }
	if err := act("onoff.off", nil); err != nil {
		t.Fatal(err)
	}
	b.PollTV(ctx, tv)
	if sink.attr(id, "onoff.on") != false || sink.attr(id, "media.state") != "stopped" {
		t.Fatalf("after off: %v", sink.state[id])
	}
	if err := act("x-firetv.remote.key", map[string]any{"key": "down", "repeat": int64(3)}); err != nil {
		t.Fatal(err)
	}
	if err := act("x-firetv.remote.text", map[string]any{"value": "the office"}); err != nil {
		t.Fatal(err)
	}
	if err := act("x-firetv.app.launch", map[string]any{"app": "Netflix"}); err != nil {
		t.Fatal(err)
	}
	if err := act("media.toggle", nil); err != nil {
		t.Fatal(err)
	}
	var ae *connector.ActionError
	if err := act("x-firetv.app.launch", map[string]any{"app": "Molotov"}); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("missing app: %v", err)
	}
	if err := act("x-firetv.remote.key", map[string]any{"key": "nope"}); !errors.As(err, &ae) || ae.Code != protocol.CodeBadArgs {
		t.Fatalf("bad key: %v", err)
	}
	if err := b.Action(ctx, "other", "onoff.on", nil); !errors.As(err, &ae) || ae.Code != protocol.CodeUnknownDevice {
		t.Fatalf("unknown device: %v", err)
	}

	got := strings.Join(f.commands(), "\n")
	for _, want := range []string{"input keyevent 223", "input keyevent 20 20 20", "input text 'the%soffice'",
		"monkey -p 'com.netflix.ninja' -c android.intent.category.LEANBACK_LAUNCHER 1", "input keyevent 85"} {
		if !strings.Contains(got, want) {
			t.Errorf("command %q not sent; sent:\n%s", want, got)
		}
	}

	// The TV goes away: status offline, actions unreachable, device still known
	// at the next start thanks to the cache.
	f.ln.Close()
	tv.mu.Lock()
	tv.conn.Close()
	tv.mu.Unlock()
	if st := b.PollTV(ctx, tv); st != adbOffline || sink.attr(id, "x-firetv.adb.status") != "offline" {
		t.Fatalf("offline: %s %v", st, sink.attr(id, "x-firetv.adb.status"))
	}
	if err := act("onoff.on", nil); !errors.As(err, &ae) || ae.Code != protocol.CodeUnreachable {
		t.Fatalf("unreachable: %v", err)
	}
	sink2 := &fakeSink{devs: map[string]connector.Device{}, state: map[string]map[string]any{}}
	b2 := NewBridge(sink2, Options{Hosts: []string{f.addr()}, Key: key(t), CacheFile: cache, Retry: time.Hour})
	cctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	b2.Run(cctx)
	if d, ok := sink2.devs[id]; !ok || d.Name != "Salon" || sink2.attr(id, "x-firetv.adb.status") != "offline" {
		t.Fatalf("cached device: %+v %v", sink2.devs, sink2.state)
	}
}
