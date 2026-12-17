package hostagent

import (
	"net"
	"os"
	"runtime"
	"strings"
	"time"
)

// Info describes the machine.
type Info struct {
	Hostname, OS, Arch, Kernel, Model string
	CPUs                              int
}

// CPUTimes are cumulated CPU times (any unit). Direct >= 0 is an instant usage
// in % for systems that give no counters.
type CPUTimes struct {
	Total, Idle float64
	Direct      float64
}

// Memory in bytes.
type Memory struct {
	Total, Available, SwapTotal, SwapFree uint64
}

// DiskUsage in bytes.
type DiskUsage struct{ Total, Free uint64 }

// NetCounters are cumulated bytes of an interface.
type NetCounters struct{ Rx, Tx uint64 }

// System reads the machine. Each method reports ok=false when the value is
// not available on this system.
type System interface {
	Info() Info
	Uptime() (time.Duration, bool)
	Load() ([3]float64, bool)
	CPU() (CPUTimes, bool)
	Memory() (Memory, bool)
	Disk(path string) (DiskUsage, error)
	Net(iface string) (NetCounters, bool)
	Temperature() (float64, bool)
	DefaultIface() string
	Addr(iface string) (mac, ip string)
}

// baseInfo fills what the standard library knows.
func baseInfo() Info {
	h, _ := os.Hostname()
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	return Info{Hostname: h, OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()}
}

// ifaceAddr returns the MAC and first IPv4 of an interface, or of the first
// interface that is up, not a loopback and has a hardware address.
func ifaceAddr(name string) (mac, ip string) {
	var cands []net.Interface
	if name != "" {
		if i, err := net.InterfaceByName(name); err == nil {
			cands = append(cands, *i)
		}
	}
	if len(cands) == 0 {
		all, _ := net.Interfaces()
		for _, i := range all {
			if i.Flags&net.FlagUp != 0 && i.Flags&net.FlagLoopback == 0 && len(i.HardwareAddr) == 6 && !virtual(i.Name) {
				cands = append(cands, i)
			}
		}
	}
	for _, i := range cands {
		addrs, _ := i.Addrs()
		v4 := ""
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				v4 = n.IP.String()
				break
			}
		}
		if len(i.HardwareAddr) > 0 && (v4 != "" || name != "") {
			return i.HardwareAddr.String(), v4
		}
	}
	return "", ""
}

// virtual tells interfaces that are not a real network card.
func virtual(name string) bool {
	for _, p := range []string{"docker", "br-", "veth", "virbr", "wg", "tun", "tap", "utun", "awdl", "llw", "bridge", "zt", "tailscale", "lo"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}
