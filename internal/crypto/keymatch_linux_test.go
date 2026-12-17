package crypto

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseLinuxMapsFilteringAndPriority(t *testing.T) {
	sample := strings.Join([]string{
		"00400000-00450000 r-xp 00000000 08:01 100 /usr/bin/wxwork",
		"00650000-00660000 rw-p 00050000 08:01 100 /opt/My App/libwx.so",
		"01000000-01020000 rw-p 00000000 00:00 0   [heap]",
		"7f000000-7f010000 rw-s 00000000 00:05 200 /dev/shm/ipc",
		"7f020000-7f040000 rw-p 00000000 00:00 0",
		"7f050000-7f060000 rw-p 00000000 00:00 0   /dev/dri/card0",
		"7fff0000-7fff2000 rw-p 00000000 00:00 0   [stack]",
		"7fff3000-7fff4000 r--p 00000000 00:00 0   [vvar]",
		"7fff4000-7fff5000 r-xp 00000000 00:00 0   [vdso]",
	}, "\n")

	regs := parseLinuxMaps(strings.NewReader(sample))
	if len(regs) != 4 {
		t.Fatalf("expected 4 RW private regions, got %d: %+v", len(regs), regs)
	}
	if regs[0].Pathname != "[heap]" || regs[0].Priority != 0 {
		t.Fatalf("expected [heap] first, got %+v", regs[0])
	}
	if regs[1].Pathname != "" || regs[1].Priority != 1 {
		t.Fatalf("expected anonymous mapping second, got %+v", regs[1])
	}
	if regs[2].Pathname != "[stack]" || regs[2].Priority != 2 {
		t.Fatalf("expected [stack] third, got %+v", regs[2])
	}
	if regs[3].Pathname != "/opt/My App/libwx.so" || regs[3].Priority != 3 {
		t.Fatalf("expected file-backed RW fourth with space preserved, got %+v", regs[3])
	}
}

func TestScanLinuxMemReaderBoundaryOverlap(t *testing.T) {
	tmp := t.TempDir()
	key := []byte("L1N2U3X4A5R6M64!")
	ctx := DBKey{Alg: "local", Key: key}
	plainBytes := createPlainTestSQLite(t, filepath.Join(tmp, "seed.sqlite"), 10)
	ep, err := EncryptPage(ctx, 1, plainBytes[:4096])
	if err != nil {
		t.Fatalf("EncryptPage: %v", err)
	}
	encPath := filepath.Join(tmp, "Info.db")
	if err := os.WriteFile(encPath, ep, 0o600); err != nil {
		t.Fatalf("write enc: %v", err)
	}
	head, _ := ReadFirst(encPath, 144)

	// Construct a 2048-byte memory image where the key struct straddles a 1024-byte chunk edge.
	const chunkSize = 1024
	mem := bytes.Repeat([]byte{0xAA}, 2048)
	var keyStruct bytes.Buffer
	keyStruct.Write([]byte{1, 0, 0, 0, 1, 0, 0, 0, 2, 0, 0, 0})
	keyStruct.Write(key)
	keyStruct.Write(bytes.Repeat([]byte{0x00}, 8)) // ARM64 8-byte alignment
	keyStruct.Write(key)
	copy(mem[chunkSize-20:], keyStruct.Bytes())

	regs := []linuxMemRegion{{Start: 0, End: uint64(len(mem)), Perms: "rw-p"}}
	found, scanned, err := scanLinuxMemReaderChunked(bytes.NewReader(mem), regs, map[string][]byte{encPath: head}, chunkSize, nil)
	if err != nil {
		t.Fatalf("scanLinuxMemReaderChunked: %v", err)
	}
	if scanned == 0 {
		t.Fatalf("expected non-zero scanned bytes")
	}
	got, ok := found[encPath]
	if !ok || got.Alg != "local" || !bytes.Equal(got.Key, key) {
		t.Fatalf("expected boundary-straddling key match, got ok=%v %+v", ok, got)
	}
}

func TestFindLinuxClientsAndFakeProcMemoryScan(t *testing.T) {
	tmp := t.TempDir()
	procRoot := filepath.Join(tmp, "proc")
	dataDir := filepath.Join(tmp, "WXWorkLocal_data", "Profiles", "abc123", "Messages1")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}

	key := []byte("S4A5S6K7E8Y90123")
	ctx := DBKey{Alg: "saas", Key: key}
	plainBytes := createPlainTestSQLite(t, filepath.Join(tmp, "seed.sqlite"), 8)
	ep, err := EncryptPage(ctx, 1, plainBytes[:4096])
	if err != nil {
		t.Fatalf("EncryptPage: %v", err)
	}
	infoDB := filepath.Join(dataDir, "Info.db")
	if err := os.WriteFile(infoDB, ep, 0o600); err != nil {
		t.Fatalf("write Info.db: %v", err)
	}
	head, _ := ReadFirst(infoDB, 144)

	// Fake PID 1001: matches by process name only (lower priority).
	pid1001 := filepath.Join(procRoot, "1001")
	_ = os.MkdirAll(filepath.Join(pid1001, "fd"), 0o755)
	_ = os.WriteFile(filepath.Join(pid1001, "comm"), []byte("WXWorkLocal\n"), 0o644)

	// Fake PID 2002: obscure custom name, but holds an open fd to Info.db (highest priority!).
	pid2002 := filepath.Join(procRoot, "2002")
	_ = os.MkdirAll(filepath.Join(pid2002, "fd"), 0o755)
	_ = os.WriteFile(filepath.Join(pid2002, "comm"), []byte("custom_uos_im\n"), 0o644)
	if err := os.Symlink(infoDB, filepath.Join(pid2002, "fd", "7")); err != nil {
		t.Fatalf("symlink fd: %v", err)
	}

	// Fake PID 3003: our own collector name (must be skipped).
	pid3003 := filepath.Join(procRoot, "3003")
	_ = os.MkdirAll(filepath.Join(pid3003, "fd"), 0o755)
	_ = os.WriteFile(filepath.Join(pid3003, "comm"), []byte("wememo-collector\n"), 0o644)
	_ = os.Symlink(infoDB, filepath.Join(pid3003, "fd", "3"))

	// Build fake /proc/2002/mem and /proc/2002/maps
	memBuf := bytes.Repeat([]byte{0x11}, 4096)
	var ks bytes.Buffer
	ks.Write([]byte{1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0}) // algByte=1 -> saas
	ks.Write(key)
	ks.Write(bytes.Repeat([]byte{0x00}, 4))
	ks.Write(key)
	copy(memBuf[512:], ks.Bytes())
	if err := os.WriteFile(filepath.Join(pid2002, "mem"), memBuf, 0o600); err != nil {
		t.Fatalf("write fake mem: %v", err)
	}
	mapsText := fmt.Sprintf("00000000-%08x rw-p 00000000 00:00 0 [heap]\n", len(memBuf))
	if err := os.WriteFile(filepath.Join(pid2002, "maps"), []byte(mapsText), 0o644); err != nil {
		t.Fatalf("write fake maps: %v", err)
	}

	cands := findLinuxClients(procRoot, []string{infoDB}, 0)
	if len(cands) != 2 {
		t.Fatalf("expected 2 candidates (excluding self-named collector), got %d: %+v", len(cands), cands)
	}
	if cands[0].PID != 2002 || cands[0].Reason != "open_fd" {
		t.Fatalf("expected open_fd PID 2002 first, got %+v", cands[0])
	}
	if cands[1].PID != 1001 || cands[1].Reason != "name_match" {
		t.Fatalf("expected name_match PID 1001 second, got %+v", cands[1])
	}

	// Verify explicit PID override selects only requested PID.
	explicit := findLinuxClients(procRoot, []string{infoDB}, 1001)
	if len(explicit) != 1 || explicit[0].PID != 1001 || explicit[0].Reason != "explicit" {
		t.Fatalf("explicit PID override mismatch: %+v", explicit)
	}

	// End-to-end scan against fake /proc/2002/{maps,mem}.
	matched, scanned, err := scanLinuxProcessMemory(procRoot, 2002, map[string][]byte{infoDB: head}, nil)
	if err != nil {
		t.Fatalf("scanLinuxProcessMemory: %v", err)
	}
	if scanned != int64(len(memBuf)) {
		t.Fatalf("expected scanned=%d, got %d", len(memBuf), scanned)
	}
	got, ok := matched[infoDB]
	if !ok || got.Alg != "saas" || !bytes.Equal(got.Key, key) {
		t.Fatalf("fake proc scan failed: ok=%v got=%+v", ok, got)
	}
}
