package session

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	_ "modernc.org/sqlite"

	"wememo/internal/openexport"
	"wememo/internal/kg"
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

func TestOpenExportRunnerSingleFlightAndCancel(t *testing.T) {
	runner := NewOpenExportRunner()
	started := make(chan struct{})
	release := make(chan struct{})

	var emittedMu sync.Mutex
	var emitted []string
	onEmit := func(p openexport.OpenExportProgress) {
		emittedMu.Lock()
		emitted = append(emitted, p.Stage)
		emittedMu.Unlock()
	}

	err := runner.Start(
		openexport.OpenExportProgress{Running: true, Stage: "prepare", Percent: 0, OutputDir: "/tmp/b1"},
		onEmit,
		func(ctx context.Context, report func(openexport.OpenExportProgress)) (*openexport.OpenExportManifest, string, error) {
			close(started)
			select {
			case <-ctx.Done():
				return nil, "/tmp/b1", ctx.Err()
			case <-release:
				return &openexport.OpenExportManifest{}, "/tmp/b1", nil
			}
		},
	)
	if err != nil {
		t.Fatalf("first Start failed: %v", err)
	}
	<-started

	// Second concurrent Start must fail while active.
	if err := runner.Start(
		openexport.OpenExportProgress{Running: true, Stage: "prepare"},
		nil,
		func(context.Context, func(openexport.OpenExportProgress)) (*openexport.OpenExportManifest, string, error) {
			return nil, "", nil
		},
	); err == nil {
		t.Fatal("expected concurrent Start to be rejected")
	}

	runner.CancelAndWait()
	st := runner.State()
	if st.Running || st.Stage != "canceled" {
		t.Fatalf("expected canceled idle state, got %+v", st)
	}

	// Failure path must transition cleanly to error state.
	err = runner.Start(
		openexport.OpenExportProgress{Running: true, Stage: "prepare", OutputDir: "/tmp/b2"},
		nil,
		func(context.Context, func(openexport.OpenExportProgress)) (*openexport.OpenExportManifest, string, error) {
			return nil, "/tmp/b2", errors.New("disk full")
		},
	)
	if err != nil {
		t.Fatalf("second Start after cancel failed: %v", err)
	}
	runner.CancelAndWait()
	st = runner.State()
	if st.Running || (st.Stage != "error" && st.Stage != "canceled") {
		t.Fatalf("expected error or canceled state, got %+v", st)
	}
}

func TestRunHeadlessHTMLExportGeneratesViewerAndJSONL(t *testing.T) {
	sourceRoot := seedPlainWeComFixture(t)
	targetDir := filepath.Join(t.TempDir(), "uos_html_export")

	var stages []string
	manifest, outDir, err := RunHeadlessHTMLExport(context.Background(), HeadlessExportRequest{
		SourceRoot: sourceRoot,
		TargetDir:  targetDir,
		MediaMode:  openexport.MediaModeLight,
		IncludeCSV: true,
	}, func(p openexport.OpenExportProgress) {
		stages = append(stages, p.Stage)
	})
	if err != nil {
		t.Fatalf("RunHeadlessHTMLExport failed: %v", err)
	}
	if outDir != targetDir || manifest == nil || manifest.MessageCount != 1 {
		t.Fatalf("unexpected headless HTML export result: outDir=%q manifest=%+v", outDir, manifest)
	}
	for _, fname := range []string{"viewer.html", "messages.jsonl", "messages.csv", "manifest.json"} {
		if _, err := os.Stat(filepath.Join(outDir, fname)); err != nil {
			t.Fatalf("expected %s in %s: %v", fname, outDir, err)
		}
	}
	if len(stages) == 0 {
		t.Fatal("expected progress callbacks during headless HTML export")
	}
}

func TestMCPTokenPersistenceAndRotation(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfgStore := platform.NewConfigStore(cfgPath)
	if err := cfgStore.SaveSection("kg", kg.Config{EnableMCP: true}); err != nil {
		t.Fatalf("seed SaveSection: %v", err)
	}

	ctrl := New(Options{
		ConfigPath:   cfgPath,
		DisableWatch: true,
		ClientProbe: func() platform.ClientStatus {
			return platform.ClientStatus{Installed: false}
		},
	})
	t.Cleanup(ctrl.Shutdown)

	var loadedKG kg.Config
	if ok, err := cfgStore.LoadSection("kg", &loadedKG); err != nil || !ok {
		t.Fatalf("LoadSection kg: ok=%v err=%v", ok, err)
	}
	firstToken := kg.NormalizeConfig(loadedKG).MCPToken
	if len(firstToken) != 64 {
		t.Fatalf("expected 64-char persisted MCPToken, got %q (len=%d)", firstToken, len(firstToken))
	}

	ctrl2 := New(Options{
		ConfigPath:   cfgPath,
		DisableWatch: true,
		ClientProbe: func() platform.ClientStatus {
			return platform.ClientStatus{Installed: false}
		},
	})
	t.Cleanup(ctrl2.Shutdown)
	if got := ctrl2.KG().Status(context.Background(), false).MCPToken; got != firstToken {
		t.Fatalf("expected second controller to keep persisted token %q, got %q", firstToken, got)
	}

	st, err := ctrl2.KG().RotateMCPToken(context.Background())
	if err != nil {
		t.Fatalf("RotateMCPToken: %v", err)
	}
	if len(st.MCPToken) != 64 || st.MCPToken == firstToken {
		t.Fatalf("expected new 64-char rotated token != %q, got %q", firstToken, st.MCPToken)
	}
	var reloadedKG kg.Config
	if ok, err := cfgStore.LoadSection("kg", &reloadedKG); err != nil || !ok {
		t.Fatalf("LoadSection reloaded kg: ok=%v err=%v", ok, err)
	}
	if got := kg.NormalizeConfig(reloadedKG).MCPToken; got != st.MCPToken {
		t.Fatalf("expected persisted rotated token %q, got %q", st.MCPToken, got)
	}
}
