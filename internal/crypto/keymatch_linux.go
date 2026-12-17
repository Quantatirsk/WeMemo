//go:build linux

package crypto

// RunDoctor performs a non-invasive Linux/UOS environment, process, /proc/mem readability,
// DB-header, and key-cache diagnostic.
func RunDoctor(dbPaths []string) DoctorReport {
	return runLinuxDoctor("/proc", dbPaths, TargetPID())
}

// LocalSession resolves decryption keys from verified local cache first, then scans
// running Linux/UOS Xingyun client process memory via /proc/<pid>/maps and /proc/<pid>/mem.
func LocalSession(dbPaths []string, check func() error) (map[string]DBKey, string) {
	return localLinuxSession("/proc", dbPaths, TargetPID(), check)
}
