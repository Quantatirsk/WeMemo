//go:build windows

package platform

import (
	"os/exec"
	"syscall"
)

const createNoWindowFlag = 0x08000000

// HideCmdWindow prevents Windows GUI apps from flashing a console window when spawning helper CLIs.
func HideCmdWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindowFlag
}
