//go:build darwin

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

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/permissionflow"

	"wememo/internal/crypto"
	"wememo/internal/platform"
	"wememo/internal/session"
)

func probeMacPermissions(ctrl *session.Controller, guideActive bool) MacPermissionsStatus {
	fda := "unknown"
	if st, err := permissionflow.Check(permissionflow.FullDiskAccess); err == nil {
		switch st {
		case permissionflow.Granted:
			fda = "granted"
		case permissionflow.Denied, permissionflow.NotDetermined:
			fda = "denied"
		default:
			fda = "unknown"
		}
	}

	containerBlocked := platform.MacOSContainerAccessBlocked()
	if containerBlocked && fda != "granted" {
		fda = "denied"
	}

	exePath, _ := os.Executable()
	bundlePath := platform.ResolveMacAppBundlePath(exePath)
	bundleName := platform.AppName + ".app"
	if bundlePath != "" {
		bundleName = filepath.Base(bundlePath)
	}

	sipStatus, sipDebugRestricted := crypto.DetectSIPStatus()
	sipBlocking := false
	if sipDebugRestricted {
		rep := ctrl.CachedDoctor(nil)
		if rep.Signature == "hardened_runtime" || rep.Signature == "" || rep.ClientPID == 0 {
			sipBlocking = true
		}
	}

	protectionKind := ""
	protectionSummary := ""
	if sipBlocking {
		protectionKind = "macos_sip"
		protectionSummary = "当前 Mac 已开启 SIP 调试保护，内核会拦截对 Hardened Runtime 客户端的进程内存读取（kr=5）。"
	}

	return MacPermissionsStatus{
		PlatformOS:         "darwin",
		Supported:          true,
		FullDiskAccess:     fda,
		ContainerBlocked:   containerBlocked,
		AppBundlePath:      bundlePath,
		AppBundleName:      bundleName,
		GuideActive:        guideActive,
		SIPStatus:          sipStatus,
		SIPBlocking:        sipBlocking,
		ProtectionKind:     protectionKind,
		ProtectionBlocking: sipBlocking,
		ProtectionSummary:  protectionSummary,
		IsRoot:             os.Geteuid() == 0,
		CanElevateInApp:    true,
	}
}

func startFullDiskAccessGuide(
	ctrl *session.Controller,
	onUpdate func(MacPermissionsStatus),
	onGranted func(),
) (func(), error) {
	ctx, cancel := context.WithCancel(context.Background())

	exePath, _ := os.Executable()
	bundlePath := platform.ResolveMacAppBundlePath(exePath)

	go func() {
		st, _ := runFullDiskAccessGuide(ctx, bundlePath, platform.AppName)
		if st == permissionflow.Granted && onGranted != nil {
			onGranted()
		}
		if onUpdate != nil {
			onUpdate(probeMacPermissions(ctrl, false))
		}
	}()

	return cancel, nil
}

func revealCurrentApp() error {
	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return fmt.Errorf("无法定位当前应用路径")
	}
	target := platform.ResolveMacAppBundlePath(exePath)
	if target == "" {
		target = exePath
	}
	if resolved, rerr := filepath.EvalSymlinks(target); rerr == nil && resolved != "" {
		target = resolved
	}
	return exec.Command("/usr/bin/open", "-R", target).Start()
}

func relaunchCurrentApp() error {
	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return fmt.Errorf("无法定位当前应用路径")
	}
	target := platform.ResolveMacAppBundlePath(exePath)
	if target != "" {
		cmd := exec.Command("/bin/sh", "-c", `sleep 0.35; /usr/bin/open -n "$1"`, "_", target)
		if err := cmd.Start(); err != nil {
			return err
		}
	} else {
		cmd := exec.Command("/bin/sh", "-c", `sleep 0.35; "$1" >/dev/null 2>&1 &`, "_", exePath)
		if err := cmd.Start(); err != nil {
			return err
		}
	}
	mygo.App.Quit()
	return nil
}

func extractKeysPrivileged(ctx context.Context, ctrl *session.Controller) (KeyExtractActionResult, error) {
	return ctrl.ExtractKeysPrivileged(ctx, session.ElevationAdapter{
		OnDiscoverError: func(_ error) string {
			if platform.MacOSContainerAccessBlocked() {
				return "尚未获得「完全磁盘访问权限」，请先完成上方授权拖拽后再提取密钥。"
			}
			return ""
		},
		Elevate: func(ctx context.Context, exePath, sourceRoot string, targetPID int, _ string, _ crypto.DoctorReport) (string, bool, bool, error) {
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
			script := session.BuildMacOSAdminExtractScript(exePath, sourceRoot, targetPID, username, uid, gid, home)
			cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script)
			outBytes, runErr := cmd.CombinedOutput()
			outText := strings.TrimSpace(string(outBytes))
			if runErr != nil {
				lower := strings.ToLower(outText)
				if strings.Contains(lower, "(-128)") || strings.Contains(lower, "user canceled") || strings.Contains(lower, "用户已取消") {
					return outText, true, true, runErr
				}
			}
			return outText, false, true, runErr
		},
		ClassifyFailure: func(outText string, _ string, _ bool, runErr error) (bool, string, string) {
			sipBlocked := strings.Contains(outText, "M1") && strings.Contains(outText, "SIP")
			if !sipBlocked && strings.Contains(outText, "kr=5") {
				_, restricted := crypto.DetectSIPStatus()
				sipBlocked = restricted
			}
			msg := extractLastMeaningfulLine(outText)
			if msg == "" && runErr != nil {
				msg = "管理员授权提取密钥未成功：" + runErr.Error()
			}
			protKind := ""
			if sipBlocked {
				protKind = "macos_sip"
			}
			return sipBlocked, protKind, msg
		},
	})
}

func extractLastMeaningfulLine(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" && !strings.HasPrefix(line, "数据根目录：") && !strings.HasPrefix(line, "密钥缓存：") {
			return line
		}
	}
	return strings.TrimSpace(raw)
}
