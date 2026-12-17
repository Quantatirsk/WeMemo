//go:build linux

package platform

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// linuxOpenDBDataRoots inspects /proc/*/fd for any running process that currently holds
// Info.db open, inferring the containing WeCom/Xingyun root directory automatically.
// This works for both native Linux builds and Deepin-Wine containers without guessing paths.
func linuxOpenDBDataRoots() []string {
	return linuxOpenDBDataRootsFrom("/proc")
}

func linuxOpenDBDataRootsFrom(procRoot string) []string {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil
	}
	selfPID := os.Getpid()
	seen := make(map[string]struct{})
	var out []string

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}
		fdDir := filepath.Join(procRoot, e.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil || !strings.HasPrefix(target, "/") {
				continue
			}
			target = strings.TrimSuffix(target, " (deleted)")
			baseLower := strings.ToLower(filepath.Base(target))
			if baseLower != "info.db" && baseLower != "info.db-wal" {
				continue
			}
			root := inferWeComRootFromInfoDB(target)
			if root == "" {
				continue
			}
			if _, dup := seen[root]; dup {
				continue
			}
			seen[root] = struct{}{}
			out = append(out, root)
		}
	}
	return out
}

// inferWeComRootFromInfoDB walks upward from .../Profiles/<hash>/Messages1/Info.db
// to return the WeComRoot directory containing Profiles/ or Saas/.
func inferWeComRootFromInfoDB(infoDBPath string) string {
	dir := filepath.Dir(filepath.Clean(infoDBPath))
	for i := 0; i < 6; i++ {
		if dir == "" || dir == "/" || dir == "." {
			break
		}
		if hasWeComDataRoot(dir) && (isDir(filepath.Join(dir, "Profiles")) || isDir(filepath.Join(dir, "Saas"))) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	// Fallback: return profile dir if it directly holds Messages*/Info.db
	msgDir := filepath.Dir(filepath.Clean(infoDBPath))
	if strings.HasPrefix(strings.ToLower(filepath.Base(msgDir)), "messages") {
		return filepath.Dir(msgDir)
	}
	return msgDir
}
