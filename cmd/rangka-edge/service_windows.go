//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// serviceLogMax is the size past which the service log starts over when the service starts.
const serviceLogMax = 10 << 20

func connectSCM() (*mgr.Mgr, error) {
	m, err := mgr.Connect()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, fmt.Errorf("%w: run this in a terminal opened as Administrator", err)
	}
	return m, err
}

func installService(name, exe string, args []string) error {
	m, err := connectSCM()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if s, err := m.OpenService(name); err == nil {
		s.Close()
		return fmt.Errorf("service %s is already installed (uninstall it first)", name)
	}
	s, err := m.CreateService(name, exe, mgr.Config{
		DisplayName: "Rangka Edge",
		Description: "Rangka agent at the outlet: prints receipts, reads scanners and scales, and syncs with Rangka.",
		StartType:   mgr.StartAutomatic,
	}, args...)
	if err != nil {
		return err
	}
	defer s.Close()
	// restart on failure, and on a non-zero exit too: that is how a self-update restarts the service
	actions := []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 15 * time.Second}, {Type: mgr.ServiceRestart, Delay: time.Minute}}
	if err := s.SetRecoveryActions(actions, uint32((24 * time.Hour).Seconds())); err != nil {
		_ = s.Delete()
		return fmt.Errorf("recovery actions: %w", err)
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		_ = s.Delete()
		return fmt.Errorf("recovery actions: %w", err)
	}
	return nil
}

func uninstallService(name string) error {
	m, err := connectSCM()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return fmt.Errorf("service %s is not installed", name)
	}
	defer s.Close()
	if st, err := s.Query(); err == nil && st.State != svc.Stopped {
		if err := waitState(s, svc.Stop, svc.Stopped); err != nil {
			return err
		}
	}
	return s.Delete()
}

func startService(name string) error {
	m, err := connectSCM()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return fmt.Errorf("service %s is not installed", name)
	}
	defer s.Close()
	return s.Start()
}

func stopService(name string) error {
	m, err := connectSCM()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return fmt.Errorf("service %s is not installed", name)
	}
	defer s.Close()
	return waitState(s, svc.Stop, svc.Stopped)
}

// waitState sends a control and waits up to 30 s for the state.
func waitState(s *mgr.Service, c svc.Cmd, want svc.State) error {
	st, err := s.Control(c)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for st.State != want {
		if time.Now().After(deadline) {
			return fmt.Errorf("service did not reach state %d in 30 s", want)
		}
		time.Sleep(300 * time.Millisecond)
		if st, err = s.Query(); err != nil {
			return err
		}
	}
	return nil
}

func serviceStatus(name string) (string, error) {
	m, err := connectSCM()
	if err != nil {
		return "", err
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return "not installed", nil
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return "", err
	}
	states := map[svc.State]string{svc.Stopped: "stopped", svc.StartPending: "starting", svc.StopPending: "stopping",
		svc.Running: "running", svc.ContinuePending: "resuming", svc.PausePending: "pausing", svc.Paused: "paused"}
	return states[st.State], nil
}

// runAsService runs the command line under the service manager when Windows started the process as a service, and
// reports false otherwise (a terminal, a scheduled task).
func runAsService(args []string) (int, bool) {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return 0, false
	}
	h := &serviceHandler{args: args}
	if err := svc.Run(defaultServiceName, h); err != nil {
		return 1, true
	}
	return h.code, true
}

type serviceHandler struct {
	args []string
	code int
}

// Execute starts serve and stops it when the service manager asks; serve ending on its own (an update that wants a
// restart, or an error) stops the service with a non-zero code, which its recovery actions answer with a restart.
func (h *serviceHandler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopCtx = ctx
	log := openServiceLog(h.args)
	if log != nil {
		defer log.Close()
	}
	done := make(chan int, 1)
	go func() {
		out := os.Stderr
		if log != nil {
			out = log
		}
		code := run(h.args, nil, out, out)
		if takeRestart() != "" {
			code = serviceRestartCode
		}
		done <- code
	}()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 20000}
				cancel()
				select {
				case h.code = <-done:
				case <-time.After(20 * time.Second):
					h.code = 1
				}
				if h.code == serviceRestartCode {
					h.code = 0 // asked to stop: no restart
				}
				return false, uint32(h.code)
			}
		case h.code = <-done:
			status <- svc.Status{State: svc.StopPending}
			return false, uint32(h.code)
		}
	}
}

// openServiceLog opens <dir>/service.log for appending (the --dir of the service's command line), starting it over
// when it grew past serviceLogMax; nil when there is no --dir or it cannot be written.
func openServiceLog(args []string) *os.File {
	dir := ""
	for i, a := range args {
		if a == "--dir" && i+1 < len(args) {
			dir = args[i+1]
		}
	}
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil
	}
	p := filepath.Join(dir, serviceLogName)
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if fi, err := os.Stat(p); err == nil && fi.Size() > serviceLogMax {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(p, flags, 0o600)
	if err != nil {
		return nil
	}
	return f
}
