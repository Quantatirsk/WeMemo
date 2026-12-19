package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"wememo/internal/crypto"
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

// ElevationAdapter supplies the thin OS-specific privilege-escalation hook consumed by
// ExtractKeysPrivileged while session owns layout discovery, cache checks, doctor probing,
// `--pid` threading, and post-elevation verification.
type ElevationAdapter struct {
	// OnDiscoverError optionally translates platform-specific discovery failures (e.g. macOS FDA block).
	OnDiscoverError func(err error) string
	// TryInProcessFirst runs session.ExtractKeys in-process before attempting elevation (Windows & Linux).
	TryInProcessFirst bool
	// Elevate invokes the OS elevation prompt (osascript / pkexec / PowerShell RunAs) targeting exePath,
	// sourceRoot, and targetPID. Returns (combinedOutput, canceled, attempted, err).
	Elevate func(ctx context.Context, exePath, sourceRoot string, targetPID int, inProcessMsg string, doc crypto.DoctorReport) (outText string, canceled bool, attempted bool, err error)
	// ClassifyFailure maps unsuccessful elevation or in-process results to OS-specific protection metadata.
	ClassifyFailure func(outText string, inProcessMsg string, attempted bool, runErr error) (sipBlocked bool, protectionKind string, message string)
}

// ExtractKeysPrivileged executes the unified cross-platform key-extraction workflow,
// threading c.targetPID through every probe, in-process extraction, and elevated subprocess call.
func (c *Controller) ExtractKeysPrivileged(ctx context.Context, adapter ElevationAdapter) (KeyExtractActionResult, error) {
	sourceRoot := ""
	targetPID := 0
	if c != nil {
		sourceRoot = c.customSourceRoot
		targetPID = c.targetPID
	}

	_, all, encrypted, discoverErr := DiscoverLayoutDBs(sourceRoot)
	if discoverErr != nil {
		msg := "未检测到三峡行云本地数据目录：" + discoverErr.Error()
		if adapter.OnDiscoverError != nil {
			if custom := strings.TrimSpace(adapter.OnDiscoverError(discoverErr)); custom != "" {
				msg = custom
			}
		}
		return KeyExtractActionResult{OK: false, Message: msg}, nil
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

	var inProcRes ExtractKeysResult
	if adapter.TryInProcessFirst || os.Geteuid() == 0 {
		inProcRes = ExtractKeys(sourceRoot, "", targetPID, nil)
		if inProcRes.OK {
			return KeyExtractActionResult{
				OK:      true,
				Matched: inProcRes.Matched,
				Total:   inProcRes.Total,
				Message: inProcRes.Message,
			}, nil
		}
		if os.Geteuid() == 0 && !adapter.TryInProcessFirst {
			return KeyExtractActionResult{
				OK:      false,
				Matched: inProcRes.Matched,
				Total:   inProcRes.Total,
				Message: inProcRes.Message,
			}, nil
		}
	}

	rep := crypto.RunDoctor(encrypted, targetPID)
	if !adapter.TryInProcessFirst {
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
	}

	var (
		outText   string
		canceled  bool
		attempted bool
		runErr    error
	)
	if adapter.Elevate != nil {
		exePath, exeErr := os.Executable()
		if exeErr != nil || strings.TrimSpace(exePath) == "" {
			if !adapter.TryInProcessFirst {
				return KeyExtractActionResult{
					OK:      false,
					Total:   len(encrypted),
					Matched: len(cachedBefore),
					Message: "无法定位当前程序路径，请改用终端命令提取密钥。",
				}, nil
			}
		} else {
			if resolved, rerr := filepath.EvalSymlinks(exePath); rerr == nil && resolved != "" {
				exePath = resolved
			}
			outText, canceled, attempted, runErr = adapter.Elevate(ctx, exePath, sourceRoot, targetPID, inProcRes.Message, rep)
		}
	}

	if canceled {
		matched := len(cachedBefore)
		if inProcRes.Matched > matched {
			matched = inProcRes.Matched
		}
		return KeyExtractActionResult{
			OK:                false,
			Canceled:          true,
			ElevatedAttempted: attempted,
			Matched:           matched,
			Total:             len(encrypted),
			Message:           "已取消系统管理员授权。",
		}, nil
	}

	if attempted {
		cachedAfter := crypto.LoadMatchingContexts(encrypted)
		if len(cachedAfter) > 0 && (len(cachedAfter) >= len(encrypted) || len(cachedAfter) > len(cachedBefore)) {
			return KeyExtractActionResult{
				OK:                true,
				ElevatedAttempted: true,
				Matched:           len(cachedAfter),
				Total:             len(encrypted),
				Message:           fmt.Sprintf("已通过系统授权提取并缓存 %d / %d 组密钥，正在载入会话…", len(cachedAfter), len(encrypted)),
			}, nil
		}
	}

	cachedAfter := crypto.LoadMatchingContexts(encrypted)
	sipBlocked := false
	protKind := ""
	msg := inProcRes.Message
	if adapter.ClassifyFailure != nil {
		sipBlocked, protKind, msg = adapter.ClassifyFailure(outText, inProcRes.Message, attempted, runErr)
	}
	if strings.TrimSpace(msg) == "" {
		msg = fmt.Sprintf("未能匹配到加密库密钥（%d / %d），请确认三峡行云已登录并打开过聊天列表。", len(cachedAfter), len(encrypted))
	}
	return KeyExtractActionResult{
		OK:                false,
		SIPBlocked:        sipBlocked,
		ProtectionKind:    protKind,
		ElevatedAttempted: attempted,
		Matched:           len(cachedAfter),
		Total:             len(encrypted),
		Message:           msg,
	}, nil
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

// BuildMacOSAdminExtractScript builds an AppleScript snippet invoking native Authorization Services
// to run `<exePath> --key-extract [--source ...] [--pid ...]` while preserving user home & ownership.
func BuildMacOSAdminExtractScript(exePath, sourceRoot string, targetPID int, username, uid, gid, home string) string {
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
	if targetPID > 0 {
		parts = append(parts, "--pid", strconv.Itoa(targetPID))
	}
	shellCmd := strings.Join(parts, " ")
	prompt := "企微拾光需要临时管理员权限，仅以只读方式从本地三峡行云进程提取并缓存数据库解密密钥（仅需验证一次）。"
	return fmt.Sprintf(
		`do shell script "%s" with administrator privileges with prompt "%s"`,
		appleScriptEscape(shellCmd),
		appleScriptEscape(prompt),
	)
}

// BuildWindowsElevatedPowerShellScript builds a hidden UAC-elevated Start-Process command
// threading `--source` and `--pid` cleanly.
func BuildWindowsElevatedPowerShellScript(exePath, sourceRoot string, targetPID int) string {
	argItems := []string{powerShellSingleQuote("--key-extract")}
	if strings.TrimSpace(sourceRoot) != "" {
		argItems = append(argItems, powerShellSingleQuote("--source"), powerShellSingleQuote(sourceRoot))
	}
	if targetPID > 0 {
		argItems = append(argItems, powerShellSingleQuote("--pid"), powerShellSingleQuote(strconv.Itoa(targetPID)))
	}
	return fmt.Sprintf(
		`$p = Start-Process -FilePath %s -ArgumentList @(%s) -Verb RunAs -WindowStyle Hidden -Wait -PassThru; exit $p.ExitCode`,
		powerShellSingleQuote(exePath),
		strings.Join(argItems, ", "),
	)
}

// BuildLinuxPkexecArgs builds arguments for `/usr/bin/pkexec` preserving user ownership and `--pid`.
func BuildLinuxPkexecArgs(exePath, sourceRoot string, targetPID int, username, uid, gid, home string) []string {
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
	if targetPID > 0 {
		args = append(args, "--pid", strconv.Itoa(targetPID))
	}
	return args
}

// ClassifyLinuxProtection determines whether Linux Yama ptrace_scope or UOS restrictions
// require user guidance beyond standard Polkit elevation.
func ClassifyLinuxProtection(isRoot bool, ptraceScope int, hasPkexec bool, isUOS bool) (kind string, blocking bool, summary string) {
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
