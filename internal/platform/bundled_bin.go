package platform

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// PlatformBinaryName returns the OS-specific executable filename (appending ".exe" on Windows).
func PlatformBinaryName(baseName string) string {
	baseName = strings.TrimSpace(baseName)
	if baseName == "" {
		return ""
	}
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(baseName), ".exe") {
		return baseName + ".exe"
	}
	return baseName
}

// ResolveBundledBinary locates a bundled or installed sidecar CLI binary cleanly across all platforms.
// Search order:
//  1. Optional environment variable override (envVar)
//  2. Bundled MyGo application resources (macOS Contents/Resources, Windows/Linux beside exe, dev resources/<goos>-<goarch>/)
//  3. Up to 4 parent directories from cwd (for `go test ./internal/...` and dev runs)
//  4. User local bin (~/.wememo/bin, ~/.local/bin)
//  5. System PATH
func ResolveBundledBinary(baseName, envVar string) string {
	binName := PlatformBinaryName(baseName)
	if binName == "" {
		return ""
	}
	platDir := runtime.GOOS + "-" + runtime.GOARCH

	if envVar != "" {
		if env := strings.TrimSpace(os.Getenv(envVar)); env != "" && IsExecutableFile(env) {
			return env
		}
	}

	var candidates []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil && resolved != "" {
			exe = resolved
		}
		exeDir := filepath.Dir(exe)
		if runtime.GOOS == "darwin" {
			resDir := filepath.Clean(filepath.Join(exeDir, "..", "Resources"))
			candidates = append(candidates,
				filepath.Join(resDir, binName),
				filepath.Join(resDir, platDir, binName),
			)
		}
		candidates = append(candidates,
			filepath.Join(exeDir, binName),
			filepath.Join(exeDir, platDir, binName),
			filepath.Join(exeDir, "resources", platDir, binName),
			filepath.Join(exeDir, "resources", binName),
		)
	}

	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		dir := cwd
		for depth := 0; depth < 4; depth++ {
			candidates = append(candidates,
				filepath.Join(dir, "resources", platDir, binName),
				filepath.Join(dir, "resources", binName),
				filepath.Join(dir, "wememo", "resources", platDir, binName),
			)
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}

	if home := RealUserHome(); home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".wememo", "bin", binName),
			filepath.Join(home, ".local", "bin", binName),
		)
	}

	for _, c := range candidates {
		if IsExecutableFile(c) {
			return c
		}
	}

	if p, err := exec.LookPath(binName); err == nil && IsExecutableFile(p) {
		return p
	}
	return ""
}

// ProbeBinaryVersion executes binPath with args (default "--version") under a short timeout
// with hidden console window on Windows, returning trimmed stdout.
func ProbeBinaryVersion(ctx context.Context, binPath string, args ...string) string {
	if strings.TrimSpace(binPath) == "" {
		return ""
	}
	if len(args) == 0 {
		args = []string{"--version"}
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, binPath, args...)
	HideCmdWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// IsExecutableFile reports whether path exists, is not a directory, and has executable permission on Unix.
func IsExecutableFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return st.Mode().Perm()&0o111 != 0
}
