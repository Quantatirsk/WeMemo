//go:build !windows

package platform

import "os/exec"

// HideCmdWindow is a no-op on Unix platforms.
func HideCmdWindow(_ *exec.Cmd) {}
