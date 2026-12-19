package platform

import (
	"runtime"
	"testing"
)

func TestTotalPhysicalMemoryBytes(t *testing.T) {
	got := TotalPhysicalMemoryBytes()
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		if got < 512<<20 {
			t.Fatalf("expected >= 512 MiB physical memory on %s, got %d", runtime.GOOS, got)
		}
	}
}
