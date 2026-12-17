//go:build windows

package platform

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// UserDocumentsDir resolves the current Windows user's Documents directory via
// KnownFolderPath(FOLDERID_Documents), honoring custom folder redirection (e.g. D:\Documents).
func UserDocumentsDir() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_Documents, 0); err == nil {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			return filepath.Clean(trimmed)
		}
	}
	return filepath.Join(RealUserHome(), "Documents")
}

// windowsRegistryDataRoots inspects read-only HKCU Tencent WXWorkLocal/WXWork registry
// entries in case the user relocated their data directory (e.g. to D:\WXWorkLocal_data).
func windowsRegistryDataRoots() []string {
	keys := []string{
		`Software\Tencent\WXWorkLocal`,
		`Software\Tencent\WXWork`,
	}
	valNames := []string{"DataLocationPath", "LocalDataPath", "UserDataPath"}
	var out []string
	for _, sub := range keys {
		k, err := registry.OpenKey(registry.CURRENT_USER, sub, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		for _, vn := range valNames {
			if raw, _, err := k.GetStringValue(vn); err == nil {
				p := strings.TrimSpace(raw)
				if p != "" && filepath.IsAbs(p) {
					cleaned := filepath.Clean(p)
					out = append(out, cleaned, filepath.Join(cleaned, "WXWorkLocal_data"))
				}
			}
		}
		_ = k.Close()
	}
	return out
}

// windowsRegistryInstallExe checks read-only HKCU/HKLM registry keys for a custom install path.
func windowsRegistryInstallExe() string {
	type regSpec struct {
		root   registry.Key
		sub    string
		values []string
		exe    string
	}
	specs := []regSpec{
		{registry.CURRENT_USER, `Software\Tencent\WXWorkLocal`, []string{"Executable", "InstallPath"}, "WXWorkLocal.exe"},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Tencent\WXWorkLocal`, []string{"InstallPath", "Executable"}, "WXWorkLocal.exe"},
		{registry.LOCAL_MACHINE, `SOFTWARE\Tencent\WXWorkLocal`, []string{"InstallPath", "Executable"}, "WXWorkLocal.exe"},
		{registry.CURRENT_USER, `Software\Tencent\WXWork`, []string{"Executable", "InstallPath"}, "WXWork.exe"},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Tencent\WXWork`, []string{"InstallPath", "Executable"}, "WXWork.exe"},
	}
	for _, sp := range specs {
		k, err := registry.OpenKey(sp.root, sp.sub, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		for _, vn := range sp.values {
			raw, _, err := k.GetStringValue(vn)
			if err != nil {
				continue
			}
			p := strings.TrimSpace(strings.Trim(raw, `"`))
			if p == "" {
				continue
			}
			if isFile(p) {
				_ = k.Close()
				return p
			}
			if cand := filepath.Join(p, sp.exe); isFile(cand) {
				_ = k.Close()
				return cand
			}
		}
		_ = k.Close()
	}
	return ""
}
