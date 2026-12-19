//go:build !windows

package platform

import (
	"os/exec"
	"syscall"
	"time"
)

// ChildProcHandle holds platform-specific OS handles tying a managed child process
// to WeMemo's lifetime (Job Object on Windows; no-op on Unix).
type ChildProcHandle struct{}

// ConfigureChildProc places managed child processes into their own process group on Unix
// so shutdown can cleanly terminate the child and any helper subprocesses it spawned.
// Note: Linux PR_SET_PDEATHSIG is intentionally NOT used because Go starts children from
// arbitrary OS worker threads; when that thread exits while WeMemo is still alive, Linux
// delivers PDEATHSIG and kills live sidecars (golang/go#27505). Instead, Unix relies on
// explicit Shutdown + startup/pre-open orphan reaping (ReapOrphanedChildProcesses).
func ConfigureChildProc(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
}

// AttachChildJob is a no-op on Unix platforms.
func AttachChildJob(_ *exec.Cmd) (*ChildProcHandle, error) {
	return &ChildProcHandle{}, nil
}

// Close releases any OS resources owned by the handle.
func (h *ChildProcHandle) Close() {}

// TerminateChildProcess gracefully stops a managed child process with SIGTERM, escalating
// to SIGKILL after grace. It checks waitDone first to avoid signaling a reaped/reused PID.
func TerminateChildProcess(cmd *exec.Cmd, waitDone <-chan struct{}, grace time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if waitDone != nil {
		select {
		case <-waitDone:
			return
		default:
		}
	}

	pid := cmd.Process.Pid
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)

	timer := time.NewTimer(grace)
	defer timer.Stop()
	if waitDone != nil {
		select {
		case <-waitDone:
			return
		case <-timer.C:
		}
	} else {
		<-timer.C
	}

	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = cmd.Process.Kill()
	if waitDone != nil {
		killTimer := time.NewTimer(time.Second)
		defer killTimer.Stop()
		select {
		case <-waitDone:
		case <-killTimer.C:
		}
	}
}
