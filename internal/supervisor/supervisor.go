// Package supervisor starts and stops, as child processes of the core, the
// connectors that run on the core's machine. Connectors on other machines are
// stopped through the protocol (message "stop") and started where they run.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"
)

// Service is a connector the core can run.
type Service struct {
	Name string            `json:"name"`           // e.g. "tuya"
	Bin  string            `json:"bin"`            // executable, e.g. bin/ion-tuya
	Args []string          `json:"args,omitempty"` // command-line arguments
	Env  map[string]string `json:"env,omitempty"`  // added to the core's environment
	// Node is the node id the connector announces, default Name.
	Node string `json:"node,omitempty"`
	// Autostart starts the connector with the core.
	Autostart bool `json:"autostart,omitempty"`
}

// States of a service.
const (
	Stopped    = "stopped"
	Running    = "running"
	Stopping   = "stopping"
	Restarting = "restarting" // exited on its own, started again after a delay
	Failed     = "failed"     // exited on its own too often, left stopped
)

// Status is what the API shows of a service.
type Status struct {
	Name      string     `json:"name"`
	Node      string     `json:"node"`
	Bin       string     `json:"bin"`
	Args      []string   `json:"args,omitempty"`
	Autostart bool       `json:"autostart,omitempty"`
	State     string     `json:"state"`
	PID       int        `json:"pid,omitempty"`
	Since     *time.Time `json:"since,omitempty"` // last state change
	Restarts  int        `json:"restarts"`        // automatic restarts since the core started
	LastExit  string     `json:"last_exit,omitempty"`
}

// ErrUnknown is returned for a service name the supervisor does not know.
var ErrUnknown = errors.New("unknown service")

const (
	stopGrace   = 5 * time.Second  // between the interrupt and the kill
	stableAfter = 30 * time.Second // a run this long resets the failure count
	maxFailures = 5                // quick exits in a row before giving up
	logLines    = 300
)

type proc struct {
	svc      Service
	state    string
	since    time.Time
	cmd      *exec.Cmd
	started  time.Time
	wanted   bool // the user wants it running
	failures int
	restarts int
	lastExit string
	retry    *time.Timer
	logs     *ring
}

// Supervisor runs local connectors.
type Supervisor struct {
	log    *slog.Logger
	notify func(Status)
	env    []string

	mu    sync.Mutex
	order []string
	procs map[string]*proc
	ctx   context.Context
	wg    sync.WaitGroup
}

// New prepares a supervisor. notify (optional) is called after every state
// change; env is added to the environment of every connector.
func New(services []Service, env []string, notify func(Status), log *slog.Logger) *Supervisor {
	if log == nil {
		log = slog.Default()
	}
	s := &Supervisor{log: log.With("component", "supervisor"), notify: notify, env: env, procs: map[string]*proc{}, ctx: context.Background()}
	for _, svc := range services {
		if svc.Node == "" {
			svc.Node = svc.Name
		}
		if _, dup := s.procs[svc.Name]; dup || svc.Name == "" || svc.Bin == "" {
			continue
		}
		s.order = append(s.order, svc.Name)
		s.procs[svc.Name] = &proc{svc: svc, state: Stopped, logs: newRing(logLines)}
	}
	return s
}

// Run starts the autostart services and, when ctx ends, stops every service.
func (s *Supervisor) Run(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	auto := []string{}
	for _, name := range s.order {
		if s.procs[name].svc.Autostart {
			auto = append(auto, name)
		}
	}
	s.mu.Unlock()
	for _, name := range auto {
		if err := s.Start(name); err != nil {
			s.log.Error("autostart failed", "service", name, "err", err)
		}
	}
	<-ctx.Done()
	s.mu.Lock()
	for _, name := range s.order {
		s.stopLocked(s.procs[name])
	}
	s.mu.Unlock()
	s.wg.Wait()
}

// List returns the services in their configuration order.
func (s *Supervisor) List() []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Status, 0, len(s.order))
	for _, name := range s.order {
		out = append(out, s.procs[name].status())
	}
	return out
}

// ByNode returns the service announcing a node id.
func (s *Supervisor) ByNode(node string) (Status, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range s.order {
		if p := s.procs[name]; p.svc.Node == node {
			return p.status(), true
		}
	}
	return Status{}, false
}

// Logs returns the last lines written by a service (stdout and stderr).
func (s *Supervisor) Logs(name string) ([]string, error) {
	s.mu.Lock()
	p := s.procs[name]
	s.mu.Unlock()
	if p == nil {
		return nil, ErrUnknown
	}
	return p.logs.lines(), nil
}

// Start starts a service; it does nothing if the service already runs.
func (s *Supervisor) Start(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.procs[name]
	if p == nil {
		return ErrUnknown
	}
	if s.ctx.Err() != nil {
		return errors.New("core is stopping")
	}
	p.wanted = true
	p.failures = 0
	if p.retry != nil {
		p.retry.Stop()
		p.retry = nil
	}
	if p.cmd != nil {
		return nil // running, or stopping: wait starts it again once it has exited
	}
	return s.spawnLocked(p)
}

// Stop stops a service: interrupt, then kill after a few seconds.
func (s *Supervisor) Stop(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.procs[name]
	if p == nil {
		return ErrUnknown
	}
	s.stopLocked(p)
	return nil
}

// Restart stops a service if it runs, then starts it again.
func (s *Supervisor) Restart(name string) error {
	s.mu.Lock()
	p := s.procs[name]
	if p == nil {
		s.mu.Unlock()
		return ErrUnknown
	}
	running := p.cmd != nil
	s.stopLocked(p)
	if running {
		p.wanted = true // wait starts it again once it has exited
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	return s.Start(name)
}

func (s *Supervisor) stopLocked(p *proc) {
	p.wanted = false
	if p.retry != nil {
		p.retry.Stop()
		p.retry = nil
	}
	if p.cmd == nil {
		if p.state != Stopped {
			s.setLocked(p, Stopped)
		}
		return
	}
	if p.state == Stopping {
		return
	}
	cmd := p.cmd
	s.setLocked(p, Stopping)
	if err := cmd.Process.Signal(os.Interrupt); err != nil { // Windows: no interrupt
		_ = cmd.Process.Kill()
		return
	}
	go func() {
		time.Sleep(stopGrace)
		s.mu.Lock()
		still := p.cmd == cmd
		s.mu.Unlock()
		if still {
			s.log.Warn("service did not stop in time, killed", "service", p.svc.Name)
			_ = cmd.Process.Kill()
		}
	}()
}

func (s *Supervisor) spawnLocked(p *proc) error {
	cmd := exec.Command(p.svc.Bin, p.svc.Args...)
	cmd.Env = append(os.Environ(), s.env...)
	for k, v := range p.svc.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stdout = p.logs
	cmd.Stderr = p.logs
	p.logs.mark(fmt.Sprintf("── démarrage %s %v", p.svc.Bin, p.svc.Args))
	if err := cmd.Start(); err != nil {
		p.wanted = false
		p.lastExit = err.Error()
		p.logs.mark("── " + err.Error())
		s.setLocked(p, Failed)
		return err
	}
	p.cmd = cmd
	p.started = time.Now()
	s.log.Info("service started", "service", p.svc.Name, "pid", cmd.Process.Pid)
	s.setLocked(p, Running)
	s.wg.Add(1)
	go s.wait(p, cmd)
	return nil
}

// wait records the end of a process and, if nobody asked for it, starts it
// again after a delay that grows with the number of quick exits in a row.
func (s *Supervisor) wait(p *proc, cmd *exec.Cmd) {
	defer s.wg.Done()
	err := cmd.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	p.cmd = nil
	exit := "code 0"
	if err != nil {
		exit = err.Error()
	}
	p.lastExit = exit
	p.logs.mark("── arrêt : " + exit)
	asked := p.state == Stopping
	s.log.Info("service exited", "service", p.svc.Name, "exit", exit, "asked", asked)
	switch {
	case !p.wanted || s.ctx.Err() != nil:
		s.setLocked(p, Stopped)
	case asked: // Restart: stopped on purpose, wanted again
		if err := s.spawnLocked(p); err != nil {
			s.log.Error("restart failed", "service", p.svc.Name, "err", err)
		}
	default: // exited on its own
		if time.Since(p.started) > stableAfter {
			p.failures = 0
		}
		p.failures++
		if p.failures > maxFailures {
			p.wanted = false
			s.log.Error("service keeps exiting, left stopped", "service", p.svc.Name, "exit", exit)
			s.setLocked(p, Failed)
			return
		}
		delay := min(time.Second<<p.failures, time.Minute)
		s.setLocked(p, Restarting)
		p.retry = time.AfterFunc(delay, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if p.retry == nil || !p.wanted || p.cmd != nil || s.ctx.Err() != nil {
				return
			}
			p.retry = nil
			p.restarts++
			_ = s.spawnLocked(p)
		})
	}
}

func (s *Supervisor) setLocked(p *proc, state string) {
	p.state = state
	p.since = time.Now()
	if s.notify != nil {
		st := p.status()
		go s.notify(st)
	}
}

func (p *proc) status() Status {
	st := Status{Name: p.svc.Name, Node: p.svc.Node, Bin: p.svc.Bin, Args: slices.Clone(p.svc.Args), Autostart: p.svc.Autostart,
		State: p.state, Restarts: p.restarts, LastExit: p.lastExit}
	if !p.since.IsZero() {
		t := p.since
		st.Since = &t
	}
	if p.cmd != nil && p.cmd.Process != nil {
		st.PID = p.cmd.Process.Pid
	}
	return st
}
