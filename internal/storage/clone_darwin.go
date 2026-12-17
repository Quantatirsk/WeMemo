//go:build darwin

package storage

import (
	"errors"
	"os"
	"sync"

	"github.com/ebitengine/purego"
)

var (
	cloneOnce   sync.Once
	clonefileFn func(src, dst string, flags uint32) int32
	cloneInitOK bool
)

// TryCloneFile performs a zero-copy APFS copy-on-write clone via macOS clonefile(2) without cgo.
// Returns an error if unsupported on the filesystem so callers fall back to buffered copy.
func TryCloneFile(src, dst string, mode os.FileMode) error {
	cloneOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&clonefileFn, lib, "clonefile")
		cloneInitOK = true
	})
	if !cloneInitOK {
		return errors.New("clonefile unavailable")
	}
	_ = os.Remove(dst)
	if rc := clonefileFn(src, dst, 0); rc != 0 {
		return errors.New("clonefile failed")
	}
	if mode != 0 {
		_ = os.Chmod(dst, mode)
	}
	return nil
}
