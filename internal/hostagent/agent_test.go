package hostagent

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/sigmundfred/ion/internal/broker"
	"github.com/sigmundfred/ion/internal/core"
	"github.com/sigmundfred/ion/pkg/connector"
	"github.com/sigmundfred/ion/pkg/protocol"
)

type fakeSys struct {
	cpu  CPUTimes
	net  NetCounters
	temp float64
}

func (f *fakeSys) Info() Info {
	return Info{Hostname: "mxq", OS: "Armbian 24.5", Arch: "arm64", Kernel: "6.6.30", Model: "MXQ Pro 4K", CPUs: 4}
}
func (f *fakeSys) Uptime() (time.Duration, bool) { return 3 * time.Hour, true }
func (f *fakeSys) Load() ([3]float64, bool)      { return [3]float64{0.5, 0.4, 0.3}, true }
func (f *fakeSys) CPU() (CPUTimes, bool)         { return f.cpu, true }
func (f *fakeSys) Memory() (Memory, bool) {
	return Memory{Total: 2_000_000_000, Available: 500_000_000, SwapTotal: 1_000_000_000, SwapFree: 750_000_000}, true
}
func (f *fakeSys) Disk(string) (DiskUsage, error) { return DiskUsage{Total: 32e9, Free: 8e9}, nil }
func (f *fakeSys) Net(string) (NetCounters, bool) { return f.net, true }
func (f *fakeSys) Temperature() (float64, bool)   { return f.temp, true }
func (f *fakeSys) DefaultIface() string           { return "end0" }
func (f *fakeSys) Addr(string) (string, string)   { return "aa:bb:cc:dd:ee:ff", "192.168.10.200" }

type sink struct {
	mu    sync.Mutex
	dev   connector.Device
	attrs map[string]any
	sigs  []string
}

func (s *sink) AddDevice(d connector.Device) { s.dev = d }
func (s *sink) SetAttrs(_ string, set map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attrs == nil {
		s.attrs = map[string]any{}
	}
	for k, v := range set {
		s.attrs[k] = v
	}
}
func (s *sink) Signal(_ string, sig string, _ map[string]any) { s.sigs = append(s.sigs, sig) }

func TestSample(t *testing.T) {
	fs := &fakeSys{cpu: CPUTimes{Total: 1000, Idle: 800, Direct: -1}, temp: 60}
	s := &sink{}
	a := New(fs, s, Options{HighTemp: 70, Disks: []Disk{{Path: "/"}, {Path: "/srv", Label: "nas"}}})
	a.Sample()
	if s.dev.MAC != "aa:bb:cc:dd:ee:ff" || s.dev.Name != "mxq" || s.dev.Caps["temperature"].Attrs != nil {
		t.Fatalf("device: %+v", s.dev)
	}
	if _, ok := s.dev.Caps["x-host.disk.nas"]; !ok {
		t.Fatal("no second disk")
	}
	if s.attrs["x-host.memory.usage"] != 75.0 || s.attrs["x-host.memory.swap"] != 25.0 || s.attrs["x-host.disk.usage"] != 75.0 || s.attrs["x-host.disk.nas.free"] != 8.0 {
		t.Fatalf("attrs: %v", s.attrs)
	}
	if _, ok := s.attrs["x-host.cpu.usage"]; ok {
		t.Fatal("cpu usage needs two samples")
	}
	fs.cpu = CPUTimes{Total: 1100, Idle: 850, Direct: -1} // 50 % busy
	fs.net = NetCounters{Rx: 1_000_000, Tx: 0}
	fs.temp = 71
	a.Sample()
	if s.attrs["x-host.cpu.usage"] != 50.0 {
		t.Fatal(s.attrs["x-host.cpu.usage"])
	}
	fs.temp = 72
	a.Sample()
	fs.temp = 66 // under the hysteresis
	a.Sample()
	fs.temp = 75
	a.Sample()
	if len(s.sigs) != 2 {
		t.Fatalf("hot signals: %v", s.sigs)
	}
}

func TestLinuxFixtures(t *testing.T) {
	l := &Linux{Root: t.TempDir()}
	write := func(p, s string) {
		t.Helper()
		if err := writeFile(l.Root+p, s); err != nil {
			t.Fatal(err)
		}
	}
	write("/proc/stat", "cpu  100 0 50 800 50 0 0 0 0 0\ncpu0 1 2 3 4\n")
	write("/proc/meminfo", "MemTotal:        2000000 kB\nMemFree:          100000 kB\nMemAvailable:     500000 kB\nSwapTotal:       0 kB\nSwapFree:        0 kB\n")
	write("/proc/loadavg", "0.52 0.41 0.30 1/123 4567\n")
	write("/proc/uptime", "12345.67 40000.00\n")
	write("/proc/net/route", "Iface\tDestination\tGateway\nend0\t00000000\t01010AC0\nend0\t000AA8C0\t00000000\n")
	write("/proc/net/dev", "Inter-|   Receive\n face |bytes packets\n  end0: 1000 10 0 0 0 0 0 0 2000 20 0 0 0 0 0 0\n    lo: 5 1 0 0 0 0 0 0 5 1 0 0 0 0 0 0\n")
	write("/sys/class/thermal/thermal_zone0/temp", "48500\n")
	write("/sys/class/thermal/thermal_zone0/type", "soc_thermal\n")
	write("/sys/class/thermal/thermal_zone1/temp", "52000\n")
	write("/sys/class/thermal/thermal_zone1/type", "ddr_thermal\n")
	c, _ := l.CPU()
	if c.Total != 1000 || c.Idle != 850 {
		t.Fatal(c)
	}
	if m, _ := l.Memory(); m.Total != 2000000*1024 || m.Available != 500000*1024 {
		t.Fatal(m)
	}
	if ld, _ := l.Load(); ld[0] != 0.52 {
		t.Fatal(ld)
	}
	if u, _ := l.Uptime(); u < 12345*time.Second {
		t.Fatal(u)
	}
	if l.DefaultIface() != "end0" {
		t.Fatal(l.DefaultIface())
	}
	if n, _ := l.Net("end0"); n.Rx != 1000 || n.Tx != 2000 {
		t.Fatal(n)
	}
	if v, ok := l.Temperature(); !ok || v != 48.5 {
		t.Fatal(v) // the SoC zone wins over the hotter DDR zone
	}
}

// TestThroughCore checks that the core accepts the declared capabilities and values.
func TestThroughCore(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	topics := protocol.NewTopics("ion")
	bs, err := broker.Start(broker.Config{TCPAddr: addr, Root: topics.Root})
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(bs, topics, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); bs.Close() })
	go c.Run(ctx)
	n, err := connector.New(connector.Config{Broker: "tcp://" + addr, NodeID: "host-mxq", Kind: "host", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	fs := &fakeSys{cpu: CPUTimes{Direct: 12.5}, temp: 55}
	New(fs, n, Options{}).Sample()
	deadline := time.Now().Add(5 * time.Second)
	for {
		v, _ := c.Registry.Attr("host-mxq.machine", "temperature.value")
		u, _ := c.Registry.Attr("host-mxq.machine", "x-host.cpu.usage")
		if fmt.Sprint(v) == "55" && u == 12.5 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not seen by the core: %v %v", v, u)
		}
		time.Sleep(20 * time.Millisecond)
	}
	d, _ := c.Registry.Device("host-mxq.machine")
	if d.MAC != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("mac: %q", d.MAC)
	}
}
