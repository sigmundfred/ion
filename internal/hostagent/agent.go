// Package hostagent exposes the machine it runs on as an Ion device: CPU,
// memory, disks, temperature, network traffic and uptime. The device carries
// the MAC address of the interface holding the default route, so that the core
// proposes to merge it with the views of the Bbox and the Deco.
package hostagent

import (
	"context"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

// Local is the local id of the machine device.
const Local = "machine"

// Sink is the part of connector.Node the agent uses (an interface for tests).
type Sink interface {
	AddDevice(d connector.Device)
	SetAttrs(local string, set map[string]any)
	Signal(local, sig string, data map[string]any)
}

// Disk is a mounted filesystem to watch.
type Disk struct {
	Path  string // mount point, e.g. "/"
	Label string // "" for the first disk (capability x-host.disk), else x-host.disk.<label>
}

// Options configures an Agent.
type Options struct {
	Name     string        // device name, default the host name
	Poll     time.Duration // default 30s
	Disks    []Disk        // default "/"
	Iface    string        // interface whose MAC is published; "" = the one with the default route
	HighTemp float64       // °C above which the x-host.alert hot signal fires; 0 = never
	Logger   *slog.Logger
}

// Agent samples the machine and reports it.
type Agent struct {
	opt  Options
	sys  System
	sink Sink
	log  *slog.Logger

	prevCPU  CPUTimes
	prevNet  NetCounters
	prevAt   time.Time
	hot      bool
	declared string // signature of the last declared meta
	last     map[string]any
}

// New returns an agent reading the machine through sys.
func New(sys System, sink Sink, opt Options) *Agent {
	if opt.Poll <= 0 {
		opt.Poll = 30 * time.Second
	}
	if len(opt.Disks) == 0 {
		opt.Disks = []Disk{{Path: "/"}}
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	return &Agent{opt: opt, sys: sys, sink: sink, log: opt.Logger, last: map[string]any{}}
}

// DiskCap is the capability name of a watched disk.
func DiskCap(d Disk) string {
	if d.Label == "" {
		return "x-host.disk"
	}
	return "x-host.disk." + d.Label
}

var (
	tStr  = protocol.TypeDecl{Type: "string"}
	tPct  = protocol.TypeDecl{Type: "float", Unit: "%", Min: f(0), Max: f(100)}
	tLoad = protocol.TypeDecl{Type: "float", Min: f(0)}
	tMB   = protocol.TypeDecl{Type: "float", Unit: "Mo", Min: f(0)}
	tGB   = protocol.TypeDecl{Type: "float", Unit: "Go", Min: f(0)}
	tMbit = protocol.TypeDecl{Type: "float", Unit: "Mbit/s", Min: f(0)}
)

func f(v float64) *float64 { return &v }

// Caps returns the capabilities of the machine device.
func (a *Agent) Caps(withTemp bool) map[string]protocol.CapDecl {
	caps := map[string]protocol.CapDecl{
		"x-host.system": {Attrs: map[string]protocol.TypeDecl{
			"hostname": tStr, "os": tStr, "arch": tStr, "kernel": tStr, "ip": tStr, "iface": tStr,
			"cpus":   {Type: "int", Min: f(1)},
			"uptime": {Type: "duration", Unit: "s", Min: f(0)},
		}},
		"x-host.cpu": {Attrs: map[string]protocol.TypeDecl{"usage": tPct, "load1": tLoad, "load5": tLoad, "load15": tLoad}},
		"x-host.memory": {Attrs: map[string]protocol.TypeDecl{
			"usage": tPct, "used": tMB, "total": tMB, "swap": tPct,
		}},
		"x-host.network": {Attrs: map[string]protocol.TypeDecl{"rx": tMbit, "tx": tMbit}},
		"x-host.alert":   {Signals: map[string]protocol.SignalDecl{"hot": {Data: map[string]protocol.TypeDecl{"temperature": {Type: "float", Unit: "°C"}}}}},
	}
	for _, d := range a.opt.Disks {
		caps[DiskCap(d)] = protocol.CapDecl{Attrs: map[string]protocol.TypeDecl{"usage": tPct, "free": tGB, "total": tGB, "path": tStr}}
	}
	if withTemp {
		caps["temperature"] = protocol.CapDecl{}
	}
	return caps
}

// Run samples until ctx ends.
func (a *Agent) Run(ctx context.Context) {
	a.Sample()
	t := time.NewTicker(a.opt.Poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.Sample()
		}
	}
}

// Sample reads the machine once and reports what changed.
func (a *Agent) Sample() {
	now := time.Now()
	info := a.sys.Info()
	iface := a.opt.Iface
	if iface == "" {
		iface = a.sys.DefaultIface()
	}
	mac, ip := a.sys.Addr(iface)
	temp, hasTemp := a.sys.Temperature()

	name := a.opt.Name
	if name == "" {
		name = info.Hostname
	}
	sig := strings.Join([]string{name, mac, boolStr(hasTemp)}, "|")
	if sig != a.declared {
		a.sink.AddDevice(connector.Device{Local: Local, Name: name, Vendor: info.OS, Model: info.Model, MAC: mac, Caps: a.Caps(hasTemp)})
		a.declared = sig
		a.last = map[string]any{} // republish everything after a new meta
	}

	set := map[string]any{
		"x-host.system.hostname": info.Hostname,
		"x-host.system.os":       info.OS,
		"x-host.system.arch":     info.Arch,
		"x-host.system.kernel":   info.Kernel,
		"x-host.system.cpus":     int64(info.CPUs),
		"x-host.system.iface":    iface,
		"x-host.system.ip":       ip,
	}
	if up, ok := a.sys.Uptime(); ok {
		set["x-host.system.uptime"] = int64(up.Seconds())
	}
	if l, ok := a.sys.Load(); ok {
		set["x-host.cpu.load1"], set["x-host.cpu.load5"], set["x-host.cpu.load15"] = round(l[0], 2), round(l[1], 2), round(l[2], 2)
	}
	if c, ok := a.sys.CPU(); ok {
		if c.Direct >= 0 {
			set["x-host.cpu.usage"] = round(c.Direct, 1)
		} else if a.prevCPU.Total > 0 && c.Total > a.prevCPU.Total {
			busy := (c.Total - c.Idle) - (a.prevCPU.Total - a.prevCPU.Idle)
			set["x-host.cpu.usage"] = round(clamp(100*busy/(c.Total-a.prevCPU.Total)), 1)
		}
		a.prevCPU = c
	}
	if m, ok := a.sys.Memory(); ok && m.Total > 0 {
		used := m.Total - m.Available
		set["x-host.memory.total"] = round(float64(m.Total)/1e6, 0)
		set["x-host.memory.used"] = round(float64(used)/1e6, 0)
		set["x-host.memory.usage"] = round(clamp(100*float64(used)/float64(m.Total)), 1)
		if m.SwapTotal > 0 {
			set["x-host.memory.swap"] = round(clamp(100*float64(m.SwapTotal-m.SwapFree)/float64(m.SwapTotal)), 1)
		} else {
			set["x-host.memory.swap"] = 0.0
		}
	}
	for _, d := range a.opt.Disks {
		u, err := a.sys.Disk(d.Path)
		if err != nil || u.Total == 0 {
			continue
		}
		c := DiskCap(d)
		set[c+".path"] = d.Path
		set[c+".total"] = round(float64(u.Total)/1e9, 1)
		set[c+".free"] = round(float64(u.Free)/1e9, 1)
		set[c+".usage"] = round(clamp(100*float64(u.Total-u.Free)/float64(u.Total)), 1)
	}
	if n, ok := a.sys.Net(iface); ok {
		if !a.prevAt.IsZero() && n.Rx >= a.prevNet.Rx && n.Tx >= a.prevNet.Tx {
			dt := now.Sub(a.prevAt).Seconds()
			if dt > 0 {
				set["x-host.network.rx"] = round(float64(n.Rx-a.prevNet.Rx)*8/1e6/dt, 2)
				set["x-host.network.tx"] = round(float64(n.Tx-a.prevNet.Tx)*8/1e6/dt, 2)
			}
		}
		a.prevNet = n
	}
	a.prevAt = now
	if hasTemp {
		set["temperature.value"] = round(temp, 1)
		if a.opt.HighTemp > 0 {
			hot := temp >= a.opt.HighTemp
			if hot && !a.hot {
				a.sink.Signal(Local, "x-host.alert.hot", map[string]any{"temperature": round(temp, 1)})
			}
			// hysteresis: 3 °C under the threshold before it can fire again
			if hot || temp < a.opt.HighTemp-3 {
				a.hot = hot
			}
		}
	}

	connector.MarkSeen(a.sink, Local) // a fresh reading of the machine
	changed := map[string]any{}
	for k, v := range set {
		if old, ok := a.last[k]; !ok || old != v {
			changed[k] = v
			a.last[k] = v
		}
	}
	if len(changed) > 0 {
		a.sink.SetAttrs(Local, changed)
	}
}

func round(v float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(v*p) / p
}

func clamp(v float64) float64 { return math.Max(0, math.Min(100, v)) }

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
