package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain lets the test binary act as a fake connector: run with
// FAKE_CONNECTOR set, it prints a line and waits for an interrupt, or exits
// at once with code 3 if FAKE_CONNECTOR=crash.
func TestMain(m *testing.M) {
	switch os.Getenv("FAKE_CONNECTOR") {
	case "":
		os.Exit(m.Run())
	case "crash":
		os.Stdout.WriteString("boom\n")
		os.Exit(3)
	default:
		os.Stdout.WriteString("hello\n")
		ch := make(chan os.Signal, 1)
		notifyInterrupt(ch)
		<-ch
		os.Exit(0)
	}
}

func fake(t *testing.T, name, mode string) Service {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Service{Name: name, Bin: exe, Args: []string{"-test.run=^$"}, Env: map[string]string{"FAKE_CONNECTOR": mode}}
}

func waitState(t *testing.T, s *Supervisor, name, want string) Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, st := range s.List() {
			if st.Name == name && st.State == want {
				return st
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: state %q not reached: %+v", name, want, s.List())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStartStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no interrupt on Windows")
	}
	s := New([]Service{fake(t, "a", "run")}, nil, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	if err := s.Start("a"); err != nil {
		t.Fatal(err)
	}
	st := waitState(t, s, "a", Running)
	if st.PID == 0 || st.Node != "a" {
		t.Fatalf("status: %+v", st)
	}
	if n, ok := s.ByNode("a"); !ok || n.Name != "a" {
		t.Fatal("ByNode")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		logs, _ := s.Logs("a")
		if strings.Contains(strings.Join(logs, "\n"), "hello") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("logs: %q", logs)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := s.Restart("a"); err != nil {
		t.Fatal(err)
	}
	st2 := waitState(t, s, "a", Running)
	for st2.PID == st.PID {
		time.Sleep(20 * time.Millisecond)
		st2 = waitState(t, s, "a", Running)
	}
	if err := s.Stop("a"); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, "a", Stopped)
	if err := s.Start("nope"); err != ErrUnknown {
		t.Fatalf("unknown: %v", err)
	}
}

func TestCrashRestartsThenFails(t *testing.T) {
	s := New([]Service{fake(t, "c", "crash")}, nil, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	if err := s.Start("c"); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, "c", Restarting) // first retry after 2 s
	if err := s.Stop("c"); err != nil {
		t.Fatal(err)
	}
	st := waitState(t, s, "c", Stopped)
	if !strings.Contains(st.LastExit, "3") {
		t.Fatalf("last exit: %q", st.LastExit)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"ion-meteo", "ion-tuya"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ION_METEO_ARGS", "-poll 5m")
	file := filepath.Join(dir, "connectors.json")
	os.WriteFile(file, []byte(`{"connectors":[
		{"name":"meteo","autostart":true},
		{"name":"tuya","disabled":true},
		{"name":"maison","bin":"/opt/ion-maison","node":"m1"}]}`), 0o644)
	got, err := Load(file, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "meteo" || !got[0].Autostart || strings.Join(got[0].Args, " ") != "-poll 5m" || got[1].Node != "m1" {
		t.Fatalf("%+v", got)
	}
	if _, err := Load(filepath.Join(dir, "absent.json"), dir); err != nil {
		t.Fatal(err)
	}
}
