//go:build !darwin && !windows && !linux

package crypto

import (
	"os"

	"wememo/internal/platform"
)

// RunDoctor summarizes database format and cached key status on POSIX systems without a native client.
func RunDoctor(dbPaths []string, _ int) DoctorReport {
	cached := LoadMatchingContexts(dbPaths)
	checks := buildDBChecks(dbPaths, cached)
	return DoctorReport{
		Platform:     platform.PlatformLabel(),
		KeyStorePath: KeyStorePath(),
		IsRoot:       os.Geteuid() == 0,
		Databases:    checks,
		Advice:       "可直接读取明文库、离线副本或已缓存密钥的加密库。",
	}
}

// LocalSession resolves verified cached keys on platforms without a native Xingyun desktop client.
func LocalSession(dbPaths []string, _ int, _ func() error) (map[string]DBKey, string) {
	found := LoadMatchingContexts(dbPaths)
	if len(found) == len(dbPaths) {
		return found, ""
	}
	return found, "P0　当前平台仅使用已校验的本地密钥缓存，未匹配的加密库将暂不可读。"
}
