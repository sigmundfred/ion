package hostagent

import (
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Darwin reads macOS with sysctl and a few system commands (no cgo).
type Darwin struct{}

// NewSystem returns the System of the running OS.
func NewSystem() System { return Darwin{} }

func (Darwin) Info() Info {
	i := baseInfo()
	i.OS = "macOS"
	if v, err := unix.Sysctl("kern.osproductversion"); err == nil {
		i.OS += " " + v
	}
	i.Kernel, _ = unix.Sysctl("kern.osrelease")
	i.Model, _ = unix.Sysctl("hw.model")
	return i
}

func (Darwin) Uptime() (time.Duration, bool) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return 0, false
	}
	return time.Since(time.Unix(tv.Unix())), true
}

func (Darwin) Load() ([3]float64, bool) {
	var out [3]float64
	raw, err := unix.SysctlRaw("vm.loadavg")
	if err != nil || len(raw) < 24 {
		return out, false
	}
	// struct loadavg { fixpt_t ldavg[3]; long fscale; }
	type loadavg struct {
		ldavg  [3]uint32
		_      uint32
		fscale int64
	}
	la := *(*loadavg)(unsafe.Pointer(&raw[0]))
	if la.fscale == 0 {
		return out, false
	}
	for i := range 3 {
		out[i] = float64(la.ldavg[i]) / float64(la.fscale)
	}
	return out, true
}

// CPU sums the %CPU of every process (ps), divided by the number of cores.
func (Darwin) CPU() (CPUTimes, bool) {
	out, err := exec.Command("ps", "-A", "-o", "%cpu=").Output()
	if err != nil {
		return CPUTimes{}, false
	}
	sum := 0.0
	for _, f := range strings.Fields(string(out)) {
		v, _ := strconv.ParseFloat(strings.ReplaceAll(f, ",", "."), 64)
		sum += v
	}
	return CPUTimes{Direct: clamp(sum / float64(baseInfo().CPUs))}, true
}

// Memory: total from hw.memsize, available = free + inactive + speculative
// + purgeable pages (vm_stat), like Activity Monitor's "memory pressure" free part.
func (Darwin) Memory() (Memory, bool) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return Memory{}, false
	}
	out, err := exec.Command("vm_stat").Output()
	if err != nil {
		return Memory{}, false
	}
	m := Memory{Total: total}
	pageSize := uint64(4096)
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "page size of") {
			for _, f := range strings.Fields(line) {
				if n, err := strconv.ParseUint(f, 10, 64); err == nil {
					pageSize = n
				}
			}
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), "."), 10, 64)
		if err != nil {
			continue
		}
		switch k {
		case "Pages free", "Pages inactive", "Pages speculative", "Pages purgeable":
			m.Available += n * pageSize
		}
	}
	if sw, err := unix.SysctlRaw("vm.swapusage"); err == nil && len(sw) >= 24 {
		// struct xsw_usage { u_int64_t xsu_total, xsu_avail, xsu_used; ... }
		m.SwapTotal = *(*uint64)(unsafe.Pointer(&sw[0]))
		m.SwapFree = *(*uint64)(unsafe.Pointer(&sw[8]))
	}
	return m, true
}

func (Darwin) Disk(path string) (DiskUsage, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return DiskUsage{}, err
	}
	bs := uint64(st.Bsize)
	return DiskUsage{Total: st.Blocks * bs, Free: st.Bavail * bs}, nil
}

// Net reads the byte counters of netstat -ibn.
func (Darwin) Net(iface string) (NetCounters, bool) {
	out, err := exec.Command("netstat", "-ibn", "-I", iface).Output()
	if err != nil {
		return NetCounters{}, false
	}
	lines := strings.Split(string(out), "\n")
	if len(lines) < 2 {
		return NetCounters{}, false
	}
	head := strings.Fields(lines[0])
	ib, ob := -1, -1
	for i, h := range head {
		switch h {
		case "Ibytes":
			ib = i
		case "Obytes":
			ob = i
		}
	}
	for _, l := range lines[1:] {
		f := strings.Fields(l)
		if len(f) == len(head) && strings.HasPrefix(f[2], "<Link") && ib >= 0 && ob >= 0 {
			rx, _ := strconv.ParseUint(f[ib], 10, 64)
			tx, _ := strconv.ParseUint(f[ob], 10, 64)
			return NetCounters{Rx: rx, Tx: tx}, true
		}
	}
	return NetCounters{}, false
}

// Temperature is not readable without private APIs on macOS.
func (Darwin) Temperature() (float64, bool) { return 0, false }

func (Darwin) DefaultIface() string {
	out, err := exec.Command("route", "-n", "get", "default").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "interface:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (Darwin) Addr(iface string) (string, string) { return ifaceAddr(iface) }
