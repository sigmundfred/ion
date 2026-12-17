package zwave

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// Command classes the mapping knows.
const (
	ccBasic          = 32
	ccBinarySwitch   = 37
	ccMultilevel     = 38
	ccBinarySensor   = 48
	ccSensor         = 49
	ccMeter          = 50
	ccColor          = 51
	ccThermoMode     = 64
	ccThermoSetp     = 67
	ccCentralScene   = 91
	ccDoorLock       = 98
	ccNotification   = 113
	ccBattery        = 128
	ccWindowCovering = 106
)

// Node status as numbered by zwave-js.
var statusNames = []string{"unknown", "asleep", "awake", "dead", "alive"}

// Meta is the metadata of a value.
type Meta struct {
	Type       string            `json:"type"`
	Readable   *bool             `json:"readable"`
	Writeable  bool              `json:"writeable"`
	Label      string            `json:"label"`
	Unit       string            `json:"unit"`
	Min        *float64          `json:"min"`
	Max        *float64          `json:"max"`
	States     map[string]string `json:"states"`
	CCSpecific map[string]any    `json:"ccSpecific"`
}

// ValueID identifies a value of a node.
type ValueID struct {
	CC          int `json:"commandClass"`
	Endpoint    int `json:"endpoint"`
	Property    any `json:"property"`              // string or number
	PropertyKey any `json:"propertyKey,omitempty"` // string or number
}

// Key is a stable map key for the value.
func (v ValueID) Key() string {
	return fmt.Sprintf("%d/%d/%v/%v", v.CC, v.Endpoint, v.Property, v.PropertyKey)
}

// Value is a value with its metadata and last known content.
type Value struct {
	ValueID
	CCName          string `json:"commandClassName"`
	PropertyName    string `json:"propertyName"`
	PropertyKeyName string `json:"propertyKeyName"`
	Meta            Meta   `json:"metadata"`
	Value           any    `json:"value"`
}

// Prop returns the property as a string.
func (v *Value) Prop() string { return str(v.Property) }

// PKey returns the property key as a string ("" if absent).
func (v *Value) PKey() string { return str(v.PropertyKey) }

// Label is the best human name of the value.
func (v *Value) Label() string {
	if v.Meta.Label != "" {
		return v.Meta.Label
	}
	if v.PropertyKeyName != "" {
		return v.PropertyName + " " + v.PropertyKeyName
	}
	if v.PropertyName != "" {
		return v.PropertyName
	}
	return v.Prop()
}

type classRef struct {
	Key   int    `json:"key"`
	Label string `json:"label"`
}

// NodeState is the part of a zwave-js node dump the bridge uses.
type NodeState struct {
	NodeID           int    `json:"nodeId"`
	Status           int    `json:"status"`
	Ready            bool   `json:"ready"`
	IsControllerNode bool   `json:"isControllerNode"`
	IsSecure         any    `json:"isSecure"`
	Name             string `json:"name"`
	Location         string `json:"location"`
	Label            string `json:"label"`
	Manufacturer     string `json:"manufacturer"`
	FirmwareVersion  string `json:"firmwareVersion"`
	InterviewStage   any    `json:"interviewStage"`
	DeviceConfig     *struct {
		Manufacturer string `json:"manufacturer"`
		Label        string `json:"label"`
		Description  string `json:"description"`
	} `json:"deviceConfig"`
	DeviceClass *struct {
		Basic    classRef `json:"basic"`
		Generic  classRef `json:"generic"`
		Specific classRef `json:"specific"`
	} `json:"deviceClass"`
	Values []*Value `json:"values"`
}

// Node is the bridge's live copy of a node.
type Node struct {
	NodeState
	values map[string]*Value
}

func newNode(st NodeState) *Node {
	n := &Node{NodeState: st, values: map[string]*Value{}}
	for _, v := range st.Values {
		n.values[v.Key()] = v
	}
	n.Values = nil
	return n
}

// StatusName returns asleep, awake, dead, alive or unknown.
func (n *Node) StatusName() string {
	if n.Status >= 0 && n.Status < len(statusNames) {
		return statusNames[n.Status]
	}
	return "unknown"
}

// Vendor and Model as shown in Ion.
func (n *Node) Vendor() string {
	if n.DeviceConfig != nil && n.DeviceConfig.Manufacturer != "" {
		return n.DeviceConfig.Manufacturer
	}
	return n.Manufacturer
}

func (n *Node) Model() string {
	if n.DeviceConfig != nil && n.DeviceConfig.Description != "" {
		if n.Label != "" {
			return n.Label + " (" + n.DeviceConfig.Description + ")"
		}
		return n.DeviceConfig.Description
	}
	return n.Label
}

// Title is a default name for a node that has none.
func (n *Node) Title() string {
	if n.Name != "" {
		return n.Name
	}
	if n.DeviceConfig != nil && n.DeviceConfig.Description != "" {
		return n.DeviceConfig.Description
	}
	if n.DeviceClass != nil && n.DeviceClass.Specific.Label != "" && n.DeviceClass.Specific.Label != "Unused" {
		return n.DeviceClass.Specific.Label
	}
	if n.Label != "" {
		return n.Label
	}
	return "Z-Wave " + strconv.Itoa(n.NodeID)
}

// get returns a value by command class, endpoint, property and key ("" = none).
func (n *Node) get(cc, ep int, prop, key string) *Value {
	for _, v := range n.values {
		if v.CC == cc && v.Endpoint == ep && v.Prop() == prop && v.PKey() == key {
			return v
		}
	}
	return nil
}

// valueArgs are the args of "value updated" / "value added" / "value notification".
type valueArgs struct {
	ValueID
	CCName          string `json:"commandClassName"`
	PropertyName    string `json:"propertyName"`
	PropertyKeyName string `json:"propertyKeyName"`
	NewValue        any    `json:"newValue"`
	Value           any    `json:"value"` // value notification
	Metadata        *Meta  `json:"metadata"`
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	}
	return fmt.Sprint(v)
}

func num(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}
