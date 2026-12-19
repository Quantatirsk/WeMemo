//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"wememo/internal/crypto"
	"wememo/internal/session"
)

func probeMacPermissions(_ bool) MacPermissionsStatus {
	rep := crypto.RunDoctor(nil, 0)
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

	// Step 1: On Windows, same-user OpenProcess usually succeeds directly without UAC.
	res := session.ExtractKeys(sourceRoot, "", 0, nil)
	if res.OK {
		return KeyExtractActionResult{
			OK:      true,
			Matched: res.Matched,
			Total:   res.Total,
			Message: res.Message,
		}, nil
	}

	// Step 2: If access was denied (e.g. WeCom client was started as Administrator / UIPI mismatch)
	// and we are not already elevated, trigger Windows native UAC elevation automatically.
	accessDenied := strings.Contains(res.Message, "P1") ||
		strings.Contains(strings.ToLower(res.Message), "access") ||
		strings.Contains(res.Message, "拒绝")
	rep := crypto.RunDoctor(encrypted, 0)
	if accessDenied && !rep.IsRoot {
		exePath, err := os.Executable()
		if err == nil && strings.TrimSpace(exePath) != "" {
			psScript := buildWindowsElevatedPowerShellScript(exePath, sourceRoot)
			cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", psScript)
			outBytes, runErr := cmd.CombinedOutput()
			outText := strings.TrimSpace(string(outBytes))
			lower := strings.ToLower(outText)
			if runErr != nil && (strings.Contains(lower, "canceled") || strings.Contains(lower, "cancelled") || strings.Contains(outText, "取消")) {
				return KeyExtractActionResult{
					OK:                false,
					Canceled:          true,
					ElevatedAttempted: true,
					Matched:           res.Matched,
					Total:             res.Total,
					Message:           "已取消 Windows 管理员 UAC 授权。",
				}, nil
			}
			cachedAfter := crypto.LoadMatchingContexts(encrypted)
			if len(cachedAfter) > 0 {
				return KeyExtractActionResult{
					OK:                true,
					ElevatedAttempted: true,
					Matched:           len(cachedAfter),
					Total:             len(encrypted),
					Message:           fmt.Sprintf("已通过管理员 UAC 授权提取并缓存 %d / %d 组密钥。", len(cachedAfter), len(encrypted)),
				}, nil
			}
			return KeyExtractActionResult{
				OK:                false,
				ElevatedAttempted: true,
				ProtectionKind:    "windows_uac_or_av",
				Matched:           len(cachedAfter),
				Total:             len(encrypted),
				Message:           "管理员提权后仍无法读取行云进程内存，可能被安全软件（火绒 / 360 / Windows 安全中心 / 企业 EDR）拦截，请查看下方指引。",
			}, nil
		}
	}

	protKind := ""
	if accessDenied {
		protKind = "windows_uac_or_av"
	}
	return KeyExtractActionResult{
		OK:             false,
		ProtectionKind: protKind,
		Matched:        res.Matched,
		Total:          res.Total,
		Message:        res.Message,
	}, nil
}
