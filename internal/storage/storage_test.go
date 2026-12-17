package storage

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestIsWithinDirIncludingDanglingSymlink(t *testing.T) {
	tmp := t.TempDir()
	container := filepath.Join(tmp, "container")
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(container, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}

	if !IsWithinDir(container, container) {
		t.Fatal("directory must be within itself")
	}
	if !IsWithinDir(container, filepath.Join(container, "sub", "uncreated")) {
		t.Fatal("uncreated child must be within container")
	}
	if IsWithinDir(container, outside) {
		t.Fatal("outside must not be within container")
	}

	// Dangling symlink pointing INTO container must still be detected as inside container!
	danglingLink := filepath.Join(outside, "escape-link")
	if err := os.Symlink(filepath.Join(container, "not-yet-created"), danglingLink); err != nil {
		t.Fatal(err)
	}
	if !IsWithinDir(container, danglingLink) {
		t.Fatal("dangling symlink targeting inside container must be caught by IsWithinDir")
	}
}

func TestWriteFileAtomicAndCloneOrCopyAtomic(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "a.bin")
	payload := bytes.Repeat([]byte("wememo-storage-test"), 2048)

	if err := WriteFileAtomic(src, payload, 0o600); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	dst := filepath.Join(tmp, "nested", "b.bin")
	if err := CloneOrCopyAtomic(context.Background(), src, dst, 0o600); err != nil {
		t.Fatalf("CloneOrCopyAtomic: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read dst: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("copied bytes mismatch: len=%d want %d", len(got), len(payload))
	}
}

func TestOpenReadOnlySQLiteAndBoundedSchemaCache(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "sample.sqlite")
	rw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rw.Exec(`CREATE TABLE MESSAGES (lid INTEGER PRIMARY KEY, body TEXT);`); err != nil {
		t.Fatal(err)
	}
	_ = rw.Close()

	ro, err := OpenReadOnlySQLite(context.Background(), dbPath, 4, 2)
	if err != nil {
		t.Fatalf("OpenReadOnlySQLite: %v", err)
	}
	defer func() {
		EvictSchemaCache(ro)
		_ = ro.Close()
	}()

	if !TableExists(ro, "MESSAGES") || TableExists(ro, "NO_SUCH") {
		t.Fatal("TableExists mismatch")
	}
	if !ColumnExists(ro, "MESSAGES", "body") || !ColumnExists(ro, "MESSAGES", "BODY") || ColumnExists(ro, "MESSAGES", "missing") {
		t.Fatal("ColumnExists mismatch")
	}

	EvictSchemaCache(ro)
	schemaCacheMu.RLock()
	_, stillPresent := schemaCacheMap[ro]
	schemaCacheMu.RUnlock()
	if stillPresent {
		t.Fatal("EvictSchemaCache did not remove handle")
	}
}
