//go:build !darwin && !linux && !windows

package platform

// TotalPhysicalMemoryBytes returns 0 on unsupported platforms.
func TotalPhysicalMemoryBytes() uint64 {
	return 0
}
