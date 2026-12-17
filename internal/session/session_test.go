package session

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"wememo/internal/mirror"
	"wememo/internal/offline"
	"wememo/internal/platform"
)

func seedPlainWeComFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	containerRoot := filepath.Join(root, "Container", "Data")
	wecomRoot := filepath.Join(containerRoot, "Library", "Application Support", "com.tencent.wecom")
	profDir := filepath.Join(wecomRoot, "Profiles", "SES01")
	msgDir := filepath.Join(profDir, "Messages1")
	if err := os.MkdirAll(msgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	infoPath := filepath.Join(msgDir, "Info.db")
	idb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(infoPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = idb.Exec(`
		PRAGMA page_size = 4096;
		CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, name TEXT, conversationtype INTEGER, is_sticky INTEGER DEFAULT 0, exited INTEGER DEFAULT 0, hidden INTEGER DEFAULT 0, sort_time INTEGER DEFAULT 0);
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, RID INTEGER, message_type INTEGER, conv_id INTEGER, seq INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, content BLOB, flag INTEGER DEFAULT 0, extras BLOB, extracontent BLOB);
		INSERT INTO CONVERSATION VALUES (10001, 20001, '会话测试', 0, 0, 0, 0, 1772500000);
		INSERT INTO MESSAGE VALUES (30001, 30001, 0, 20001, 1, 1001, 2, 1772500000, CAST('hello session' AS BLOB), 2, NULL, NULL);
	`)
	_ = idb.Close()
	if err != nil {
		t.Fatal(err)
	}

	sessPath := filepath.Join(msgDir, "Session.db")
	sdb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(sessPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = sdb.Exec(`
		PRAGMA page_size = 4096;
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT, job TEXT);
		CREATE TABLE DEPARTMENT (RID INTEGER PRIMARY KEY, name TEXT, parent_RID INTEGER, usercount INTEGER, haschild INTEGER, disporder INTEGER);
		CREATE TABLE MYHEAD (UID INTEGER, departmentid INTEGER);
		INSERT INTO USER VALUES (1001, '我', '研发'), (20001, '同事', '产品');
		INSERT INTO DEPARTMENT VALUES (1, '总部', 0, 2, 0, 1);
		INSERT INTO MYHEAD VALUES (1001, 1), (20001, 1);
	`)
	_ = sdb.Close()
	if err != nil {
		t.Fatal(err)
	}
	return containerRoot
}

func TestExportRunnerSingleFlightAndCancel(t *testing.T) {
	runner := NewExportRunner()
	started := make(chan struct{})
	release := make(chan struct{})

	var emittedMu sync.Mutex
	var emitted []string
	onEmit := func(p offline.ExportProgress) {
		emittedMu.Lock()
		emitted = append(emitted, p.Stage)
		emittedMu.Unlock()
	}

	err := runner.Start(
		offline.ExportProgress{Stage: "prepare", Percent: 0, BundleDir: "/tmp/b1"},
		0,
		onEmit,
		nil,
		func(ctx context.Context, report func(offline.ExportProgress)) (*offline.Manifest, string, error) {
			close(started)
			select {
			case <-ctx.Done():
				return nil, "/tmp/b1", ctx.Err()
			case <-release:
				return &offline.Manifest{}, "/tmp/b1", nil
			}
		},
	)
	if err != nil {
		t.Fatalf("first Start failed: %v", err)
	}
	<-started

	// Second concurrent Start must fail while active.
	if err := runner.Start(
		offline.ExportProgress{Stage: "prepare"},
		0, nil, nil,
		func(context.Context, func(offline.ExportProgress)) (*offline.Manifest, string, error) {
			return nil, "", nil
		},
	); err == nil {
		t.Fatal("expected concurrent Start to be rejected")
	}

	runner.CancelAndWait()
	st := runner.State()
	if st.Running || st.Done {
		t.Fatalf("expected canceled idle state, got %+v", st)
	}
	if st.Progress == nil || st.Progress.Stage != "canceled" {
		t.Fatalf("expected canceled progress stage, got %+v", st.Progress)
	}
	if st.Error == "" {
		t.Fatal("expected error message on cancellation")
	}

	// Verify error propagation when workFn fails.
	boom := errors.New("disk full")
	if err := runner.Start(
		offline.ExportProgress{Stage: "prepare", BundleDir: "/tmp/b2"},
		0, onEmit, nil,
		func(context.Context, func(offline.ExportProgress)) (*offline.Manifest, string, error) {
			return nil, "/tmp/b2", boom
		},
	); err != nil {
		t.Fatalf("Start after cancel failed: %v", err)
	}
	runner.wg.Wait()
	st2 := runner.State()
	if st2.Running || st2.Done || st2.Error != "disk full" {
		t.Fatalf("unexpected error state: %+v", st2)
	}
	if st2.Progress == nil || st2.Progress.Stage != "error" {
		t.Fatalf("expected error stage, got %+v", st2.Progress)
	}
}

func TestInspectEnvironmentExtractKeysAndHeadlessExport(t *testing.T) {
	containerRoot := seedPlainWeComFixture(t)

	env := InspectEnvironment(containerRoot)
	if env.DiscoverErr != nil || env.Layout == nil {
		t.Fatalf("InspectEnvironment failed: err=%v layout=%v", env.DiscoverErr, env.Layout)
	}
	if len(env.AllDBs) != 2 || len(env.EncryptedDBs) != 0 {
		t.Fatalf("expected 2 plaintext DBs, got all=%d encrypted=%d", len(env.AllDBs), len(env.EncryptedDBs))
	}

	kres := ExtractKeys(containerRoot, "", nil)
	if !kres.OK || !kres.AllPlaintext || kres.TotalDBs != 2 {
		t.Fatalf("unexpected ExtractKeys result: %+v", kres)
	}

	outDir := filepath.Join(t.TempDir(), "headless-bundle")
	var stages []string
	manifest, actualDir, err := RunHeadlessExport(context.Background(), ExportRequest{
		SourceRoot:         containerRoot,
		TargetDir:          outDir,
		IncludeLargeFiles:  true,
		SkipNetworkAvatars: true,
		NoKeyExtract:       true,
	}, func(p offline.ExportProgress) {
		stages = append(stages, p.Stage)
	})
	if err != nil {
		t.Fatalf("RunHeadlessExport failed: %v", err)
	}
	if actualDir != outDir {
		t.Fatalf("actualDir=%q want %q", actualDir, outDir)
	}
	if manifest.Conversations != 1 || manifest.Messages != 1 {
		t.Fatalf("unexpected manifest counts: %+v", manifest)
	}
	if len(stages) == 0 || stages[len(stages)-1] != "done" {
		t.Fatalf("expected terminal done progress, got %v", stages)
	}
	if _, err := offline.ValidateBundleDir(outDir); err != nil {
		t.Fatalf("ValidateBundleDir failed: %v", err)
	}
}

func TestControllerAutoFallbackToOfflineWhenClientAbsent(t *testing.T) {
	containerRoot := seedPlainWeComFixture(t)
	bundleDir := filepath.Join(t.TempDir(), "portable-bundle")
	if _, _, err := RunHeadlessExport(context.Background(), ExportRequest{
		SourceRoot:         containerRoot,
		TargetDir:          bundleDir,
		IncludeLargeFiles:  true,
		SkipNetworkAvatars: true,
		NoKeyExtract:       true,
	}, nil); err != nil {
		t.Fatalf("seed offline bundle failed: %v", err)
	}

	var liveUpdates []LiveUpdate
	var mu sync.Mutex
	var openedDir string

	ctrl := New(Options{
		MirrorOpts: mirror.Options{
			CustomRoot: filepath.Join(t.TempDir(), "nonexistent-wecom"),
			CacheDir:   filepath.Join(t.TempDir(), "mirror-cache"),
		},
		ConfigPath:        filepath.Join(t.TempDir(), "config.json"),
		DefaultOfflineDir: bundleDir,
		DisableWatch:      true,
		ClientProbe: func() platform.ClientStatus {
			return platform.ClientStatus{Installed: false}
		},
		OpenPath: func(p string) error {
			openedDir = p
			return nil
		},
		OnLiveUpdate: func(u LiveUpdate) {
			mu.Lock()
			liveUpdates = append(liveUpdates, u)
			mu.Unlock()
		},
	})
	t.Cleanup(ctrl.Shutdown)

	if err := ctrl.Init(context.Background()); err != nil {
		t.Fatalf("expected Init to auto-open default offline bundle when client absent, got err: %v", err)
	}
	if !ctrl.IsOffline() {
		t.Fatal("expected controller to be in offline mode")
	}
	st := ctrl.GetAppStatus()
	if st.DataSourceMode != platform.DataSourceOffline || st.Counts.Messages != 1 {
		t.Fatalf("unexpected offline AppStatus: %+v", st)
	}

	// OpenOfflineBundleDir opens the active bundle and rejects .app paths.
	if err := ctrl.OpenOfflineBundleDir(""); err != nil || openedDir != bundleDir {
		t.Fatalf("OpenOfflineBundleDir failed: err=%v opened=%q", err, openedDir)
	}
	fakeApp := filepath.Join(t.TempDir(), "Evil.app")
	_ = os.MkdirAll(fakeApp, 0o755)
	if err := ctrl.OpenOfflineBundleDir(fakeApp); err == nil {
		t.Fatal("expected OpenOfflineBundleDir to reject .app path")
	}

	// Verify idle RefreshLive in offline mode returns cleanly.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ref, err := ctrl.RefreshLive(ctx)
	if err != nil || len(ref.Changed) != 0 || ref.Counts.Messages != 1 {
		t.Fatalf("unexpected offline RefreshLive: res=%+v err=%v", ref, err)
	}
}
