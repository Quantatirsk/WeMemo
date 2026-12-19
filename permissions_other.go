//go:build !darwin && !windows && !linux

package main

import (
	"context"
	"os"
	"runtime"

	"wememo/internal/session"
)

func probeMacPermissions(_ *session.Controller, _ bool) MacPermissionsStatus {
	return MacPermissionsStatus{
		PlatformOS:      runtime.GOOS,
		Supported:       false,
		FullDiskAccess:  "not_applicable",
		IsRoot:          os.Geteuid() == 0,
		CanElevateInApp: os.Geteuid() == 0,
	}
}

func startFullDiskAccessGuide(_ *session.Controller, _ func(MacPermissionsStatus), _ func()) (func(), error) {
	return nil, nil
}

func revealCurrentApp() error  { return nil }
func relaunchCurrentApp() error { return nil }

func extractKeysPrivileged(ctx context.Context, ctrl *session.Controller) (KeyExtractActionResult, error) {
	return ctrl.ExtractKeysPrivileged(ctx, session.ElevationAdapter{TryInProcessFirst: true})
}
