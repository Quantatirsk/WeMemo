//go:build windows

package platform

import (
	"os/exec"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ChildProcHandle owns a Win32 Job Object handle configured with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so the Windows kernel immediately reaps the child
// if wememo.exe exits or crashes unexpectedly.
type ChildProcHandle struct {
	job windows.Handle
}

// ConfigureChildProc hides console windows for managed background child processes on Windows.
func ConfigureChildProc(cmd *exec.Cmd) {
	HideCmdWindow(cmd)
}

// AttachChildJob binds a started child process to a Win32 Job Object with KILL_ON_JOB_CLOSE.
func AttachChildJob(cmd *exec.Cmd) (*ChildProcHandle, error) {
	if cmd == nil || cmd.Process == nil {
		return &ChildProcHandle{}, nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return &ChildProcHandle{}, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return &ChildProcHandle{}, err
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return &ChildProcHandle{}, err
	}
	defer windows.CloseHandle(proc)
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		_ = windows.CloseHandle(job)
		return &ChildProcHandle{}, err
	}
	return &ChildProcHandle{job: job}, nil
}

// Close closes the Job Object handle (terminating any process still assigned to it).
func (h *ChildProcHandle) Close() {
	if h != nil && h.job != 0 {
		_ = windows.CloseHandle(h.job)
		h.job = 0
	}
}

// TerminateChildProcess terminates a running Windows child process while avoiding signaling
// a PID that has already exited and been reaped.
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
	_ = cmd.Process.Kill()
	if waitDone != nil {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-waitDone:
		case <-timer.C:
		}
	}
}
