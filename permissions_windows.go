//go:build windows

package main

import (
	"context"
	"os/exec"
	"strings"

	"wememo/internal/crypto"
	"wememo/internal/session"
)

func probeMacPermissions(ctrl *session.Controller, _ bool) MacPermissionsStatus {
	rep := ctrl.CachedDoctor(nil)
	return MacPermissionsStatus{
		PlatformOS:         "windows",
		Supported:          false,
		FullDiskAccess:     "not_applicable",
		ContainerBlocked:   false,
		GuideActive:        false,
		ProtectionKind:     "",
		ProtectionBlocking: false,
		IsRoot:             rep.IsRoot,
		CanElevateInApp:    true,
	}
}

func startFullDiskAccessGuide(_ *session.Controller, _ func(MacPermissionsStatus), _ func()) (func(), error) {
	return nil, nil
}

func revealCurrentApp() error  { return nil }
func relaunchCurrentApp() error { return nil }

func extractKeysPrivileged(ctx context.Context, ctrl *session.Controller) (KeyExtractActionResult, error) {
	return ctrl.ExtractKeysPrivileged(ctx, session.ElevationAdapter{
		TryInProcessFirst: true,
		Elevate: func(ctx context.Context, exePath, sourceRoot string, targetPID int, inProcessMsg string, doc crypto.DoctorReport) (string, bool, bool, error) {
			accessDenied := strings.Contains(inProcessMsg, "P1") ||
				strings.Contains(strings.ToLower(inProcessMsg), "access") ||
				strings.Contains(inProcessMsg, "拒绝")
			if !accessDenied || doc.IsRoot {
				return "", false, false, nil
			}
			psScript := session.BuildWindowsElevatedPowerShellScript(exePath, sourceRoot, targetPID)
			cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", psScript)
			outBytes, runErr := cmd.CombinedOutput()
			outText := strings.TrimSpace(string(outBytes))
			lower := strings.ToLower(outText)
			if runErr != nil && (strings.Contains(lower, "canceled") || strings.Contains(lower, "cancelled") || strings.Contains(outText, "取消")) {
				return outText, true, true, runErr
			}
			return outText, false, true, runErr
		},
		ClassifyFailure: func(_ string, inProcessMsg string, attempted bool, _ error) (bool, string, string) {
			if attempted {
				return false, "windows_uac_or_av", "管理员提权后仍无法读取行云进程内存，可能被安全软件（火绒 / 360 / Windows 安全中心 / 企业 EDR）拦截，请查看下方指引。"
			}
			accessDenied := strings.Contains(inProcessMsg, "P1") ||
				strings.Contains(strings.ToLower(inProcessMsg), "access") ||
				strings.Contains(inProcessMsg, "拒绝")
			protKind := ""
			if accessDenied {
				protKind = "windows_uac_or_av"
			}
			return false, protKind, inProcessMsg
		},
	})
}
