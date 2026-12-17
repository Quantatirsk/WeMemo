//go:build darwin

package platform

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// FindXingyunApp locates an installed macOS 三峡行云 / 企业微信 .app bundle.
func FindXingyunApp() string {
	home := RealUserHome()
	candidates := []string{
		"/Applications/三峡行云.app",
		filepath.Join(home, "Applications", "三峡行云.app"),
		"/Applications/行云.app",
		filepath.Join(home, "Applications", "行云.app"),
		"/Applications/企业微信.app",
		filepath.Join(home, "Applications", "企业微信.app"),
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
	}
	return ""
}

func bundleFromExePath(exePath string) string {
	idx := strings.Index(exePath, ".app/")
	if idx > 0 {
		return exePath[:idx+4]
	}
	return ""
}

// DetectXingyunClient non-invasively inspects whether 三峡行云 is installed, running, and logged in.
// Logged-in detection uses non-privileged `lsof -nP -Fn -p <pids>` to verify active profile Info.db/Session.db handles.
func DetectXingyunClient() ClientStatus {
	appPath := FindXingyunApp()

	var pids []int
	var exePath string
	for _, name := range []string{"UniWeCom", "WXWorkLocal", "WXWork"} {
		out, err := exec.Command("pgrep", "-x", name).Output()
		if err != nil {
			continue
		}
		for _, tok := range strings.Fields(string(out)) {
			if pid, err := strconv.Atoi(tok); err == nil && pid > 0 {
				pids = append(pids, pid)
			}
		}
		if len(pids) > 0 {
			if commOut, err := exec.Command("ps", "-p", strconv.Itoa(pids[0]), "-o", "comm=").Output(); err == nil {
				exePath = strings.TrimSpace(string(commOut))
			}
			break
		}
	}

	if appPath == "" && exePath != "" {
		appPath = bundleFromExePath(exePath)
	}

	if len(pids) == 0 {
		if appPath != "" {
			return ClientStatus{
				State:     ClientNotRunning,
				Installed: true,
				Running:   false,
				LoggedIn:  false,
				AppPath:   appPath,
				Message:   "三峡行云尚未打开，可直接浏览本地数据或打开客户端接收最新消息。",
			}
		}
		return ClientStatus{
			State:     ClientNotInstalled,
			Installed: false,
			Running:   false,
			LoggedIn:  false,
			Message:   "未在本机检测到三峡行云客户端，请先安装并登录。",
		}
	}

	pidArgs := make([]string, len(pids))
	for i, pid := range pids {
		pidArgs[i] = strconv.Itoa(pid)
	}
	lsofOut, _ := exec.Command("lsof", "-nP", "-Fn", "-p", strings.Join(pidArgs, ",")).Output()
	openDBs := countOpenChatDBs(string(lsofOut))

	if openDBs > 0 {
		return ClientStatus{
			State:     ClientLoggedIn,
			Installed: true,
			Running:   true,
			LoggedIn:  true,
			PID:          pids[0],
			AppPath:      appPath,
			OpenDBs:      openDBs,
			OpenDBsKnown: true,
			Message:      "三峡行云已登录，本地数据实时可读。",
		}
	}

	return ClientStatus{
		State:     ClientNotLoggedIn,
		Installed: true,
		Running:   true,
		LoggedIn:  false,
		PID:          pids[0],
		AppPath:      appPath,
		OpenDBs:      0,
		OpenDBsKnown: true,
		Message:      "三峡行云已打开但尚未登录，请先在行云窗口完成扫码登录。",
	}
}

// LaunchXingyunApp opens 三峡行云 (or brings its window to the foreground if already running).
func LaunchXingyunApp(appPath string) error {
	target := strings.TrimSpace(appPath)
	if target == "" {
		target = FindXingyunApp()
	}
	if target != "" {
		return startAndReap(exec.Command("open", target))
	}
	if err := startAndReap(exec.Command("open", "-a", "三峡行云")); err == nil {
		return nil
	}
	return errors.New("未找到已安装的三峡行云应用，请确认已安装至「应用程序」目录。")
}
