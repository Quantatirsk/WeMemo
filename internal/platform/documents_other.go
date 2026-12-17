//go:build !windows

package platform

import "path/filepath"

// UserDocumentsDir returns the invoking user's Documents directory on non-Windows platforms.
func UserDocumentsDir() string {
	return filepath.Join(RealUserHome(), "Documents")
}

func windowsRegistryDataRoots() []string {
	return nil
}
