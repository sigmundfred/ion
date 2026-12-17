package camera

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func soap(body string) string {
	return `<?xml version="1.0"?><env:Envelope xmlns:env="http://www.w3.org/2003/05/soap-envelope" xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:trt="http://www.onvif.org/ver10/media/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema"><env:Body>` + body + `</env:Body></env:Envelope>`
}

func TestONVIFResolve(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		req := string(b)
		if !strings.Contains(req, "GetSystemDateAndTime") && !strings.Contains(req, "PasswordDigest") {
			w.WriteHeader(400)
			io.WriteString(w, soap(`<env:Fault><env:Reason><env:Text>Sender not authorized</env:Text></env:Reason></env:Fault>`))
			return
		}
		switch {
		case strings.Contains(req, "GetSystemDateAndTime"):
			io.WriteString(w, soap(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:UTCDateTime><tt:Time><tt:Hour>10</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>12</tt:Month><tt:Day>16</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`))
		case strings.Contains(req, "GetDeviceInformation"):
			io.WriteString(w, soap(`<tds:GetDeviceInformationResponse><tds:Manufacturer>Reolink</tds:Manufacturer><tds:Model>RLC-510A</tds:Model></tds:GetDeviceInformationResponse>`))
		case strings.Contains(req, "GetCapabilities"):
			io.WriteString(w, soap(`<tds:GetCapabilitiesResponse><tds:Capabilities><tt:Media><tt:XAddr>http://0.0.0.0:`+strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)+`/onvif/media</tt:XAddr></tt:Media></tds:Capabilities></tds:GetCapabilitiesResponse>`))
		case strings.Contains(req, "GetProfiles"):
			io.WriteString(w, soap(`<trt:GetProfilesResponse><trt:Profiles token="main" fixed="true"><tt:Name>main</tt:Name></trt:Profiles><trt:Profiles token="sub"/></trt:GetProfilesResponse>`))
		case strings.Contains(req, "GetStreamUri"):
			if !strings.Contains(req, "<ProfileToken>main</ProfileToken>") {
				w.WriteHeader(500)
				return
			}
			io.WriteString(w, soap(`<trt:GetStreamUriResponse><trt:MediaUri><tt:Uri>rtsp://192.168.1.30:554/h264Preview_01_main</tt:Uri></trt:MediaUri></trt:GetStreamUriResponse>`))
		case strings.Contains(req, "GetSnapshotUri"):
			io.WriteString(w, soap(`<trt:GetSnapshotUriResponse><trt:MediaUri><tt:Uri>http://192.168.1.30/cgi-bin/api.cgi?cmd=Snap&amp;channel=0</tt:Uri></trt:MediaUri></trt:GetSnapshotUriResponse>`))
		case strings.Contains(req, "GetNetworkInterfaces"):
			io.WriteString(w, soap(`<tds:GetNetworkInterfacesResponse><tds:NetworkInterfaces token="eth0"><tt:Info><tt:HwAddress>EC:71:DB:00:11:22</tt:HwAddress></tt:Info></tds:NetworkInterfaces></tds:GetNetworkInterfacesResponse>`))
		default:
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	o := &ONVIF{XAddr: DeviceURL(srv.URL), User: "admin", Pass: "pw"}
	if o.XAddr != srv.URL+"/onvif/device_service" {
		t.Fatal(o.XAddr)
	}
	info, err := o.Resolve(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Vendor != "Reolink" || info.Model != "RLC-510A" || info.MAC != "ec:71:db:00:11:22" ||
		info.Stream != "rtsp://192.168.1.30:554/h264Preview_01_main" || !strings.Contains(info.Snapshot, "cmd=Snap&channel=0") {
		t.Fatalf("%+v", info)
	}
	o.Pass = ""
	o.User = ""
	if _, err := o.Resolve(context.Background()); err == nil || !strings.Contains(err.Error(), "password") {
		t.Fatalf("no auth: %v", err)
	}
}

func TestProbeMatch(t *testing.T) {
	msg := `<?xml version="1.0"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery"><s:Body><d:ProbeMatches><d:ProbeMatch><d:Scopes>onvif://www.onvif.org/type/video_encoder onvif://www.onvif.org/name/IPC%20Salon onvif://www.onvif.org/hardware/C6N</d:Scopes><d:XAddrs>http://[fe80::1]/onvif/device_service http://192.168.1.31:8000/onvif/device_service</d:XAddrs></d:ProbeMatch></d:ProbeMatches></s:Body></s:Envelope>`
	f := parseProbeMatch([]byte(msg), "192.168.1.31")
	if len(f) != 1 || f[0].XAddr != "http://192.168.1.31:8000/onvif/device_service" || f[0].Name != "IPC Salon" || f[0].Hardware != "C6N" {
		t.Fatalf("%+v", f)
	}
}
