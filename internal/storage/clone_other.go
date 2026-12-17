//go:build !darwin

package storage

import (
	"errors"
	"os"
)

var errCloneUnsupported = errors.New("clonefile unsupported on this OS")

// TryCloneFile is unsupported on non-macOS systems; callers fall back to buffered copy.
func TryCloneFile(_, _ string, _ os.FileMode) error {
	return errCloneUnsupported
}
