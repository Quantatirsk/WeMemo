//go:build windows

package crypto

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"wememo/internal/platform"
)

const (
	pinnedWinClientSHA256 = "f97bc1e11179e7f763d2066a92ad6f60f40506bae10feedeaed42f46db6e844d"
	pinnedWinClientSize   = int64(423192)

	// Exact Win32 memory filter & overlap parameters aligned with root Python src/crypto/win_key_match.py.
	winMemPrivate    uint32  = 0x20000 // MEM_PRIVATE (131072)
	winStillActive   uint32  = 259     // STILL_ACTIVE
	winScanChunkStep uintptr = 1_048_576
	winScanChunkRead uintptr = 1_048_736 // 1 MiB + 160-byte boundary overlap
)

type winMatchedProc struct {
	pid       uint32
	exePath   string
	status    string // "OK" (pinned build) or "V1" (compatible other build)
	signature string
	primary   bool // true for WXWorkLocal.exe
}

func isWindowsElevated() bool {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return false
	}
	defer tok.Close()
	return tok.IsElevated()
}

func winFileVersion(path string) string {
	var zero windows.Handle
	sz, err := windows.GetFileVersionInfoSize(path, &zero)
	if err != nil || sz == 0 {
		return ""
	}
	buf := make([]byte, sz)
	if err := windows.GetFileVersionInfo(path, 0, sz, unsafe.Pointer(&buf[0])); err != nil {
		return ""
	}
	var ffi *windows.VS_FIXEDFILEINFO
	var n uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\`, unsafe.Pointer(&ffi), &n); err != nil || ffi == nil {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d.%d",
		ffi.FileVersionMS>>16, ffi.FileVersionMS&0xffff,
		ffi.FileVersionLS>>16, ffi.FileVersionLS&0xffff,
	)
}

func fileSHA256Hex(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func winClientSignature(path string) string {
	ver := winFileVersion(path)
	if ver == "" {
		ver = "未知"
	}
	shaHex, size, err := fileSHA256Hex(path)
	if err != nil {
		return "无法读取程序文件信息"
	}
	short := shaHex
	if len(short) > 16 {
		short = short[:16] + "…"
	}
	return fmt.Sprintf("版本 %s / 大小 %d 字节 / SHA-256 %s", ver, size, short)
}

func isLocalFixedDrive(p string) bool {
	vol := filepath.VolumeName(p)
	if vol == "" || strings.HasPrefix(vol, `\\`) {
		return false
	}
	root := vol + `\`
	utf16Root, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return false
	}
	return windows.GetDriveType(utf16Root) == windows.DRIVE_FIXED
}

func winClientImageStatus(raw string) (status string, primary bool) {
	if raw == "" || !filepath.IsAbs(raw) || strings.HasPrefix(raw, `\\`) {
		return "P2", false
	}
	baseLower := strings.ToLower(filepath.Base(raw))
	switch baseLower {
	case "wxworklocal.exe":
		primary = true
	case "wxwork.exe", "uniwecom.exe":
		primary = false
	default:
		return "P2", false
	}
	if !isLocalFixedDrive(raw) {
		return "P2", primary
	}
	resolved, err := filepath.EvalSymlinks(raw)
	if err != nil {
		return "U1", primary
	}
	resolvedLower := strings.ToLower(filepath.Base(resolved))
	if resolvedLower != baseLower || !isLocalFixedDrive(resolved) {
		return "P2", primary
	}
	if !primary {
		return "V1", false
	}
	shaHex, size, err := fileSHA256Hex(resolved)
	if err != nil {
		return "U1", true
	}
	if size == pinnedWinClientSize && shaHex == pinnedWinClientSHA256 {
		return "OK", true
	}
	return "V1", true
}

func currentWinUserSID() (*windows.SID, error) {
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

func isProcessAlive(h windows.Handle) bool {
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == winStillActive
}

// matchWindowsClients locates running same-session, same-user Xingyun client processes on a fixed local drive.
// Exact pinned build (3.5.0.5424) is prioritized; when allowV1 is true, compatible other builds are included.
func matchWindowsClients(allowV1 bool) ([]winMatchedProc, string) {
	elevated := isWindowsElevated()

	var mySession uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &mySession); err != nil {
		return nil, "S1　无法确认当前桌面会话。"
	}
	mySID, err := currentWinUserSID()
	if err != nil {
		return nil, "S1　无法确认当前 Windows 用户身份。"
	}

	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, winSafeDiagnostic("C1", err)
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil, winSafeDiagnostic("C1", err)
	}

	var pinned []winMatchedProc
	var compatPrimary []winMatchedProc
	var compatFallback []winMatchedProc
	reasons := make(map[string]bool)
	var v1Sig string

	for {
		exeName := strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
		if exeName == "wxworklocal.exe" || exeName == "wxwork.exe" || exeName == "uniwecom.exe" {
			pid := pe.ProcessID
			var sid uint32
			if err := windows.ProcessIdToSessionId(pid, &sid); err != nil || sid != mySession {
				reasons["S1"] = true
			} else {
				h, oerr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
				if oerr != nil {
					reasons["U1"] = true
				} else {
					sameUser := false
					var tok windows.Token
					if terr := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); terr == nil {
						if tu, uerr := tok.GetTokenUser(); uerr == nil && tu != nil && windows.EqualSid(tu.User.Sid, mySID) {
							sameUser = true
						}
						_ = tok.Close()
					}
					var exePath string
					if sameUser {
						buf := make([]uint16, 1024)
						n := uint32(len(buf))
						if qerr := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); qerr == nil && n > 0 {
							exePath = windows.UTF16ToString(buf[:n])
						}
					}
					alive := sameUser && isProcessAlive(h)
					_ = windows.CloseHandle(h)

					if !sameUser {
						reasons["S1"] = true
					} else if exePath == "" || !alive {
						reasons["U1"] = true
					} else {
						status, isPrimary := winClientImageStatus(exePath)
						switch status {
						case "OK":
							pinned = append(pinned, winMatchedProc{
								pid:       pid,
								exePath:   exePath,
								status:    "OK",
								signature: winClientSignature(exePath),
								primary:   true,
							})
						case "V1":
							reasons["V1"] = true
							sig := winClientSignature(exePath)
							if v1Sig == "" && isPrimary {
								v1Sig = sig
							}
							proc := winMatchedProc{
								pid:       pid,
								exePath:   exePath,
								status:    "V1",
								signature: sig,
								primary:   isPrimary,
							}
							if isPrimary {
								compatPrimary = append(compatPrimary, proc)
							} else {
								compatFallback = append(compatFallback, proc)
							}
						default:
							reasons[status] = true
						}
					}
				}
			}
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}

	if len(pinned) == 1 {
		suffix := ""
		if elevated {
			suffix = "（管理员兼容模式）"
		}
		return pinned, "OK　已识别本机当前用户的行云 3.5.0.5424，程序文件校验通过。" + suffix
	}
	if len(pinned) > 1 {
		if allowV1 {
			return pinned, fmt.Sprintf("OK　已识别 %d 个同用户行云进程，将依次进行只读密钥校验。", len(pinned))
		}
		return nil, "M2　发现多个匹配实例，请只保留一个本人登录的行云。"
	}
	if allowV1 {
		if len(compatPrimary) > 0 {
			suffix := ""
			if elevated {
				suffix = "；管理员兼容模式"
			}
			sig := compatPrimary[0].signature
			if sig == "" {
				sig = "版本信息未知"
			}
			return compatPrimary, fmt.Sprintf("OK　已识别本机当前用户的行云（兼容模式）：%s%s", sig, suffix)
		}
		if len(compatFallback) > 0 {
			return compatFallback, fmt.Sprintf("OK　已识别本机当前用户的企业微信/行云客户端（兼容模式）：%s", compatFallback[0].signature)
		}
	}

	if reasons["V1"] {
		if v1Sig == "" {
			v1Sig = "未取得版本信息"
		}
		return nil, fmt.Sprintf("V1　程序文件和已验证的 3.5.0.5424 构建不一致（%s），已停止匹配。", v1Sig)
	}
	if reasons["P2"] {
		return nil, "P2　仅支持本机固定磁盘上的行云安装。"
	}
	if reasons["U1"] {
		return nil, "U1　无法读取客户端程序信息，请确认客户端权限与当前用户一致。"
	}
	if reasons["S1"] {
		return nil, "S1　客户端与本程序不在同一 Windows 用户或桌面会话中。"
	}
	return nil, "N0　未找到正在运行的 WXWorkLocal.exe，请先打开并登录三峡行云。"
}

func winSafeDiagnostic(step string, err error) string {
	stages := map[string]string{
		"C1": "识别客户端",
		"C3": "读取本地消息库文件信息",
		"C4": "访问当前行云会话",
		"C5": "核对客户端运行状态",
	}
	stage := stages[step]
	if stage == "" {
		stage = "访问客户端"
	}

	var errno windows.Errno
	hasErrno := errors.As(err, &errno)

	kind := "系统访问失败"
	tip := "请确认三峡行云仍在运行且与当前程序为同一 Windows 用户。"
	switch {
	case hasErrno && (errno == windows.ERROR_ACCESS_DENIED || errno == windows.ERROR_PRIVILEGE_NOT_HELD):
		kind = "访问被拒绝"
		tip = "请以普通用户权限运行（不要混用不同权限级别），或联系单位 IT 确认安全策略。"
	case hasErrno && (errno == windows.ERROR_FILE_NOT_FOUND || errno == windows.ERROR_PATH_NOT_FOUND):
		kind = "文件或目录已不存在"
		tip = "请检查行云资料目录是否仍在原位置。"
	case hasErrno && (errno == windows.ERROR_SHARING_VIOLATION || errno == windows.ERROR_LOCK_VIOLATION):
		kind = "文件当前被占用"
		tip = "请等待文件同步完成后重试。"
	case hasErrno && (errno == windows.ERROR_INVALID_HANDLE || errno == windows.ERROR_PARTIAL_COPY):
		kind = "客户端状态变化或读取未完成"
		tip = "请确认三峡行云仍在运行后重试。"
	}

	details := err.Error()
	if hasErrno {
		details = fmt.Sprintf("WinError %d", uint32(errno))
	}
	return fmt.Sprintf("%s　%s时%s（%s）。%s", step, stage, kind, details, tip)
}

func scanWindowsProcessMemory(
	pid uint32,
	wanted map[string][]byte,
	found map[string]DBKey,
	check func() error,
) (int64, int, string, error) {
	// Access mask 1040 = PROCESS_VM_READ (0x0010) | PROCESS_QUERY_INFORMATION (0x0400),
	// exact parity with root Python src/crypto/win_key_match.py OpenProcess(1040, False, pid).
	h, err := windows.OpenProcess(windows.PROCESS_VM_READ|windows.PROCESS_QUERY_INFORMATION, false, pid)
	if err != nil {
		return 0, 0, winSafeDiagnostic("C4", err), nil
	}
	defer windows.CloseHandle(h)

	if !isProcessAlive(h) {
		return 0, 0, "C5　客户端已退出或发生切换，请确认三峡行云仍在运行。", nil
	}

	var scanned int64
	var candidates int
	buf := make([]byte, winScanChunkRead)
	var addr uintptr
	var mbi windows.MemoryBasicInformation
	mbiSize := unsafe.Sizeof(mbi)

	for {
		if check != nil {
			if err := check(); err != nil {
				return scanned, candidates, "", err
			}
		}
		if err := windows.VirtualQueryEx(h, addr, &mbi, mbiSize); err != nil {
			break
		}
		end := mbi.BaseAddress + mbi.RegionSize
		if end <= addr || end <= mbi.BaseAddress {
			break
		}

		isCandidateRegion := mbi.State == windows.MEM_COMMIT &&
			(mbi.Protect == windows.PAGE_READWRITE || mbi.Protect == windows.PAGE_WRITECOPY) &&
			mbi.Type == winMemPrivate &&
			mbi.RegionSize > 0

		if isCandidateRegion {
			for start := mbi.BaseAddress; start < end; start += winScanChunkStep {
				if check != nil {
					if err := check(); err != nil {
						return scanned, candidates, "", err
					}
				}
				readLen := end - start
				if readLen > winScanChunkRead {
					readLen = winScanChunkRead
				}
				var bytesRead uintptr
				rerr := windows.ReadProcessMemory(h, start, &buf[0], readLen, &bytesRead)
				if bytesRead == 0 && rerr != nil {
					continue
				}
				if bytesRead > 0 {
					if bytesRead > uintptr(len(buf)) {
						bytesRead = uintptr(len(buf))
					}
					scanned += int64(bytesRead)
					candidates += scanBufferForContextsCount(buf[:bytesRead], wanted, found)
					if len(found) == len(wanted) {
						return scanned, candidates, "", nil
					}
				}
			}
		}

		addr = end
	}
	return scanned, candidates, "", nil
}

func filterWinProcsByPID(procs []winMatchedProc, targetPID int) []winMatchedProc {
	if targetPID <= 0 {
		return procs
	}
	for _, p := range procs {
		if int(p.pid) == targetPID {
			return []winMatchedProc{p}
		}
	}
	return []winMatchedProc{{pid: uint32(targetPID), status: "V1", signature: "explicit_pid", primary: true}}
}

// RunDoctor performs a non-invasive Windows environment, client signature, DB-header, and key-cache check.
func RunDoctor(dbPaths []string, targetPID int) DoctorReport {
	elevated := isWindowsElevated()
	procs, diag := matchWindowsClients(true)
	procs = filterWinProcsByPID(procs, targetPID)
	cached := LoadMatchingContexts(dbPaths)
	checks := buildDBChecks(dbPaths, cached)

	var clientPID int
	var clientExe string
	sig := "none"
	if len(procs) > 0 {
		clientPID = int(procs[0].pid)
		clientExe = procs[0].exePath
		sig = procs[0].signature
	}

	allReady := len(checks) > 0
	for _, c := range checks {
		if c.Status != "plaintext" && !c.CachedKey {
			allReady = false
			break
		}
	}

	var advice string
	switch {
	case allReady:
		advice = "全部数据库已就绪（明文或已有校验通过的本地密钥缓存），可直接读取浏览。"
	case clientPID == 0:
		if diag != "" {
			advice = diag
		} else {
			advice = "未检测到运行中的三峡行云（WXWorkLocal.exe）。请先打开并登录三峡行云，再点击「重新检测」自动提取只读密钥。"
		}
	default:
		advice = "已检测到运行中的三峡行云，点击「重新检测」或运行 `--key-extract` 即可在普通用户权限下自动只读提取并缓存密钥（无需管理员权限）。"
	}

	return DoctorReport{
		Platform:     platform.PlatformLabel(),
		KeyStorePath: KeyStorePath(),
		IsRoot:       elevated,
		ClientPID:    clientPID,
		ClientExe:    clientExe,
		Signature:    sig,
		Databases:    checks,
		Advice:       advice,
	}
}

// LocalSession resolves decryption keys on Windows: verified local key cache first,
// then unprivileged read-only memory inspection of the current user's running WXWorkLocal.exe.
func LocalSession(dbPaths []string, targetPID int, check func() error) (map[string]DBKey, string) {
	return LocalSessionWindows(dbPaths, targetPID, check, true)
}

// LocalSessionWindows resolves Windows decryption contexts with configurable non-pinned build compatibility.
func LocalSessionWindows(dbPaths []string, targetPID int, check func() error, allowV1 bool) (map[string]DBKey, string) {
	found := LoadMatchingContexts(dbPaths)
	var remaining []string
	for _, p := range dbPaths {
		if _, ok := found[p]; !ok {
			remaining = append(remaining, p)
		}
	}
	if len(remaining) == 0 {
		return found, ""
	}

	procs, diag := matchWindowsClients(allowV1)
	procs = filterWinProcsByPID(procs, targetPID)
	if len(procs) == 0 {
		return found, diag
	}

	wanted := make(map[string][]byte, len(remaining))
	for _, p := range remaining {
		if hdr, err := ReadFirst(p, 144); err == nil && len(hdr) >= 128 {
			wanted[p] = hdr
		}
	}
	if len(wanted) == 0 {
		return found, "C3　无法读取目标数据库文件头。"
	}

	newlyFound := make(map[string]DBKey)
	var totalScanned int64
	var totalCandidates int
	var lastScanDiag string

	for _, proc := range procs {
		scanned, candidates, scanDiag, cancelErr := scanWindowsProcessMemory(proc.pid, wanted, newlyFound, check)
		totalScanned += scanned
		totalCandidates += candidates
		if cancelErr != nil {
			return found, "扫描被中断：" + cancelErr.Error()
		}
		if scanDiag != "" {
			lastScanDiag = scanDiag
		}
		if len(newlyFound) == len(wanted) {
			break
		}
	}

	if len(newlyFound) > 0 {
		for k, v := range newlyFound {
			found[k] = v
		}
		_, _ = SaveVerifiedContexts(newlyFound)
	}

	if len(found) == len(dbPaths) {
		return found, fmt.Sprintf("OK　已只读扫描 %s 进程内存，匹配并缓存全部 %d 组密钥。", formatMiB(totalScanned), len(found))
	}
	if len(newlyFound) > 0 {
		return found, fmt.Sprintf("W2　已扫描 %s 内存，匹配 %d / %d 组密钥。", formatMiB(totalScanned), len(found), len(dbPaths))
	}
	if lastScanDiag != "" {
		return found, lastScanDiag
	}
	return found, fmt.Sprintf("D2　已扫描 %s 内存（检查 %d 个候选特征、%d 个加密库），未命中匹配的数据库密钥，请确认三峡行云已登录并打开过聊天列表。", formatMiB(totalScanned), totalCandidates, len(wanted))
}
