//go:build linux

package crypto

// RunDoctor performs a non-invasive Linux/UOS environment, process, /proc/mem readability,
// DB-header, and key-cache diagnostic. Pass targetPID=0 for automatic client process discovery.
func RunDoctor(dbPaths []string, targetPID int) DoctorReport {
	return runLinuxDoctor("/proc", dbPaths, targetPID)
}

// LocalSession resolves decryption keys from verified local cache first, then scans
// running Linux/UOS Xingyun client process memory via /proc/<pid>/maps and /proc/<pid>/mem.
func LocalSession(dbPaths []string, targetPID int, check func() error) (map[string]DBKey, string) {
	return localLinuxSession("/proc", dbPaths, targetPID, check)
}
