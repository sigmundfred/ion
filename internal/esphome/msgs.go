package esphome

import "reflect"

// Messages of the ESPHome native API (esphome/components/api/api.proto).
// Only the fields the connector uses are declared; the others are skipped.

// Connection.
type HelloRequest struct {
	ClientInfo      string `pb:"1"`
	APIVersionMajor uint32 `pb:"2"`
	APIVersionMinor uint32 `pb:"3"`
}
type HelloResponse struct {
	APIVersionMajor   uint32 `pb:"1"`
	APIVersionMinor   uint32 `pb:"2"`
	ServerInfo        string `pb:"3"`
	Name              string `pb:"4"`
	KeepaliveInterval uint32 `pb:"5"`
}
type AuthenticationRequest struct {
	Password string `pb:"1"`
}
type AuthenticationResponse struct {
	InvalidPassword bool `pb:"1"`
}
type DisconnectRequest struct{}
type DisconnectResponse struct{}
type PingRequest struct{}
type PingResponse struct{}
type DeviceInfoRequest struct{}

type AreaInfo struct {
	AreaID uint32 `pb:"1"`
	Name   string `pb:"2"`
}
type SubDeviceInfo struct {
	DeviceID uint32 `pb:"1"`
	Name     string `pb:"2"`
	AreaID   uint32 `pb:"3"`
}
type DeviceInfoResponse struct {
	UsesPassword           bool            `pb:"1"`
	Name                   string          `pb:"2"`
	MACAddress             string          `pb:"3"`
	ESPHomeVersion         string          `pb:"4"`
	CompilationTime        string          `pb:"5"`
	Model                  string          `pb:"6"`
	HasDeepSleep           bool            `pb:"7"`
	ProjectName            string          `pb:"8"`
	ProjectVersion         string          `pb:"9"`
	WebserverPort          uint32          `pb:"10"`
	Manufacturer           string          `pb:"12"`
	FriendlyName           string          `pb:"13"`
	SuggestedArea          string          `pb:"16"`
	APIEncryptionSupported bool            `pb:"19"`
	Devices                []SubDeviceInfo `pb:"20"`
	Areas                  []AreaInfo      `pb:"21"`
	Area                   *AreaInfo       `pb:"22"`
}

type ListEntitiesRequest struct{}
type ListEntitiesDoneResponse struct{}
type SubscribeStatesRequest struct{}

// Entity categories.
const (
	CategoryNone       = 0
	CategoryConfig     = 1
	CategoryDiagnostic = 2
)

type ListEntitiesBinarySensorResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	DeviceClass    string `pb:"5"`
	IsStatus       bool   `pb:"6"`
	Disabled       bool   `pb:"7"`
	Icon           string `pb:"8"`
	EntityCategory int32  `pb:"9"`
	DeviceID       uint32 `pb:"10"`
}
type BinarySensorStateResponse struct {
	Key     uint32 `pb:"1,fixed"`
	State   bool   `pb:"2"`
	Missing bool   `pb:"3"`
}

type ListEntitiesCoverResponse struct {
	ObjectID         string `pb:"1"`
	Key              uint32 `pb:"2,fixed"`
	Name             string `pb:"3"`
	AssumedState     bool   `pb:"5"`
	SupportsPosition bool   `pb:"6"`
	SupportsTilt     bool   `pb:"7"`
	DeviceClass      string `pb:"8"`
	Disabled         bool   `pb:"9"`
	Icon             string `pb:"10"`
	EntityCategory   int32  `pb:"11"`
	SupportsStop     bool   `pb:"12"`
	DeviceID         uint32 `pb:"13"`
}
type CoverStateResponse struct {
	Key       uint32  `pb:"1,fixed"`
	Position  float32 `pb:"3"`
	Tilt      float32 `pb:"4"`
	Operation int32   `pb:"5"` // 0 idle, 1 opening, 2 closing
}
type CoverCommandRequest struct {
	Key         uint32  `pb:"1,fixed"`
	HasPosition bool    `pb:"4"`
	Position    float32 `pb:"5"`
	HasTilt     bool    `pb:"6"`
	Tilt        float32 `pb:"7"`
	Stop        bool    `pb:"8"`
	DeviceID    uint32  `pb:"9"`
}

type ListEntitiesFanResponse struct {
	ObjectID            string   `pb:"1"`
	Key                 uint32   `pb:"2,fixed"`
	Name                string   `pb:"3"`
	SupportsOscillation bool     `pb:"5"`
	SupportsSpeed       bool     `pb:"6"`
	SupportsDirection   bool     `pb:"7"`
	SpeedCount          int32    `pb:"8"`
	Disabled            bool     `pb:"9"`
	Icon                string   `pb:"10"`
	EntityCategory      int32    `pb:"11"`
	PresetModes         []string `pb:"12"`
	DeviceID            uint32   `pb:"13"`
}
type FanStateResponse struct {
	Key         uint32 `pb:"1,fixed"`
	State       bool   `pb:"2"`
	Oscillating bool   `pb:"3"`
	Direction   int32  `pb:"5"` // 0 forward, 1 reverse
	SpeedLevel  int32  `pb:"6"`
	PresetMode  string `pb:"7"`
}
type FanCommandRequest struct {
	Key            uint32 `pb:"1,fixed"`
	HasState       bool   `pb:"2"`
	State          bool   `pb:"3"`
	HasOscillating bool   `pb:"6"`
	Oscillating    bool   `pb:"7"`
	HasDirection   bool   `pb:"8"`
	Direction      int32  `pb:"9"`
	HasSpeedLevel  bool   `pb:"10"`
	SpeedLevel     int32  `pb:"11"`
	HasPresetMode  bool   `pb:"12"`
	PresetMode     string `pb:"13"`
	DeviceID       uint32 `pb:"14"`
}

// Light colour modes (bit field: 1 on/off, 2 brightness, 4 white, 8 colour temperature,
// 16 cold/warm white, 32 RGB).
const (
	ColorModeOnOff         = 1
	ColorModeBrightness    = 3
	ColorModeWhite         = 7
	ColorModeColorTemp     = 11
	ColorModeColdWarmWhite = 19
	ColorModeRGB           = 35
	ColorModeRGBWhite      = 39
	ColorModeRGBColorTemp  = 47
	ColorModeRGBColdWarm   = 51

	capBrightness = 2
	capColorTemp  = 8
	capColdWarm   = 16
	capRGB        = 32
)

type ListEntitiesLightResponse struct {
	ObjectID         string   `pb:"1"`
	Key              uint32   `pb:"2,fixed"`
	Name             string   `pb:"3"`
	LegacyBrightness bool     `pb:"5"`
	LegacyRGB        bool     `pb:"6"`
	LegacyWhite      bool     `pb:"7"`
	LegacyColorTemp  bool     `pb:"8"`
	MinMireds        float32  `pb:"9"`
	MaxMireds        float32  `pb:"10"`
	Effects          []string `pb:"11"`
	ColorModes       []int32  `pb:"12"`
	Disabled         bool     `pb:"13"`
	Icon             string   `pb:"14"`
	EntityCategory   int32    `pb:"15"`
	DeviceID         uint32   `pb:"16"`
}
type LightStateResponse struct {
	Key             uint32  `pb:"1,fixed"`
	State           bool    `pb:"2"`
	Brightness      float32 `pb:"3"`
	Red             float32 `pb:"4"`
	Green           float32 `pb:"5"`
	Blue            float32 `pb:"6"`
	White           float32 `pb:"7"`
	ColorTemp       float32 `pb:"8"`
	Effect          string  `pb:"9"`
	ColorBrightness float32 `pb:"10"`
	ColorMode       int32   `pb:"11"`
	ColdWhite       float32 `pb:"12"`
	WarmWhite       float32 `pb:"13"`
}
type LightCommandRequest struct {
	Key                uint32  `pb:"1,fixed"`
	HasState           bool    `pb:"2"`
	State              bool    `pb:"3"`
	HasBrightness      bool    `pb:"4"`
	Brightness         float32 `pb:"5"`
	HasRGB             bool    `pb:"6"`
	Red                float32 `pb:"7"`
	Green              float32 `pb:"8"`
	Blue               float32 `pb:"9"`
	HasColorTemp       bool    `pb:"12"`
	ColorTemp          float32 `pb:"13"`
	HasTransition      bool    `pb:"14"`
	Transition         uint32  `pb:"15"` // ms
	HasFlashLength     bool    `pb:"16"`
	FlashLength        uint32  `pb:"17"` // ms
	HasEffect          bool    `pb:"18"`
	Effect             string  `pb:"19"`
	HasColorBrightness bool    `pb:"20"`
	ColorBrightness    float32 `pb:"21"`
	HasColorMode       bool    `pb:"22"`
	ColorMode          int32   `pb:"23"`
	DeviceID           uint32  `pb:"28"`
}

type ListEntitiesSensorResponse struct {
	ObjectID         string `pb:"1"`
	Key              uint32 `pb:"2,fixed"`
	Name             string `pb:"3"`
	Icon             string `pb:"5"`
	Unit             string `pb:"6"`
	AccuracyDecimals int32  `pb:"7"`
	ForceUpdate      bool   `pb:"8"`
	DeviceClass      string `pb:"9"`
	StateClass       int32  `pb:"10"`
	Disabled         bool   `pb:"12"`
	EntityCategory   int32  `pb:"13"`
	DeviceID         uint32 `pb:"14"`
}
type SensorStateResponse struct {
	Key     uint32  `pb:"1,fixed"`
	State   float32 `pb:"2"`
	Missing bool    `pb:"3"`
}

type ListEntitiesSwitchResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Icon           string `pb:"5"`
	AssumedState   bool   `pb:"6"`
	Disabled       bool   `pb:"7"`
	EntityCategory int32  `pb:"8"`
	DeviceClass    string `pb:"9"`
	DeviceID       uint32 `pb:"10"`
}
type SwitchStateResponse struct {
	Key     uint32 `pb:"1,fixed"`
	State   bool   `pb:"2"`
	Missing bool   `pb:"4"`
}
type SwitchCommandRequest struct {
	Key      uint32 `pb:"1,fixed"`
	State    bool   `pb:"2"`
	DeviceID uint32 `pb:"3"`
}

type ListEntitiesTextSensorResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Icon           string `pb:"5"`
	Disabled       bool   `pb:"6"`
	EntityCategory int32  `pb:"7"`
	DeviceClass    string `pb:"8"`
	DeviceID       uint32 `pb:"9"`
}
type TextSensorStateResponse struct {
	Key     uint32 `pb:"1,fixed"`
	State   string `pb:"2"`
	Missing bool   `pb:"3"`
}

type SubscribeLogsRequest struct {
	Level      int32 `pb:"1"`
	DumpConfig bool  `pb:"2"`
}
type SubscribeLogsResponse struct {
	Level   int32  `pb:"1"`
	Message []byte `pb:"3"`
}

type SubscribeHomeassistantServicesRequest struct{}
type HomeassistantServiceMap struct {
	Key   string `pb:"1"`
	Value string `pb:"2"`
}
type HomeassistantActionRequest struct {
	Service       string                    `pb:"1"`
	Data          []HomeassistantServiceMap `pb:"2"`
	DataTemplate  []HomeassistantServiceMap `pb:"3"`
	Variables     []HomeassistantServiceMap `pb:"4"`
	IsEvent       bool                      `pb:"5"`
	CallID        uint32                    `pb:"6"`
	WantsResponse bool                      `pb:"7"`
}
type HomeassistantActionResponse struct {
	CallID       uint32 `pb:"1"`
	Success      bool   `pb:"2"`
	ErrorMessage string `pb:"3"`
}

type SubscribeHomeAssistantStatesRequest struct{}
type SubscribeHomeAssistantStateResponse struct {
	EntityID  string `pb:"1"`
	Attribute string `pb:"2"`
	Once      bool   `pb:"3"`
}
type HomeAssistantStateResponse struct {
	EntityID  string `pb:"1"`
	State     string `pb:"2"`
	Attribute string `pb:"3"`
}

type GetTimeRequest struct{}
type GetTimeResponse struct {
	EpochSeconds uint32 `pb:"1,fixed"`
	Timezone     string `pb:"2"` // POSIX TZ string
}

// User-defined actions ("services") of the device.
const (
	ArgBool = iota
	ArgInt
	ArgFloat
	ArgString
	ArgBoolArray
	ArgIntArray
	ArgFloatArray
	ArgStringArray
)

type ServiceArgument struct {
	Name     string `pb:"1"`
	Type     int32  `pb:"2"`
	Optional bool   `pb:"5"`
}
type ListEntitiesServicesResponse struct {
	Name             string            `pb:"1"`
	Key              uint32            `pb:"2,fixed"`
	Args             []ServiceArgument `pb:"3"`
	SupportsResponse int32             `pb:"4"`
	Description      string            `pb:"5"`
}
type ExecuteServiceArgument struct {
	Bool        bool      `pb:"1"`
	LegacyInt   int32     `pb:"2"`
	Float       float32   `pb:"3"`
	String      string    `pb:"4"`
	Int         int32     `pb:"5,zigzag"`
	BoolArray   []bool    `pb:"6"`
	IntArray    []int32   `pb:"7,zigzag"`
	FloatArray  []float32 `pb:"8"`
	StringArray []string  `pb:"9"`
}
type ExecuteServiceRequest struct {
	Key    uint32                   `pb:"1,fixed"`
	Args   []ExecuteServiceArgument `pb:"2"`
	CallID uint32                   `pb:"3"`
}
type ExecuteServiceResponse struct {
	CallID       uint32 `pb:"1"`
	Success      bool   `pb:"2"`
	ErrorMessage string `pb:"3"`
}

type ListEntitiesCameraResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Disabled       bool   `pb:"5"`
	Icon           string `pb:"6"`
	EntityCategory int32  `pb:"7"`
	DeviceID       uint32 `pb:"8"`
}

// Climate.
const (
	climateCurrentTemp      = 1 << 0
	climateTwoPoint         = 1 << 1
	climateRequiresTwoPoint = 1 << 2
	climateCurrentHumidity  = 1 << 3
	climateTargetHumidity   = 1 << 4
	climateAction           = 1 << 5
)

type ListEntitiesClimateResponse struct {
	ObjectID                string   `pb:"1"`
	Key                     uint32   `pb:"2,fixed"`
	Name                    string   `pb:"3"`
	SupportsCurrentTemp     bool     `pb:"5"`
	SupportsTwoPoint        bool     `pb:"6"`
	Modes                   []int32  `pb:"7"`
	MinTemp                 float32  `pb:"8"`
	MaxTemp                 float32  `pb:"9"`
	TempStep                float32  `pb:"10"`
	SupportsAction          bool     `pb:"12"`
	FanModes                []int32  `pb:"13"`
	SwingModes              []int32  `pb:"14"`
	CustomFanModes          []string `pb:"15"`
	Presets                 []int32  `pb:"16"`
	CustomPresets           []string `pb:"17"`
	Disabled                bool     `pb:"18"`
	Icon                    string   `pb:"19"`
	EntityCategory          int32    `pb:"20"`
	SupportsCurrentHumidity bool     `pb:"22"`
	SupportsTargetHumidity  bool     `pb:"23"`
	MinHumidity             float32  `pb:"24"`
	MaxHumidity             float32  `pb:"25"`
	DeviceID                uint32   `pb:"26"`
	FeatureFlags            uint32   `pb:"27"`
	TemperatureUnit         int32    `pb:"28"`
}
type ClimateStateResponse struct {
	Key             uint32  `pb:"1,fixed"`
	Mode            int32   `pb:"2"`
	CurrentTemp     float32 `pb:"3"`
	TargetTemp      float32 `pb:"4"`
	TargetTempLow   float32 `pb:"5"`
	TargetTempHigh  float32 `pb:"6"`
	Action          int32   `pb:"8"`
	FanMode         int32   `pb:"9"`
	SwingMode       int32   `pb:"10"`
	CustomFanMode   string  `pb:"11"`
	Preset          int32   `pb:"12"`
	CustomPreset    string  `pb:"13"`
	CurrentHumidity float32 `pb:"14"`
	TargetHumidity  float32 `pb:"15"`
	Missing         bool    `pb:"17"`
}
type ClimateCommandRequest struct {
	Key               uint32  `pb:"1,fixed"`
	HasMode           bool    `pb:"2"`
	Mode              int32   `pb:"3"`
	HasTargetTemp     bool    `pb:"4"`
	TargetTemp        float32 `pb:"5"`
	HasTargetTempLow  bool    `pb:"6"`
	TargetTempLow     float32 `pb:"7"`
	HasTargetTempHigh bool    `pb:"8"`
	TargetTempHigh    float32 `pb:"9"`
	HasFanMode        bool    `pb:"12"`
	FanMode           int32   `pb:"13"`
	HasSwingMode      bool    `pb:"14"`
	SwingMode         int32   `pb:"15"`
	HasCustomFanMode  bool    `pb:"16"`
	CustomFanMode     string  `pb:"17"`
	HasPreset         bool    `pb:"18"`
	Preset            int32   `pb:"19"`
	HasCustomPreset   bool    `pb:"20"`
	CustomPreset      string  `pb:"21"`
	HasTargetHumidity bool    `pb:"22"`
	TargetHumidity    float32 `pb:"23"`
	DeviceID          uint32  `pb:"24"`
}

type ListEntitiesNumberResponse struct {
	ObjectID       string  `pb:"1"`
	Key            uint32  `pb:"2,fixed"`
	Name           string  `pb:"3"`
	Icon           string  `pb:"5"`
	Min            float32 `pb:"6"`
	Max            float32 `pb:"7"`
	Step           float32 `pb:"8"`
	Disabled       bool    `pb:"9"`
	EntityCategory int32   `pb:"10"`
	Unit           string  `pb:"11"`
	Mode           int32   `pb:"12"`
	DeviceClass    string  `pb:"13"`
	DeviceID       uint32  `pb:"14"`
}
type NumberStateResponse struct {
	Key     uint32  `pb:"1,fixed"`
	State   float32 `pb:"2"`
	Missing bool    `pb:"3"`
}
type NumberCommandRequest struct {
	Key      uint32  `pb:"1,fixed"`
	State    float32 `pb:"2"`
	DeviceID uint32  `pb:"3"`
}

type ListEntitiesSelectResponse struct {
	ObjectID       string   `pb:"1"`
	Key            uint32   `pb:"2,fixed"`
	Name           string   `pb:"3"`
	Icon           string   `pb:"5"`
	Options        []string `pb:"6"`
	Disabled       bool     `pb:"7"`
	EntityCategory int32    `pb:"8"`
	DeviceID       uint32   `pb:"9"`
}
type SelectStateResponse struct {
	Key     uint32 `pb:"1,fixed"`
	State   string `pb:"2"`
	Missing bool   `pb:"3"`
}
type SelectCommandRequest struct {
	Key      uint32 `pb:"1,fixed"`
	State    string `pb:"2"`
	DeviceID uint32 `pb:"3"`
}

type ListEntitiesSirenResponse struct {
	ObjectID         string   `pb:"1"`
	Key              uint32   `pb:"2,fixed"`
	Name             string   `pb:"3"`
	Icon             string   `pb:"5"`
	Disabled         bool     `pb:"6"`
	Tones            []string `pb:"7"`
	SupportsDuration bool     `pb:"8"`
	SupportsVolume   bool     `pb:"9"`
	EntityCategory   int32    `pb:"10"`
	DeviceID         uint32   `pb:"11"`
}
type SirenStateResponse struct {
	Key   uint32 `pb:"1,fixed"`
	State bool   `pb:"2"`
}
type SirenCommandRequest struct {
	Key         uint32  `pb:"1,fixed"`
	HasState    bool    `pb:"2"`
	State       bool    `pb:"3"`
	HasTone     bool    `pb:"4"`
	Tone        string  `pb:"5"`
	HasDuration bool    `pb:"6"`
	Duration    uint32  `pb:"7"` // seconds
	HasVolume   bool    `pb:"8"`
	Volume      float32 `pb:"9"`
	DeviceID    uint32  `pb:"10"`
}

// Lock states and commands.
const (
	LockNone = iota
	LockLocked
	LockUnlocked
	LockJammed
	LockLocking
	LockUnlocking
	LockOpening
	LockOpen
)

type ListEntitiesLockResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Icon           string `pb:"5"`
	Disabled       bool   `pb:"6"`
	EntityCategory int32  `pb:"7"`
	AssumedState   bool   `pb:"8"`
	SupportsOpen   bool   `pb:"9"`
	RequiresCode   bool   `pb:"10"`
	CodeFormat     string `pb:"11"`
	DeviceID       uint32 `pb:"12"`
}
type LockStateResponse struct {
	Key   uint32 `pb:"1,fixed"`
	State int32  `pb:"2"`
}
type LockCommandRequest struct {
	Key      uint32 `pb:"1,fixed"`
	Command  int32  `pb:"2"` // 0 unlock, 1 lock, 2 open
	HasCode  bool   `pb:"3"`
	Code     string `pb:"4"`
	DeviceID uint32 `pb:"5"`
}

type ListEntitiesButtonResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Icon           string `pb:"5"`
	Disabled       bool   `pb:"6"`
	EntityCategory int32  `pb:"7"`
	DeviceClass    string `pb:"8"`
	DeviceID       uint32 `pb:"9"`
}
type ButtonCommandRequest struct {
	Key      uint32 `pb:"1,fixed"`
	DeviceID uint32 `pb:"2"`
}

// Media players.
const (
	mediaFeaturePause      = 1 << 0
	mediaFeatureVolumeSet  = 1 << 2
	mediaFeatureVolumeMute = 1 << 3
	mediaFeaturePrevious   = 1 << 4
	mediaFeatureNext       = 1 << 5
	mediaFeatureTurnOn     = 1 << 7
	mediaFeatureTurnOff    = 1 << 8
	mediaFeaturePlayMedia  = 1 << 9
	mediaFeatureStop       = 1 << 12
	mediaFeaturePlay       = 1 << 14

	MediaCmdPlay    = 0
	MediaCmdPause   = 1
	MediaCmdStop    = 2
	MediaCmdMute    = 3
	MediaCmdUnmute  = 4
	MediaCmdToggle  = 5
	MediaCmdTurnOn  = 12
	MediaCmdTurnOff = 13
)

type ListEntitiesMediaPlayerResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Icon           string `pb:"5"`
	Disabled       bool   `pb:"6"`
	EntityCategory int32  `pb:"7"`
	SupportsPause  bool   `pb:"8"`
	DeviceID       uint32 `pb:"10"`
	FeatureFlags   uint32 `pb:"11"`
}
type MediaPlayerStateResponse struct {
	Key    uint32  `pb:"1,fixed"`
	State  int32   `pb:"2"` // 0 none, 1 idle, 2 playing, 3 paused, 4 announcing, 5 off, 6 on
	Volume float32 `pb:"3"`
	Muted  bool    `pb:"4"`
}
type MediaPlayerCommandRequest struct {
	Key             uint32  `pb:"1,fixed"`
	HasCommand      bool    `pb:"2"`
	Command         int32   `pb:"3"`
	HasVolume       bool    `pb:"4"`
	Volume          float32 `pb:"5"`
	HasMediaURL     bool    `pb:"6"`
	MediaURL        string  `pb:"7"`
	HasAnnouncement bool    `pb:"8"`
	Announcement    bool    `pb:"9"`
	DeviceID        uint32  `pb:"10"`
}

// Alarm control panels.
const (
	alarmArmHome         = 1 << 0
	alarmArmAway         = 1 << 1
	alarmArmNight        = 1 << 2
	alarmTrigger         = 1 << 3
	alarmArmCustomBypass = 1 << 4
	alarmArmVacation     = 1 << 5
)

type ListEntitiesAlarmControlPanelResponse struct {
	ObjectID          string `pb:"1"`
	Key               uint32 `pb:"2,fixed"`
	Name              string `pb:"3"`
	Icon              string `pb:"5"`
	Disabled          bool   `pb:"6"`
	EntityCategory    int32  `pb:"7"`
	SupportedFeatures uint32 `pb:"8"`
	RequiresCode      bool   `pb:"9"`
	RequiresCodeToArm bool   `pb:"10"`
	DeviceID          uint32 `pb:"11"`
}
type AlarmControlPanelStateResponse struct {
	Key   uint32 `pb:"1,fixed"`
	State int32  `pb:"2"`
}
type AlarmControlPanelCommandRequest struct {
	Key      uint32 `pb:"1,fixed"`
	Command  int32  `pb:"2"`
	Code     string `pb:"3"`
	DeviceID uint32 `pb:"4"`
}

type ListEntitiesTextResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Icon           string `pb:"5"`
	Disabled       bool   `pb:"6"`
	EntityCategory int32  `pb:"7"`
	MinLength      uint32 `pb:"8"`
	MaxLength      uint32 `pb:"9"`
	Pattern        string `pb:"10"`
	Mode           int32  `pb:"11"` // 1 = password
	DeviceID       uint32 `pb:"12"`
}
type TextStateResponse struct {
	Key     uint32 `pb:"1,fixed"`
	State   string `pb:"2"`
	Missing bool   `pb:"3"`
}
type TextCommandRequest struct {
	Key      uint32 `pb:"1,fixed"`
	State    string `pb:"2"`
	DeviceID uint32 `pb:"3"`
}

type ListEntitiesDateResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Icon           string `pb:"5"`
	Disabled       bool   `pb:"6"`
	EntityCategory int32  `pb:"7"`
	DeviceID       uint32 `pb:"8"`
}
type DateStateResponse struct {
	Key     uint32 `pb:"1,fixed"`
	Missing bool   `pb:"2"`
	Year    uint32 `pb:"3"`
	Month   uint32 `pb:"4"`
	Day     uint32 `pb:"5"`
}
type DateCommandRequest struct {
	Key      uint32 `pb:"1,fixed"`
	Year     uint32 `pb:"2"`
	Month    uint32 `pb:"3"`
	Day      uint32 `pb:"4"`
	DeviceID uint32 `pb:"5"`
}

type ListEntitiesTimeResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Icon           string `pb:"5"`
	Disabled       bool   `pb:"6"`
	EntityCategory int32  `pb:"7"`
	DeviceID       uint32 `pb:"8"`
}
type TimeStateResponse struct {
	Key     uint32 `pb:"1,fixed"`
	Missing bool   `pb:"2"`
	Hour    uint32 `pb:"3"`
	Minute  uint32 `pb:"4"`
	Second  uint32 `pb:"5"`
}
type TimeCommandRequest struct {
	Key      uint32 `pb:"1,fixed"`
	Hour     uint32 `pb:"2"`
	Minute   uint32 `pb:"3"`
	Second   uint32 `pb:"4"`
	DeviceID uint32 `pb:"5"`
}

type ListEntitiesDateTimeResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Icon           string `pb:"5"`
	Disabled       bool   `pb:"6"`
	EntityCategory int32  `pb:"7"`
	DeviceID       uint32 `pb:"8"`
}
type DateTimeStateResponse struct {
	Key          uint32 `pb:"1,fixed"`
	Missing      bool   `pb:"2"`
	EpochSeconds uint32 `pb:"3,fixed"`
}
type DateTimeCommandRequest struct {
	Key          uint32 `pb:"1,fixed"`
	EpochSeconds uint32 `pb:"2,fixed"`
	DeviceID     uint32 `pb:"3"`
}

type ListEntitiesEventResponse struct {
	ObjectID       string   `pb:"1"`
	Key            uint32   `pb:"2,fixed"`
	Name           string   `pb:"3"`
	Icon           string   `pb:"5"`
	Disabled       bool     `pb:"6"`
	EntityCategory int32    `pb:"7"`
	DeviceClass    string   `pb:"8"`
	EventTypes     []string `pb:"9"`
	DeviceID       uint32   `pb:"10"`
}
type EventResponse struct {
	Key       uint32 `pb:"1,fixed"`
	EventType string `pb:"2"`
}

type ListEntitiesValveResponse struct {
	ObjectID         string `pb:"1"`
	Key              uint32 `pb:"2,fixed"`
	Name             string `pb:"3"`
	Icon             string `pb:"5"`
	Disabled         bool   `pb:"6"`
	EntityCategory   int32  `pb:"7"`
	DeviceClass      string `pb:"8"`
	AssumedState     bool   `pb:"9"`
	SupportsPosition bool   `pb:"10"`
	SupportsStop     bool   `pb:"11"`
	DeviceID         uint32 `pb:"12"`
}
type ValveStateResponse struct {
	Key       uint32  `pb:"1,fixed"`
	Position  float32 `pb:"2"`
	Operation int32   `pb:"3"`
}
type ValveCommandRequest struct {
	Key         uint32  `pb:"1,fixed"`
	HasPosition bool    `pb:"2"`
	Position    float32 `pb:"3"`
	Stop        bool    `pb:"4"`
	DeviceID    uint32  `pb:"5"`
}

type ListEntitiesUpdateResponse struct {
	ObjectID       string `pb:"1"`
	Key            uint32 `pb:"2,fixed"`
	Name           string `pb:"3"`
	Icon           string `pb:"5"`
	Disabled       bool   `pb:"6"`
	EntityCategory int32  `pb:"7"`
	DeviceClass    string `pb:"8"`
	DeviceID       uint32 `pb:"9"`
}
type UpdateStateResponse struct {
	Key            uint32  `pb:"1,fixed"`
	Missing        bool    `pb:"2"`
	InProgress     bool    `pb:"3"`
	HasProgress    bool    `pb:"4"`
	Progress       float32 `pb:"5"`
	CurrentVersion string  `pb:"6"`
	LatestVersion  string  `pb:"7"`
	Title          string  `pb:"8"`
	ReleaseURL     string  `pb:"10"`
}
type UpdateCommandRequest struct {
	Key      uint32 `pb:"1,fixed"`
	Command  int32  `pb:"2"` // 1 update, 2 check
	DeviceID uint32 `pb:"3"`
}

// msgIDs maps every message type to its id in the API.
var msgIDs = map[reflect.Type]uint32{}

// msgTypes maps an id to its message type.
var msgTypes = map[uint32]reflect.Type{}

func register(id uint32, m any) {
	t := reflect.TypeOf(m)
	msgIDs[t] = id
	msgTypes[id] = t
}

func init() {
	for id, m := range map[uint32]any{
		1: HelloRequest{}, 2: HelloResponse{}, 3: AuthenticationRequest{}, 4: AuthenticationResponse{},
		5: DisconnectRequest{}, 6: DisconnectResponse{}, 7: PingRequest{}, 8: PingResponse{},
		9: DeviceInfoRequest{}, 10: DeviceInfoResponse{}, 11: ListEntitiesRequest{},
		12: ListEntitiesBinarySensorResponse{}, 13: ListEntitiesCoverResponse{}, 14: ListEntitiesFanResponse{},
		15: ListEntitiesLightResponse{}, 16: ListEntitiesSensorResponse{}, 17: ListEntitiesSwitchResponse{},
		18: ListEntitiesTextSensorResponse{}, 19: ListEntitiesDoneResponse{}, 20: SubscribeStatesRequest{},
		21: BinarySensorStateResponse{}, 22: CoverStateResponse{}, 23: FanStateResponse{}, 24: LightStateResponse{},
		25: SensorStateResponse{}, 26: SwitchStateResponse{}, 27: TextSensorStateResponse{},
		28: SubscribeLogsRequest{}, 29: SubscribeLogsResponse{},
		30: CoverCommandRequest{}, 31: FanCommandRequest{}, 32: LightCommandRequest{}, 33: SwitchCommandRequest{},
		34: SubscribeHomeassistantServicesRequest{}, 35: HomeassistantActionRequest{},
		36: GetTimeRequest{}, 37: GetTimeResponse{},
		38: SubscribeHomeAssistantStatesRequest{}, 39: SubscribeHomeAssistantStateResponse{}, 40: HomeAssistantStateResponse{},
		41: ListEntitiesServicesResponse{}, 42: ExecuteServiceRequest{}, 43: ListEntitiesCameraResponse{},
		46: ListEntitiesClimateResponse{}, 47: ClimateStateResponse{}, 48: ClimateCommandRequest{},
		49: ListEntitiesNumberResponse{}, 50: NumberStateResponse{}, 51: NumberCommandRequest{},
		52: ListEntitiesSelectResponse{}, 53: SelectStateResponse{}, 54: SelectCommandRequest{},
		55: ListEntitiesSirenResponse{}, 56: SirenStateResponse{}, 57: SirenCommandRequest{},
		58: ListEntitiesLockResponse{}, 59: LockStateResponse{}, 60: LockCommandRequest{},
		61: ListEntitiesButtonResponse{}, 62: ButtonCommandRequest{},
		63: ListEntitiesMediaPlayerResponse{}, 64: MediaPlayerStateResponse{}, 65: MediaPlayerCommandRequest{},
		94: ListEntitiesAlarmControlPanelResponse{}, 95: AlarmControlPanelStateResponse{}, 96: AlarmControlPanelCommandRequest{},
		97: ListEntitiesTextResponse{}, 98: TextStateResponse{}, 99: TextCommandRequest{},
		100: ListEntitiesDateResponse{}, 101: DateStateResponse{}, 102: DateCommandRequest{},
		103: ListEntitiesTimeResponse{}, 104: TimeStateResponse{}, 105: TimeCommandRequest{},
		107: ListEntitiesEventResponse{}, 108: EventResponse{},
		109: ListEntitiesValveResponse{}, 110: ValveStateResponse{}, 111: ValveCommandRequest{},
		112: ListEntitiesDateTimeResponse{}, 113: DateTimeStateResponse{}, 114: DateTimeCommandRequest{},
		116: ListEntitiesUpdateResponse{}, 117: UpdateStateResponse{}, 118: UpdateCommandRequest{},
		130: HomeassistantActionResponse{}, 131: ExecuteServiceResponse{},
	} {
		register(id, m)
	}
}

// encodeMsg returns the id and payload of a message (a pointer to one of the types above).
func encodeMsg(m any) (uint32, []byte) {
	id, ok := msgIDs[reflect.TypeOf(m).Elem()]
	if !ok {
		panic("esphome: unregistered message " + reflect.TypeOf(m).String())
	}
	return id, Marshal(m)
}

// decodeMsg decodes a payload of the given id; unknown ids return (nil, nil).
func decodeMsg(id uint32, b []byte) (any, error) {
	t, ok := msgTypes[id]
	if !ok {
		return nil, nil
	}
	v := reflect.New(t)
	if err := Unmarshal(b, v.Interface()); err != nil {
		return nil, err
	}
	return v.Interface(), nil
}
