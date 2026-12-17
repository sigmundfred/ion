//go:build !linux && !darwin

package hostagent

import (
	"errors"
	"time"
)

type other struct{}

// NewSystem returns a System that only knows what Go's standard library knows.
func NewSystem() System { return other{} }

func (other) Info() Info                         { return baseInfo() }
func (other) Uptime() (time.Duration, bool)      { return 0, false }
func (other) Load() ([3]float64, bool)           { return [3]float64{}, false }
func (other) CPU() (CPUTimes, bool)              { return CPUTimes{}, false }
func (other) Memory() (Memory, bool)             { return Memory{}, false }
func (other) Disk(string) (DiskUsage, error)     { return DiskUsage{}, errors.New("not supported") }
func (other) Net(string) (NetCounters, bool)     { return NetCounters{}, false }
func (other) Temperature() (float64, bool)       { return 0, false }
func (other) DefaultIface() string               { return "" }
func (other) Addr(iface string) (string, string) { return ifaceAddr(iface) }
