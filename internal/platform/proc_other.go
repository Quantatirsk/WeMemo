//go:build !linux

package platform

func linuxOpenDBDataRoots() []string {
	return nil
}
