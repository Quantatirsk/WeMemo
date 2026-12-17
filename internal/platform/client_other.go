//go:build !darwin && !windows

package platform

import "errors"

// FindXingyunApp returns empty on platforms without a native Xingyun desktop client.
func FindXingyunApp() string {
	return ""
}

// DetectXingyunClient reports that no native Xingyun client is available on this OS.
func DetectXingyunClient() ClientStatus {
	return ClientStatus{
		State:     ClientNotInstalled,
		Installed: false,
		Message:   "当前系统未检测到三峡行云客户端，可打开离线副本或手动指定资料目录。",
	}
}

// LaunchXingyunApp is unsupported on platforms without a native Xingyun desktop client.
func LaunchXingyunApp(_ string) error {
	return errors.New("当前系统不支持直接启动三峡行云客户端。")
}
