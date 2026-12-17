package main

import (
	"fmt"
	"strings"
)

// MacPermissionsStatus reports OS-level permission & memory-protection readiness across
// macOS (Full Disk Access + SIP), Windows (UAC / AV), and Linux/UOS (Yama ptrace_scope + Polkit).
type MacPermissionsStatus struct {
	PlatformOS         string `json:"platformOs"` // "darwin" | "windows" | "linux" | other
	Supported          bool   `json:"supported"`  // true on macOS (Full Disk Access guide)
	FullDiskAccess     string `json:"fullDiskAccess"`
	ContainerBlocked   bool   `json:"containerBlocked"`
	AppBundlePath      string `json:"appBundlePath,omitempty"`
	AppBundleName      string `json:"appBundleName,omitempty"`
	GuideActive        bool   `json:"guideActive"`
	SIPStatus          string `json:"sipStatus,omitempty"` // "disabled" | "debug_allowed" | "enabled" | "unknown"
	SIPBlocking        bool   `json:"sipBlocking"`
	ProtectionKind     string `json:"protectionKind,omitempty"` // "macos_sip" | "linux_yama" | "linux_uos" | "windows_uac_or_av" | ""
	ProtectionBlocking bool   `json:"protectionBlocking"`
	ProtectionSummary  string `json:"protectionSummary,omitempty"`
	PtraceScope        int    `json:"ptraceScope"`
	HasPkexec          bool   `json:"hasPkexec"`
	IsRoot             bool   `json:"isRoot"`
	CanElevateInApp    bool   `json:"canElevateInApp"`
}

// KeyExtractActionResult summarizes an in-app key extraction attempt.
type KeyExtractActionResult struct {
	OK                bool   `json:"ok"`
	Canceled          bool   `json:"canceled"`
	SIPBlocked        bool   `json:"sipBlocked"`
	ProtectionKind    string `json:"protectionKind,omitempty"` // "macos_sip" | "linux_yama" | "linux_uos" | "windows_uac_or_av" | ""
	Matched           int    `json:"matched"`
	Total             int    `json:"total"`
	Message           string `json:"message"`
	ElevatedAttempted bool   `json:"elevatedAttempted"`
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func appleScriptEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func powerShellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// buildMacOSAdminExtractScript builds an AppleScript snippet that invokes Apple's native
// Authorization Services dialog (Touch ID / Apple Watch / Administrator Password) to run
// `<exePath> --key-extract` read-only while preserving the invoking user's home and ownership.
func buildMacOSAdminExtractScript(exePath, sourceRoot, username, uid, gid, home string) string {
	var parts []string
	if strings.TrimSpace(username) != "" {
		parts = append(parts, "SUDO_USER="+shellSingleQuote(username))
	}
	if strings.TrimSpace(uid) != "" {
		parts = append(parts, "SUDO_UID="+shellSingleQuote(uid))
	}
	if strings.TrimSpace(gid) != "" {
		parts = append(parts, "SUDO_GID="+shellSingleQuote(gid))
	}
	if strings.TrimSpace(home) != "" {
		parts = append(parts, "HOME="+shellSingleQuote(home))
	}
	parts = append(parts, shellSingleQuote(exePath), "--key-extract")
	if strings.TrimSpace(sourceRoot) != "" {
		parts = append(parts, "--source", shellSingleQuote(sourceRoot))
	}
	shellCmd := strings.Join(parts, " ")
	prompt := "企微拾光需要临时管理员权限，仅以只读方式从本地三峡行云进程提取并缓存数据库解密密钥（仅需验证一次）。"
	return fmt.Sprintf(
		`do shell script "%s" with administrator privileges with prompt "%s"`,
		appleScriptEscape(shellCmd),
		appleScriptEscape(prompt),
	)
}

// buildWindowsElevatedPowerShellScript builds a hidden UAC-elevated Start-Process command
// used as an automatic fallback on Windows when the target WeCom client runs elevated (UIPI).
func buildWindowsElevatedPowerShellScript(exePath, sourceRoot string) string {
	argItems := []string{powerShellSingleQuote("--key-extract")}
	if strings.TrimSpace(sourceRoot) != "" {
		argItems = append(argItems, powerShellSingleQuote("--source"), powerShellSingleQuote(sourceRoot))
	}
	return fmt.Sprintf(
		`$p = Start-Process -FilePath %s -ArgumentList @(%s) -Verb RunAs -WindowStyle Hidden -Wait -PassThru; exit $p.ExitCode`,
		powerShellSingleQuote(exePath),
		strings.Join(argItems, ", "),
	)
}

// buildLinuxPkexecArgs builds arguments for `/usr/bin/pkexec` (Polkit graphical auth dialog)
// preserving the invoking user's SUDO_USER/SUDO_UID/SUDO_GID/HOME so keys.json is saved with user ownership.
func buildLinuxPkexecArgs(exePath, sourceRoot, username, uid, gid, home string) []string {
	args := []string{"env"}
	if strings.TrimSpace(username) != "" {
		args = append(args, "SUDO_USER="+username)
	}
	if strings.TrimSpace(uid) != "" {
		args = append(args, "SUDO_UID="+uid)
	}
	if strings.TrimSpace(gid) != "" {
		args = append(args, "SUDO_GID="+gid)
	}
	if strings.TrimSpace(home) != "" {
		args = append(args, "HOME="+home)
	}
	args = append(args, exePath, "--key-extract")
	if strings.TrimSpace(sourceRoot) != "" {
		args = append(args, "--source", sourceRoot)
	}
	return args
}

// classifyLinuxProtection determines whether Linux Yama ptrace_scope or UOS restrictions
// require user guidance beyond standard Polkit elevation.
func classifyLinuxProtection(isRoot bool, ptraceScope int, hasPkexec bool, isUOS bool) (kind string, blocking bool, summary string) {
	if isRoot {
		if ptraceScope >= 3 {
			return "linux_yama", true, "当前内核 kernel.yama.ptrace_scope=3 已全局禁止所有 ptrace 读取（含 root），需重启调整内核参数或使用离线副本。"
		}
		if isUOS {
			return "linux_uos", false, "统信 UOS 如拦截 /proc/<pid>/mem，请确认已在「控制中心 → 通用 → 开发者模式」中开启开发者模式。"
		}
		return "", false, ""
	}
	if ptraceScope >= 3 {
		return "linux_yama", true, "当前内核 kernel.yama.ptrace_scope=3 已禁止进程内存读取，需调整内核参数后重试或改用离线副本。"
	}
	if ptraceScope > 0 && !hasPkexec {
		if isUOS {
			return "linux_uos", true, fmt.Sprintf("当前系统 yama/ptrace_scope=%d 且未检测到图形提权组件 pkexec，请开启统信 UOS 开发者模式或在终端执行 sudo 提权。", ptraceScope)
		}
		return "linux_yama", true, fmt.Sprintf("当前系统 yama/ptrace_scope=%d 且未检测到图形提权组件 pkexec，请在终端执行 sudo 或临时设置 ptrace_scope=0。", ptraceScope)
	}
	if isUOS {
		return "linux_uos", false, "统信 UOS 提取密钥需已开启开发者模式，点击下方按钮将弹出系统管理员密码验证。"
	}
	if ptraceScope > 0 {
		return "linux_yama", false, fmt.Sprintf("当前系统开启了 yama/ptrace_scope=%d，点击下方按钮将通过系统 Polkit 密码弹窗临时提权完成只读提取。", ptraceScope)
	}
	return "", false, ""
}
