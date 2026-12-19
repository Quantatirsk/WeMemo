//go:build windows

package platform

// ReapOrphanedChildProcesses is a no-op on Windows because Win32 Job Objects
// (JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE) already guarantee kernel-level child reaping.
func ReapOrphanedChildProcesses(_, _ string) int { return 0 }

// ReapOrphanedRelateForDB is a no-op on Windows because Win32 Job Objects reap relate.exe on parent exit.
func ReapOrphanedRelateForDB(_ string) int { return 0 }
