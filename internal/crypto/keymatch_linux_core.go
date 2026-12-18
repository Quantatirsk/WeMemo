package crypto

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"wememo/internal/platform"
)

const (
	linuxScanChunkBytes   = 2 * 1024 * 1024 // 2 MiB chunks
	linuxScanOverlapBytes = 160             // bridge boundary matches across chunk splits
	linuxMaxRegionBytes   = 512 * 1024 * 1024
)

type linuxMemRegion struct {
	Start    uint64
	End      uint64
	Perms    string
	Pathname string
	Priority int // lower is scanned first (heap / anonymous RW first)
}

type linuxClientCandidate struct {
	PID     int
	Comm    string
	ExePath string
	Cmdline string
	OpenDBs []string
	Reason  string // "explicit", "open_fd", "name_match"
}

// parseLinuxMaps parses /proc/<pid>/maps and returns readable+writable private memory regions
// ordered so heap and anonymous private mappings are scanned first.
func parseLinuxMaps(r io.Reader) []linuxMemRegion {
	var regions []linuxMemRegion
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		addrRange := fields[0]
		perms := fields[1]
		if len(perms) < 2 || perms[0] != 'r' || perms[1] != 'w' {
			continue
		}
		// Skip shared mappings (IPC shm, GPU/DRM buffers, memory-mapped devices) to avoid
		// bus errors or hangs while covering all private heaps, anonymous maps, stacks, and Wine heaps.
		if len(perms) >= 4 && perms[3] == 's' {
			continue
		}
		dash := strings.IndexByte(addrRange, '-')
		if dash <= 0 || dash >= len(addrRange)-1 {
			continue
		}
		start, err1 := strconv.ParseUint(addrRange[:dash], 16, 64)
		end, err2 := strconv.ParseUint(addrRange[dash+1:], 16, 64)
		if err1 != nil || err2 != nil || end <= start {
			continue
		}
		size := end - start
		if size > linuxMaxRegionBytes {
			continue
		}
		var pathname string
		if len(fields) >= 6 {
			// Skip past the first 5 whitespace-separated columns to preserve spaces in paths.
			rest := line
			for i := 0; i < 5; i++ {
				rest = strings.TrimLeft(rest, " \t")
				sp := strings.IndexAny(rest, " \t")
				if sp < 0 {
					rest = ""
					break
				}
				rest = rest[sp:]
			}
			pathname = strings.TrimSpace(rest)
		}
		if shouldSkipLinuxMapping(pathname) {
			continue
		}
		regions = append(regions, linuxMemRegion{
			Start:    start,
			End:      end,
			Perms:    perms,
			Pathname: pathname,
			Priority: linuxRegionPriority(pathname),
		})
	}
	sort.SliceStable(regions, func(i, j int) bool {
		if regions[i].Priority != regions[j].Priority {
			return regions[i].Priority < regions[j].Priority
		}
		return regions[i].Start < regions[j].Start
	})
	return regions
}

func shouldSkipLinuxMapping(pathname string) bool {
	if pathname == "" {
		return false
	}
	switch pathname {
	case "[vvar]", "[vdso]", "[vsyscall]", "[vectors]", "[sigpage]":
		return true
	}
	if strings.HasPrefix(pathname, "/dev/") && pathname != "/dev/zero" {
		return true
	}
	if strings.HasPrefix(pathname, "/sys/") || strings.HasPrefix(pathname, "/proc/") {
		return true
	}
	return false
}

func linuxRegionPriority(pathname string) int {
	switch {
	case pathname == "[heap]":
		return 0
	case pathname == "" || strings.HasPrefix(pathname, "[anon"):
		return 1
	case strings.HasPrefix(pathname, "[stack"):
		return 2
	default:
		return 3
	}
}

// scanLinuxMemReader scans the specified memory regions from an io.ReaderAt (such as /proc/<pid>/mem)
// with chunk boundary overlap so key structs straddling chunk edges are never missed.
func scanLinuxMemReader(r io.ReaderAt, regions []linuxMemRegion, wanted map[string][]byte, check func() error) (map[string]DBKey, int64, error) {
	return scanLinuxMemReaderChunked(r, regions, wanted, linuxScanChunkBytes, check)
}

func scanLinuxMemReaderChunked(r io.ReaderAt, regions []linuxMemRegion, wanted map[string][]byte, chunkSize int, check func() error) (map[string]DBKey, int64, error) {
	found := make(map[string]DBKey)
	var scanned int64
	if len(wanted) == 0 || len(regions) == 0 {
		return found, 0, nil
	}
	if chunkSize <= 0 {
		chunkSize = linuxScanChunkBytes
	}

	chunkBuf := make([]byte, chunkSize)
	var prevTail [linuxScanOverlapBytes]byte
	var bridge [linuxScanOverlapBytes * 2]byte

	for _, reg := range regions {
		if check != nil {
			if err := check(); err != nil {
				return found, scanned, err
			}
		}
		var prevTailLen int
		for off := reg.Start; off < reg.End; {
			if check != nil {
				if err := check(); err != nil {
					return found, scanned, err
				}
			}
			readLen := uint64(chunkSize)
			if reg.End-off < readLen {
				readLen = reg.End - off
			}
			if off > uint64(1<<63-1) {
				break
			}
			n, err := r.ReadAt(chunkBuf[:readLen], int64(off))
			if n > 0 {
				chunk := chunkBuf[:n]
				scanned += int64(n)
				if prevTailLen > 0 {
					headLen := len(chunk)
					if headLen > linuxScanOverlapBytes {
						headLen = linuxScanOverlapBytes
					}
					bn := copy(bridge[:], prevTail[:prevTailLen])
					bn += copy(bridge[bn:], chunk[:headLen])
					ScanBufferForContexts(bridge[:bn], wanted, found)
				}
				if len(found) < len(wanted) {
					ScanBufferForContexts(chunk, wanted, found)
				}
				if len(found) == len(wanted) {
					return found, scanned, nil
				}
				if len(chunk) >= linuxScanOverlapBytes {
					prevTailLen = copy(prevTail[:], chunk[len(chunk)-linuxScanOverlapBytes:])
				} else {
					keep := prevTailLen + len(chunk)
					if keep > linuxScanOverlapBytes {
						drop := keep - linuxScanOverlapBytes
						copy(prevTail[:], prevTail[drop:prevTailLen])
						prevTailLen -= drop
					}
					prevTailLen += copy(prevTail[prevTailLen:], chunk)
				}
			} else {
				prevTailLen = 0
			}
			if err != nil && !errors.Is(err, io.EOF) {
				prevTailLen = 0
			}
			off += readLen
		}
	}
	return found, scanned, nil
}

func readLinuxProcCandidate(procRoot string, pid int, targetDBSet map[string]struct{}) linuxClientCandidate {
	pidDir := filepath.Join(procRoot, strconv.Itoa(pid))
	cand := linuxClientCandidate{PID: pid}

	if raw, err := os.ReadFile(filepath.Join(pidDir, "comm")); err == nil {
		cand.Comm = strings.TrimSpace(string(raw))
	}
	if link, err := os.Readlink(filepath.Join(pidDir, "exe")); err == nil {
		cand.ExePath = strings.TrimSuffix(link, " (deleted)")
	}
	if raw, err := os.ReadFile(filepath.Join(pidDir, "cmdline")); err == nil && len(raw) > 0 {
		parts := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		cand.Cmdline = strings.Join(parts, " ")
	}

	fdDir := filepath.Join(pidDir, "fd")
	if entries, err := os.ReadDir(fdDir); err == nil {
		seen := make(map[string]struct{})
		for _, e := range entries {
			target, err := os.Readlink(filepath.Join(fdDir, e.Name()))
			if err != nil || !strings.HasPrefix(target, "/") {
				continue
			}
			target = strings.TrimSuffix(target, " (deleted)")
			baseLower := strings.ToLower(filepath.Base(target))
			matched := false
			if _, ok := targetDBSet[target]; ok {
				matched = true
			} else if baseLower == "info.db" || baseLower == "info.db-wal" || baseLower == "session.db" || baseLower == "session.db-wal" {
				matched = true
			}
			if matched {
				if _, dup := seen[target]; !dup {
					seen[target] = struct{}{}
					cand.OpenDBs = append(cand.OpenDBs, target)
				}
			}
		}
		sort.Strings(cand.OpenDBs)
	}
	return cand
}

func isKnownLinuxXingyunProcess(comm, exePath, cmdline string) bool {
	haystack := strings.ToLower(comm + " " + filepath.Base(exePath) + " " + cmdline)
	if strings.Contains(haystack, "wememo") || strings.Contains(haystack, "xingyun-collector") || strings.Contains(haystack, "xingyun-native") || strings.Contains(haystack, "xingyun-mygo") {
		return false
	}
	keywords := []string{
		"wxworklocal",
		"wxwork",
		"uniwecom",
		"wecom",
		"ctgxingyun",
		"xingyun",
		"com.tencent.wxwork",
		"com.tencent.wecom",
	}
	for _, kw := range keywords {
		if strings.Contains(haystack, kw) {
			return true
		}
	}
	return false
}

// findLinuxClients discovers running Xingyun / WeCom processes (both native Linux and Deepin-Wine).
// Priority: (1) explicit PID override, (2) processes holding open fds to target DBs / Info.db,
// (3) processes matching known Xingyun/WeCom names.
func findLinuxClients(procRoot string, targetDBs []string, explicitPID int) []linuxClientCandidate {
	selfPID := os.Getpid()
	targetDBSet := make(map[string]struct{}, len(targetDBs)*2)
	for _, p := range targetDBs {
		if clean := filepath.Clean(strings.TrimSpace(p)); clean != "" && clean != "." {
			targetDBSet[clean] = struct{}{}
			targetDBSet[clean+"-wal"] = struct{}{}
		}
	}

	if explicitPID > 0 {
		if _, err := os.Stat(filepath.Join(procRoot, strconv.Itoa(explicitPID))); err == nil {
			cand := readLinuxProcCandidate(procRoot, explicitPID, targetDBSet)
			cand.Reason = "explicit"
			return []linuxClientCandidate{cand}
		}
		return nil
	}

	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil
	}

	var openFDMatches []linuxClientCandidate
	var nameMatches []linuxClientCandidate

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}
		cand := readLinuxProcCandidate(procRoot, pid, targetDBSet)
		if len(cand.OpenDBs) > 0 {
			lowerComm := strings.ToLower(cand.Comm)
			if strings.Contains(lowerComm, "wememo") || strings.Contains(lowerComm, "xingyun-collect") || strings.Contains(lowerComm, "xingyun-native") || strings.Contains(lowerComm, "xingyun-mygo") {
				continue
			}
			cand.Reason = "open_fd"
			openFDMatches = append(openFDMatches, cand)
			continue
		}
		if isKnownLinuxXingyunProcess(cand.Comm, cand.ExePath, cand.Cmdline) {
			cand.Reason = "name_match"
			nameMatches = append(nameMatches, cand)
		}
	}

	sort.Slice(openFDMatches, func(i, j int) bool {
		if len(openFDMatches[i].OpenDBs) != len(openFDMatches[j].OpenDBs) {
			return len(openFDMatches[i].OpenDBs) > len(openFDMatches[j].OpenDBs)
		}
		return openFDMatches[i].PID < openFDMatches[j].PID
	})
	sort.Slice(nameMatches, func(i, j int) bool {
		return nameMatches[i].PID < nameMatches[j].PID
	})

	return append(openFDMatches, nameMatches...)
}

func readYamaPtraceScope(procRoot string) (int, bool) {
	raw, err := os.ReadFile(filepath.Join(procRoot, "sys", "kernel", "yama", "ptrace_scope"))
	if err != nil {
		return 0, false
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return 0, false
	}
	return v, true
}

func probeLinuxProcMem(procRoot string, pid int) (bool, error) {
	f, err := os.Open(filepath.Join(procRoot, strconv.Itoa(pid), "mem"))
	if err != nil {
		return false, err
	}
	_ = f.Close()
	return true, nil
}

func scanLinuxProcessMemory(procRoot string, pid int, wanted map[string][]byte, check func() error) (map[string]DBKey, int64, error) {
	mapsFile, err := os.Open(filepath.Join(procRoot, strconv.Itoa(pid), "maps"))
	if err != nil {
		return nil, 0, err
	}
	regions := parseLinuxMaps(mapsFile)
	_ = mapsFile.Close()
	if len(regions) == 0 {
		return map[string]DBKey{}, 0, nil
	}

	memFile, err := os.Open(filepath.Join(procRoot, strconv.Itoa(pid), "mem"))
	if err != nil {
		return nil, 0, err
	}
	defer memFile.Close()

	return scanLinuxMemReader(memFile, regions, wanted, check)
}

func candidateDisplayExe(c linuxClientCandidate) string {
	if c.ExePath != "" {
		return c.ExePath
	}
	if c.Cmdline != "" {
		return c.Cmdline
	}
	return c.Comm
}

func runLinuxDoctor(procRoot string, dbPaths []string, explicitPID int) DoctorReport {
	isRoot := os.Geteuid() == 0
	isSSH := os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != ""
	cached := LoadMatchingContexts(dbPaths)
	checks := buildDBChecks(dbPaths, cached)

	cands := findLinuxClients(procRoot, dbPaths, explicitPID)
	var pid int
	var exe string
	var sig string
	var memOK *bool
	var memErr error

	if len(cands) > 0 {
		primary := cands[0]
		pid = primary.PID
		exe = candidateDisplayExe(primary)
		if len(primary.OpenDBs) > 0 {
			sig = fmt.Sprintf("open_fd(%d db)", len(primary.OpenDBs))
		} else {
			sig = primary.Reason
		}
		ok, err := probeLinuxProcMem(procRoot, pid)
		memOK = &ok
		memErr = err
	}

	ptraceScope, hasPtraceScope := readYamaPtraceScope(procRoot)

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
		advice = "全部数据库已就绪（明文或已有校验通过的本地密钥缓存），可直接导出离线副本。"
	case pid == 0:
		if explicitPID > 0 {
			advice = fmt.Sprintf("指定的进程 PID=%d 不存在或已退出，请确认三峡行云已打开并登录。", explicitPID)
		} else {
			advice = "未检测到运行中的三峡行云进程。请先打开并登录客户端，或使用 `--pid <PID>` 手动指定行云进程。"
		}
	case memOK != nil && !*memOK:
		if !isRoot {
			if hasPtraceScope && ptraceScope > 0 {
				advice = fmt.Sprintf("当前非 root 权限且系统 yama/ptrace_scope=%d，无法读取 /proc/%d/mem（%v）。请改用 `sudo` 运行采集器。", ptraceScope, pid, memErr)
			} else {
				advice = fmt.Sprintf("无法读取 /proc/%d/mem（%v）。请改用 `sudo` 运行采集器；统信 UOS 请确认已开启开发者模式。", pid, memErr)
			}
		} else {
			advice = fmt.Sprintf("即便在 root 权限下仍无法读取 /proc/%d/mem（%v）。如在统信 UOS 上，请检查系统安全中心/开发者模式是否限制了 ptrace/proc 访问。", pid, memErr)
		}
	default:
		advice = fmt.Sprintf("进程内存读取已就绪（PID=%d），可执行 `--key-extract` 或 `--export-html <目录>` 导出离线 HTML 查看器。", pid)
	}

	return DoctorReport{
		Platform:     platform.PlatformLabel(),
		KeyStorePath: KeyStorePath(),
		IsRoot:       isRoot,
		IsSSH:        isSSH,
		ClientPID:    pid,
		ClientExe:    exe,
		Signature:    sig,
		TaskPortOK:   memOK,
		Databases:    checks,
		Advice:       advice,
	}
}

func localLinuxSession(procRoot string, dbPaths []string, explicitPID int, check func() error) (map[string]DBKey, string) {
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

	cands := findLinuxClients(procRoot, dbPaths, explicitPID)
	if len(cands) == 0 {
		if explicitPID > 0 {
			return found, fmt.Sprintf("N0　指定的进程 PID=%d 不存在，请确认三峡行云正在运行并已登录。", explicitPID)
		}
		return found, "N0　未找到正在运行的三峡行云进程。请先打开并登录客户端，或使用 `--pid <PID>` 指定进程。"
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
	var lastPermErr error
	var scannedProcs int

	for _, cand := range cands {
		if len(found)+len(newlyFound) >= len(dbPaths) {
			break
		}
		stillWanted := make(map[string][]byte)
		for dbPath, hdr := range wanted {
			if _, ok := found[dbPath]; ok {
				continue
			}
			if _, ok := newlyFound[dbPath]; ok {
				continue
			}
			stillWanted[dbPath] = hdr
		}
		if len(stillWanted) == 0 {
			break
		}

		matched, scanned, err := scanLinuxProcessMemory(procRoot, cand.PID, stillWanted, check)
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				lastPermErr = err
				continue
			}
			if check != nil && check() != nil {
				return found, "扫描被中断：" + err.Error()
			}
			continue
		}
		scannedProcs++
		totalScanned += scanned
		for k, v := range matched {
			newlyFound[k] = v
		}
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

	if scannedProcs == 0 && lastPermErr != nil {
		if os.Geteuid() != 0 {
			return found, fmt.Sprintf("L1　读取 /proc/<pid>/mem 权限不足（%v）。请使用 `sudo` 运行，并在统信 UOS 上确认已开启开发者模式。", lastPermErr)
		}
		return found, fmt.Sprintf("L1　读取 /proc/<pid>/mem 被系统拒绝（%v）。请检查统信 UOS 安全策略或开发者模式。", lastPermErr)
	}
	if saveErr != nil {
		return found, fmt.Sprintf("W1　已只读扫描 %d 个进程共 %s 内存并匹配 %d / %d 组密钥，但写入本地密钥缓存失败：%v", scannedProcs, formatMiB(totalScanned), len(found), len(dbPaths), saveErr)
	}
	if len(found) == len(dbPaths) {
		return found, fmt.Sprintf("OK　已只读扫描 %d 个进程共 %s 内存，匹配并缓存全部 %d 组密钥。", scannedProcs, formatMiB(totalScanned), len(found))
	}
	if len(newlyFound) > 0 {
		return found, fmt.Sprintf("L2　已扫描 %d 个进程共 %s 内存，匹配 %d / %d 组密钥。", scannedProcs, formatMiB(totalScanned), len(found), len(dbPaths))
	}
	return found, fmt.Sprintf("L3　已扫描 %d 个进程共 %s 内存，未命中已知密钥结构（请确认账号已登录且本地数据目录与运行进程一致）。", scannedProcs, formatMiB(totalScanned))
}
