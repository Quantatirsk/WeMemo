//go:build windows

package platform

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32DLL             = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows       = user32DLL.NewProc("EnumWindows")
	procGetWindowThreadID = user32DLL.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible   = user32DLL.NewProc("IsWindowVisible")
	procGetWindowRect     = user32DLL.NewProc("GetWindowRect")
	procGetWindowTextW    = user32DLL.NewProc("GetWindowTextW")
	procGetWindow         = user32DLL.NewProc("GetWindow")
	procIsIconic          = user32DLL.NewProc("IsIconic")
)

const winGWOwner = 4

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

// FindXingyunApp locates an installed Windows 三峡行云 / WXWorkLocal executable.
func FindXingyunApp() string {
	var bases []string
	for _, envKey := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		if base := strings.TrimSpace(os.Getenv(envKey)); base != "" {
			bases = append(bases, base)
		}
	}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		bases = append(bases, filepath.Join(localAppData, "Programs"), localAppData)
	}
	var candidates []string
	for _, rel := range [][2]string{
		{"WXWorkLocal", "WXWorkLocal.exe"},
		{"WXWork", "WXWork.exe"},
		{"UniWeCom", "UniWeCom.exe"},
	} {
		for _, base := range bases {
			candidates = append(candidates, filepath.Join(base, rel[0], rel[1]))
		}
	}
	for _, p := range candidates {
		if isFile(p) {
			return p
		}
	}
	if regExe := windowsRegistryInstallExe(); regExe != "" {
		return regExe
	}
	return ""
}

func currentProcessUserSID() (*windows.SID, error) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return nil, err
	}
	defer tok.Close()
	tu, err := tok.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return tu.User.Sid.Copy()
}

func processSameSessionAndUser(pid uint32, mySession uint32, mySID *windows.SID) (bool, string) {
	var sid uint32
	if err := windows.ProcessIdToSessionId(pid, &sid); err != nil || sid != mySession {
		return false, ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false, ""
	}
	defer windows.CloseHandle(h)

	if mySID != nil {
		var tok windows.Token
		if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
			return false, ""
		}
		tu, err := tok.GetTokenUser()
		_ = tok.Close()
		if err != nil || tu == nil || !windows.EqualSid(tu.User.Sid, mySID) {
			return false, ""
		}
	}

	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	var exePath string
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err == nil && n > 0 {
		exePath = windows.UTF16ToString(buf[:n])
	}
	return true, exePath
}

type winClientProc struct {
	pid     uint32
	exePath string
	primary bool // true for WXWorkLocal.exe
}

func findSameUserWindowsClients() []winClientProc {
	var mySession uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &mySession); err != nil {
		return nil
	}
	mySID, _ := currentProcessUserSID()

	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil
	}

	var primaries []winClientProc
	var fallbacks []winClientProc
	for {
		name := strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
		switch name {
		case "wxworklocal.exe":
			if ok, exe := processSameSessionAndUser(pe.ProcessID, mySession, mySID); ok {
				primaries = append(primaries, winClientProc{pid: pe.ProcessID, exePath: exe, primary: true})
			}
		case "wxwork.exe", "uniwecom.exe":
			if ok, exe := processSameSessionAndUser(pe.ProcessID, mySession, mySID); ok {
				fallbacks = append(fallbacks, winClientProc{pid: pe.ProcessID, exePath: exe})
			}
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	if len(primaries) > 0 {
		return primaries
	}
	return fallbacks
}

type winLoginProbeState struct {
	pids           map[uint32]struct{}
	hasMainWindow  bool
	hasLoginWindow bool
}

var (
	winLoginKeywords = []string{"登录", "登陆", "扫码", "登录验证", "sign in", "log in"}
	winLoginProbeMu  sync.Mutex
	activeLoginProbe *winLoginProbeState
	enumWindowsCB    = syscall.NewCallback(enumWindowsLoginProc)
)

func enumWindowsLoginProc(hwnd uintptr, _ uintptr) uintptr {
	st := activeLoginProbe
	if st == nil {
		return 0
	}
	var pid uint32
	_, _, _ = procGetWindowThreadID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if _, ok := st.pids[pid]; !ok {
		return 1
	}
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	if vis == 0 {
		return 1
	}
	var rect winRect
	ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rect)))
	if ok == 0 {
		return 1
	}
	w := rect.Right - rect.Left
	h := rect.Bottom - rect.Top
	if w < 180 || h < 120 {
		return 1
	}
	var titleBuf [141]uint16
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf)))
	title := ""
	if n > 0 {
		title = strings.ToLower(windows.UTF16ToString(titleBuf[:n]))
	}
	for _, kw := range winLoginKeywords {
		if strings.Contains(title, kw) {
			st.hasLoginWindow = true
			return 1
		}
	}
	owner, _, _ := procGetWindow.Call(hwnd, winGWOwner)
	iconic, _, _ := procIsIconic.Call(hwnd)
	if owner == 0 && w >= 540 && h >= 340 && iconic == 0 {
		st.hasMainWindow = true
	}
	return 1
}

func probeWindowsLoginState(pids map[uint32]struct{}) (hasMainWindow bool, hasLoginWindow bool) {
	if len(pids) == 0 {
		return false, false
	}
	st := &winLoginProbeState{pids: pids}
	winLoginProbeMu.Lock()
	activeLoginProbe = st
	_, _, _ = procEnumWindows.Call(enumWindowsCB, 0)
	activeLoginProbe = nil
	winLoginProbeMu.Unlock()
	return st.hasMainWindow, st.hasLoginWindow
}

// DetectXingyunClient non-invasively inspects whether Windows 三峡行云 is installed,
// running under the current user's desktop session, and past the login prompt.
func DetectXingyunClient() ClientStatus {
	appPath := FindXingyunApp()
	procs := findSameUserWindowsClients()
	if len(procs) == 0 {
		if appPath != "" {
			return ClientStatus{
				State:     ClientNotRunning,
				Installed: true,
				AppPath:   appPath,
				Message:   "三峡行云尚未打开，可直接浏览本地数据或打开客户端接收最新消息。",
			}
		}
		return ClientStatus{
			State:   ClientNotInstalled,
			Message: "未在本机检测到三峡行云客户端，请先安装并登录。",
		}
	}

	if appPath == "" && procs[0].exePath != "" {
		appPath = procs[0].exePath
	}
	pidSet := make(map[uint32]struct{}, len(procs))
	for _, p := range procs {
		pidSet[p.pid] = struct{}{}
	}
	hasMain, hasLogin := probeWindowsLoginState(pidSet)
	if hasLogin && !hasMain {
		return ClientStatus{
			State:     ClientNotLoggedIn,
			Installed: true,
			Running:   true,
			LoggedIn:  false,
			PID:       int(procs[0].pid),
			AppPath:   appPath,
			Message:   "三峡行云已打开但尚未登录，请先在行云窗口完成扫码登录。",
		}
	}
	return ClientStatus{
		State:     ClientLoggedIn,
		Installed: true,
		Running:   true,
		LoggedIn:  true,
		PID:       int(procs[0].pid),
		AppPath:   appPath,
		Message:   "三峡行云已登录，本地数据实时可读。",
	}
}

// LaunchXingyunApp launches the Xingyun desktop executable on Windows.
func LaunchXingyunApp(appPath string) error {
	target := strings.TrimSpace(appPath)
	if target == "" {
		target = FindXingyunApp()
	}
	if target == "" {
		return errors.New("未找到三峡行云客户端程序。")
	}
	return startAndReap(exec.Command(target))
}
