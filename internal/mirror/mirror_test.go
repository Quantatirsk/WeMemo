package mirror

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"wememo/internal/crypto"
	"wememo/internal/platform"
)

func createPlainDB(t *testing.T, path string, setupSQL string) []byte {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	_ = os.Remove(path)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("open sqlite %s: %v", path, err)
	}
	if _, err := db.Exec("PRAGMA page_size = 4096;\n" + setupSQL); err != nil {
		db.Close()
		t.Fatalf("exec setup %s: %v", path, err)
	}
	db.Close()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return raw
}

func writeEncryptedFromPlain(t *testing.T, plain []byte, dst string, key crypto.DBKey) {
	t.Helper()
	const pageSize = 4096
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dst, err)
	}
	numPages := len(plain) / pageSize
	var buf bytes.Buffer
	for p := 1; p <= numPages; p++ {
		ep, err := crypto.EncryptPage(key, p, plain[(p-1)*pageSize:p*pageSize])
		if err != nil {
			t.Fatalf("EncryptPage %d: %v", p, err)
		}
		buf.Write(ep)
	}
	if err := os.WriteFile(dst, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write encrypted %s: %v", dst, err)
	}
}

func walChecksum(s1, s2 uint32, data []byte) (uint32, uint32) {
	for i := 0; i+8 <= len(data); i += 8 {
		x := binary.LittleEndian.Uint32(data[i : i+4])
		y := binary.LittleEndian.Uint32(data[i+4 : i+8])
		s1 += x + s2
		s2 += y + s1
	}
	return s1, s2
}

type testWALFrame struct {
	pageNo      int
	payload     []byte
	commitPages int
}

func buildTestWAL(pageSize int, salt [8]byte, frames []testWALFrame) []byte {
	var hdr [32]byte
	hdr[0], hdr[1], hdr[2], hdr[3] = 0x37, 0x7f, 0x06, 0x82
	binary.BigEndian.PutUint32(hdr[4:8], 3007000)
	binary.BigEndian.PutUint32(hdr[8:12], uint32(pageSize))
	binary.BigEndian.PutUint32(hdr[12:16], 1)
	copy(hdr[16:24], salt[:])

	s1, s2 := walChecksum(0, 0, hdr[:24])
	binary.BigEndian.PutUint32(hdr[24:28], s1)
	binary.BigEndian.PutUint32(hdr[28:32], s2)

	var out bytes.Buffer
	out.Write(hdr[:])
	for _, fr := range frames {
		var fh [24]byte
		binary.BigEndian.PutUint32(fh[0:4], uint32(fr.pageNo))
		binary.BigEndian.PutUint32(fh[4:8], uint32(fr.commitPages))
		copy(fh[8:16], salt[:])
		s1, s2 = walChecksum(s1, s2, fh[:8])
		s1, s2 = walChecksum(s1, s2, fr.payload)
		binary.BigEndian.PutUint32(fh[16:20], s1)
		binary.BigEndian.PutUint32(fh[20:24], s2)
		out.Write(fh[:])
		out.Write(fr.payload)
	}
	return out.Bytes()
}

func hashAndMtime(t *testing.T, p string) ([32]byte, time.Time) {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat %s: %v", p, err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return sha256.Sum256(raw), st.ModTime()
}

func TestMirrorFullLifecycleWALPatchCheckpointAndConcurrency(t *testing.T) {
	tmp := t.TempDir()
	containerData := filepath.Join(tmp, "container", "Data")
	wecomRoot := filepath.Join(containerData, "Library", "Application Support", "com.tencent.wecom")
	profDir := filepath.Join(wecomRoot, "Profiles", "TESTPROF01")
	saasDir := filepath.Join(wecomRoot, "Saas", "TESTSAAS01")
	scratchDir := filepath.Join(tmp, "scratch")
	_ = os.MkdirAll(scratchDir, 0o755)

	localKey := crypto.DBKey{Alg: "local", Key: []byte("L0123456789abcde")}
	saasKey := crypto.DBKey{Alg: "saas", Key: []byte("S0123456789abcde")}

	// 1. Create synthetic Info.db (version 1: 50 messages)
	infoSeedPath := filepath.Join(scratchDir, "info_seed.sqlite")
	var seedSQL strings.Builder
	seedSQL.WriteString(`CREATE TABLE MESSAGE(lid INTEGER PRIMARY KEY, body TEXT);`)
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&seedSQL, `INSERT INTO MESSAGE VALUES(%d, 'hello-v1-%03d-%s');`, i, i, strings.Repeat("A", 120))
	}
	infoV1Plain := createPlainDB(t, infoSeedPath, seedSQL.String())
	infoDBPath := filepath.Join(profDir, "Messages1", "Info.db")
	writeEncryptedFromPlain(t, infoV1Plain, infoDBPath, localKey)

	// 2. Create synthetic Session.db & Collection.db using the SAME profile key!
	sessPlain := createPlainDB(t, filepath.Join(scratchDir, "session_seed.sqlite"),
		`CREATE TABLE USER(rid INTEGER PRIMARY KEY, name TEXT); INSERT INTO USER VALUES(1001, '测试用户');`)
	writeEncryptedFromPlain(t, sessPlain, filepath.Join(profDir, "Messages1", "Session.db"), localKey)

	collPlain := createPlainDB(t, filepath.Join(scratchDir, "coll_seed.sqlite"),
		`CREATE TABLE tb_favorite(local_id INTEGER PRIMARY KEY, appinfo TEXT); INSERT INTO tb_favorite VALUES(1, 'fav-1');`)
	writeEncryptedFromPlain(t, collPlain, filepath.Join(profDir, "collection", "Collection.db"), localKey)

	// 3. Create synthetic SaaS Calendar_tmp19.db using AES saasKey!
	calPlain := createPlainDB(t, filepath.Join(scratchDir, "cal_seed.sqlite"),
		`CREATE TABLE calevent2(id INTEGER PRIMARY KEY, schedule_id TEXT); INSERT INTO calevent2 VALUES(1, 'sched-1');`)
	writeEncryptedFromPlain(t, calPlain, filepath.Join(saasDir, "Calendar", "Calendar_tmp19.db"), saasKey)

	// 4. Create plaintext FileMapping, local_storage_index, and WeDriveLocal DBs
	fmPath := filepath.Join(profDir, "FileMapping", "file_mapping.db")
	createPlainDB(t, fmPath, `CREATE TABLE file_mapping(businessid INTEGER, filepath TEXT); INSERT INTO file_mapping VALUES(1, 'a.png');`)
	lsiPath := filepath.Join(wecomRoot, "local_storage_index.db")
	createPlainDB(t, lsiPath, `CREATE TABLE MD5Record(md5 TEXT PRIMARY KEY, rel_path TEXT, size INTEGER); INSERT INTO MD5Record VALUES('abc', 'x', 10);`)
	wdPath := filepath.Join(containerData, "Library", "Application Support", "Tencent", "WXWorkLocal", "WXDriveLocal", "sqlite3", "uin1688849882401041.sqlite")
	createPlainDB(t, wdPath, `CREATE TABLE File(id INTEGER PRIMARY KEY, name TEXT); INSERT INTO File VALUES(1, 'report.pdf');`)

	layout, err := platform.DiscoverWeComLayout(containerData)
	if err != nil {
		t.Fatalf("DiscoverWeComLayout: %v", err)
	}

	// Use a cache path containing Chinese characters to verify file: URI encoding!
	cacheDir := filepath.Join(tmp, "企微拾光", "mirror")
	primaryStore := filepath.Join(tmp, "keys", "native_keys.json")
	legacyStore := filepath.Join(tmp, "keys", "legacy_keys.json")
	ks := crypto.NewKeyStoreWithPaths(primaryStore, primaryStore, legacyStore)

	mgr := NewManager(Options{
		Layout:      layout,
		CacheDir:    cacheDir,
		KeyStore:    ks,
		GracePeriod: 2 * time.Second,
	})
	defer mgr.Close()

	ctx := context.Background()

	// Phase A: Open WITHOUT keys -> must NOT crash, must report StateNeedsKeyExtraction,
	// while plaintext DBs are already readable!
	if err := mgr.Open(ctx); err != nil {
		t.Fatalf("Open without keys should not error: %v", err)
	}
	st := mgr.Status()
	if st.State != StateNeedsKeyExtraction || !st.NeedsKey || st.Ready {
		t.Fatalf("expected NeedsKeyExtraction state, got %+v", st)
	}
	if mgr.DB(DBInfo) != nil {
		t.Fatal("expected info DB nil when locked")
	}
	if mgr.DB(DBFileMapping) == nil || mgr.DB(DBWeDriveLocal) == nil {
		t.Fatal("expected plaintext DBs readable even when encrypted DBs are locked")
	}
	if st.DBStatuses[DBQyDisk].Mode != "missing" {
		t.Fatalf("expected missing optional qydisk mode=missing, got %+v", st.DBStatuses[DBQyDisk])
	}

	// Phase B: Populate legacyStore with ONLY Info.db's exact path + SaaS Calendar key ->
	// Refresh unlocks Info, Session, Collection (via cross-DB profile key match!), and SaaS Calendar!
	_ = os.MkdirAll(filepath.Dir(legacyStore), 0o755)
	storePayload, _ := json.Marshal(map[string]map[string]string{
		infoDBPath:            {"alg": "local", "key": hex.EncodeToString(localKey.Key)},
		layout.SaasCalendarDB: {"alg": "saas", "key": hex.EncodeToString(saasKey.Key)},
	})
	if err := os.WriteFile(legacyStore, storePayload, 0o600); err != nil {
		t.Fatalf("write legacyStore: %v", err)
	}

	changed, err := mgr.Refresh(ctx)
	if err != nil {
		t.Fatalf("Refresh after adding keys: %v", err)
	}
	if len(changed) < 4 {
		t.Fatalf("expected at least 4 unlocked DBs in changed, got %v", changed)
	}
	st = mgr.Status()
	if !st.Ready || st.NeedsKey || st.State != StateReady {
		t.Fatalf("expected StateReady after unlocking, got %+v", st)
	}

	// Verify read-only enforcement on mirror DB
	if err := mgr.WithDB(DBInfo, func(db *sql.DB) error {
		_, werr := db.Exec(`INSERT INTO MESSAGE VALUES(99999, 'should-fail')`)
		return werr
	}); err == nil {
		t.Fatal("expected write to read-only mirror DB to fail")
	}

	// Verify initial query counts across all mirrored DBs
	assertCount := func(dbName, query string, want int) {
		t.Helper()
		var got int
		err := mgr.WithDB(dbName, func(db *sql.DB) error {
			return db.QueryRow(query).Scan(&got)
		})
		if err != nil {
			t.Fatalf("query %s (%s): %v", dbName, query, err)
		}
		if got != want {
			t.Fatalf("%s: got %d want %d", dbName, got, want)
		}
	}
	assertCount(DBInfo, "SELECT COUNT(*) FROM MESSAGE", 50)
	assertCount(DBSession, "SELECT COUNT(*) FROM USER", 1)
	assertCount(DBCollection, "SELECT COUNT(*) FROM tb_favorite", 1)
	assertCount(DBSaasCalendar, "SELECT COUNT(*) FROM calevent2", 1)
	assertCount(DBFileMapping, "SELECT COUNT(*) FROM file_mapping", 1)
	assertCount(DBLocalStorageIndex, "SELECT COUNT(*) FROM MD5Record", 1)
	assertCount(DBWeDriveLocal, "SELECT COUNT(*) FROM File", 1)

	// Record old *sql.DB pointer before WAL refresh to confirm grace-period safety.
	oldInfoDB := mgr.DB(DBInfo)

	// Phase C: Produce v2 (80 messages) and write ONLY dirty pages into Info.db-wal!
	dbSeed, err := sql.Open("sqlite", "file:"+filepath.ToSlash(infoSeedPath))
	if err != nil {
		t.Fatalf("open seed for v2: %v", err)
	}
	for i := 51; i <= 80; i++ {
		if _, err := dbSeed.Exec(`INSERT INTO MESSAGE VALUES(?, ?)`, i, fmt.Sprintf("hello-v2-%03d-%s", i, strings.Repeat("B", 120))); err != nil {
			t.Fatalf("insert v2 %d: %v", i, err)
		}
	}
	dbSeed.Close()
	infoV2Plain, err := os.ReadFile(infoSeedPath)
	if err != nil {
		t.Fatalf("read v2: %v", err)
	}

	const pageSize = 4096
	v1Pages := len(infoV1Plain) / pageSize
	v2Pages := len(infoV2Plain) / pageSize
	var dirtyFrames []testWALFrame
	for p := 1; p <= v2Pages; p++ {
		pg2 := infoV2Plain[(p-1)*pageSize : p*pageSize]
		if p <= v1Pages && bytes.Equal(pg2, infoV1Plain[(p-1)*pageSize:p*pageSize]) {
			continue
		}
		ep, err := crypto.EncryptPage(localKey, p, pg2)
		if err != nil {
			t.Fatalf("encrypt dirty page %d: %v", p, err)
		}
		dirtyFrames = append(dirtyFrames, testWALFrame{pageNo: p, payload: ep})
	}
	dirtyFrames[len(dirtyFrames)-1].commitPages = v2Pages

	salt1 := [8]byte{10, 20, 30, 40, 50, 60, 70, 80}
	walPath := infoDBPath + "-wal"
	if err := os.WriteFile(walPath, buildTestWAL(pageSize, salt1, dirtyFrames), 0o600); err != nil {
		t.Fatalf("write Info.db-wal: %v", err)
	}

	infoHashBefore, infoModBefore := hashAndMtime(t, infoDBPath)
	walHashBefore, walModBefore := hashAndMtime(t, walPath)

	// Hammer concurrent queries while Refresh runs WAL-only patch!
	var queryWG sync.WaitGroup
	queryStop := make(chan struct{})
	queryErrs := make(chan error, 16)
	for g := 0; g < 4; g++ {
		queryWG.Add(1)
		go func() {
			defer queryWG.Done()
			for {
				select {
				case <-queryStop:
					return
				default:
					var c int
					if err := mgr.WithDB(DBInfo, func(db *sql.DB) error {
						return db.QueryRow("SELECT COUNT(*) FROM MESSAGE").Scan(&c)
					}); err != nil {
						queryErrs <- err
						return
					}
					if c != 50 && c != 80 {
						queryErrs <- fmt.Errorf("unexpected count during refresh: %d", c)
						return
					}
				}
			}
		}()
	}

	changed, err = mgr.Refresh(ctx)
	close(queryStop)
	queryWG.Wait()
	close(queryErrs)
	for qerr := range queryErrs {
		t.Fatalf("concurrent query error during WAL refresh: %v", qerr)
	}
	if err != nil {
		t.Fatalf("Refresh WAL patch: %v", err)
	}
	if len(changed) != 1 || changed[0] != DBInfo {
		t.Fatalf("expected changed=[info], got %v", changed)
	}
	if gotMode := mgr.Status().DBStatuses[DBInfo].LastSyncMode; gotMode != "wal_patch" {
		t.Fatalf("expected LastSyncMode=wal_patch, got %q", gotMode)
	}
	assertCount(DBInfo, "SELECT COUNT(*) FROM MESSAGE", 80)

	// Old handle returned prior to Refresh must still work cleanly during grace period.
	var oldCnt int
	if err := oldInfoDB.QueryRow("SELECT COUNT(*) FROM MESSAGE").Scan(&oldCnt); err != nil || oldCnt != 50 {
		t.Fatalf("expected old handle valid during grace period (cnt=50), got cnt=%d err=%v", oldCnt, err)
	}

	// Verify source Info.db and Info.db-wal were NOT touched!
	infoHashAfter, infoModAfter := hashAndMtime(t, infoDBPath)
	walHashAfter, walModAfter := hashAndMtime(t, walPath)
	if infoHashAfter != infoHashBefore || !infoModAfter.Equal(infoModBefore) {
		t.Fatal("source Info.db was modified!")
	}
	if walHashAfter != walHashBefore || !walModAfter.Equal(walModBefore) {
		t.Fatal("source Info.db-wal was modified!")
	}

	// Phase D: Simulate base DB checkpoint (v3 = 110 messages written directly to Info.db + WAL removed)
	dbSeed, err = sql.Open("sqlite", "file:"+filepath.ToSlash(infoSeedPath))
	if err != nil {
		t.Fatalf("open seed for v3: %v", err)
	}
	for i := 81; i <= 110; i++ {
		if _, err := dbSeed.Exec(`INSERT INTO MESSAGE VALUES(?, ?)`, i, fmt.Sprintf("hello-v3-%03d-%s", i, strings.Repeat("C", 120))); err != nil {
			t.Fatalf("insert v3 %d: %v", i, err)
		}
	}
	dbSeed.Close()
	infoV3Plain, err := os.ReadFile(infoSeedPath)
	if err != nil {
		t.Fatalf("read v3: %v", err)
	}
	// Ensure mtime advances even on coarse filesystems.
	time.Sleep(15 * time.Millisecond)
	writeEncryptedFromPlain(t, infoV3Plain, infoDBPath, localKey)
	_ = os.Remove(walPath)

	changed, err = mgr.Refresh(ctx)
	if err != nil {
		t.Fatalf("Refresh after checkpoint: %v", err)
	}
	if len(changed) != 1 || changed[0] != DBInfo {
		t.Fatalf("expected changed=[info] after checkpoint, got %v", changed)
	}
	if gotMode := mgr.Status().DBStatuses[DBInfo].LastSyncMode; gotMode != "full" {
		t.Fatalf("expected LastSyncMode=full after base checkpoint, got %q", gotMode)
	}
	assertCount(DBInfo, "SELECT COUNT(*) FROM MESSAGE", 110)

	// Phase E: Verify Watch detects an update and invokes callback cleanly.
	watchCtx, cancelWatch := context.WithCancel(ctx)
	watchCh := make(chan []string, 2)
	go mgr.Watch(watchCtx, 40*time.Millisecond, func(ch []string) {
		select {
		case watchCh <- ch:
		default:
		}
	})

	dbSeed, err = sql.Open("sqlite", "file:"+filepath.ToSlash(infoSeedPath))
	if err != nil {
		t.Fatalf("open seed for v4: %v", err)
	}
	_, _ = dbSeed.Exec(`INSERT INTO MESSAGE VALUES(111, 'watch-event')`)
	dbSeed.Close()
	infoV4Plain, _ := os.ReadFile(infoSeedPath)
	time.Sleep(15 * time.Millisecond)
	writeEncryptedFromPlain(t, infoV4Plain, infoDBPath, localKey)

	select {
	case gotChanged := <-watchCh:
		if len(gotChanged) != 1 || gotChanged[0] != DBInfo {
			t.Fatalf("Watch callback got unexpected changed=%v", gotChanged)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Watch callback")
	}
	cancelWatch()
	assertCount(DBInfo, "SELECT COUNT(*) FROM MESSAGE", 111)
}

func TestCloneOrCopyFile(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src.sqlite")
	dst := filepath.Join(tmp, "dst.sqlite")
	payload := bytes.Repeat([]byte("SQLiteTestData"), 1024)
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}
	if err := cloneOrCopyFile(src, dst); err != nil {
		t.Fatalf("cloneOrCopyFile: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read dst: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("cloned file bytes differ from source")
	}
	// Mutating dst must NOT affect src (verifying CoW isolation!).
	if err := os.WriteFile(dst, []byte("mutated"), 0o600); err != nil {
		t.Fatalf("mutate dst: %v", err)
	}
	srcAfter, _ := os.ReadFile(src)
	if !bytes.Equal(srcAfter, payload) {
		t.Fatal("mutating cloned dst altered src!")
	}
}

func TestManagerOfflineBundleAndSwitchToLive(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Seed a standalone offline bundle with zero keys.json and zero WeCom layout.
	bundleDir := filepath.Join(tmp, "offline_bundle")
	dbDir := filepath.Join(bundleDir, "db")
	if err := os.MkdirAll(dbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	infoOffline := filepath.Join(dbDir, "info.sqlite")
	sessOffline := filepath.Join(dbDir, "session.sqlite")
	colOffline := filepath.Join(dbDir, "collection.sqlite")

	createPlainDB(t, infoOffline, `
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, body TEXT);
		INSERT INTO MESSAGE VALUES (1, 'offline-msg-1'), (2, 'offline-msg-2');
	`)
	createPlainDB(t, sessOffline, `
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT);
		INSERT INTO USER VALUES (10, '离线用户');
	`)
	createPlainDB(t, colOffline, `
		CREATE TABLE tb_favorite (local_id INTEGER PRIMARY KEY);
		INSERT INTO tb_favorite VALUES (100);
	`)

	// 2. Also seed a live plaintext WeCom container for SwitchToLive testing.
	liveRoot := filepath.Join(tmp, "live_container")
	liveInfo := filepath.Join(liveRoot, "Library", "Application Support", "com.tencent.wecom", "Profiles", "P1", "Messages1", "Info.db")
	liveSess := filepath.Join(liveRoot, "Library", "Application Support", "com.tencent.wecom", "Profiles", "P1", "Messages1", "Session.db")
	_ = os.MkdirAll(filepath.Dir(liveInfo), 0o755)
	createPlainDB(t, liveInfo, `
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, body TEXT);
		INSERT INTO MESSAGE VALUES (99, 'live-msg-1');
	`)
	createPlainDB(t, liveSess, `
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT);
		INSERT INTO USER VALUES (20, '实时用户');
	`)

	mgr := NewManager(Options{
		CustomRoot:  liveRoot,
		CacheDir:    filepath.Join(tmp, "cache"),
		KeyStore:    crypto.NewKeyStoreWithPaths(filepath.Join(tmp, "nonexistent_keys.json")),
		GracePeriod: 20 * time.Millisecond,
	})

	// Open offline bundle BEFORE any live Open (zero keys, zero WeCom needed).
	if err := mgr.OpenOfflineBundle(ctx, bundleDir); err != nil {
		t.Fatalf("OpenOfflineBundle: %v", err)
	}
	if !mgr.IsOffline() || mgr.OfflineBundleDir() != bundleDir {
		t.Fatalf("expected offline mode %q, got isOffline=%v dir=%q", bundleDir, mgr.IsOffline(), mgr.OfflineBundleDir())
	}
	st := mgr.Status()
	if !st.Ready || st.NeedsKey || st.DataSourceMode != platform.DataSourceOffline || st.OfflineBundleDir != bundleDir {
		t.Fatalf("unexpected offline status: %+v", st)
	}

	var cnt int
	if err := mgr.DB(DBInfo).QueryRow(`SELECT COUNT(*) FROM MESSAGE`).Scan(&cnt); err != nil || cnt != 2 {
		t.Fatalf("offline info query failed: cnt=%d err=%v", cnt, err)
	}
	if err := mgr.DB(DBCollection).QueryRow(`SELECT COUNT(*) FROM tb_favorite`).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("offline collection query failed: cnt=%d err=%v", cnt, err)
	}
	// Verify strictly read-only on offline DB.
	if _, err := mgr.DB(DBInfo).Exec(`INSERT INTO MESSAGE VALUES (999, 'mutate')`); err == nil {
		t.Fatal("expected read-only error when attempting write on offline DB")
	}

	// Refresh in offline mode must be a safe no-op.
	changed, err := mgr.Refresh(ctx)
	if err != nil || len(changed) != 0 {
		t.Fatalf("expected no-op Refresh in offline mode, got changed=%v err=%v", changed, err)
	}

	// SwitchToLive must restore live mode and NEVER delete offline bundle DB files after grace period.
	if err := mgr.SwitchToLive(ctx); err != nil {
		t.Fatalf("SwitchToLive: %v", err)
	}
	if mgr.IsOffline() || mgr.OfflineBundleDir() != "" {
		t.Fatalf("expected live mode after SwitchToLive")
	}
	stLive := mgr.Status()
	if !stLive.Ready || stLive.DataSourceMode != platform.DataSourceLive {
		t.Fatalf("unexpected live status: %+v", stLive)
	}
	if err := mgr.DB(DBInfo).QueryRow(`SELECT COUNT(*) FROM MESSAGE`).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("live info query failed: cnt=%d err=%v", cnt, err)
	}

	// Wait past grace period and trigger Refresh + Close; user's offline DB files MUST still exist!
	time.Sleep(40 * time.Millisecond)
	_, _ = mgr.Refresh(ctx)
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for _, p := range []string{infoOffline, sessOffline, colOffline} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("CRITICAL: offline bundle file %q was deleted or inaccessible after SwitchToLive/Close: %v", p, err)
		}
	}
}

func seedLiveAndOfflinePair(t *testing.T, tmp string) (liveRoot, bundleDir string) {
	t.Helper()
	liveRoot = filepath.Join(tmp, "live_container")
	profDir := filepath.Join(liveRoot, "Library", "Application Support", "com.tencent.wecom", "Profiles", "P1")
	createPlainDB(t, filepath.Join(profDir, "Messages1", "Info.db"), `
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, body TEXT);
		INSERT INTO MESSAGE VALUES (1, 'live-1'), (2, 'live-2'), (3, 'live-3');
	`)
	createPlainDB(t, filepath.Join(profDir, "Messages1", "Session.db"), `
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT);
		INSERT INTO USER VALUES (10, '实时用户');
	`)
	createPlainDB(t, filepath.Join(profDir, "collection", "Collection.db"), `
		CREATE TABLE tb_favorite (local_id INTEGER PRIMARY KEY);
		INSERT INTO tb_favorite VALUES (1);
	`)
	createPlainDB(t, filepath.Join(profDir, "FileMapping", "file_mapping.db"), `
		CREATE TABLE file_mapping (businessid INTEGER, filepath TEXT);
		INSERT INTO file_mapping VALUES (1, 'a.png');
	`)

	bundleDir = filepath.Join(tmp, "offline_bundle")
	dbDir := filepath.Join(bundleDir, "db")
	createPlainDB(t, filepath.Join(dbDir, "info.sqlite"), `
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, body TEXT);
		INSERT INTO MESSAGE VALUES (101, 'offline-1');
	`)
	createPlainDB(t, filepath.Join(dbDir, "session.sqlite"), `
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT);
		INSERT INTO USER VALUES (20, '离线用户');
	`)
	return liveRoot, bundleDir
}

func TestRapidLiveOfflineLiveNoGenerationCollision(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	liveRoot, bundleDir := seedLiveAndOfflinePair(t, tmp)

	mgr := NewManager(Options{
		CustomRoot:  liveRoot,
		CacheDir:    filepath.Join(tmp, "cache"),
		KeyStore:    crypto.NewKeyStoreWithPaths(filepath.Join(tmp, "keys.json")),
		GracePeriod: 150 * time.Millisecond,
	})
	defer mgr.Close()

	// 1. Live
	if err := mgr.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	firstInfoPath := mgr.Status().DBStatuses[DBInfo].MirrorPath
	if firstInfoPath == "" {
		t.Fatal("expected non-empty initial Info mirror path")
	}

	// 2. Rapid Live -> Offline -> Live well within GracePeriod.
	if err := mgr.OpenOfflineBundle(ctx, bundleDir); err != nil {
		t.Fatalf("OpenOfflineBundle: %v", err)
	}
	if err := mgr.SwitchToLive(ctx); err != nil {
		t.Fatalf("SwitchToLive: %v", err)
	}
	secondInfoPath := mgr.Status().DBStatuses[DBInfo].MirrorPath
	if secondInfoPath == "" {
		t.Fatal("expected non-empty second Info mirror path")
	}
	if secondInfoPath == firstInfoPath {
		t.Fatalf("generation collision: Live -> Offline -> Live reused retired mirror path %q", secondInfoPath)
	}

	// 3. Wait past GracePeriod and explicitly reap retired handles.
	time.Sleep(180 * time.Millisecond)
	mgr.reapRetired(false)

	if _, err := os.Stat(firstInfoPath); !os.IsNotExist(err) {
		t.Fatalf("expected retired mirror %q to be reaped, stat err=%v", firstInfoPath, err)
	}
	if _, err := os.Stat(secondInfoPath); err != nil {
		t.Fatalf("active live mirror %q was deleted or missing after reapRetired: %v", secondInfoPath, err)
	}

	var cnt int
	if err := mgr.WithDB(DBInfo, func(db *sql.DB) error {
		return db.QueryRow(`SELECT COUNT(*) FROM MESSAGE`).Scan(&cnt)
	}); err != nil || cnt != 3 {
		t.Fatalf("active live mirror query failed after reapRetired: cnt=%d err=%v", cnt, err)
	}
}

func TestRefreshMidFlightContextCancelNoRaceOrLeak(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	liveRoot, _ := seedLiveAndOfflinePair(t, tmp)
	cacheDir := filepath.Join(tmp, "cache")

	mgr := NewManager(Options{
		CustomRoot:  liveRoot,
		CacheDir:    cacheDir,
		KeyStore:    crypto.NewKeyStoreWithPaths(filepath.Join(tmp, "keys.json")),
		GracePeriod: 50 * time.Millisecond,
	})

	if err := mgr.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}

	profDir := filepath.Join(liveRoot, "Library", "Application Support", "com.tencent.wecom", "Profiles", "P1")
	sourceDBs := []string{
		filepath.Join(profDir, "Messages1", "Info.db"),
		filepath.Join(profDir, "Messages1", "Session.db"),
		filepath.Join(profDir, "collection", "Collection.db"),
		filepath.Join(profDir, "FileMapping", "file_mapping.db"),
	}

	baseTime := time.Now().Add(time.Minute)
	for iter := 0; iter < 8; iter++ {
		nextTime := baseTime.Add(time.Duration(iter+1) * time.Second)
		for _, p := range sourceDBs {
			if err := os.Chtimes(p, nextTime, nextTime); err != nil {
				t.Fatalf("chtimes %s: %v", p, err)
			}
		}

		cctx, cancel := context.WithCancel(ctx)
		if iter%2 == 0 {
			// Cancel concurrently while Refresh is launching/running goroutines.
			go func(delay time.Duration) {
				time.Sleep(delay)
				cancel()
			}(time.Duration(iter%3) * time.Millisecond)
		} else {
			cancel()
		}

		_, _ = mgr.Refresh(cctx)
		cancel()

		// Existing active handle must remain readable regardless of cancellation.
		var cnt int
		if err := mgr.WithDB(DBInfo, func(db *sql.DB) error {
			return db.QueryRow(`SELECT COUNT(*) FROM MESSAGE`).Scan(&cnt)
		}); err != nil || cnt != 3 {
			t.Fatalf("iter %d: active Info DB broken after cancelled Refresh: cnt=%d err=%v", iter, cnt, err)
		}
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Verify no mirror or temp files leaked in cacheDir after Close.
	mirrorSubDir := filepath.Join(cacheDir, "P1")
	entries, err := os.ReadDir(mirrorSubDir)
	if err != nil {
		t.Fatalf("ReadDir %s: %v", mirrorSubDir, err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected zero leaked mirror files after cancelled Refresh + Close, found: %v", names)
	}
}

func TestRetiredLiveMirrorAutoReapedInOfflineMode(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	liveRoot, bundleDir := seedLiveAndOfflinePair(t, tmp)

	mgr := NewManager(Options{
		CustomRoot:  liveRoot,
		CacheDir:    filepath.Join(tmp, "cache"),
		KeyStore:    crypto.NewKeyStoreWithPaths(filepath.Join(tmp, "keys.json")),
		GracePeriod: 60 * time.Millisecond,
	})
	defer mgr.Close()

	if err := mgr.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	liveInfoPath := mgr.Status().DBStatuses[DBInfo].MirrorPath
	if _, err := os.Stat(liveInfoPath); err != nil {
		t.Fatalf("expected live mirror %q to exist: %v", liveInfoPath, err)
	}

	// Transition to Offline mode and stay there without calling Refresh or reapRetired.
	if err := mgr.OpenOfflineBundle(ctx, bundleDir); err != nil {
		t.Fatalf("OpenOfflineBundle: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, statErr := os.Stat(liveInfoPath)
		mgr.mu.RLock()
		retiredLen := len(mgr.retired)
		mgr.mu.RUnlock()
		if os.IsNotExist(statErr) && retiredLen == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if _, err := os.Stat(liveInfoPath); !os.IsNotExist(err) {
		t.Fatalf("retired live mirror %q was NOT automatically reaped while in Offline mode (stat err=%v)", liveInfoPath, err)
	}
	mgr.mu.RLock()
	retiredLen := len(mgr.retired)
	mgr.mu.RUnlock()
	if retiredLen != 0 {
		t.Fatalf("expected 0 retired handles after grace period in Offline mode, got %d", retiredLen)
	}

	// Offline bundle must remain healthy and queryable.
	var cnt int
	if err := mgr.WithDB(DBInfo, func(db *sql.DB) error {
		return db.QueryRow(`SELECT COUNT(*) FROM MESSAGE`).Scan(&cnt)
	}); err != nil || cnt != 1 {
		t.Fatalf("offline query failed after auto-reap: cnt=%d err=%v", cnt, err)
	}
}

func TestOpenLivePreservesLastErrorOnInfoFailure(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	liveRoot := filepath.Join(tmp, "broken_container")
	profDir := filepath.Join(liveRoot, "Library", "Application Support", "com.tencent.wecom", "Profiles", "P1")
	_ = os.MkdirAll(filepath.Join(profDir, "Messages1"), 0o755)

	// Write a corrupt file with valid SQLite magic header so it's treated as plaintext (not locked)
	// and fails page-size validation during buildSlotFromScratch.
	corruptHeader := append([]byte(nil), crypto.SQLiteHeader...)
	corruptHeader = append(corruptHeader, make([]byte, 128)...)
	if err := os.WriteFile(filepath.Join(profDir, "Messages1", "Info.db"), corruptHeader, 0o600); err != nil {
		t.Fatal(err)
	}
	createPlainDB(t, filepath.Join(profDir, "Messages1", "Session.db"), `CREATE TABLE USER (RID INTEGER PRIMARY KEY);`)

	mgr := NewManager(Options{
		CustomRoot:  liveRoot,
		CacheDir:    filepath.Join(tmp, "cache"),
		KeyStore:    crypto.NewKeyStoreWithPaths(filepath.Join(tmp, "keys.json")),
		GracePeriod: 50 * time.Millisecond,
	})
	defer mgr.Close()

	if err := mgr.Open(ctx); err != nil {
		t.Fatalf("Open returned unexpected error: %v", err)
	}
	st := mgr.Status()
	if st.State != StateError {
		t.Fatalf("expected StateError for corrupt Info.db, got %+v", st)
	}
	if st.LastError == "" {
		t.Fatalf("expected non-empty LastError when Info.db failed to build, got status=%+v", st)
	}
	if want := st.DBStatuses[DBInfo].Error; want == "" || st.LastError != want {
		t.Fatalf("expected LastError=%q to match Info.db error, got %q", want, st.LastError)
	}
}

func TestManagerAutoKeyExtractOnOpenAndRefresh(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// Build a Windows-style WXWorkLocal_data root with encrypted Info.db & Session.db.
	winRoot := filepath.Join(tmp, "WXWorkLocal_data")
	profDir := filepath.Join(winRoot, "Profiles", "WIN_AUTO_1")
	infoPlain := createPlainDB(t, filepath.Join(tmp, "seed_info.sqlite"), `
		CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, NAME TEXT);
		INSERT INTO CONVERSATION VALUES (1, '测试会话');
	`)
	sessPlain := createPlainDB(t, filepath.Join(tmp, "seed_sess.sqlite"), `
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, NAME TEXT);
		INSERT INTO USER VALUES (1, '张三');
	`)
	localKey := crypto.DBKey{Alg: "local", Key: []byte("WinAutoKey123456")}
	infoPath := filepath.Join(profDir, "Messages1", "Info.db")
	sessPath := filepath.Join(profDir, "Messages1", "Session.db")
	writeEncryptedFromPlain(t, infoPlain, infoPath, localKey)
	writeEncryptedFromPlain(t, sessPlain, sessPath, localKey)

	// Case 1: Auto-extract succeeds immediately on Open (Windows client already running).
	ks1Path := filepath.Join(tmp, "ks1", "keys.json")
	extractCalls := 0
	mgr1 := NewManager(Options{
		CustomRoot:  winRoot,
		CacheDir:    filepath.Join(tmp, "cache1"),
		KeyStore:    crypto.NewKeyStoreWithPaths(ks1Path),
		GracePeriod: 50 * time.Millisecond,
		KeyExtractor: func(dbPaths []string, _ func() error) (map[string]crypto.DBKey, string) {
			extractCalls++
			out := make(map[string]crypto.DBKey, len(dbPaths))
			for _, p := range dbPaths {
				out[p] = localKey
			}
			return out, "OK"
		},
	})
	defer mgr1.Close()

	if err := mgr1.Open(ctx); err != nil {
		t.Fatalf("mgr1.Open: %v", err)
	}
	if extractCalls != 1 {
		t.Fatalf("expected 1 auto-extract call on Open, got %d", extractCalls)
	}
	if st := mgr1.Status(); st.State != StateReady || st.NeedsKey {
		t.Fatalf("expected StateReady after auto-extract on Open, got %+v", st)
	}
	// Verify keys were persisted into ks1Path so subsequent opens need zero memory scans.
	if _, err := os.Stat(ks1Path); err != nil {
		t.Fatalf("expected persisted keys.json at %s: %v", ks1Path, err)
	}

	// Case 2: Client starts AFTER Open -> initially StateNeedsKeyExtraction, then Refresh unlocks.
	ks2Path := filepath.Join(tmp, "ks2", "keys.json")
	clientLoggedIn := false
	mgr2 := NewManager(Options{
		CustomRoot:  winRoot,
		CacheDir:    filepath.Join(tmp, "cache2"),
		KeyStore:    crypto.NewKeyStoreWithPaths(ks2Path),
		GracePeriod: 50 * time.Millisecond,
		KeyExtractor: func(dbPaths []string, _ func() error) (map[string]crypto.DBKey, string) {
			if !clientLoggedIn {
				return nil, "N0 未运行"
			}
			out := make(map[string]crypto.DBKey, len(dbPaths))
			for _, p := range dbPaths {
				out[p] = localKey
			}
			return out, "OK"
		},
	})
	defer mgr2.Close()

	if err := mgr2.Open(ctx); err != nil {
		t.Fatalf("mgr2.Open: %v", err)
	}
	if st := mgr2.Status(); st.State != StateNeedsKeyExtraction || !st.NeedsKey {
		t.Fatalf("expected StateNeedsKeyExtraction before client login, got %+v", st)
	}

	clientLoggedIn = true
	changed, err := mgr2.Refresh(ctx)
	if err != nil {
		t.Fatalf("mgr2.Refresh: %v", err)
	}
	if len(changed) < 2 {
		t.Fatalf("expected unlocked info+session in changed, got %v", changed)
	}
	if st := mgr2.Status(); st.State != StateReady || st.NeedsKey {
		t.Fatalf("expected StateReady after deferred Refresh auto-extract, got %+v", st)
	}

	// Case 3: DisableAutoKeyExtract prevents extraction even if KeyExtractor is set.
	mgr3 := NewManager(Options{
		CustomRoot:            winRoot,
		CacheDir:              filepath.Join(tmp, "cache3"),
		KeyStore:              crypto.NewKeyStoreWithPaths(filepath.Join(tmp, "ks3", "keys.json")),
		GracePeriod:           50 * time.Millisecond,
		DisableAutoKeyExtract: true,
		KeyExtractor: func(_ []string, _ func() error) (map[string]crypto.DBKey, string) {
			t.Fatal("KeyExtractor must not be called when DisableAutoKeyExtract=true")
			return nil, ""
		},
	})
	defer mgr3.Close()
	if err := mgr3.Open(ctx); err != nil {
		t.Fatalf("mgr3.Open: %v", err)
	}
	if st := mgr3.Status(); st.State != StateNeedsKeyExtraction {
		t.Fatalf("expected StateNeedsKeyExtraction when auto-extract disabled, got %+v", st)
	}
}

func TestManagerOpenPivotsToKeyVerifiedSiblingProfile(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	winRoot := filepath.Join(tmp, "WXWorkLocal_data")

	makeEnc := func(dst string, key crypto.DBKey, setupSQL string) {
		t.Helper()
		plain := createPlainDB(t, filepath.Join(t.TempDir(), "plain.sqlite"), setupSQL)
		writeEncryptedFromPlain(t, plain, dst, key)
	}

	// Profile A: larger DB, encrypted with deadKey (NOT in running client's memory).
	profA := filepath.Join(winRoot, "Profiles", "PROF_A_LARGER")
	deadKey := crypto.DBKey{Alg: "local", Key: []byte("DeadAccountKey00")}
	infoA := filepath.Join(profA, "Messages1", "Info.db")
	sessA := filepath.Join(profA, "Messages1", "Session.db")
	makeEnc(infoA, deadKey, `CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, body TEXT); INSERT INTO MESSAGE VALUES (1, 'dead-a'), (2, 'dead-b'), (3, 'dead-c'), (4, 'dead-d');`)
	makeEnc(sessA, deadKey, `CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT); INSERT INTO USER VALUES (1, '旧账号');`)

	// Profile B: smaller DB, encrypted with activeKey (present in running client's memory).
	profB := filepath.Join(winRoot, "Profiles", "PROF_B_ACTIVE")
	activeKey := crypto.DBKey{Alg: "local", Key: []byte("LiveAccountKey99")}
	infoB := filepath.Join(profB, "Messages1", "Info.db")
	sessB := filepath.Join(profB, "Messages1", "Session.db")
	makeEnc(infoB, activeKey, `CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, body TEXT); INSERT INTO MESSAGE VALUES (10, 'live-msg');`)
	makeEnc(sessB, activeKey, `CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT); INSERT INTO USER VALUES (2, '当前账号');`)

	ksPath := filepath.Join(tmp, "ks", "keys.json")
	mgr := NewManager(Options{
		CustomRoot:  winRoot,
		CacheDir:    filepath.Join(tmp, "cache"),
		KeyStore:    crypto.NewKeyStoreWithPaths(ksPath),
		GracePeriod: 50 * time.Millisecond,
		KeyExtractor: func(dbPaths []string, _ func() error) (map[string]crypto.DBKey, string) {
			// Simulate live process memory that only holds activeKey (matching Profile B).
			pc, err := crypto.NewPageCipher(activeKey)
			if err != nil {
				t.Fatal(err)
			}
			out := make(map[string]crypto.DBKey)
			for _, p := range dbPaths {
				hdr, herr := crypto.ReadFirst(p, 144)
				if herr == nil && pc.Fits(hdr) {
					out[p] = activeKey
				}
			}
			return out, "OK"
		},
	})
	defer mgr.Close()

	if err := mgr.Open(ctx); err != nil {
		t.Fatalf("mgr.Open: %v", err)
	}
	st := mgr.Status()
	if !st.Ready || st.NeedsKey || st.ProfileHash != "PROF_B_ACTIVE" {
		t.Fatalf("expected auto-pivot to PROF_B_ACTIVE with Ready=true, got %+v", st)
	}
	var body string
	if err := mgr.DB(DBInfo).QueryRow(`SELECT body FROM MESSAGE WHERE LID = 10`).Scan(&body); err != nil || body != "live-msg" {
		t.Fatalf("expected live-msg from PROF_B_ACTIVE, got body=%q err=%v", body, err)
	}
}
