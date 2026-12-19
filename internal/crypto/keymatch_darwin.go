//go:build darwin

package crypto

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"

	"wememo/internal/platform"
)

const (
	kernSuccess            = 0
	vmProtRead             = 1
	vmProtWrite            = 2
	vmRegionBasicInfo64    = 9
	vmRegionBasicInfoCnt64 = 9
	machScanChunkBytes     = 2 * 1024 * 1024
	machScanOverlapBytes   = 128
	maxScanRegionBytes     = 512 * 1024 * 1024
)

type vmRegionBasicInfo64Struct struct {
	Protection     int32
	MaxProtection  int32
	Inheritance    uint32
	Shared         uint32
	Reserved       uint32
	Offset         uint64
	Behavior       int32
	UserWiredCount uint16
	_pad           uint16
}

type machFuncs struct {
	machTaskSelf       func() uint32
	taskForPID         func(host uint32, pid int32, task *uint32) int32
	machPortDeallocate func(task uint32, name uint32) int32
	machVMRegion       func(task uint32, addr *uint64, size *uint64, flavor int32, info unsafe.Pointer, infoCnt *uint32, objName *uint32) int32
	machVMRead         func(task uint32, addr uint64, size uint64, data *unsafe.Pointer, dataCnt *uint32) int32
	machVMDeallocate   func(task uint32, addr unsafe.Pointer, size uint64) int32
}

var (
	machOnce   sync.Once
	loadedMach *machFuncs
	machErr    error
)

func getMach() (*machFuncs, error) {
	machOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			machErr = err
			return
		}
		m := &machFuncs{}
		purego.RegisterLibFunc(&m.machTaskSelf, lib, "mach_task_self")
		purego.RegisterLibFunc(&m.taskForPID, lib, "task_for_pid")
		purego.RegisterLibFunc(&m.machPortDeallocate, lib, "mach_port_deallocate")
		purego.RegisterLibFunc(&m.machVMRegion, lib, "mach_vm_region")
		purego.RegisterLibFunc(&m.machVMRead, lib, "mach_vm_read")
		purego.RegisterLibFunc(&m.machVMDeallocate, lib, "mach_vm_deallocate")
		loadedMach = m
	})
	return loadedMach, machErr
}

func findMacOSClient() (int, string) {
	for _, name := range []string{"UniWeCom", "WXWorkLocal", "WXWork"} {
		out, err := exec.Command("pgrep", "-x", name).Output()
		if err != nil {
			continue
		}
		fields := strings.Fields(string(out))
		if len(fields) == 0 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		exeOut, _ := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
		return pid, strings.TrimSpace(string(exeOut))
	}
	return 0, ""
}

func detectSignatureKind(exePath string) string {
	if exePath == "" {
		return "none"
	}
	cmd := exec.Command("codesign", "-dvv", exePath)
	out, _ := cmd.CombinedOutput()
	details := string(out)
	if strings.Contains(details, "Signature=adhoc") || strings.Contains(details, "(adhoc)") {
		return "adhoc"
	}
	if strings.Contains(details, "(runtime)") {
		return "hardened_runtime"
	}
	return "unknown"
}

// ParseCSRUtilStatus parses `csrutil status` output into a normalized status
// ("disabled", "debug_allowed", "enabled", "unknown") and whether SIP Debugging Restrictions are active.
func ParseCSRUtilStatus(raw string) (status string, debugRestricted bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return "unknown", false
	}
	if strings.Contains(lower, "status: disabled") {
		return "disabled", false
	}
	if strings.Contains(lower, "debugging restrictions: disabled") {
		return "debug_allowed", false
	}
	if strings.Contains(lower, "debugging restrictions: enabled") {
		return "enabled", true
	}
	if strings.Contains(lower, "status: enabled") {
		return "enabled", true
	}
	return "unknown", false
}

// DetectSIPStatus runs `csrutil status` (read-only, non-root safe) on macOS.
func DetectSIPStatus() (status string, debugRestricted bool) {
	out, err := exec.Command("/usr/bin/csrutil", "status").CombinedOutput()
	if err != nil && len(out) == 0 {
		return "unknown", false
	}
	return ParseCSRUtilStatus(string(out))
}

func deallocateMachPort(port uint32) {
	if port == 0 {
		return
	}
	if m, err := getMach(); err == nil {
		m.machPortDeallocate(m.machTaskSelf(), port)
	}
}

func acquireTaskPort(pid int) (bool, int, uint32) {
	m, err := getMach()
	if err != nil {
		return false, -1, 0
	}
	selfTask := m.machTaskSelf()
	var task uint32
	kr := m.taskForPID(selfTask, int32(pid), &task)
	if kr != kernSuccess {
		if task != 0 {
			m.machPortDeallocate(selfTask, task)
		}
		return false, int(kr), 0
	}
	return true, int(kr), task
}

func probeTaskPort(pid int) (bool, int) {
	ok, kr, task := acquireTaskPort(pid)
	if task != 0 {
		deallocateMachPort(task)
	}
	return ok, kr
}

func scanMachMemory(task uint32, wanted map[string][]byte, check func() error) (map[string]DBKey, int64, error) {
	m, err := getMach()
	if err != nil {
		return nil, 0, err
	}
	selfTask := m.machTaskSelf()
	found := make(map[string]DBKey)
	var scanned int64

	var addr uint64
	var size uint64
	var info vmRegionBasicInfo64Struct
	var objName uint32

	for {
		if check != nil {
			if err := check(); err != nil {
				return found, scanned, err
			}
		}
		cnt := uint32(vmRegionBasicInfoCnt64)
		kr := m.machVMRegion(task, &addr, &size, vmRegionBasicInfo64, unsafe.Pointer(&info), &cnt, &objName)
		if kr != kernSuccess {
			break
		}
		start := addr
		end := start + size
		if end <= start {
			break
		}
		isRW := (info.Protection & (vmProtRead | vmProtWrite)) == (vmProtRead | vmProtWrite)
		if isRW && size > 0 && size <= maxScanRegionBytes {
			var prevTail [machScanOverlapBytes]byte
			var prevTailLen int
			var bridge [machScanOverlapBytes * 2]byte
			for off := start; off < end; {
				if check != nil {
					if err := check(); err != nil {
						return found, scanned, err
					}
				}
				readLen := uint64(machScanChunkBytes)
				if end-off < readLen {
					readLen = end - off
				}
				var dataPtr unsafe.Pointer
				var dataCnt uint32
				rkr := m.machVMRead(task, off, readLen, &dataPtr, &dataCnt)
				if rkr == kernSuccess && dataPtr != nil && dataCnt > 0 {
					chunk := unsafe.Slice((*byte)(dataPtr), dataCnt)
					scanned += int64(dataCnt)
					if prevTailLen > 0 {
						headLen := len(chunk)
						if headLen > machScanOverlapBytes {
							headLen = machScanOverlapBytes
						}
						n := copy(bridge[:], prevTail[:prevTailLen])
						n += copy(bridge[n:], chunk[:headLen])
						ScanBufferForContexts(bridge[:n], wanted, found)
					}
					if len(found) < len(wanted) {
						ScanBufferForContexts(chunk, wanted, found)
					}
					if len(chunk) >= machScanOverlapBytes {
						prevTailLen = copy(prevTail[:], chunk[len(chunk)-machScanOverlapBytes:])
					} else {
						keep := prevTailLen + len(chunk)
						if keep > machScanOverlapBytes {
							drop := keep - machScanOverlapBytes
							copy(prevTail[:], prevTail[drop:prevTailLen])
							prevTailLen -= drop
						}
						prevTailLen += copy(prevTail[prevTailLen:], chunk)
					}
					m.machVMDeallocate(selfTask, dataPtr, uint64(dataCnt))
					if len(found) == len(wanted) {
						return found, scanned, nil
					}
				} else {
					prevTailLen = 0
				}
				off += readLen
			}
		}
		addr = end
	}
	return found, scanned, nil
}

// RunDoctor performs a non-invasive macOS environment, signature, DB-header, and key-cache check.
// Pass targetPID=0 for automatic client discovery.
func RunDoctor(dbPaths []string, targetPID int) DoctorReport {
	isRoot := os.Geteuid() == 0
	isSSH := os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != ""
	pid, exe := findMacOSClient()
	if targetPID > 0 {
		pid = targetPID
	}
	sig := detectSignatureKind(exe)
	sipStatus, sipDebugRestricted := DetectSIPStatus()
	cached := LoadMatchingContexts(dbPaths)
	checks := buildDBChecks(dbPaths, cached)

	var tfpOK *bool
	var tfpKR *int
	if isRoot && pid > 0 {
		ok, kr := probeTaskPort(pid)
		tfpOK = &ok
		tfpKR = &kr
	}

	allReady := len(checks) > 0
	for _, c := range checks {
		if c.Status != "plaintext" && !c.CachedKey {
			allReady = false
			break
		}
	}

	sipBlocking := !allReady && sipDebugRestricted && (sig == "hardened_runtime" || (tfpOK != nil && !*tfpOK))

	var advice string
	switch {
	case allReady:
		advice = "全部数据库已就绪（明文或已有校验通过的本地密钥缓存），可直接读取浏览。"
	case pid == 0:
		advice = "未检测到运行中的三峡行云（UniWeCom）。如尚无本地密钥缓存，请先打开并登录三峡行云。"
	case sipBlocking:
		advice = "检测到 macOS SIP 调试保护已开启，内核会拦截对 Hardened Runtime 客户端的进程内存读取（kr=5）。如需在本机提取密钥，请重启进入恢复模式在终端运行 `csrutil enable --without debug` 后重启提取（缓存密钥后可随时执行 `csrutil enable` 恢复保护）；或直接导入其他设备导出的离线副本。"
	case isSSH && sig == "hardened_runtime":
		advice = "当前为 SSH 会话且客户端为 Hardened Runtime 签名，请在本机桌面端一键授权或本机终端执行密钥提取。"
	case !isRoot:
		advice = "可在应用内点击一键提取（通过系统指纹/密码验证），或在本机终端运行一次 `sudo ./wememo --key-extract`；提取后日常浏览无需管理员权限。"
	case tfpOK != nil && !*tfpOK:
		advice = fmt.Sprintf("task_for_pid 被 macOS 拒绝（kr=%d）。请确认当前 Mac 已关闭 SIP 调试限制（`csrutil status`）。", *tfpKR)
	default:
		advice = "task_for_pid 已就绪，可执行密钥提取并缓存全部密钥。"
	}

	return DoctorReport{
		Platform:     platform.PlatformLabel(),
		KeyStorePath: KeyStorePath(),
		IsRoot:       isRoot,
		IsSSH:        isSSH,
		ClientPID:    pid,
		ClientExe:    exe,
		Signature:    sig,
		SIPStatus:    sipStatus,
		SIPBlocking:  sipBlocking,
		TaskPortOK:   tfpOK,
		TaskPortKR:   tfpKR,
		Databases:    checks,
		Advice:       advice,
	}
}

// LocalSession resolves decryption keys from local verified cache first, then optional root Mach VM scan.
func LocalSession(dbPaths []string, targetPID int, check func() error) (map[string]DBKey, string) {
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
	if os.Geteuid() != 0 {
		return found, "M0　未命中本地密钥缓存且当前为非 root 权限。请先打开三峡行云并在终端运行一次 `sudo ./wememo --key-extract` 缓存密钥后即可直接浏览。"
	}

	pid, exe := findMacOSClient()
	if targetPID > 0 {
		pid = targetPID
	}
	if pid == 0 {
		return found, "N0　未找到正在运行的三峡行云（UniWeCom），请先打开并登录客户端。"
	}
	ok, kr, taskPort := acquireTaskPort(pid)
	if !ok {
		sig := detectSignatureKind(exe)
		sipStatus, sipDebugRestricted := DetectSIPStatus()
		if sipDebugRestricted && sig == "hardened_runtime" {
			return found, fmt.Sprintf(
				"M1　task_for_pid 被 macOS 拒绝（kr=%d，签名=%s，SIP=%s）。当前 Mac 已开启 SIP 调试保护，请重启进入恢复模式执行 `csrutil enable --without debug` 后再提取（提取缓存后可执行 `csrutil enable` 恢复），或改用离线副本。",
				kr, sig, sipStatus,
			)
		}
		return found, fmt.Sprintf("M1　task_for_pid 被 macOS 拒绝（kr=%d，签名=%s）。", kr, sig)
	}
	defer deallocateMachPort(taskPort)

	wanted := make(map[string][]byte, len(remaining))
	for _, p := range remaining {
		if hdr, err := ReadFirst(p, 144); err == nil && len(hdr) >= 128 {
			wanted[p] = hdr
		}
	}
	if len(wanted) == 0 {
		return found, "C3　无法读取目标数据库文件头。"
	}

	newlyFound, scanned, err := scanMachMemory(taskPort, wanted, check)
	if err != nil {
		return found, "扫描被中断：" + err.Error()
	}
	var saveErr error
	if len(newlyFound) > 0 {
		for k, v := range newlyFound {
			found[k] = v
		}
		if _, err := SaveVerifiedContexts(newlyFound); err != nil {
			saveErr = err
		}
	}
	if saveErr != nil {
		return found, fmt.Sprintf("W1　已只读扫描 %s 进程内存并匹配 %d / %d 组密钥，但写入本地密钥缓存失败：%v", formatMiB(scanned), len(found), len(dbPaths), saveErr)
	}
	if len(found) == len(dbPaths) {
		return found, fmt.Sprintf("OK　已只读扫描 %s 进程内存，匹配并缓存全部 %d 组密钥。", formatMiB(scanned), len(found))
	}
	if len(newlyFound) > 0 {
		return found, fmt.Sprintf("M2　已扫描 %s 内存，匹配 %d / %d 组密钥。", formatMiB(scanned), len(found), len(dbPaths))
	}
	return found, fmt.Sprintf("M3　已扫描 %s 内存，未命中已知密钥结构。", formatMiB(scanned))
}
