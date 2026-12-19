//go:build !windows

package platform

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type orphanProc struct {
	pid  int
	pgid int
}

// ReapOrphanedChildProcesses terminates orphaned (PPID == 1) WeMemo child processes
// (`relate serve`, `llama-server`, `wememo-agent`) owned by the current effective UID
// left behind after a crash, Force Quit, or dev hot-restart SIGKILL. Live children owned
// by any running WeMemo instance (PPID > 1) and unrelated user processes are never touched.
func ReapOrphanedChildProcesses(kgRoot, localAIRoot string) int {
	out, err := listUnixProcesses()
	if err != nil || out == "" {
		return 0
	}
	procs := parseOrphanedWeMemoProcs(out, os.Getpid(), kgRoot, localAIRoot, "")
	return terminateOrphanProcs(procs)
}

// ReapOrphanedRelateForDB terminates any orphaned (PPID == 1) `relate serve` process
// owned by the current effective UID still holding a lock on dbPath so a restarted WeMemo
// instance can reopen the store cleanly.
func ReapOrphanedRelateForDB(dbPath string) int {
	dbPath = filepath.Clean(strings.TrimSpace(dbPath))
	if dbPath == "" || dbPath == "." {
		return 0
	}
	out, err := listUnixProcesses()
	if err != nil || out == "" {
		return 0
	}
	procs := parseOrphanedWeMemoProcs(out, os.Getpid(), "", "", dbPath)
	return terminateOrphanProcs(procs)
}

func listUnixProcesses() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Restrict strictly to current effective UID so running under sudo never touches other users' processes.
	uid := strconv.Itoa(os.Geteuid())
	raw, err := exec.CommandContext(ctx, "ps", "-u", uid, "-o", "pid=,ppid=,pgid=,command=").Output()
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func parseOrphanedWeMemoPIDs(psOutput string, selfPID int, kgRoot, localAIRoot, onlyRelateDBPath string) []int {
	procs := parseOrphanedWeMemoProcs(psOutput, selfPID, kgRoot, localAIRoot, onlyRelateDBPath)
	out := make([]int, len(procs))
	for i, p := range procs {
		out[i] = p.pid
	}
	return out
}

func parseOrphanedWeMemoProcs(psOutput string, selfPID int, kgRoot, localAIRoot, onlyRelateDBPath string) []orphanProc {
	kgClean := cleanNonEmptyPath(kgRoot)
	aiClean := cleanNonEmptyPath(localAIRoot)
	dbClean := cleanNonEmptyPath(onlyRelateDBPath)

	var procs []orphanProc
	for _, rawLine := range strings.Split(psOutput, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		pid, ppid, pgid, cmdLine, ok := parsePSLine(line)
		if !ok || pid <= 1 || pid == selfPID || ppid != 1 {
			continue
		}
		if dbClean != "" {
			if isRelateServeForExactDB(cmdLine, dbClean) {
				procs = append(procs, orphanProc{pid: pid, pgid: pgid})
			}
			continue
		}
		if isOrphanedWeMemoChild(cmdLine, kgClean, aiClean) {
			procs = append(procs, orphanProc{pid: pid, pgid: pgid})
		}
	}
	return procs
}

func parseIntToken(line string, pos int) (val, nextPos int, ok bool) {
	n := len(line)
	for pos < n && (line[pos] == ' ' || line[pos] == '\t') {
		pos++
	}
	start := pos
	for pos < n && line[pos] >= '0' && line[pos] <= '9' {
		pos++
	}
	if pos == start {
		return 0, pos, false
	}
	v, err := strconv.Atoi(line[start:pos])
	if err != nil {
		return 0, pos, false
	}
	return v, pos, true
}

func parsePSLine(line string) (pid, ppid, pgid int, cmdLine string, ok bool) {
	var pos int
	if pid, pos, ok = parseIntToken(line, 0); !ok {
		return 0, 0, 0, "", false
	}
	if ppid, pos, ok = parseIntToken(line, pos); !ok {
		return 0, 0, 0, "", false
	}
	if pgid, pos, ok = parseIntToken(line, pos); !ok {
		return 0, 0, 0, "", false
	}
	cmd := strings.TrimSpace(line[pos:])
	if cmd == "" {
		return 0, 0, 0, "", false
	}
	return pid, ppid, pgid, cmd, true
}

func cleanNonEmptyPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

// splitRelateServe splits `<exe>/relate serve <args>` only when argv[0] itself is a `relate` binary.
func splitRelateServe(cmdLine string) (args string, ok bool) {
	idx := strings.Index(cmdLine, " serve ")
	if idx <= 0 {
		return "", false
	}
	exe := strings.TrimSpace(cmdLine[:idx])
	if exe != "relate" && !strings.HasSuffix(exe, "/relate") {
		return "", false
	}
	return cmdLine[idx+len(" serve "):], true
}

func isRelateServeForExactDB(cmdLine, dbClean string) bool {
	args, ok := splitRelateServe(cmdLine)
	if !ok {
		return false
	}
	idx := strings.Index(args, "--database ")
	if idx < 0 {
		return false
	}
	rest := strings.TrimSpace(args[idx+len("--database "):])
	if !strings.HasPrefix(rest, dbClean) {
		return false
	}
	tail := rest[len(dbClean):]
	if tail == "" {
		return true
	}
	// Require the next CLI option (` --...`) after whitespace so `/tmp/db` never matches `/tmp/db 2 --preview`.
	if tail[0] != ' ' && tail[0] != '\t' {
		return false
	}
	return strings.HasPrefix(strings.TrimLeft(tail, " \t"), "--")
}

func isOrphanedWeMemoChild(cmdLine, kgClean, aiClean string) bool {
	// 1. RelateDB serve executable (`.../relate serve --database <kgClean>/...`).
	if kgClean != "" {
		if args, ok := splitRelateServe(cmdLine); ok &&
			strings.Contains(args, "--database "+kgClean+string(os.PathSeparator)) {
			return true
		}
	}
	// 2. WeMemo's private llama-server executable strictly inside `<aiClean>/runtime/.../llama-server`.
	if aiClean != "" {
		runtimePrefix := filepath.Join(aiClean, "runtime") + string(os.PathSeparator)
		if strings.HasPrefix(cmdLine, runtimePrefix) {
			exe := cmdLine
			if flagIdx := strings.Index(cmdLine, " --"); flagIdx >= 0 {
				exe = strings.TrimSpace(cmdLine[:flagIdx])
			}
			if strings.HasSuffix(exe, "/llama-server") {
				return true
			}
		}
	}
	// 3. WeMemo's bundled `wememo-agent` executable (argv[0] ends in `/wememo-agent`)
	//    or dev Bun runner (`.../bun run .../tools/wememo-agent/src/server.ts`).
	if strings.HasSuffix(cmdLine, "/wememo-agent") {
		if aiClean != "" && strings.HasPrefix(cmdLine, aiClean+string(os.PathSeparator)) {
			return true
		}
		if strings.Contains(cmdLine, "企微拾光") || strings.Contains(cmdLine, "/resources/") {
			return true
		}
	}
	if runIdx := strings.Index(cmdLine, " run "); runIdx > 0 {
		exe := strings.TrimSpace(cmdLine[:runIdx])
		script := strings.TrimSpace(cmdLine[runIdx+len(" run "):])
		if (exe == "bun" || strings.HasSuffix(exe, "/bun")) &&
			strings.HasSuffix(script, "/tools/wememo-agent/src/server.ts") {
			return true
		}
	}
	return false
}

func terminateOrphanProcs(procs []orphanProc) int {
	if len(procs) == 0 {
		return 0
	}
	alive := make([]orphanProc, 0, len(procs))
	for _, p := range procs {
		// Only signal the process group if the orphan is actually its own PGID leader (Setpgid: true).
		if p.pgid == p.pid && p.pid > 0 {
			_ = syscall.Kill(-p.pid, syscall.SIGTERM)
		}
		if err := syscall.Kill(p.pid, syscall.SIGTERM); err == nil {
			alive = append(alive, p)
		}
	}
	if len(alive) == 0 {
		return 0
	}

	deadline := time.Now().Add(1500 * time.Millisecond)
	for len(alive) > 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		next := alive[:0]
		for _, p := range alive {
			if syscall.Kill(p.pid, 0) == nil {
				next = append(next, p)
			}
		}
		alive = next
	}

	for _, p := range alive {
		if p.pgid == p.pid && p.pid > 0 {
			_ = syscall.Kill(-p.pid, syscall.SIGKILL)
		}
		_ = syscall.Kill(p.pid, syscall.SIGKILL)
	}
	return len(procs)
}
