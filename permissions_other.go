//go:build !darwin && !windows && !linux

package main

import (
	"context"
	"os"
	"runtime"

	"wememo/internal/session"
)

func probeMacPermissions(_ bool) MacPermissionsStatus {
	return MacPermissionsStatus{
		PlatformOS:      runtime.GOOS,
		Supported:       false,
		FullDiskAccess:  "not_applicable",
		IsRoot:          os.Geteuid() == 0,
		CanElevateInApp: os.Geteuid() == 0,
	}
}

func startFullDiskAccessGuide(_ func(MacPermissionsStatus), _ func()) (func(), error) {
	return nil, nil
}

func revealCurrentApp() error {
	return nil
}

func relaunchCurrentApp() error {
	return nil
}

func extractKeysPrivileged(_ context.Context, sourceRoot string) (KeyExtractActionResult, error) {
	res := session.ExtractKeys(sourceRoot, "", 0, nil)
	return KeyExtractActionResult{
		OK:      res.OK,
		Matched: res.Matched,
		Total:   res.Total,
		Message: res.Message,
	}, nil
}
