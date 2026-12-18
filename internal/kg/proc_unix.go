//go:build !windows

package kg

import (
	"os/exec"
	"syscall"
	"time"
)

type procHandle struct{}

func configureChildProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
}

func attachChildJob(_ *exec.Cmd) (*procHandle, error) {
	return &procHandle{}, nil
}

func (h *procHandle) Close() {}

func terminateChildProcess(cmd *exec.Cmd, waitDone <-chan struct{}, grace time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// If the child has already exited and been reaped, never signal its PID (avoids PID-reuse hazard).
	select {
	case <-waitDone:
		return
	default:
	}

	pid := cmd.Process.Pid
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)

	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-waitDone:
		return
	case <-timer.C:
		if pid > 0 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		_ = cmd.Process.Kill()
		<-waitDone
	}
}
