//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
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

func probeMacPermissions(_ bool) MacPermissionsStatus {
	isRoot := os.Geteuid() == 0
	ptraceScope := readLinuxPtraceScope()
	_, pkexecErr := exec.LookPath("pkexec")
	hasPkexec := pkexecErr == nil
	uos := isUOSOrDeepin()
	kind, blocking, summary := classifyLinuxProtection(isRoot, ptraceScope, hasPkexec, uos)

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

func startFullDiskAccessGuide(_ func(MacPermissionsStatus), _ func()) (func(), error) {
	return nil, nil
}

func revealCurrentApp() error {
	return nil
}

func relaunchCurrentApp() error {
	return nil
}

func extractKeysPrivileged(ctx context.Context, sourceRoot string) (KeyExtractActionResult, error) {
	_, all, encrypted, discoverErr := session.DiscoverLayoutDBs(sourceRoot)
	if discoverErr != nil {
		return KeyExtractActionResult{
			OK:      false,
			Message: "未检测到三峡行云本地数据目录：" + discoverErr.Error(),
		}, nil
	}
	if len(encrypted) == 0 {
		return KeyExtractActionResult{
			OK:      true,
			Matched: len(all),
			Total:   len(all),
			Message: "全部本地数据库均为明文，无需提取密钥。",
		}, nil
	}

	// Step 1: Try in-process first (succeeds immediately when root or ptrace_scope == 0).
	res := session.ExtractKeys(sourceRoot, "", 0, nil)
	if res.OK {
		return KeyExtractActionResult{
			OK:      true,
			Matched: res.Matched,
			Total:   res.Total,
			Message: res.Message,
		}, nil
	}

	uos := isUOSOrDeepin()
	ptraceScope := readLinuxPtraceScope()
	defaultKind := "linux_yama"
	if uos {
		defaultKind = "linux_uos"
	}

	// Step 2: If non-root and pkexec is available, trigger native Polkit graphical auth dialog.
	if os.Geteuid() != 0 {
		if pkexecPath, err := exec.LookPath("pkexec"); err == nil {
			exePath, exeErr := os.Executable()
			if exeErr == nil && strings.TrimSpace(exePath) != "" {
				if resolved, rerr := filepath.EvalSymlinks(exePath); rerr == nil && resolved != "" {
					exePath = resolved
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
				args := buildLinuxPkexecArgs(exePath, sourceRoot, username, uid, gid, home)
				cmd := exec.CommandContext(ctx, pkexecPath, args...)
				outBytes, runErr := cmd.CombinedOutput()
				outText := strings.TrimSpace(string(outBytes))
				if runErr != nil {
					if ee, ok := runErr.(*exec.ExitError); ok && ee.ExitCode() == 126 {
						return KeyExtractActionResult{
							OK:                false,
							Canceled:          true,
							ElevatedAttempted: true,
							Matched:           res.Matched,
							Total:             res.Total,
							Message:           "已取消系统管理员授权。",
						}, nil
					}
				}
				cachedAfter := crypto.LoadMatchingContexts(encrypted)
				if len(cachedAfter) > 0 {
					return KeyExtractActionResult{
						OK:                true,
						ElevatedAttempted: true,
						Matched:           len(cachedAfter),
						Total:             len(encrypted),
						Message:           fmt.Sprintf("已通过系统授权提取并缓存 %d / %d 组密钥。", len(cachedAfter), len(encrypted)),
					}, nil
				}
				msg := outText
				if msg == "" {
					msg = res.Message
				}
				return KeyExtractActionResult{
					OK:                false,
					ElevatedAttempted: true,
					ProtectionKind:    defaultKind,
					Matched:           len(cachedAfter),
					Total:             len(encrypted),
					Message:           msg,
				}, nil
			}
		}
	}

	protKind := ""
	if ptraceScope > 0 || strings.Contains(res.Message, "L1") {
		protKind = defaultKind
	}
	return KeyExtractActionResult{
		OK:             false,
		ProtectionKind: protKind,
		Matched:        res.Matched,
		Total:          res.Total,
		Message:        res.Message,
	}, nil
}
