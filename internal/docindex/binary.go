package docindex

import (
	"context"

	"wememo/internal/platform"
)

// ResolveAnydocBinary locates the bundled or installed wememo-anydoc CLI binary.
func ResolveAnydocBinary() string {
	return platform.ResolveBundledBinary("wememo-anydoc", "WEMEMO_ANYDOC_BIN")
}

// ProbeAnydocVersion returns the version string from `wememo-anydoc --version`.
func ProbeAnydocVersion(ctx context.Context, binPath string) string {
	return platform.ProbeBinaryVersion(ctx, binPath, "--version")
}
