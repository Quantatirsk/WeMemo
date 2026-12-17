package crypto

import (
	"bytes"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
)

var explicitTargetPID atomic.Int64

// SetTargetPID sets an optional explicit client PID override (0 clears it).
// Used primarily by the headless collector CLI on Linux/UOS when a client uses a custom process name.
func SetTargetPID(pid int) {
	if pid < 0 {
		pid = 0
	}
	explicitTargetPID.Store(int64(pid))
}

// TargetPID returns the currently configured explicit client PID override, or 0 for auto-discovery.
func TargetPID() int {
	return int(explicitTargetPID.Load())
}

// DBFormatCheck describes one inspected database file.
type DBFormatCheck struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Status    string `json:"status"`
	PageSize  int    `json:"pageSize"`
	CachedKey bool   `json:"cachedKey"`
}

// DoctorReport summarizes environment, permissions, client state, and key coverage.
type DoctorReport struct {
	Platform     string          `json:"platform"`
	KeyStorePath string          `json:"keyStorePath"`
	IsRoot       bool            `json:"isRoot"`
	IsSSH        bool            `json:"isSsh"`
	ClientPID    int             `json:"clientPid"`
	ClientExe    string          `json:"clientExe"`
	Signature    string          `json:"signature"`
	SIPStatus    string          `json:"sipStatus,omitempty"`
	SIPBlocking  bool            `json:"sipBlocking"`
	TaskPortOK   *bool           `json:"taskPortOk,omitempty"`
	TaskPortKR   *int            `json:"taskPortKr,omitempty"`
	Databases    []DBFormatCheck `json:"databases"`
	Advice       string          `json:"advice"`
}

var keyStructPrefix8 = []byte{1, 0, 0, 0, 1, 0, 0, 0}

// ScanBufferForContexts scans a process memory slice for Xingyun key structs and verifies each with Fits().
func ScanBufferForContexts(buf []byte, wanted map[string][]byte, found map[string]DBKey) {
	_ = scanBufferForContextsCount(buf, wanted, found)
}

// scanBufferForContextsCount performs a sliding +4 byte search (handling overlapping \x01\x00\x00\x00
// preceding fields identically to Python's backtracking regex) and returns the number of candidate
// 12-byte key-struct prefixes examined.
func scanBufferForContextsCount(buf []byte, wanted map[string][]byte, found map[string]DBKey) int {
	if len(buf) < 48 || len(found) == len(wanted) {
		return 0
	}
	candidates := 0
	for cursor := 0; cursor+48 <= len(buf); {
		rel := bytes.Index(buf[cursor:], keyStructPrefix8)
		if rel < 0 {
			break
		}
		start := cursor + rel
		// Always advance by 4 bytes so a preceding uint32(1) (\x01\x00\x00\x00) never hides
		// a real \x01\0\0\0 \x01\0\0\0 [\x01\x02]\0\0\0 key struct starting 4 bytes later.
		cursor = start + 4

		if start+28 > len(buf) {
			break
		}
		algByte := buf[start+8]
		if (algByte != 1 && algByte != 2) || buf[start+9] != 0 || buf[start+10] != 0 || buf[start+11] != 0 {
			continue
		}
		candidates++
		keyStart := start + 12
		alg := "saas"
		if algByte == 2 {
			alg = "local"
		}
		key := buf[keyStart : keyStart+16]
		// Expect repeated 16-byte key copy within 0..16 bytes (handles both 4-byte Windows & 8-byte arm64 padding)
		repeatEnd := keyStart + 16 + 16 + 16
		if repeatEnd > len(buf) {
			repeatEnd = len(buf)
		}
		if !bytes.Contains(buf[keyStart+16:repeatEnd], key) {
			continue
		}
		keyCopy := make([]byte, 16)
		copy(keyCopy, key)
		ctx := DBKey{Alg: alg, Key: keyCopy}
		pc, err := NewPageCipher(ctx)
		if err != nil {
			continue
		}
		for dbPath, hdr := range wanted {
			if _, ok := found[dbPath]; !ok && pc.Fits(hdr) {
				found[dbPath] = pc.Key()
			}
		}
		if len(found) == len(wanted) {
			return candidates
		}
	}
	return candidates
}

func buildDBChecks(dbPaths []string, cached map[string]DBKey) []DBFormatCheck {
	checks := make([]DBFormatCheck, 0, len(dbPaths))
	for _, p := range dbPaths {
		status, pg := CheckDBHeaderFormat(p)
		var size int64
		if st, err := os.Stat(p); err == nil {
			size = st.Size()
		}
		_, hasKey := cached[p]
		checks = append(checks, DBFormatCheck{
			Path:      p,
			Size:      size,
			Status:    status,
			PageSize:  pg,
			CachedKey: hasKey,
		})
	}
	return checks
}

func formatMiB(bytes int64) string {
	return fmt.Sprintf("%.1f MiB", float64(bytes)/(1024*1024))
}

// SupportsUnprivilegedKeyExtract reports whether the current OS can read the user's own
// running Xingyun client memory without elevation (true on Windows; macOS requires sudo).
func SupportsUnprivilegedKeyExtract() bool {
	return runtime.GOOS == "windows"
}

// KeyExtractCommand returns the platform-appropriate CLI command for one-time key extraction.
func KeyExtractCommand(exePath string) string {
	if runtime.GOOS == "windows" {
		if exePath == "" {
			exePath = `.\wememo.exe`
		}
		return fmt.Sprintf("%q --key-extract", exePath)
	}
	if exePath == "" {
		exePath = "./wememo"
	}
	return fmt.Sprintf("sudo %q --key-extract", exePath)
}
