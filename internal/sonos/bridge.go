package sonos

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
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
	NodeID       string        // to build device ids in x-sonos.group.coordinator
	Hosts        []string      // speakers given by hand (when multicast does not cross the network)
	Poll         time.Duration // state polling interval, default 2s
	Topology     time.Duration // topology and favourites refresh, default 30s
	NoDiscovery  bool          // disable SSDP
	DiscoverWait time.Duration // SSDP listening time, default 2s
	Logger       *slog.Logger
}

// Bridge keeps Ion devices in sync with the speakers of a Sonos household.
type Bridge struct {
	opt  Options
	cli  *Client
	sink Sink
	log  *slog.Logger
	kick chan struct{}

	mu      sync.Mutex
	members map[string]*speaker // by UUID
	favs    []Favorite
	last    map[string]map[string]any // last reported values, by UUID
}

type speaker struct {
	Member
	model string
	caps  string // key of the declared favourites, to republish meta only on change
}

// NewBridge returns a bridge publishing to sink.
func NewBridge(cli *Client, sink Sink, opt Options) *Bridge {
	if opt.Poll <= 0 {
		opt.Poll = 2 * time.Second
	}
	if opt.Topology <= 0 {
		opt.Topology = 30 * time.Second
	}
	if opt.DiscoverWait <= 0 {
		opt.DiscoverWait = 2 * time.Second
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	return &Bridge{opt: opt, cli: cli, sink: sink, log: opt.Logger, kick: make(chan struct{}, 1),
		members: map[string]*speaker{}, last: map[string]map[string]any{}}
}

// Run polls topology and state until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	b.Refresh(ctx)
	b.Poll(ctx)
	poll := time.NewTicker(b.opt.Poll)
	topo := time.NewTicker(b.opt.Topology)
	defer poll.Stop()
	defer topo.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-topo.C:
			b.Refresh(ctx)
		case <-poll.C:
			b.Poll(ctx)
		case <-b.kick:
			b.Poll(ctx)
		}
	}
}

// kickPoll asks Run for an immediate state poll (after an action).
func (b *Bridge) kickPoll() {
	select {
	case b.kick <- struct{}{}:
	default:
	}
}

// seeds returns the speakers to ask for the topology: known ones, manual hosts, then SSDP.
func (b *Bridge) seeds(ctx context.Context, withSSDP bool) []string {
	var out []string
	b.mu.Lock()
	for _, s := range b.members {
		out = append(out, s.Base)
	}
	b.mu.Unlock()
	for _, h := range b.opt.Hosts {
		out = append(out, BaseURL(h))
	}
	if withSSDP && !b.opt.NoDiscovery {
		found, err := Discover(ctx, b.opt.DiscoverWait)
		if err != nil {
			b.log.Warn("SSDP discovery failed", "err", err)
		}
		out = append(out, found...)
	}
	return out
}

// Refresh reloads the zone group topology and the favourites, and declares new speakers.
func (b *Bridge) Refresh(ctx context.Context) {
	var members []Member
	var from string
	for _, withSSDP := range []bool{false, true} {
		for _, base := range b.seeds(ctx, withSSDP) {
			m, err := b.cli.Topology(ctx, base)
			if err == nil && len(m) > 0 {
				members, from = m, base
				break
			}
			b.log.Debug("topology", "speaker", base, "err", err)
		}
		if members != nil {
			break
		}
	}
	if members == nil {
		b.log.Warn("no Sonos speaker found (use -hosts if multicast does not reach them)")
		return
	}
	if favs, err := b.cli.Favorites(ctx, from); err == nil {
		b.mu.Lock()
		b.favs = favs
		b.mu.Unlock()
	} else {
		b.log.Debug("favourites", "err", err)
	}

	for _, m := range members {
		b.mu.Lock()
		s := b.members[m.UUID]
		if s == nil {
			s = &speaker{}
			b.members[m.UUID] = s
		}
		s.Member = m
		needModel := s.model == ""
		b.mu.Unlock()
		if needModel {
			if d, err := b.cli.Describe(ctx, m.Base); err == nil {
				b.mu.Lock()
				s.model = strings.TrimPrefix(d.ModelName, "Sonos ")
				b.mu.Unlock()
			}
		}
	}
	// Declare once every speaker is known, so that rooms sharing a name are told apart.
	for _, m := range members {
		b.mu.Lock()
		s := b.members[m.UUID]
		b.mu.Unlock()
		b.declare(s)
		b.report(m.UUID, map[string]any{"x-sonos.group.coordinator": b.devID(m.Coord)})
	}
}

func (b *Bridge) devID(uuid string) string { return b.opt.NodeID + "." + uuid }

// declare publishes the device meta when it is new or the favourites changed.
func (b *Bridge) declare(s *speaker) {
	b.mu.Lock()
	names := make([]string, 0, len(b.favs))
	for _, f := range b.favs {
		names = append(names, f.Title)
	}
	name := s.Name
	for _, o := range b.members {
		if o != s && o.Name == s.Name && s.model != "" { // two rooms with the same name
			name = s.Name + " (" + s.model + ")"
			break
		}
	}
	key := name + "|" + s.model + "|" + strings.Join(names, "\x00")
	if key == s.caps {
		b.mu.Unlock()
		return
	}
	s.caps = key
	d := connector.Device{Local: s.UUID, Name: name, Room: s.Name, Vendor: "Sonos", Model: s.model, Caps: Caps(names)}
	b.mu.Unlock()
	b.sink.AddDevice(d)
}

// Caps returns the capabilities of a speaker; favourites become the values of
// x-sonos.favorite.play's argument so that editors can offer them.
func Caps(favorites []string) map[string]protocol.CapDecl {
	fav := protocol.TypeDecl{Type: "string"}
	if len(favorites) > 0 {
		fav = protocol.TypeDecl{Type: "enum", Values: favorites}
	}
	str := protocol.TypeDecl{Type: "string"}
	return map[string]protocol.CapDecl{
		"media":  {},
		"volume": {},
		"x-sonos.favorite": {Cmds: map[string]protocol.CmdDecl{
			"play": {Args: map[string]protocol.TypeDecl{"name": fav}, Required: []string{"name"}},
		}},
		"x-sonos.group": {
			Attrs: map[string]protocol.TypeDecl{"coordinator": str},
			Cmds: map[string]protocol.CmdDecl{
				"join":  {Args: map[string]protocol.TypeDecl{"target": str}, Required: []string{"target"}},
				"leave": {},
			},
		},
	}
}

// Poll reads the state of every group and the volume of every speaker.
func (b *Bridge) Poll(ctx context.Context) {
	b.mu.Lock()
	sp := make([]Member, 0, len(b.members))
	for _, s := range b.members {
		sp = append(sp, s.Member)
	}
	b.mu.Unlock()

	status := map[string]*Status{} // by coordinator UUID
	for _, m := range sp {
		if !m.IsCoord {
			continue
		}
		st, err := b.cli.Status(ctx, m.Base)
		if err != nil {
			b.log.Debug("status", "speaker", m.Name, "err", err)
			continue
		}
		status[m.UUID] = st
	}
	for _, m := range sp {
		set := map[string]any{}
		if m.IsCoord && status[m.UUID] != nil {
			connector.MarkSeen(b.sink, m.UUID)
		}
		if st := status[m.Coord]; st != nil {
			set["media.state"] = st.State
			set["media.title"] = st.Track.Title
			set["media.artist"] = st.Track.Artist
			set["media.album"] = st.Track.Album
			set["media.art"] = st.Track.Art
			set["media.source"] = Source(st.Track.URI)
		}
		if vol, mute, err := b.cli.Volume(ctx, m.Base); err == nil {
			connector.MarkSeen(b.sink, m.UUID)
			set["volume.value"] = vol
			set["volume.muted"] = mute
		}
		b.report(m.UUID, set)
	}
}

// report publishes the values that changed since last time.
func (b *Bridge) report(uuid string, set map[string]any) {
	b.mu.Lock()
	last := b.last[uuid]
	if last == nil {
		last = map[string]any{}
		b.last[uuid] = last
	}
	changed := map[string]any{}
	for k, v := range set {
		if old, ok := last[k]; !ok || old != v {
			changed[k] = v
			last[k] = v
		}
	}
	b.mu.Unlock()
	if len(changed) > 0 {
		b.sink.SetAttrs(uuid, changed)
	}
}

// Action implements connector.ActionFunc.
func (b *Bridge) Action(ctx context.Context, local, cmd string, args map[string]any) error {
	b.mu.Lock()
	s := b.members[local]
	var me, coord Member
	if s != nil {
		me = s.Member
		coord = me
		if c := b.members[me.Coord]; c != nil {
			coord = c.Member
		}
	}
	b.mu.Unlock()
	if s == nil {
		return &connector.ActionError{Code: protocol.CodeUnknownDevice, Msg: local}
	}
	err := b.do(ctx, me, coord, cmd, args)
	if err == nil {
		b.kickPoll()
	}
	return actionErr(err)
}

func (b *Bridge) do(ctx context.Context, me, coord Member, cmd string, args map[string]any) error {
	switch cmd {
	case "media.play":
		return b.cli.Transport(ctx, coord.Base, "Play")
	case "media.pause":
		return b.pause(ctx, coord.Base)
	case "media.stop":
		return b.cli.Transport(ctx, coord.Base, "Stop")
	case "media.next":
		return b.cli.Transport(ctx, coord.Base, "Next")
	case "media.previous":
		return b.cli.Transport(ctx, coord.Base, "Previous")
	case "media.toggle":
		st, err := b.cli.Status(ctx, coord.Base)
		if err != nil {
			return err
		}
		if st.State == "playing" || st.State == "transitioning" {
			return b.pause(ctx, coord.Base)
		}
		return b.cli.Transport(ctx, coord.Base, "Play")

	case "volume.set":
		v, ok := intArg(args, "value")
		if !ok {
			return badArgs("value must be an integer")
		}
		if err := b.cli.SetVolume(ctx, me.Base, v); err != nil {
			return err
		}
		b.report(me.UUID, map[string]any{"volume.value": clamp(v, 0, 100)})
		return nil
	case "volume.step":
		d, ok := intArg(args, "delta")
		if !ok {
			return badArgs("delta must be an integer")
		}
		v, err := b.cli.StepVolume(ctx, me.Base, d)
		if err != nil {
			return err
		}
		b.report(me.UUID, map[string]any{"volume.value": v})
		return nil
	case "volume.mute", "volume.unmute":
		mute := cmd == "volume.mute"
		if err := b.cli.SetMute(ctx, me.Base, mute); err != nil {
			return err
		}
		b.report(me.UUID, map[string]any{"volume.muted": mute})
		return nil

	case "x-sonos.favorite.play":
		name, _ := args["name"].(string)
		f, ok := b.favorite(name)
		if !ok {
			return badArgs(fmt.Sprintf("unknown favourite %q", name))
		}
		return b.cli.PlayFavorite(ctx, coord.Base, coord.UUID, f)

	case "x-sonos.group.join":
		target, _ := args["target"].(string)
		t, ok := b.find(target)
		if !ok {
			return badArgs(fmt.Sprintf("unknown speaker %q", target))
		}
		if t.Coord == me.UUID || t.UUID == me.UUID {
			return nil
		}
		err := b.cli.Join(ctx, me.Base, t.Coord)
		if err == nil {
			b.refreshSoon()
		}
		return err
	case "x-sonos.group.leave":
		err := b.cli.Leave(ctx, me.Base)
		if err == nil {
			b.refreshSoon()
		}
		return err
	}
	return &connector.ActionError{Code: protocol.CodeUnknownCommand, Msg: cmd}
}

// pause falls back to Stop for sources that cannot pause (radio, TV: UPnP error 701).
func (b *Bridge) pause(ctx context.Context, base string) error {
	err := b.cli.Transport(ctx, base, "Pause")
	var ue *UPnPError
	if errors.As(err, &ue) && ue.Code == "701" {
		return b.cli.Transport(ctx, base, "Stop")
	}
	return err
}

// refreshSoon reloads the topology shortly after a grouping change.
func (b *Bridge) refreshSoon() {
	time.AfterFunc(time.Second, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		b.Refresh(ctx)
		b.kickPoll()
	})
}

func (b *Bridge) favorite(name string) (Favorite, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, f := range b.favs {
		if strings.EqualFold(f.Title, strings.TrimSpace(name)) {
			return f, true
		}
	}
	return Favorite{}, false
}

// find resolves a device id ("sonos.RINCON_x"), a RINCON id or a room name.
func (b *Bridge) find(target string) (Member, bool) {
	target = strings.TrimPrefix(target, b.opt.NodeID+".")
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.members[target]; s != nil {
		return s.Member, true
	}
	for _, s := range b.members {
		if strings.EqualFold(s.Name, target) {
			return s.Member, true
		}
	}
	return Member{}, false
}

// Speakers returns the known speakers sorted by room name (for logs and tests).
func (b *Bridge) Speakers() []Member {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Member, 0, len(b.members))
	for _, s := range b.members {
		out = append(out, s.Member)
	}
	slices.SortFunc(out, func(a, c Member) int { return strings.Compare(a.Name, c.Name) })
	return out
}

func actionErr(err error) error {
	var ae *connector.ActionError
	var ue *UPnPError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return err
	case errors.Is(err, ErrUnreachable):
		return &connector.ActionError{Code: protocol.CodeUnreachable, Msg: err.Error()}
	case errors.As(err, &ue):
		return &connector.ActionError{Code: protocol.CodeInternal, Msg: ue.Error()}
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
