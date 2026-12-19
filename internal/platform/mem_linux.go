//go:build linux

package platform

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// TotalPhysicalMemoryBytes returns total physical RAM in bytes from /proc/meminfo or sysinfo (zero-CGO).
func TotalPhysicalMemoryBytes() uint64 {
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if !strings.HasPrefix(line, "MemTotal:") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, perr := strconv.ParseUint(fields[1], 10, 64); perr == nil && kb > 0 {
					return kb * 1024
				}
			}
		}
	}
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err == nil {
		unit := uint64(info.Unit)
		if unit == 0 {
			unit = 1
		}
		return uint64(info.Totalram) * unit
	}
	return 0
}
