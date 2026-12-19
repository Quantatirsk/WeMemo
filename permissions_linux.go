//go:build linux

package main

import (
	"context"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"

	"wememo/internal/crypto"
	"wememo/internal/platform"
	"wememo/internal/session"
)

func readLinuxPtraceScope() int {
	data, err := os.ReadFile("/proc/sys/kernel/yama/ptrace_scope")
	if err != nil {
		return 0
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}
	return v
}

func isUOSOrDeepin() bool {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return false
	}
	lower := strings.ToLower(string(data))
	return strings.Contains(lower, "uos") || strings.Contains(lower, "uniontech") || strings.Contains(lower, "deepin")
}

func probeMacPermissions(_ *session.Controller, _ bool) MacPermissionsStatus {
	isRoot := os.Geteuid() == 0
	ptraceScope := readLinuxPtraceScope()
	_, pkexecErr := exec.LookPath("pkexec")
	hasPkexec := pkexecErr == nil
	uos := isUOSOrDeepin()
	kind, blocking, summary := session.ClassifyLinuxProtection(isRoot, ptraceScope, hasPkexec, uos)

	return MacPermissionsStatus{
		PlatformOS:         "linux",
		Supported:          false,
		FullDiskAccess:     "not_applicable",
		ContainerBlocked:   false,
		GuideActive:        false,
		ProtectionKind:     kind,
		ProtectionBlocking: blocking,
		ProtectionSummary:  summary,
		PtraceScope:        ptraceScope,
		HasPkexec:          hasPkexec,
		IsRoot:             isRoot,
		CanElevateInApp:    isRoot || hasPkexec,
	}
}

func startFullDiskAccessGuide(_ *session.Controller, _ func(MacPermissionsStatus), _ func()) (func(), error) {
	return nil, nil
}

func revealCurrentApp() error  { return nil }
func relaunchCurrentApp() error { return nil }

func extractKeysPrivileged(ctx context.Context, ctrl *session.Controller) (KeyExtractActionResult, error) {
	uos := isUOSOrDeepin()
	ptraceScope := readLinuxPtraceScope()
	defaultKind := "linux_yama"
	if uos {
		defaultKind = "linux_uos"
	}

	return ctrl.ExtractKeysPrivileged(ctx, session.ElevationAdapter{
		TryInProcessFirst: true,
		Elevate: func(ctx context.Context, exePath, sourceRoot string, targetPID int, _ string, _ crypto.DoctorReport) (string, bool, bool, error) {
			if os.Geteuid() == 0 {
				return "", false, false, nil
			}
			pkexecPath, err := exec.LookPath("pkexec")
			if err != nil {
				return "", false, false, nil
			}
			username := ""
			uid := strconv.Itoa(os.Getuid())
			gid := strconv.Itoa(os.Getgid())
			home := platform.RealUserHome()
			if u, uerr := user.Current(); uerr == nil && u != nil {
				username = u.Username
				if u.Uid != "" {
					uid = u.Uid
				}
				if u.Gid != "" {
					gid = u.Gid
				}
				if u.HomeDir != "" {
					home = u.HomeDir
				}
			}
			args := session.BuildLinuxPkexecArgs(exePath, sourceRoot, targetPID, username, uid, gid, home)
			cmd := exec.CommandContext(ctx, pkexecPath, args...)
			outBytes, runErr := cmd.CombinedOutput()
			outText := strings.TrimSpace(string(outBytes))
			if runErr != nil {
				if ee, ok := runErr.(*exec.ExitError); ok && ee.ExitCode() == 126 {
					return outText, true, true, runErr
				}
			}
			return outText, false, true, runErr
		},
		ClassifyFailure: func(outText, inProcessMsg string, attempted bool, _ error) (bool, string, string) {
			if attempted {
				msg := outText
				if msg == "" {
					msg = inProcessMsg
				}
				return false, defaultKind, msg
			}
			protKind := ""
			if ptraceScope > 0 || strings.Contains(inProcessMsg, "L1") {
				protKind = defaultKind
			}
			return false, protKind, inProcessMsg
		},
	})
}
