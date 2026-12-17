package camera

import "github.com/sigmundfred/ion/pkg/protocol"

var tStr = protocol.TypeDecl{Type: "string"}

// HubCaps returns the capabilities of the camera list device.
func HubCaps() map[string]protocol.CapDecl {
	min0 := 0.0
	return map[string]protocol.CapDecl{
		"x-camera.cameras": {
			Attrs: map[string]protocol.TypeDecl{
				"count": {Type: "int", Min: &min0},
				"list":  tStr, // names, one per line
				"found": tStr, // ONVIF cameras of the LAN not added yet, one per line: "host (name)"
			},
			Cmds: map[string]protocol.CmdDecl{
				// url: rtsp://… or the ONVIF address of the camera (IP, host:port, http URL)
				"add":      {Args: map[string]protocol.TypeDecl{"name": tStr, "url": tStr, "user": tStr, "password": tStr}, Required: []string{"name", "url"}},
				"remove":   {Args: map[string]protocol.TypeDecl{"name": tStr}, Required: []string{"name"}},
				"discover": {},
			},
		},
	}
}
