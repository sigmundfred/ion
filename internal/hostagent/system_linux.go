package hostagent

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Linux reads /proc and /sys. Root is "" in production, a fixture dir in tests.
type Linux struct{ Root string }

// NewSystem returns the System of the running OS.
func NewSystem() System { return &Linux{} }

func (l *Linux) read(p string) string {
	b, err := os.ReadFile(filepath.Join(l.Root, p))
	if err != nil {
		return ""
	}
	return string(b)
}

func (l *Linux) Info() Info {
	i := baseInfo()
	i.Kernel = strings.TrimSpace(l.read("/proc/sys/kernel/osrelease"))
	// Distribution name for the vendor field.
	for _, line := range strings.Split(l.read("/etc/os-release"), "\n") {
		if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			i.OS = strings.Trim(v, `"`)
		}
	}
	// Board model on ARM boxes (MXQ, Raspberry Pi).
	i.Model = strings.TrimRight(strings.TrimSpace(l.read("/proc/device-tree/model")), "\x00")
	if i.Model == "" {
		i.Model = strings.TrimSpace(l.read("/sys/class/dmi/id/product_name"))
	}
	return i
}

func (l *Linux) Uptime() (time.Duration, bool) {
	f := strings.Fields(l.read("/proc/uptime"))
	if len(f) == 0 {
		return 0, false
	}
	s, err := strconv.ParseFloat(f[0], 64)
	return time.Duration(s * float64(time.Second)), err == nil
}

func (l *Linux) Load() ([3]float64, bool) {
	var out [3]float64
	f := strings.Fields(l.read("/proc/loadavg"))
	if len(f) < 3 {
		return out, false
	}
	for i := range 3 {
		out[i], _ = strconv.ParseFloat(f[i], 64)
	}
	return out, true
}

func (l *Linux) CPU() (CPUTimes, bool) {
	for _, line := range strings.Split(l.read("/proc/stat"), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "cpu" {
			continue
		}
		var c CPUTimes
		c.Direct = -1
		for i, v := range f[1:] {
			n, _ := strconv.ParseFloat(v, 64)
			if i >= 8 { // guest and guest_nice are already in user and nice
				break
			}
			c.Total += n
			if i == 3 || i == 4 { // idle, iowait
				c.Idle += n
			}
		}
		return c, true
	}
	return CPUTimes{}, false
}

func (l *Linux) Memory() (Memory, bool) {
	kv := map[string]uint64{}
	for _, line := range strings.Split(l.read("/proc/meminfo"), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		n, _ := strconv.ParseUint(f[0], 10, 64)
		kv[k] = n * 1024
	}
	m := Memory{Total: kv["MemTotal"], SwapTotal: kv["SwapTotal"], SwapFree: kv["SwapFree"]}
	if a, ok := kv["MemAvailable"]; ok {
		m.Available = a
	} else { // kernels before 3.14
		m.Available = kv["MemFree"] + kv["Buffers"] + kv["Cached"]
	}
	return m, m.Total > 0
}

func (l *Linux) Disk(path string) (DiskUsage, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(filepath.Join(l.Root, path), &st); err != nil {
		return DiskUsage{}, err
	}
	bs := uint64(st.Bsize)
	return DiskUsage{Total: uint64(st.Blocks) * bs, Free: uint64(st.Bavail) * bs}, nil
}

func (l *Linux) Net(iface string) (NetCounters, bool) {
	for _, line := range strings.Split(l.read("/proc/net/dev"), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) != iface {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			return NetCounters{}, false
		}
		rx, _ := strconv.ParseUint(f[0], 10, 64)
		tx, _ := strconv.ParseUint(f[8], 10, 64)
		return NetCounters{Rx: rx, Tx: tx}, true
	}
	return NetCounters{}, false
}

// Temperature returns the hottest CPU/SoC thermal zone, or the hottest zone
// when none is labelled as such.
func (l *Linux) Temperature() (float64, bool) {
	zones, _ := filepath.Glob(filepath.Join(l.Root, "/sys/class/thermal/thermal_zone*"))
	best, bestCPU := -1000.0, -1000.0
	for _, z := range zones {
		raw, err := os.ReadFile(filepath.Join(z, "temp"))
		if err != nil {
			continue
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
		if err != nil || n <= 0 {
			continue
		}
		c := n / 1000
		typ, _ := os.ReadFile(filepath.Join(z, "type"))
		t := strings.ToLower(string(typ))
		if strings.Contains(t, "cpu") || strings.Contains(t, "soc") || strings.Contains(t, "x86_pkg") {
			bestCPU = max(bestCPU, c)
		}
		best = max(best, c)
	}
	if bestCPU > -1000 {
		return bestCPU, true
	}
	return best, best > -1000
}

// DefaultIface reads the routing table.
func (l *Linux) DefaultIface() string {
	sc := bufio.NewScanner(strings.NewReader(l.read("/proc/net/route")))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) > 2 && f[1] == "00000000" && f[0] != "Iface" {
			return f[0]
		}
	}
	return ""
}

func (l *Linux) Addr(iface string) (string, string) { return ifaceAddr(iface) }
