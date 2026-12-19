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

func probeMacPermissions(guideActive bool) MacPermissionsStatus {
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
		rep := crypto.RunDoctor(nil, 0)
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
			onUpdate(probeMacPermissions(false))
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

func extractKeysPrivileged(ctx context.Context, sourceRoot string) (KeyExtractActionResult, error) {
	_, all, encrypted, discoverErr := session.DiscoverLayoutDBs(sourceRoot)
	if discoverErr != nil {
		if platform.MacOSContainerAccessBlocked() {
			return KeyExtractActionResult{
				OK:      false,
				Message: "尚未获得「完全磁盘访问权限」，请先完成上方授权拖拽后再提取密钥。",
			}, nil
		}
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

	cachedBefore := crypto.LoadMatchingContexts(encrypted)
	if len(cachedBefore) >= len(encrypted) {
		return KeyExtractActionResult{
			OK:      true,
			Matched: len(cachedBefore),
			Total:   len(encrypted),
			Message: fmt.Sprintf("已命中全部 %d / %d 组本地密钥缓存。", len(cachedBefore), len(encrypted)),
		}, nil
	}

	rep := crypto.RunDoctor(encrypted, 0)
	if rep.ClientPID == 0 {
		return KeyExtractActionResult{
			OK:      false,
			Total:   len(encrypted),
			Matched: len(cachedBefore),
			Message: "未检测到运行中的三峡行云客户端，请先启动并登录三峡行云后再试。",
		}, nil
	}
	if rep.SIPBlocking {
		return KeyExtractActionResult{
			OK:             false,
			SIPBlocked:     true,
			ProtectionKind: "macos_sip",
			Total:          len(encrypted),
			Matched:        len(cachedBefore),
			Message:        rep.Advice,
		}, nil
	}

	// If already running as root, extract directly in-process without osascript.
	if os.Geteuid() == 0 {
		res := session.ExtractKeys(sourceRoot, "", 0, nil)
		return KeyExtractActionResult{
			OK:      res.OK,
			Matched: res.Matched,
			Total:   res.Total,
			Message: res.Message,
		}, nil
	}

	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return KeyExtractActionResult{
			OK:      false,
			Total:   len(encrypted),
			Matched: len(cachedBefore),
			Message: "无法定位当前程序路径，请改用终端命令提取密钥。",
		}, nil
	}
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

	script := buildMacOSAdminExtractScript(exePath, sourceRoot, username, uid, gid, home)
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script)
	outBytes, runErr := cmd.CombinedOutput()
	outText := strings.TrimSpace(string(outBytes))

	if runErr != nil {
		lower := strings.ToLower(outText)
		if strings.Contains(lower, "(-128)") || strings.Contains(lower, "user canceled") || strings.Contains(lower, "用户已取消") {
			return KeyExtractActionResult{
				OK:       false,
				Canceled: true,
				Matched:  len(cachedBefore),
				Total:    len(encrypted),
				Message:  "已取消管理员身份验证。",
			}, nil
		}
	}

	cachedAfter := crypto.LoadMatchingContexts(encrypted)
	if len(cachedAfter) > 0 && (len(cachedAfter) >= len(encrypted) || len(cachedAfter) > len(cachedBefore)) {
		return KeyExtractActionResult{
			OK:      true,
			Matched: len(cachedAfter),
			Total:   len(encrypted),
			Message: fmt.Sprintf("密钥提取并缓存成功（%d / %d 组加密库），正在载入会话…", len(cachedAfter), len(encrypted)),
		}, nil
	}

	sipBlocked := strings.Contains(outText, "M1") && strings.Contains(outText, "SIP")
	if !sipBlocked && strings.Contains(outText, "kr=5") {
		_, restricted := crypto.DetectSIPStatus()
		sipBlocked = restricted
	}

	msg := extractLastMeaningfulLine(outText)
	if msg == "" && runErr != nil {
		msg = "管理员授权提取密钥未成功：" + runErr.Error()
	}
	if msg == "" {
		msg = fmt.Sprintf("未能匹配到加密库密钥（%d / %d），请确认三峡行云已登录并打开过聊天列表。", len(cachedAfter), len(encrypted))
	}
	protKind := ""
	if sipBlocked {
		protKind = "macos_sip"
	}
	return KeyExtractActionResult{
		OK:                false,
		SIPBlocked:        sipBlocked,
		ProtectionKind:    protKind,
		ElevatedAttempted: true,
		Matched:           len(cachedAfter),
		Total:             len(encrypted),
		Message:           msg,
	}, nil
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
