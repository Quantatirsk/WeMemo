//go:build windows

package kg

import (
	"os/exec"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"wememo/internal/platform"
)

type procHandle struct {
	job windows.Handle
}

func configureChildProc(cmd *exec.Cmd) {
	platform.HideCmdWindow(cmd)
}

// attachChildJob assigns the started relate.exe child to a Win32 Job Object with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so the OS kernel immediately reaps relate.exe
// if wememo.exe exits unexpectedly.
func attachChildJob(cmd *exec.Cmd) (*procHandle, error) {
	if cmd == nil || cmd.Process == nil {
		return &procHandle{}, nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return &procHandle{}, err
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
		return &procHandle{}, err
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return &procHandle{}, err
	}
	defer windows.CloseHandle(proc)
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		_ = windows.CloseHandle(job)
		return &procHandle{}, err
	}
	return &procHandle{job: job}, nil
}

func (h *procHandle) Close() {
	if h != nil && h.job != 0 {
		_ = windows.CloseHandle(h.job)
		h.job = 0
	}
}

func terminateChildProcess(cmd *exec.Cmd, waitDone <-chan struct{}, grace time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	select {
	case <-waitDone:
		return
	default:
	}
	_ = cmd.Process.Kill()
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-waitDone:
	case <-timer.C:
	}
}
