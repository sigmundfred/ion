package firetv

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// Sink is the part of connector.Node the bridge uses (an interface for tests).
type Sink interface {
	AddDevice(d connector.Device)
	SetAttrs(local string, set map[string]any)
}

// Options configures a Bridge.
type Options struct {
	Hosts     []string // "192.168.1.40" or "192.168.1.40:5555"
	Key       *rsa.PrivateKey
	CacheFile string        // remembers the identity of each host, to declare TVs that are off at start-up
	Poll      time.Duration // state polling interval, default 3s
	Apps      time.Duration // installed apps refresh, default 10min
	AuthWait  time.Duration // time left to accept the ADB prompt on the TV, default 60s
	Retry     time.Duration // delay before reconnecting to an unreachable TV, default 10s
	Logger    *slog.Logger
}

// Key codes (android.view.KeyEvent) offered by x-firetv.remote.key.
var keyCodes = map[string]int{
	"up": 19, "down": 20, "left": 21, "right": 22, "select": 23, "back": 4, "home": 3,
	"menu": 82, "settings": 176, "play_pause": 85, "rewind": 89, "fast_forward": 90,
	"volume_up": 24, "volume_down": 25, "mute": 164, "power": 26, "sleep": 223, "wakeup": 224,
}

// ADB link status reported in x-firetv.adb.status.
const (
	adbConnected    = "connected"
	adbUnauthorized = "unauthorized"
	adbOffline      = "offline"
)

// Bridge keeps one Ion device per Fire TV in sync.
type Bridge struct {
	opt  Options
	sink Sink
	log  *slog.Logger
	tvs  []*tv

	cacheMu sync.Mutex
	cache   map[string]Ident // by host
}

type tv struct {
	host string
	kick chan struct{}

	mu       sync.Mutex
	conn     *Conn
	id       Ident
	apps     []string // packages offered for launch
	appsAt   time.Time
	declared string // key of the declared meta
	adb      string
	last     map[string]any
	awake    bool
}

// NewBridge returns a bridge publishing to sink.
func NewBridge(sink Sink, opt Options) *Bridge {
	if opt.Poll <= 0 {
		opt.Poll = 3 * time.Second
	}
	if opt.Apps <= 0 {
		opt.Apps = 10 * time.Minute
	}
	if opt.AuthWait <= 0 {
		opt.AuthWait = 60 * time.Second
	}
	if opt.Retry <= 0 {
		opt.Retry = 10 * time.Second
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	b := &Bridge{opt: opt, sink: sink, log: opt.Logger, cache: map[string]Ident{}}
	b.loadCache()
	for _, h := range opt.Hosts {
		h = HostPort(h)
		t := &tv{host: h, kick: make(chan struct{}, 1), last: map[string]any{}}
		if id, ok := b.cache[h]; ok {
			t.id = id
		}
		b.tvs = append(b.tvs, t)
	}
	return b
}

// HostPort adds the default ADB port to a host.
func HostPort(h string) string {
	h = strings.TrimSpace(h)
	if _, _, err := net.SplitHostPort(h); err != nil {
		return net.JoinHostPort(h, "5555")
	}
	return h
}

// Run declares the TVs known from the cache, then polls each TV in its own
// goroutine until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, t := range b.tvs {
		if t.id.Serial != "" {
			b.declare(t)
			b.report(t, map[string]any{"x-firetv.adb.status": adbOffline})
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.loop(ctx, t)
		}()
	}
	wg.Wait()
	for _, t := range b.tvs {
		t.mu.Lock()
		if t.conn != nil {
			t.conn.Close()
		}
		t.mu.Unlock()
	}
}

func (b *Bridge) loop(ctx context.Context, t *tv) {
	for {
		wait := b.opt.Poll
		switch b.PollTV(ctx, t) {
		case adbOffline:
			wait = b.opt.Retry
		case adbUnauthorized:
			wait = 6 * b.opt.Retry // do not show the prompt on the TV in a loop
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-t.kick:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// connect returns the TV's connection, dialing it if needed.
func (b *Bridge) connect(ctx context.Context, t *tv, authWait time.Duration) (*Conn, error) {
	t.mu.Lock()
	c := t.conn
	t.mu.Unlock()
	if c != nil && !c.Broken() {
		return c, nil
	}
	c, err := Dial(ctx, t.host, b.opt.Key, authWait)
	if err != nil {
		st := adbOffline
		if errors.Is(err, ErrUnauthorized) {
			st = adbUnauthorized
			b.log.Warn("Fire TV did not accept the key: confirm \"Allow USB debugging\" on the TV (tick \"Always allow\")", "host", t.host)
		} else {
			b.log.Debug("connect", "host", t.host, "err", err)
		}
		b.setADB(t, st)
		return nil, err
	}
	idOut, err := c.Shell(ctx, identCmd)
	if err != nil {
		c.Close()
		b.setADB(t, adbOffline)
		return nil, err
	}
	id := ParseIdent(idOut)
	if id.Serial == "" {
		id.Serial = safeID(strings.NewReplacer(".", "_", ":", "_").Replace(t.host))
	}
	t.mu.Lock()
	if t.conn != nil {
		t.conn.Close()
	}
	t.conn = c
	changed := t.id != id
	t.id = id
	t.mu.Unlock()
	b.log.Info("Fire TV connected", "host", t.host, "name", id.Name, "model", ModelName(id.Model), "id", id.Serial)
	if changed {
		b.saveCache(t.host, id)
	}
	b.declare(t)
	b.setADB(t, adbConnected)
	return c, nil
}

func (b *Bridge) setADB(t *tv, st string) {
	t.mu.Lock()
	t.adb = st
	ok := t.id.Serial != ""
	t.mu.Unlock()
	if ok {
		b.report(t, map[string]any{"x-firetv.adb.status": st})
	}
}

// PollTV reads the state of one TV and returns its ADB status.
func (b *Bridge) PollTV(ctx context.Context, t *tv) string {
	c, err := b.connect(ctx, t, b.opt.AuthWait)
	if err != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.adb
	}
	t.mu.Lock()
	needApps := time.Since(t.appsAt) > b.opt.Apps
	t.mu.Unlock()
	if needApps {
		if out, err := c.Shell(ctx, appsCmd); err == nil {
			t.mu.Lock()
			t.apps, t.appsAt = ParseApps(out), time.Now()
			t.mu.Unlock()
			b.declare(t)
		}
	}
	out, err := c.Shell(ctx, pollCmd)
	if err != nil {
		b.log.Debug("poll", "host", t.host, "err", err)
		b.setADB(t, adbOffline)
		return adbOffline
	}
	st := ParseStatus(out)
	t.mu.Lock()
	t.awake = st.Awake
	local := t.id.Serial
	t.mu.Unlock()
	if local != "" {
		connector.MarkSeen(b.sink, local)
	}
	app := ""
	if st.Awake && st.App != "" {
		app = AppName(st.App)
	}
	source := app
	if st.Player != "" {
		source = AppName(st.Player)
	}
	b.report(t, map[string]any{
		"onoff.on":             st.Awake,
		"media.state":          st.State,
		"media.title":          st.Title,
		"media.artist":         st.Artist,
		"media.source":         source,
		"x-firetv.app.current": app,
	})
	return adbConnected
}

// declare publishes the device meta when it is new or its app list changed.
func (b *Bridge) declare(t *tv) {
	t.mu.Lock()
	labels, _ := appLabels(t.apps)
	name := t.id.Name
	if name == "" {
		name = ModelName(t.id.Model)
	}
	key := t.id.Serial + "|" + name + "|" + t.id.Model + "|" + strings.Join(labels, "\x00")
	if t.id.Serial == "" || key == t.declared {
		t.mu.Unlock()
		return
	}
	t.declared = key
	d := connector.Device{Local: t.id.Serial, Name: name, Vendor: "Amazon", Model: ModelName(t.id.Model), Caps: Caps(labels)}
	t.mu.Unlock()
	b.sink.AddDevice(d)
}

// Caps returns the capabilities of a Fire TV; the installed apps become the
// values of x-firetv.app.launch's argument so that editors can offer them.
func Caps(apps []string) map[string]protocol.CapDecl {
	str := protocol.TypeDecl{Type: "string"}
	app := str
	if len(apps) > 0 {
		app = protocol.TypeDecl{Type: "enum", Values: apps}
	}
	keys := make([]string, 0, len(keyCodes))
	for k := range keyCodes {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	one, twenty := 1.0, 20.0
	return map[string]protocol.CapDecl{
		"onoff": {},
		"media": {},
		"x-firetv.app": {
			Attrs: map[string]protocol.TypeDecl{"current": str},
			Cmds: map[string]protocol.CmdDecl{
				"launch": {Args: map[string]protocol.TypeDecl{"app": app}, Required: []string{"app"}},
			},
		},
		"x-firetv.remote": {Cmds: map[string]protocol.CmdDecl{
			"key": {Args: map[string]protocol.TypeDecl{
				"key":    {Type: "enum", Values: keys},
				"repeat": {Type: "int", Min: &one, Max: &twenty},
			}, Required: []string{"key"}},
			"text": {Args: map[string]protocol.TypeDecl{"value": str}, Required: []string{"value"}},
		}},
		"x-firetv.adb": {Attrs: map[string]protocol.TypeDecl{
			"status": {Type: "enum", Values: []string{adbConnected, adbUnauthorized, adbOffline}},
		}},
	}
}

// report publishes the values that changed since last time.
func (b *Bridge) report(t *tv, set map[string]any) {
	t.mu.Lock()
	local := t.id.Serial
	changed := map[string]any{}
	for k, v := range set {
		if old, ok := t.last[k]; !ok || old != v {
			changed[k] = v
			t.last[k] = v
		}
	}
	t.mu.Unlock()
	if len(changed) > 0 && local != "" {
		b.sink.SetAttrs(local, changed)
	}
}

func (b *Bridge) find(local string) *tv {
	for _, t := range b.tvs {
		t.mu.Lock()
		ok := t.id.Serial == local
		t.mu.Unlock()
		if ok {
			return t
		}
	}
	return nil
}

// Action implements connector.ActionFunc.
func (b *Bridge) Action(ctx context.Context, local, cmd string, args map[string]any) error {
	t := b.find(local)
	if t == nil {
		return &connector.ActionError{Code: protocol.CodeUnknownDevice, Msg: local}
	}
	c, err := b.connect(ctx, t, time.Second)
	if err != nil {
		return actionErr(err)
	}
	shell, err := b.command(t, cmd, args)
	if err != nil {
		return err
	}
	out, err := c.Shell(ctx, shell)
	if err != nil {
		return actionErr(err)
	}
	if cmd == "x-firetv.app.launch" && strings.Contains(out, "No activities found") {
		return &connector.ActionError{Code: protocol.CodeInternal, Msg: "the app has no launcher activity"}
	}
	select {
	case t.kick <- struct{}{}:
	default:
	}
	return nil
}

// command translates an Ion command into a shell line.
func (b *Bridge) command(t *tv, cmd string, args map[string]any) (string, error) {
	key := func(codes ...int) string {
		s := make([]string, len(codes))
		for i, c := range codes {
			s[i] = strconv.Itoa(c)
		}
		return "input keyevent " + strings.Join(s, " ")
	}
	switch cmd {
	case "onoff.on":
		return key(224), nil
	case "onoff.off":
		return key(223), nil
	case "onoff.toggle":
		t.mu.Lock()
		awake := t.awake
		t.mu.Unlock()
		if awake {
			return key(223), nil
		}
		return key(224), nil
	case "media.play":
		return key(126), nil
	case "media.pause":
		return key(127), nil
	case "media.toggle":
		return key(85), nil
	case "media.stop":
		return key(86), nil
	case "media.next":
		return key(87), nil
	case "media.previous":
		return key(88), nil

	case "x-firetv.remote.key":
		name, _ := args["key"].(string)
		code, ok := keyCodes[name]
		if !ok {
			return "", badArgs("unknown key " + name)
		}
		n := 1
		if r, ok := intArg(args, "repeat"); ok {
			if r < 1 || r > 20 {
				return "", badArgs("repeat must be between 1 and 20")
			}
			n = r
		}
		codes := make([]int, n)
		for i := range codes {
			codes[i] = code
		}
		return key(codes...), nil

	case "x-firetv.remote.text":
		v, _ := args["value"].(string)
		if v == "" {
			return "", badArgs("value must be a non-empty string")
		}
		// "input text" types %s as a space.
		return "input text " + shellQuote(strings.ReplaceAll(v, " ", "%s")), nil

	case "x-firetv.app.launch":
		name, _ := args["app"].(string)
		t.mu.Lock()
		_, byLabel := appLabels(t.apps)
		installed := slices.Contains(t.apps, name)
		t.mu.Unlock()
		pkg, ok := byLabel[name]
		if !ok && installed {
			pkg, ok = name, true
		}
		if !ok {
			return "", badArgs("app not installed: " + name)
		}
		q := shellQuote(pkg)
		// Fire TV apps declare the leanback launcher category; phone apps only LAUNCHER.
		return key(224) + "; monkey -p " + q + " -c android.intent.category.LEANBACK_LAUNCHER 1 2>&1 | grep -q 'No activities' && " +
			"monkey -p " + q + " -c android.intent.category.LAUNCHER 1 2>&1 | grep 'No activities'; true", nil
	}
	return "", &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
}

func actionErr(err error) error {
	var ae *connector.ActionError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return err
	case errors.Is(err, ErrUnauthorized):
		return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: err.Error()}
	case errors.Is(err, ErrUnreachable):
		return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: err.Error()}
	default:
		return err
	}
}

func badArgs(msg string) error { return &connector.ActionError{Code: protocol.CodeBadArgs, Msg: msg} }

func intArg(args map[string]any, k string) (int, bool) {
	switch v := args[k].(type) {
	case int64:
		return int(v), true
	case int:
		return v, true
	case float64:
		return int(v), v == float64(int(v))
	case uint64:
		return int(v), true
	}
	return 0, false
}

// TVs returns the host and identity of each TV (for logs and tests).
func (b *Bridge) TVs() map[string]Ident {
	out := map[string]Ident{}
	for _, t := range b.tvs {
		t.mu.Lock()
		out[t.host] = t.id
		t.mu.Unlock()
	}
	return out
}

func (b *Bridge) loadCache() {
	if b.opt.CacheFile == "" {
		return
	}
	data, err := os.ReadFile(b.opt.CacheFile)
	if err != nil {
		return
	}
	if err := json.Unmarshal(data, &b.cache); err != nil {
		b.log.Warn("ignoring the TV cache", "file", b.opt.CacheFile, "err", err)
	}
}

func (b *Bridge) saveCache(host string, id Ident) {
	if b.opt.CacheFile == "" {
		return
	}
	b.cacheMu.Lock()
	defer b.cacheMu.Unlock()
	b.cache[host] = id
	data, _ := json.MarshalIndent(b.cache, "", "  ")
	if err := os.MkdirAll(filepath.Dir(b.opt.CacheFile), 0o700); err == nil {
		err = os.WriteFile(b.opt.CacheFile, data, 0o600)
		if err != nil {
			b.log.Warn("cannot save the TV cache", "err", fmt.Sprint(err))
		}
	}
}
