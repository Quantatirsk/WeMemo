package kg

import (
	"context"

	"wememo/internal/platform"
)

func resolveRelateBinary() string {
	return platform.ResolveBundledBinary("relate", "WEMEMO_RELATE_BIN")
}

func probeRelateVersion(ctx context.Context, binPath string) string {
	return platform.ProbeBinaryVersion(ctx, binPath, "--version")
}
