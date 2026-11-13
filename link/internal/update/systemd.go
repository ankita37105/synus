package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/synus/link/internal/fsutil"
	"github.com/synus/link/internal/hermes"
)

// Trigger file names in the link control dir (<link state>/ctl). The installer adds
// root-owned systemd .path units that watch them and run exactly one fixed command:
//
//	restart-agent -> systemctl restart synus-agent.service
//	stop-agent    -> systemctl stop synus-agent.service
//
// synus-link therefore needs no sudo, no polkit grant and no setuid helper, and runs
// with NoNewPrivileges=yes. Writing a trigger can do nothing except those two actions.
const (
	TriggerRestartAgent = "restart-agent"
	TriggerStopAgent    = "stop-agent"
	// TriggerUninstallHost runs the uninstaller (synus-uninstall --yes) as root: the remote uninstall.
	TriggerUninstallHost = "uninstall-host"
)

// Services restarts/stops the agent through trigger files and confirms the effect
// through the agent API (a restart is done when /health/detailed reports a new pid).
type Services struct {
	CtlDir string
	Agent  *hermes.Client
	// Shutdown is called by DisableLink (uninstall) to stop this daemon for good.
	Shutdown func()
	// RestartTimeout bounds RestartAgent (default 90s); Poll is the check interval (default 1s).
	RestartTimeout time.Duration
	Poll           time.Duration
}

func (s *Services) poll() time.Duration {
	if s.Poll > 0 {
		return s.Poll
	}
	return time.Second
}

func (s *Services) trigger(name string) error {
	if s.CtlDir == "" {
		return errors.New("no control dir configured")
	}
	stamp := []byte(strconv.FormatInt(time.Now().UnixNano(), 10) + "\n")
	return fsutil.WriteFileAtomic(filepath.Join(s.CtlDir, name), stamp, 0o600)
}

func (s *Services) pid(ctx context.Context) int {
	if s.Agent == nil {
		return 0
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	p, err := s.Agent.PID(pctx)
	if err != nil {
		return 0
	}
	return p
}

// RestartAgent requests a restart and waits until a different agent process answers.
func (s *Services) RestartAgent(ctx context.Context) error {
	before := s.pid(ctx)
	if err := s.trigger(TriggerRestartAgent); err != nil {
		return fmt.Errorf("request agent restart: %w", err)
	}
	if s.Agent == nil {
		return nil
	}
	timeout := s.RestartTimeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		if p := s.pid(ctx); p != 0 && p != before {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("agent did not come back after the restart request (is synus-agent-restart.path enabled?)")
		case <-time.After(s.poll()):
		}
	}
}

// StopAgent requests a stop and waits (best effort, 30 s) until the agent stops answering.
func (s *Services) StopAgent(ctx context.Context) error {
	if err := s.trigger(TriggerStopAgent); err != nil {
		return fmt.Errorf("request agent stop: %w", err)
	}
	if s.Agent == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		hctx, hcancel := context.WithTimeout(ctx, 2*time.Second)
		err := s.Agent.Health(hctx)
		hcancel()
		if err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("agent still running after the stop request")
		case <-time.After(s.poll()):
		}
	}
}

// DisableAgent asks the root trigger unit to run the uninstaller, which disables and removes every Synus unit
// (the agent stays down after a reboot, no unit stays enabled). It is called after the data wipe was acked.
func (s *Services) DisableAgent(context.Context) error { return s.trigger(TriggerUninstallHost) }

// DisableLink ends this daemon. The unit has ConditionPathExists on state.json (removed
// by uninstall) and Restart=on-failure, so a clean exit keeps it down, also after reboot.
func (s *Services) DisableLink(context.Context) error {
	if s.Shutdown != nil {
		s.Shutdown()
	}
	return nil
}

// ensure the ctl dir exists for direct (development) mode.
func (s *Services) Init() error {
	if s.CtlDir == "" {
		return nil
	}
	return os.MkdirAll(s.CtlDir, 0o700)
}
