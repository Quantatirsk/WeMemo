package storage

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ResolvePathWithSymlinks resolves symlinks across existing prefixes AND dangling leaf
// symlinks (up to 40 hops) so containment checks cannot be bypassed by uncreated target paths.
func ResolvePathWithSymlinks(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	cur := filepath.Clean(abs)
	var tail []string
	hops := 0

	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, filepath.Clean(resolved))
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...)), nil
		}
		if hops < 40 {
			if st, lerr := os.Lstat(cur); lerr == nil && st.Mode()&os.ModeSymlink != 0 {
				if linkTarget, rerr := os.Readlink(cur); rerr == nil {
					hops++
					if !filepath.IsAbs(linkTarget) {
						linkTarget = filepath.Join(filepath.Dir(cur), linkTarget)
					}
					cur = filepath.Clean(linkTarget)
					continue
				}
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, cur)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...)), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// IsWithinDir reports whether target resolves inside (or equal to) base, following symlinks
// including dangling leaf symlinks. Case-insensitive on macOS and Windows.
func IsWithinDir(base, target string) bool {
	if strings.TrimSpace(base) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	resBase, err1 := ResolvePathWithSymlinks(base)
	resTarget, err2 := ResolvePathWithSymlinks(target)
	if err1 != nil || err2 != nil {
		return false
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		resBase = strings.ToLower(resBase)
		resTarget = strings.ToLower(resTarget)
	}
	rel, err := filepath.Rel(resBase, resTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

// RejectProtectedRoots returns an error if targetDir resolves inside any protected WeCom source directory.
func RejectProtectedRoots(targetDir string, protectedRoots []string) error {
	for _, root := range protectedRoots {
		if root != "" && IsWithinDir(root, targetDir) {
			return errors.New("导出目录不能位于企微原始数据目录内部")
		}
	}
	return nil
}
