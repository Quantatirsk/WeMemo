//go:build darwin

package platform

import "golang.org/x/sys/unix"

// TotalPhysicalMemoryBytes returns total physical RAM in bytes using sysctl hw.memsize (zero-CGO).
func TotalPhysicalMemoryBytes() uint64 {
	v, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0
	}
	return v
}
