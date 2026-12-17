package crypto

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestSM4StandardVector(t *testing.T) {
	key, _ := hex.DecodeString("0123456789abcdeffedcba9876543210")
	plain, _ := hex.DecodeString("0123456789abcdeffedcba9876543210")
	want, _ := hex.DecodeString("681edf34d206965e86b3e94f536e4246")

	blk, err := NewSM4Cipher(key)
	if err != nil {
		t.Fatalf("NewSM4Cipher: %v", err)
	}
	got := make([]byte, 16)
	blk.Encrypt(got, plain)
	if !bytes.Equal(got, want) {
		t.Fatalf("SM4 encrypt mismatch: got %x want %x", got, want)
	}
	dec := make([]byte, 16)
	blk.Decrypt(dec, got)
	if !bytes.Equal(dec, plain) {
		t.Fatalf("SM4 decrypt mismatch: got %x want %x", dec, plain)
	}

	// Official GB/T 32907-2016 1,000,000-iteration test vector
	want1M, _ := hex.DecodeString("595298c7c6fd271f0402f804c33d3f66")
	buf := make([]byte, 16)
	copy(buf, plain)
	for i := 0; i < 1_000_000; i++ {
		blk.Encrypt(buf, buf)
	}
	if !bytes.Equal(buf, want1M) {
		t.Fatalf("SM4 1M-round mismatch: got %x want %x", buf, want1M)
	}
}

func TestDBKeyRedactsLogs(t *testing.T) {
	rawKey := []byte("0123456789abcdef")
	k := DBKey{Alg: "local", Key: rawKey}
	hexKey := hex.EncodeToString(rawKey)
	for _, s := range []string{fmt.Sprintf("%v", k), fmt.Sprintf("%+v", k), fmt.Sprintf("%#v", k)} {
		if strings.Contains(s, hexKey) || strings.Contains(s, string(rawKey)) {
			t.Fatalf("DBKey leaked key material in formatted output: %s", s)
		}
	}
}

type walFrameSpec struct {
	pageNo      int
	payload     []byte
	commitPages int // > 0 on last frame of a committed transaction
}

func buildSyntheticWALFromFrames(pageSize int, salt [8]byte, frames []walFrameSpec) []byte {
	var hdr [32]byte
	// Magic: 0x377f0682 (little-endian checksums)
	hdr[0], hdr[1], hdr[2], hdr[3] = 0x37, 0x7f, 0x06, 0x82
	binary.BigEndian.PutUint32(hdr[4:8], 3007000)
	binary.BigEndian.PutUint32(hdr[8:12], uint32(pageSize))
	binary.BigEndian.PutUint32(hdr[12:16], 1)
	copy(hdr[16:24], salt[:])

	s1, s2 := updateWALChecksum(0, 0, hdr[:24], true)
	binary.BigEndian.PutUint32(hdr[24:28], s1)
	binary.BigEndian.PutUint32(hdr[28:32], s2)

	var out bytes.Buffer
	out.Write(hdr[:])

	for _, fr := range frames {
		var fh [24]byte
		binary.BigEndian.PutUint32(fh[0:4], uint32(fr.pageNo))
		binary.BigEndian.PutUint32(fh[4:8], uint32(fr.commitPages))
		copy(fh[8:16], salt[:])
		s1, s2 = updateWALChecksum(s1, s2, fh[:8], true)
		s1, s2 = updateWALChecksum(s1, s2, fr.payload, true)
		binary.BigEndian.PutUint32(fh[16:20], s1)
		binary.BigEndian.PutUint32(fh[20:24], s2)
		out.Write(fh[:])
		out.Write(fr.payload)
	}
	return out.Bytes()
}

func createPlainTestSQLite(t *testing.T, path string, rowCount int) []byte {
	t.Helper()
	_ = os.Remove(path)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("open plain sqlite: %v", err)
	}
	_, err = db.Exec(`
		PRAGMA page_size = 4096;
		CREATE TABLE conversation(rid INTEGER PRIMARY KEY, name TEXT, conversationtype INTEGER);
		CREATE TABLE message(lid INTEGER PRIMARY KEY, conv_id INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, seq INTEGER, content TEXT);
		INSERT INTO conversation VALUES(100, '测试群聊', 1);
	`)
	if err != nil {
		t.Fatalf("init plain sqlite: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	stmt, err := tx.Prepare(`INSERT INTO message VALUES(?, 100, 200, 2, ?, ?, ?)`)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	pad := strings.Repeat("X", 180)
	for i := 1; i <= rowCount; i++ {
		if _, err := stmt.Exec(i, 1735689600+i, i, fmt.Sprintf("msg-%04d-%s", i, pad)); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	db.Close()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read plain sqlite: %v", err)
	}
	return raw
}

func singleThreadDecryptForTest(t *testing.T, srcPath string, key *DBKey) []byte {
	t.Helper()
	const pageSize = 4096
	base, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read base: %v", err)
	}
	isPlain := bytes.Equal(base[:16], SQLiteHeader)
	walPages, walSize, err := ParseWALFrames(srcPath, pageSize)
	if err != nil {
		t.Fatalf("ParseWALFrames: %v", err)
	}
	totalPages := walSize
	if totalPages == 0 {
		totalPages = len(base) / pageSize
	}
	var out bytes.Buffer
	for p := 1; p <= totalPages; p++ {
		var raw []byte
		if wp, ok := walPages[p]; ok {
			raw = wp
		} else {
			raw = base[(p-1)*pageSize : p*pageSize]
		}
		var plain []byte
		if isPlain {
			plain = append([]byte(nil), raw...)
		} else {
			plain, err = DecryptPage(key, p, raw)
			if err != nil {
				t.Fatalf("DecryptPage %d: %v", p, err)
			}
		}
		if p == 1 {
			plain[18] = 0x01
			plain[19] = 0x01
		}
		out.Write(plain)
	}
	return out.Bytes()
}

func fileSHA256AndModTime(t *testing.T, path string) ([32]byte, time.Time) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return sha256.Sum256(data), st.ModTime()
}

func TestParallelDecryptMatchesSingleThreadByteForByte(t *testing.T) {
	const pageSize = 4096

	cases := []struct {
		name string
		key  *DBKey
	}{
		{name: "sm4_local", key: &DBKey{Alg: "local", Key: []byte("0123456789abcdef")}},
		{name: "aes_saas", key: &DBKey{Alg: "saas", Key: []byte("abcdef0123456789")}},
		{name: "plaintext", key: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			plainBytes := createPlainTestSQLite(t, filepath.Join(tmp, "orig.sqlite"), 600)
			// Mark WAL flags in page 1 to verify DecryptToFileParallel clears them.
			plainBytes[18] = 0x02
			plainBytes[19] = 0x02

			numPages := len(plainBytes) / pageSize
			if numPages < 10 {
				t.Fatalf("expected >= 10 pages for parallel test, got %d", numPages)
			}

			pages := make([][]byte, numPages)
			for p := 1; p <= numPages; p++ {
				pg := plainBytes[(p-1)*pageSize : p*pageSize]
				if tc.key == nil {
					pages[p-1] = append([]byte(nil), pg...)
				} else {
					ep, err := EncryptPage(*tc.key, p, pg)
					if err != nil {
						t.Fatalf("EncryptPage %d: %v", p, err)
					}
					pages[p-1] = ep
				}
			}

			// Corrupt page 2 and page 5 on disk; supply valid pages via WAL!
			srcPath := filepath.Join(tmp, "Info.db")
			var diskBuf bytes.Buffer
			for i := 0; i < numPages; i++ {
				if i == 1 || i == 4 {
					diskBuf.Write(bytes.Repeat([]byte{0xEE}, pageSize))
				} else {
					diskBuf.Write(pages[i])
				}
			}
			if err := os.WriteFile(srcPath, diskBuf.Bytes(), 0o600); err != nil {
				t.Fatalf("write src: %v", err)
			}

			salt := [8]byte{1, 2, 3, 4, 5, 6, 7, 8}
			wal := buildSyntheticWALFromFrames(pageSize, salt, []walFrameSpec{
				{pageNo: 2, payload: pages[1], commitPages: 0},
				{pageNo: 5, payload: pages[4], commitPages: numPages},
			})
			walPath := srcPath + "-wal"
			if err := os.WriteFile(walPath, wal, 0o600); err != nil {
				t.Fatalf("write wal: %v", err)
			}

			srcHashBefore, srcModBefore := fileSHA256AndModTime(t, srcPath)
			walHashBefore, walModBefore := fileSHA256AndModTime(t, walPath)

			dstPath := filepath.Join(tmp, "mirror", "info.sqlite")
			if err := DecryptToFileParallel(srcPath, dstPath, tc.key); err != nil {
				t.Fatalf("DecryptToFileParallel: %v", err)
			}

			want := singleThreadDecryptForTest(t, srcPath, tc.key)
			got, err := os.ReadFile(dstPath)
			if err != nil {
				t.Fatalf("read dst: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("parallel decrypt output differs from single-thread output (got %dB want %dB)", len(got), len(want))
			}

			// Check private permissions and cleared WAL flags.
			st, err := os.Stat(dstPath)
			if err != nil {
				t.Fatalf("stat dst: %v", err)
			}
			if st.Mode().Perm()&0o077 != 0 {
				t.Fatalf("expected 0600 permissions on mirror, got %o", st.Mode().Perm())
			}
			if got[18] != 0x01 || got[19] != 0x01 {
				t.Fatalf("expected WAL flags cleared to 1/1, got %d/%d", got[18], got[19])
			}

			// Open read-only with modernc.org/sqlite and query rows.
			db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dstPath)+"?mode=ro&_pragma=query_only(ON)")
			if err != nil {
				t.Fatalf("open mirror: %v", err)
			}
			defer db.Close()
			var cnt int
			if err := db.QueryRow("SELECT COUNT(*) FROM message").Scan(&cnt); err != nil {
				t.Fatalf("count message: %v", err)
			}
			if cnt != 600 {
				t.Fatalf("expected 600 messages, got %d", cnt)
			}

			// Verify source files were NOT modified (SHA-256 and mtime untouched).
			srcHashAfter, srcModAfter := fileSHA256AndModTime(t, srcPath)
			walHashAfter, walModAfter := fileSHA256AndModTime(t, walPath)
			if srcHashAfter != srcHashBefore || !srcModAfter.Equal(srcModBefore) {
				t.Fatalf("source DB was modified!")
			}
			if walHashAfter != walHashBefore || !walModAfter.Equal(walModBefore) {
				t.Fatalf("source WAL was modified!")
			}
		})
	}
}

func TestPatchMirrorFromWALIncrementalAndResetDetection(t *testing.T) {
	const pageSize = 4096
	tmp := t.TempDir()
	key := DBKey{Alg: "local", Key: []byte("K0123456789abcde")}

	// Create version 1 DB (100 rows) and version 2 DB (150 rows, mutating some pages and possibly adding pages).
	v1Path := filepath.Join(tmp, "v1.sqlite")
	v1Plain := createPlainTestSQLite(t, v1Path, 100)

	// Open v1 and insert 50 more rows in-place so diff pages are realistic SQLite page mutations.
	dbW, err := sql.Open("sqlite", "file:"+filepath.ToSlash(v1Path))
	if err != nil {
		t.Fatalf("open v1 for update: %v", err)
	}
	tx, _ := dbW.Begin()
	stmt, _ := tx.Prepare(`INSERT INTO message VALUES(?, 100, 200, 2, ?, ?, ?)`)
	pad := strings.Repeat("Y", 180)
	for i := 101; i <= 150; i++ {
		if _, err := stmt.Exec(i, 1735689600+i, i, fmt.Sprintf("msg-%04d-%s", i, pad)); err != nil {
			t.Fatalf("insert v2 row %d: %v", i, err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit v2: %v", err)
	}
	dbW.Close()

	v2Plain, err := os.ReadFile(v1Path)
	if err != nil {
		t.Fatalf("read v2: %v", err)
	}

	v1Pages := len(v1Plain) / pageSize
	v2Pages := len(v2Plain) / pageSize

	// Write encrypted v1 as base Info.db
	srcPath := filepath.Join(tmp, "Info.db")
	var baseBuf bytes.Buffer
	for p := 1; p <= v1Pages; p++ {
		ep, err := EncryptPage(key, p, v1Plain[(p-1)*pageSize:p*pageSize])
		if err != nil {
			t.Fatalf("encrypt v1 page %d: %v", p, err)
		}
		baseBuf.Write(ep)
	}
	if err := os.WriteFile(srcPath, baseBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write base Info.db: %v", err)
	}

	// Build initial mirror from v1 (no WAL yet).
	mirrorPath := filepath.Join(tmp, "mirror.sqlite")
	info, err := DecryptToFileParallelWithInfo(srcPath, mirrorPath, &key)
	if err != nil {
		t.Fatalf("initial decrypt: %v", err)
	}
	if info.WALCommittedOffset != 0 {
		t.Fatalf("expected WALCommittedOffset=0 without WAL, got %d", info.WALCommittedOffset)
	}

	// Collect dirty pages between v1 and v2.
	var dirtyFrames []walFrameSpec
	for p := 1; p <= v2Pages; p++ {
		pg2 := v2Plain[(p-1)*pageSize : p*pageSize]
		if p <= v1Pages && bytes.Equal(pg2, v1Plain[(p-1)*pageSize:p*pageSize]) {
			continue
		}
		ep, err := EncryptPage(key, p, pg2)
		if err != nil {
			t.Fatalf("encrypt dirty page %d: %v", p, err)
		}
		dirtyFrames = append(dirtyFrames, walFrameSpec{pageNo: p, payload: ep})
	}
	if len(dirtyFrames) < 2 {
		t.Fatalf("expected >= 2 dirty pages, got %d", len(dirtyFrames))
	}

	// First write an UNCOMMITTED WAL (commitPages=0 on all frames).
	salt1 := [8]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88}
	walPath := srcPath + "-wal"
	uncommittedWAL := buildSyntheticWALFromFrames(pageSize, salt1, dirtyFrames[:len(dirtyFrames)-1])
	if err := os.WriteFile(walPath, uncommittedWAL, 0o600); err != nil {
		t.Fatalf("write uncommitted wal: %v", err)
	}
	offAfterUncommitted, patched, needRebuild, err := PatchMirrorFromWAL(walPath, mirrorPath, &key, pageSize, 0)
	if err != nil || needRebuild || patched != 0 || offAfterUncommitted != 32 {
		t.Fatalf("uncommitted WAL: off=%d patched=%d rebuild=%v err=%v", offAfterUncommitted, patched, needRebuild, err)
	}

	// Now commit the transaction by writing the full set with commitPages=v2Pages on the last frame.
	dirtyFrames[len(dirtyFrames)-1].commitPages = v2Pages
	committedWAL := buildSyntheticWALFromFrames(pageSize, salt1, dirtyFrames)
	if err := os.WriteFile(walPath, committedWAL, 0o600); err != nil {
		t.Fatalf("write committed wal: %v", err)
	}

	srcHashBefore, srcModBefore := fileSHA256AndModTime(t, srcPath)
	walHashBefore, walModBefore := fileSHA256AndModTime(t, walPath)

	newOff, patched, needRebuild, err := PatchMirrorFromWAL(walPath, mirrorPath, &key, pageSize, offAfterUncommitted)
	if err != nil {
		t.Fatalf("PatchMirrorFromWAL: %v", err)
	}
	if needRebuild {
		t.Fatal("unexpected needFullRebuild on normal WAL growth")
	}
	if patched != len(dirtyFrames) {
		t.Fatalf("expected %d patched pages, got %d", len(dirtyFrames), patched)
	}
	if newOff != int64(len(committedWAL)) {
		t.Fatalf("expected newOff=%d, got %d", len(committedWAL), newOff)
	}

	// Verify mirror now has all 150 rows!
	dbM, err := sql.Open("sqlite", "file:"+filepath.ToSlash(mirrorPath)+"?mode=ro&_pragma=query_only(ON)")
	if err != nil {
		t.Fatalf("open patched mirror: %v", err)
	}
	var cnt int
	if err := dbM.QueryRow("SELECT COUNT(*) FROM message").Scan(&cnt); err != nil {
		t.Fatalf("query patched mirror: %v", err)
	}
	dbM.Close()
	if cnt != 150 {
		t.Fatalf("expected 150 rows after incremental WAL patch, got %d", cnt)
	}

	// Verify source files remained completely untouched!
	srcHashAfter, srcModAfter := fileSHA256AndModTime(t, srcPath)
	walHashAfter, walModAfter := fileSHA256AndModTime(t, walPath)
	if srcHashAfter != srcHashBefore || !srcModAfter.Equal(srcModBefore) {
		t.Fatal("source base DB was modified during WAL patch")
	}
	if walHashAfter != walHashBefore || !walModAfter.Equal(walModBefore) {
		t.Fatal("source WAL was modified during WAL patch")
	}

	// Case A: WAL salt changed (checkpoint reset) -> must set needFullRebuild = true.
	salt2 := [8]byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF, 0x01, 0x02}
	resetWAL := buildSyntheticWALFromFrames(pageSize, salt2, dirtyFrames)
	if err := os.WriteFile(walPath, resetWAL, 0o600); err != nil {
		t.Fatalf("write reset wal: %v", err)
	}
	_, _, needRebuild, err = PatchMirrorFromWALWithSalt(
		walPath, mirrorPath, &key, pageSize, newOff,
		binary.BigEndian.Uint32(salt1[0:4]), binary.BigEndian.Uint32(salt1[4:8]), true,
	)
	if err != nil || !needRebuild {
		t.Fatalf("expected needFullRebuild=true on salt change, got rebuild=%v err=%v", needRebuild, err)
	}

	// Case B: WAL shrank (truncated after checkpoint) -> must set needFullRebuild = true.
	if err := os.WriteFile(walPath, resetWAL[:32], 0o600); err != nil {
		t.Fatalf("truncate wal: %v", err)
	}
	_, _, needRebuild, err = PatchMirrorFromWAL(walPath, mirrorPath, &key, pageSize, newOff)
	if err != nil || !needRebuild {
		t.Fatalf("expected needFullRebuild=true on WAL shrink, got rebuild=%v err=%v", needRebuild, err)
	}
}

func TestPatchMirrorFromWALSecondTransactionAppendFromOffset(t *testing.T) {
	const pageSize = 4096
	tmp := t.TempDir()
	key := DBKey{Alg: "local", Key: []byte("M0123456789abcde")}

	seedPath := filepath.Join(tmp, "seed.sqlite")
	v1Plain := createPlainTestSQLite(t, seedPath, 60)

	// Base Info.db = v1
	srcPath := filepath.Join(tmp, "Info.db")
	v1Pages := len(v1Plain) / pageSize
	var baseBuf bytes.Buffer
	for p := 1; p <= v1Pages; p++ {
		ep, err := EncryptPage(key, p, v1Plain[(p-1)*pageSize:p*pageSize])
		if err != nil {
			t.Fatalf("encrypt v1 p=%d: %v", p, err)
		}
		baseBuf.Write(ep)
	}
	if err := os.WriteFile(srcPath, baseBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write base: %v", err)
	}

	// Produce v2 (80 rows)
	appendRows := func(from, to int) []byte {
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(seedPath))
		if err != nil {
			t.Fatalf("open seed: %v", err)
		}
		tx, _ := db.Begin()
		stmt, _ := tx.Prepare(`INSERT INTO message VALUES(?, 100, 200, 2, ?, ?, ?)`)
		for i := from; i <= to; i++ {
			if _, err := stmt.Exec(i, 1735689600+i, i, fmt.Sprintf("msg-%04d-%s", i, strings.Repeat("Z", 180))); err != nil {
				t.Fatalf("insert %d: %v", i, err)
			}
		}
		stmt.Close()
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit: %v", err)
		}
		db.Close()
		raw, err := os.ReadFile(seedPath)
		if err != nil {
			t.Fatalf("read seed: %v", err)
		}
		return raw
	}

	diffFrames := func(prev, next []byte) []walFrameSpec {
		prevPages := len(prev) / pageSize
		nextPages := len(next) / pageSize
		var frames []walFrameSpec
		for p := 1; p <= nextPages; p++ {
			pg := next[(p-1)*pageSize : p*pageSize]
			if p <= prevPages && bytes.Equal(pg, prev[(p-1)*pageSize:p*pageSize]) {
				continue
			}
			ep, err := EncryptPage(key, p, pg)
			if err != nil {
				t.Fatalf("encrypt diff p=%d: %v", p, err)
			}
			frames = append(frames, walFrameSpec{pageNo: p, payload: ep})
		}
		frames[len(frames)-1].commitPages = nextPages
		return frames
	}

	v2Plain := appendRows(61, 80)
	tx1Frames := diffFrames(v1Plain, v2Plain)

	salt := [8]byte{0x41, 0x42, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48}
	walPath := srcPath + "-wal"
	walTx1 := buildSyntheticWALFromFrames(pageSize, salt, tx1Frames)
	if err := os.WriteFile(walPath, walTx1, 0o600); err != nil {
		t.Fatalf("write walTx1: %v", err)
	}

	// Build initial mirror with Tx1 already in WAL -> walOffset > 32!
	mirrorPath := filepath.Join(tmp, "mirror.sqlite")
	info, err := DecryptToFileParallelWithInfo(srcPath, mirrorPath, &key)
	if err != nil {
		t.Fatalf("initial build: %v", err)
	}
	if info.WALCommittedOffset != int64(len(walTx1)) || info.WALCommittedOffset <= 32 {
		t.Fatalf("expected WALCommittedOffset=%d (>32), got %d", len(walTx1), info.WALCommittedOffset)
	}

	// Now produce v3 (100 rows) and append Tx2 to the SAME WAL with the SAME salt!
	v3Plain := appendRows(81, 100)
	tx2Frames := diffFrames(v2Plain, v3Plain)
	allFrames := append(append([]walFrameSpec(nil), tx1Frames...), tx2Frames...)
	walTx12 := buildSyntheticWALFromFrames(pageSize, salt, allFrames)
	if err := os.WriteFile(walPath, walTx12, 0o600); err != nil {
		t.Fatalf("write walTx12: %v", err)
	}

	// Patch ONLY from info.WALCommittedOffset (>32) -> must pick up ONLY tx2Frames!
	newOff, patched, needRebuild, err := PatchMirrorFromWALWithSalt(
		walPath, mirrorPath, &key, pageSize, info.WALCommittedOffset,
		info.WALSalt1, info.WALSalt2, info.HasWAL,
	)
	if err != nil || needRebuild {
		t.Fatalf("PatchMirrorFromWALWithSalt tx2: off=%d patched=%d rebuild=%v err=%v", newOff, patched, needRebuild, err)
	}
	if patched != len(tx2Frames) {
		t.Fatalf("expected %d patched pages for tx2, got %d", len(tx2Frames), patched)
	}
	if newOff != int64(len(walTx12)) {
		t.Fatalf("expected newOff=%d, got %d", len(walTx12), newOff)
	}

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(mirrorPath)+"?mode=ro&_pragma=query_only(ON)")
	if err != nil {
		t.Fatalf("open mirror: %v", err)
	}
	defer db.Close()
	var cnt int
	if err := db.QueryRow("SELECT COUNT(*) FROM message").Scan(&cnt); err != nil {
		t.Fatalf("count: %v", err)
	}
	if cnt != 100 {
		t.Fatalf("expected 100 rows after tx2 incremental WAL patch, got %d", cnt)
	}
}

func TestKeyStoreCrossDBProfileDiscoveryAndMultiStoreMerge(t *testing.T) {
	tmp := t.TempDir()
	profileDir := filepath.Join(tmp, "Profiles", "PROF123", "Messages1")
	_ = os.MkdirAll(profileDir, 0o755)
	collDir := filepath.Join(tmp, "Profiles", "PROF123", "collection")
	_ = os.MkdirAll(collDir, 0o755)

	sharedKey := DBKey{Alg: "local", Key: []byte("S0123456789abcde")}
	plainBytes := createPlainTestSQLite(t, filepath.Join(tmp, "seed.sqlite"), 40)

	writeEncrypted := func(dst string, salt8 []byte) {
		const pageSize = 4096
		numPages := len(plainBytes) / pageSize
		var buf bytes.Buffer
		for p := 1; p <= numPages; p++ {
			ep, err := EncryptPage(sharedKey, p, plainBytes[(p-1)*pageSize:p*pageSize])
			if err != nil {
				t.Fatalf("encrypt %s page %d: %v", dst, p, err)
			}
			if p == 1 && len(salt8) == 8 {
				copy(ep[:8], salt8)
			}
			buf.Write(ep)
		}
		if err := os.WriteFile(dst, buf.Bytes(), 0o600); err != nil {
			t.Fatalf("write %s: %v", dst, err)
		}
	}

	infoPath := filepath.Join(profileDir, "Info.db")
	sessionPath := filepath.Join(profileDir, "Session.db")
	collectionPath := filepath.Join(collDir, "Collection.db")
	writeEncrypted(infoPath, []byte{1, 2, 3, 4, 5, 6, 7, 8})
	writeEncrypted(sessionPath, []byte{1, 2, 3, 4, 5, 6, 7, 8})
	// Even with a different leading 8-byte header prefix, FindMatchingKey must match via Fits()!
	writeEncrypted(collectionPath, []byte{9, 9, 9, 9, 9, 9, 9, 9})

	primaryStore := filepath.Join(tmp, "native", "keys.json")
	legacyStore := filepath.Join(tmp, "legacy", "keys.json")
	_ = os.MkdirAll(filepath.Dir(legacyStore), 0o755)

	// Legacy store caches key ONLY under Info.db's exact path!
	legacyData, _ := json.Marshal(map[string]cachedKeyEntry{
		infoPath: {Alg: "local", Key: hex.EncodeToString(sharedKey.Key)},
	})
	if err := os.WriteFile(legacyStore, legacyData, 0o600); err != nil {
		t.Fatalf("write legacy store: %v", err)
	}

	ks := NewKeyStoreWithPaths(primaryStore, primaryStore, legacyStore)

	// 1. Exact path match on Info.db
	kInfo, err := ks.FindMatchingKey(infoPath)
	if err != nil || kInfo.Alg != "local" || !bytes.Equal(kInfo.Key, sharedKey.Key) {
		t.Fatalf("FindMatchingKey(Info.db) failed: err=%v", err)
	}
	// 2. Sibling Session.db automatically discovers the shared profile key
	kSess, err := ks.FindMatchingKey(sessionPath)
	if err != nil || kSess.Alg != "local" || !bytes.Equal(kSess.Key, sharedKey.Key) {
		t.Fatalf("FindMatchingKey(Session.db) failed: err=%v", err)
	}
	// 3. Collection.db with different header prefix also discovers the shared profile key via PageCipher.Fits()
	kColl, err := ks.FindMatchingKey(collectionPath)
	if err != nil || kColl.Alg != "local" || !bytes.Equal(kColl.Key, sharedKey.Key) {
		t.Fatalf("FindMatchingKey(Collection.db) failed: err=%v", err)
	}

	// 4. SaveKeys writes ONLY to primaryStore with 0600, leaving legacyStore untouched
	legacyHashBefore, legacyModBefore := fileSHA256AndModTime(t, legacyStore)
	savedPath, err := ks.SaveKeys(map[string]DBKey{infoPath: sharedKey})
	if err != nil || savedPath != primaryStore {
		t.Fatalf("SaveKeys: path=%q err=%v", savedPath, err)
	}
	st, err := os.Stat(primaryStore)
	if err != nil {
		t.Fatalf("stat primaryStore: %v", err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("expected 0600 perms on primaryStore, got %o", st.Mode().Perm())
	}
	legacyHashAfter, legacyModAfter := fileSHA256AndModTime(t, legacyStore)
	if legacyHashAfter != legacyHashBefore || !legacyModAfter.Equal(legacyModBefore) {
		t.Fatal("legacy store was modified by SaveKeys!")
	}

	// 5. Clear removes ONLY primaryStore, leaving legacyStore intact
	if !ks.Clear() {
		t.Fatal("expected Clear() to return true")
	}
	if _, err := os.Stat(primaryStore); !os.IsNotExist(err) {
		t.Fatal("expected primaryStore to be removed")
	}
	if _, err := os.Stat(legacyStore); err != nil {
		t.Fatal("legacyStore must not be removed by Clear()")
	}
}

func TestScanBufferForContextsArm64AndWindowsPadding(t *testing.T) {
	tmp := t.TempDir()
	key := []byte("A1B2C3D4E5F60718")
	ctx := DBKey{Alg: "local", Key: key}
	plainBytes := createPlainTestSQLite(t, filepath.Join(tmp, "seed.sqlite"), 20)
	ep, err := EncryptPage(ctx, 1, plainBytes[:4096])
	if err != nil {
		t.Fatalf("EncryptPage: %v", err)
	}
	encPath := filepath.Join(tmp, "Info.db")
	if err := os.WriteFile(encPath, ep, 0o600); err != nil {
		t.Fatalf("write enc: %v", err)
	}
	head, _ := ReadFirst(encPath, 144)

	for _, padLen := range []int{0, 4, 8} {
		var mem bytes.Buffer
		mem.Write(bytes.Repeat([]byte{0x99}, 32))
		mem.Write([]byte{1, 0, 0, 0, 1, 0, 0, 0, 2, 0, 0, 0})
		mem.Write(key)
		mem.Write(bytes.Repeat([]byte{0x00}, padLen))
		mem.Write(key)
		mem.Write(bytes.Repeat([]byte{0x55}, 32))

		wanted := map[string][]byte{encPath: head}
		found := map[string]DBKey{}
		ScanBufferForContexts(mem.Bytes(), wanted, found)
		got, ok := found[encPath]
		if !ok || got.Alg != "local" || !bytes.Equal(got.Key, key) {
			t.Fatalf("ScanBufferForContexts failed for padLen=%d", padLen)
		}
	}
}

func TestDecryptToFileParallelWithInfoAcceptsOnContinuousMtimeChange(t *testing.T) {
	const pageSize = 4096
	tmp := t.TempDir()
	key := DBKey{Alg: "local", Key: []byte("R0123456789abcde")}

	plainBytes := createPlainTestSQLite(t, filepath.Join(tmp, "seed.sqlite"), 80)
	numPages := len(plainBytes) / pageSize
	var encBuf bytes.Buffer
	for p := 1; p <= numPages; p++ {
		ep, err := EncryptPage(key, p, plainBytes[(p-1)*pageSize:p*pageSize])
		if err != nil {
			t.Fatalf("EncryptPage %d: %v", p, err)
		}
		encBuf.Write(ep)
	}
	srcPath := filepath.Join(tmp, "Info.db")
	if err := os.WriteFile(srcPath, encBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	attempts := 0
	baseTime := time.Unix(1735689600, 0)
	if err := os.Chtimes(srcPath, baseTime, baseTime); err != nil {
		t.Fatalf("initial chtimes: %v", err)
	}
	testHookBeforePostStat = func(p string) {
		attempts++
		next := baseTime.Add(time.Duration(attempts) * time.Second)
		_ = os.Chtimes(p, next, next)
	}
	t.Cleanup(func() { testHookBeforePostStat = nil })

	dstPath := filepath.Join(tmp, "mirror", "info.sqlite")
	info, err := DecryptToFileParallelWithInfo(srcPath, dstPath, &key)
	if err != nil {
		t.Fatalf("DecryptToFileParallelWithInfo failed: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("expected 3 attempts (2 retries + 1 final acceptOnChange), got %d", attempts)
	}
	if info.PageSize != pageSize || info.TotalPages != numPages || info.BaseSize != int64(len(encBuf.Bytes())) {
		t.Fatalf("expected valid non-zero MirrorBuildInfo, got %+v", info)
	}
	if _, err := os.Stat(dstPath); err != nil {
		t.Fatalf("expected output mirror file to exist at %s: %v", dstPath, err)
	}
	if _, err := os.Stat(dstPath + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("expected no leftover .tmp file, stat err=%v", err)
	}

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dstPath)+"?mode=ro&_pragma=query_only(ON)")
	if err != nil {
		t.Fatalf("open output mirror: %v", err)
	}
	defer db.Close()
	var cnt int
	if err := db.QueryRow("SELECT COUNT(*) FROM message").Scan(&cnt); err != nil {
		t.Fatalf("query output mirror: %v", err)
	}
	if cnt != 80 {
		t.Fatalf("expected 80 rows in output mirror, got %d", cnt)
	}
}

func TestScanBufferForContextsWindowsExact4ByteLayoutAndMultiDB(t *testing.T) {
	tmp := t.TempDir()
	plainBytes := createPlainTestSQLite(t, filepath.Join(tmp, "plain.sqlite"), 10)
	localKey := []byte("WinLocalKey12345")
	saasKey := []byte("WinSaasKey678901")

	encLocalPage, err := EncryptPage(DBKey{Alg: "local", Key: localKey}, 1, plainBytes[:4096])
	if err != nil {
		t.Fatalf("EncryptPage local: %v", err)
	}
	encSaasPage, err := EncryptPage(DBKey{Alg: "saas", Key: saasKey}, 1, plainBytes[:4096])
	if err != nil {
		t.Fatalf("EncryptPage saas: %v", err)
	}

	// Simulate exact Windows WXWorkLocal.exe memory layout (win_key_match.py):
	// \x01\0\0\0 \x01\0\0\0 <alg:\x01|\x02>\0\0\0 <16-byte key> <4 arbitrary bytes> <16-byte key>
	// Place local key right across a 1 MiB boundary to verify 160-byte overlap catches it.
	const chunkStep = 1_048_576
	const chunkRead = 1_048_736
	region := make([]byte, chunkStep+4096)
	buildWinStruct := func(algByte byte, key []byte) []byte {
		var b bytes.Buffer
		b.Write([]byte{1, 0, 0, 0, 1, 0, 0, 0, algByte, 0, 0, 0})
		b.Write(key)
		b.Write([]byte{0xDE, 0xAD, 0xBE, 0xEF}) // 4-byte Windows gap
		b.Write(key)
		return b.Bytes()
	}

	// Put local struct straddling chunkStep (starts at chunkStep-20, ends at chunkStep+28).
	localStruct := buildWinStruct(0x02, localKey)
	copy(region[chunkStep-20:], localStruct)
	// Put saas struct in the second chunk.
	saasStruct := buildWinStruct(0x01, saasKey)
	copy(region[chunkStep+512:], saasStruct)

	wanted := map[string][]byte{
		"Info.db":           encLocalPage[:144],
		"Session.db":        encLocalPage[:144],
		"SaasCalendar.db":   encSaasPage[:144],
	}
	found := make(map[string]DBKey)

	// Scan using the exact Windows chunkStep/chunkRead overlap loop.
	for start := 0; start < len(region); start += chunkStep {
		end := start + chunkRead
		if end > len(region) {
			end = len(region)
		}
		ScanBufferForContexts(region[start:end], wanted, found)
	}

	if len(found) != 3 {
		t.Fatalf("expected all 3 DBs matched across boundary overlap, got %d", len(found))
	}
	if found["Info.db"].Alg != "local" || !bytes.Equal(found["Info.db"].Key, localKey) {
		t.Fatalf("Info.db key mismatch: %+v", found["Info.db"])
	}
	if found["Session.db"].Alg != "local" || !bytes.Equal(found["Session.db"].Key, localKey) {
		t.Fatalf("Session.db key mismatch: %+v", found["Session.db"])
	}
	if found["SaasCalendar.db"].Alg != "saas" || !bytes.Equal(found["SaasCalendar.db"].Key, saasKey) {
		t.Fatalf("SaasCalendar.db key mismatch: %+v", found["SaasCalendar.db"])
	}
}

func TestScanBufferForContextsOverlappingPrefix(t *testing.T) {
	tmp := t.TempDir()
	plainBytes := createPlainTestSQLite(t, filepath.Join(tmp, "plain.sqlite"), 4)
	localKey := []byte("OverlapKey123456")

	encLocalPage, err := EncryptPage(DBKey{Alg: "local", Key: localKey}, 1, plainBytes[:4096])
	if err != nil {
		t.Fatalf("EncryptPage: %v", err)
	}

	// Simulate a preceding uint32(1) (\x01\0\0\0) immediately before the real key struct:
	// Non-overlapping regex would consume bytes [0:12] and skip the true struct at offset 4.
	var buf bytes.Buffer
	buf.Write([]byte{0x01, 0x00, 0x00, 0x00}) // preceding int32(1)
	buf.Write([]byte{0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x02, 0x00, 0x00, 0x00})
	buf.Write(localKey)
	buf.Write([]byte{0x11, 0x22, 0x33, 0x44})
	buf.Write(localKey)
	buf.Write(make([]byte, 32))

	wanted := map[string][]byte{"Info.db": encLocalPage[:144]}
	found := make(map[string]DBKey)
	ScanBufferForContexts(buf.Bytes(), wanted, found)

	if len(found) != 1 || found["Info.db"].Alg != "local" || !bytes.Equal(found["Info.db"].Key, localKey) {
		t.Fatalf("expected overlapping prefix key to match, got %+v", found)
	}
}

func TestKeyExtractCommandFormat(t *testing.T) {
	cmd := KeyExtractCommand("/tmp/wememo")
	if !strings.Contains(cmd, "--key-extract") {
		t.Fatalf("expected --key-extract flag in %q", cmd)
	}
	if SupportsUnprivilegedKeyExtract() {
		if strings.HasPrefix(cmd, "sudo ") {
			t.Fatalf("Windows KeyExtractCommand should not prefix sudo: %q", cmd)
		}
	} else {
		if !strings.HasPrefix(cmd, "sudo ") {
			t.Fatalf("non-Windows KeyExtractCommand should prefix sudo: %q", cmd)
		}
	}
}
