package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Known lists the connectors of this repository, in the order of the UI.
var Known = []string{"sim", "tuya", "bbox", "deco", "sonos", "firetv", "esphome", "meteo", "camera", "zwave", "agent", "wireguard"}

// Defaults returns a service for every known connector whose executable
// (ion-<name>) is in dir, usually the core's own directory. Arguments come
// from ION_<NAME>_ARGS, as in dev.sh.
func Defaults(dir string) []Service {
	var out []Service
	for _, name := range Known {
		bin := filepath.Join(dir, "ion-"+name)
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		if fi, err := os.Stat(bin); err != nil || fi.IsDir() {
			continue
		}
		svc := Service{Name: name, Bin: bin, Node: name, Args: strings.Fields(os.Getenv("ION_" + strings.ToUpper(name) + "_ARGS"))}
		switch name {
		case "sim":
			if os.Getenv("ION_SIM_ARGS") == "" {
				svc.Args = []string{"-motion-every", "20s", "-button-every", "45s"}
			}
		case "agent":
			svc.Node = os.Getenv("AGENT_NODE")
			if svc.Node == "" {
				svc.Node = "host-" + HostNode()
			}
		case "wireguard":
			if os.Getenv("WG_CONFIG") == "" { // as dev.sh: a simulated server
				svc.Args = append([]string{"-simulate", "-config", filepath.Join(".dev", "wireguard-sim")}, svc.Args...)
			}
		}
		out = append(out, svc)
	}
	return out
}

// HostNode is this machine's name as ion-agent turns it into a node id.
func HostNode() string {
	h, _ := os.Hostname()
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	var b strings.Builder
	for _, r := range strings.ToLower(h) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// File is the optional connectors file (option -connectors of the core).
type File struct {
	// Defaults=false keeps only the services of the file.
	Defaults *bool         `json:"defaults,omitempty"`
	Services []FileService `json:"connectors"`
}

// FileService overrides or adds a service; empty fields keep the default.
type FileService struct {
	Service
	Disabled bool `json:"disabled,omitempty"`
}

// Load returns the services: the defaults found in dir, changed by the file
// if it exists. A missing file is not an error.
func Load(path, dir string) ([]Service, error) {
	services := Defaults(dir)
	if path == "" {
		return services, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return services, nil
	}
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Defaults != nil && !*f.Defaults {
		services = nil
	}
	for _, fs := range f.Services {
		i := -1
		for j := range services {
			if services[j].Name == fs.Name {
				i = j
			}
		}
		if fs.Disabled {
			if i >= 0 {
				services = append(services[:i], services[i+1:]...)
			}
			continue
		}
		if i < 0 {
			if fs.Bin == "" {
				return nil, fmt.Errorf("%s: connector %q: bin is required", path, fs.Name)
			}
			services = append(services, fs.Service)
			continue
		}
		d := &services[i]
		if fs.Bin != "" {
			d.Bin = fs.Bin
		}
		if fs.Args != nil {
			d.Args = fs.Args
		}
		if fs.Env != nil {
			d.Env = fs.Env
		}
		if fs.Node != "" {
			d.Node = fs.Node
		}
		d.Autostart = fs.Autostart
	}
	return services, nil
}
