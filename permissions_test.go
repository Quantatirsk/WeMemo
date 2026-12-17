package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wememo/internal/platform"
)

func TestBuildMacOSAdminExtractScriptEscapesPathsAndPreservesUserEnv(t *testing.T) {
	script := buildMacOSAdminExtractScript(
		`/Applications/企微拾光.app/Contents/MacOS/企微拾光`,
		`/Users/alice/My "Data" 'Dir'`,
		`alice`,
		`501`,
		`20`,
		`/Users/alice`,
	)

	if !strings.Contains(script, `with administrator privileges`) {
		t.Fatalf("expected administrator privileges clause, got: %s", script)
	}
	if !strings.Contains(script, `SUDO_USER='alice'`) || !strings.Contains(script, `SUDO_UID='501'`) || !strings.Contains(script, `SUDO_GID='20'`) {
		t.Fatalf("expected SUDO_USER/UID/GID env vars in script, got: %s", script)
	}
	if !strings.Contains(script, `'/Applications/企微拾光.app/Contents/MacOS/企微拾光' --key-extract`) {
		t.Fatalf("expected quoted exePath and --key-extract, got: %s", script)
	}
	if !strings.Contains(script, `--source '/Users/alice/My \"Data\" '\\''Dir'\\'''`) {
		t.Fatalf("expected properly escaped sourceRoot in script, got: %s", script)
	}
}

func TestResolveMacAppBundlePath(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "企微拾光.app", "Contents", "MacOS")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	exe := filepath.Join(binDir, "企微拾光")
	if err := os.WriteFile(exe, []byte("stub"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := platform.ResolveMacAppBundlePath(exe)
	want := filepath.Join(tmp, "企微拾光.app")
	if got != want {
		t.Fatalf("ResolveMacAppBundlePath(%q) = %q, want %q", exe, got, want)
	}

	plainExe := filepath.Join(tmp, "wememo")
	if gotPlain := platform.ResolveMacAppBundlePath(plainExe); gotPlain != "" {
		t.Fatalf("expected empty bundle path for plain binary, got %q", gotPlain)
	}
}

func TestBuildWindowsElevatedPowerShellScript(t *testing.T) {
	ps := buildWindowsElevatedPowerShellScript(`C:\Users\Alice\AppData\Local\Programs\WeMemo\企微拾光.exe`, `D:\My 'Data'\WXWorkLocal`)
	if !strings.Contains(ps, `-Verb RunAs`) || !strings.Contains(ps, `'--key-extract'`) {
		t.Fatalf("expected RunAs elevation and --key-extract, got: %s", ps)
	}
	if !strings.Contains(ps, `'D:\My ''Data''\WXWorkLocal'`) {
		t.Fatalf("expected PowerShell-escaped single quotes, got: %s", ps)
	}
}

func TestBuildLinuxPkexecArgsAndClassifyProtection(t *testing.T) {
	args := buildLinuxPkexecArgs(`/opt/wememo/wememo`, `/home/u/data`, `u`, `1000`, `1000`, `/home/u`)
	joined := strings.Join(args, " ")
	for _, want := range []string{"env", "SUDO_USER=u", "SUDO_UID=1000", "SUDO_GID=1000", "HOME=/home/u", "/opt/wememo/wememo", "--key-extract", "--source /home/u/data"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in pkexec args, got: %v", want, args)
		}
	}

	kind, blocking, _ := classifyLinuxProtection(false, 1, false, false)
	if kind != "linux_yama" || !blocking {
		t.Fatalf("expected blocking linux_yama without pkexec, got (%q, %v)", kind, blocking)
	}
	kind2, blocking2, _ := classifyLinuxProtection(false, 1, true, false)
	if kind2 != "linux_yama" || blocking2 {
		t.Fatalf("expected non-blocking linux_yama with pkexec, got (%q, %v)", kind2, blocking2)
	}
	kind3, blocking3, _ := classifyLinuxProtection(false, 3, true, true)
	if kind3 != "linux_yama" || !blocking3 {
		t.Fatalf("expected blocking linux_yama when ptrace_scope=3, got (%q, %v)", kind3, blocking3)
	}
	kind4, blocking4, _ := classifyLinuxProtection(false, 1, false, true)
	if kind4 != "linux_uos" || !blocking4 {
		t.Fatalf("expected blocking linux_uos on UOS without pkexec, got (%q, %v)", kind4, blocking4)
	}
}
