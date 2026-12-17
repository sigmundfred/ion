package wireguard

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

// ClientTemplate holds what goes into a new client configuration. Missing
// fields are taken from an existing peer_*/peer_*.conf of the config directory.
type ClientTemplate struct {
	Endpoint   string // public host:port of the server
	DNS        string
	AllowedIPs string // routed through the tunnel: split tunnel (LAN + tunnel subnet) or 0.0.0.0/0
}

// readTemplate reads the [Interface] DNS and [Peer] Endpoint / AllowedIPs of
// the first existing client configuration.
func readTemplate(dir string) ClientTemplate {
	var t ClientTemplate
	files, _ := filepath.Glob(filepath.Join(dir, "peer_*", "peer_*.conf"))
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		section := ""
		for _, l := range strings.Split(string(raw), "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "[") {
				section = strings.ToLower(l)
				continue
			}
			k, v, ok := strings.Cut(l, "=")
			if !ok {
				continue
			}
			k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
			switch {
			case section == "[interface]" && k == "dns" && t.DNS == "":
				t.DNS = v
			case section == "[peer]" && k == "endpoint" && t.Endpoint == "":
				t.Endpoint = v
			case section == "[peer]" && k == "allowedips" && t.AllowedIPs == "":
				t.AllowedIPs = v
			}
		}
		if t.Endpoint != "" {
			break
		}
	}
	return t
}

func (t ClientTemplate) merge(over ClientTemplate) ClientTemplate {
	if over.Endpoint != "" {
		t.Endpoint = over.Endpoint
	}
	if over.DNS != "" {
		t.DNS = over.DNS
	}
	if over.AllowedIPs != "" {
		t.AllowedIPs = over.AllowedIPs
	}
	return t
}

// clientConf writes a client configuration. privateKey "" leaves a
// placeholder: the device keeps its own key.
func clientConf(ip, privateKey, dns, serverKey, psk, endpoint, allowed string) string {
	var b strings.Builder
	b.WriteString("[Interface]\n")
	fmt.Fprintf(&b, "Address = %s\n", ip)
	if privateKey != "" {
		fmt.Fprintf(&b, "PrivateKey = %s\n", privateKey)
	} else {
		b.WriteString("# PrivateKey = (la clé privée de l'appareil, qui ne quitte pas l'appareil)\n")
	}
	if dns != "" {
		fmt.Fprintf(&b, "DNS = %s\n", dns)
	}
	b.WriteString("\n[Peer]\n")
	fmt.Fprintf(&b, "PublicKey = %s\n", serverKey)
	if psk != "" {
		fmt.Fprintf(&b, "PresharedKey = %s\n", psk)
	}
	fmt.Fprintf(&b, "Endpoint = %s\n", endpoint)
	fmt.Fprintf(&b, "AllowedIPs = %s\n", allowed)
	return b.String()
}

// qrPNG encodes a configuration as a PNG QR code, for the WireGuard mobile apps.
func qrPNG(conf string) ([]byte, error) { return qrcode.Encode(conf, qrcode.Medium, 512) }

func dataURL(png []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}

// peerDir is the linuxserver/wireguard folder of a peer.
func peerDir(dir, name string) string { return filepath.Join(dir, "peer_"+name) }

// writePeerFiles writes a peer folder the way linuxserver/wireguard does, so
// that the container and Ion see the same tunnels.
func writePeerFiles(dir, name, conf, priv, pub, psk string, png []byte) error {
	d := peerDir(dir, name)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	files := map[string]string{
		"peer_" + name + ".conf":    conf,
		"publickey-peer_" + name:    pub + "\n",
		"presharedkey-peer_" + name: psk + "\n",
	}
	if priv != "" {
		files["privatekey-peer_"+name] = priv + "\n"
	}
	for f, content := range files {
		if err := os.WriteFile(filepath.Join(d, f), []byte(content), 0o600); err != nil {
			return err
		}
	}
	if png != nil {
		if err := os.WriteFile(filepath.Join(d, "peer_"+name+".png"), png, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// readPeerConf returns the stored client configuration of a peer, if any.
func readPeerConf(dir, name string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(peerDir(dir, name), "peer_"+name+".conf"))
	if err != nil {
		return "", false
	}
	return string(raw), true
}
