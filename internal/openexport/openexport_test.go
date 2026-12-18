package openexport

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

type fakeSource struct {
	protected    []string
	users        []User
	convs        []Conversation
	messages     []Message
	cancelAfterN int
}

func (f *fakeSource) ProtectedRoots() []string { return f.protected }

func (f *fakeSource) StreamOpenExport(
	ctx context.Context,
	filter Filter,
	onMeta func(users []User, convs []Conversation, totalEstimate int),
	onMsg func(Message) error,
) error {
	var allowed map[string]bool
	if len(filter.ConvLIDs) > 0 {
		allowed = make(map[string]bool, len(filter.ConvLIDs))
		for _, id := range filter.ConvLIDs {
			allowed[strconv.FormatInt(id, 10)] = true
		}
	}
	var filtered []Message
	for _, m := range f.messages {
		if allowed != nil && !allowed[m.ConvID] {
			continue
		}
		if filter.StartUnix > 0 && m.TS < filter.StartUnix {
			continue
		}
		if filter.EndUnix > 0 && m.TS > filter.EndUnix {
			continue
		}
		filtered = append(filtered, m)
	}
	onMeta(f.users, f.convs, len(filtered))
	for i, m := range filtered {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if f.cancelAfterN > 0 && i >= f.cancelAfterN {
			return context.Canceled
		}
		if err := onMsg(m); err != nil {
			return err
		}
	}
	return nil
}

func TestExportAllFormatsCSVFormulaAndViewerSafety(t *testing.T) {
	tmp := t.TempDir()
	srcMediaDir := filepath.Join(tmp, "src_media")
	if err := os.MkdirAll(srcMediaDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Two identical images (SHA-256 dedup), one video (skipped in light mode), one symlink (must be skipped).
	img1 := filepath.Join(srcMediaDir, "pic1.png")
	img2 := filepath.Join(srcMediaDir, "pic2_dup.png")
	vid1 := filepath.Join(srcMediaDir, "clip.mp4")
	sym1 := filepath.Join(srcMediaDir, "evil_link.png")
	if err := os.WriteFile(img1, []byte("fake-png-content-12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img2, []byte("fake-png-content-12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vid1, []byte("fake-video-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(img1, sym1); err != nil {
		t.Fatal(err)
	}

	protectedRoot := filepath.Join(tmp, "wecom_protected")
	if err := os.MkdirAll(protectedRoot, 0o700); err != nil {
		t.Fatal(err)
	}

	src := &fakeSource{
		protected: []string{protectedRoot},
		users: []User{
			{UID: "1001", Name: "张三", Dept: "研发部"},
			{UID: "1002", Name: "李四", Dept: "产品部"},
		},
		convs: []Conversation{
			{ConvID: "5001", Title: "项目评审群", Type: "group", MemberCount: 2, Members: []string{"1001", "1002"}},
			{ConvID: "5002", Title: "私聊会话", Type: "dm", MemberCount: 2},
		},
		messages: []Message{
			{
				ID:         "1",
				ConvID:     "5001",
				ConvTitle:  "项目评审群",
				ConvType:   "group",
				TS:         1735689600,
				Time:       "2025-01-01 08:00:00",
				SenderID:   "1001",
				SenderName: "张三",
				SenderDept: "研发部",
				IsSelf:     true,
				Type:       "text",
				Text:       `=HYPERLINK("http://evil.test","click") </script><script>alert(1)</script> & <!-- comment -->`,
				Mentions:   []Mention{{UID: "1002", Name: "李四"}},
				Quote:      &Quote{MsgID: "0", SenderName: "@admin", Text: "+cmd|'/C calc'!A0"},
				Link:       &LinkCard{Title: "架构文档", Desc: "说明", URL: "https://example.com/doc"},
			},
			{
				ID:         "2",
				ConvID:     "5001",
				ConvTitle:  "项目评审群",
				ConvType:   "group",
				TS:         1735689660,
				Time:       "2025-01-01 08:01:00",
				SenderID:   "1002",
				SenderName: "李四",
				SenderDept: "产品部",
				Type:       "image",
				Text:       "",
				Attachments: []Attachment{
					{Kind: "image", Name: "设计图.png", SourcePath: img1},
					{Kind: "image", Name: "重复图.png", SourcePath: img2},
					{Kind: "video", Name: "录屏.mp4", SourcePath: vid1},
					{Kind: "image", Name: "符号链接.png", SourcePath: sym1},
				},
			},
			{
				ID:         "3",
				ConvID:     "5002",
				ConvTitle:  "私聊会话",
				ConvType:   "dm",
				TS:         1735689720,
				Time:       "2025-01-01 08:02:00",
				SenderID:   "1002",
				SenderName: "李四",
				Type:       "text",
				Text:       "另一会话的消息",
			},
		},
	}

	// 1. Writing into protected WeCom root must be rejected.
	if _, _, err := Export(context.Background(), src, OpenExportRequest{
		TargetDir: filepath.Join(protectedRoot, "sub"),
	}, nil); err == nil {
		t.Fatalf("expected error when exporting inside protected WeCom root")
	}

	// 2. Filtered export of ConvID 5001 with JSONL + CSV + SQLite + HTML + light media mode.
	outDir := filepath.Join(tmp, "out_light")
	manifest, gotDir, err := Export(context.Background(), src, OpenExportRequest{
		TargetDir:     outDir,
		ConvLIDs:      []string{"5001"},
		IncludeCSV:    true,
		IncludeSQLite: true,
		IncludeHTML:   true,
		MediaMode:     MediaModeLight,
	}, nil)
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}
	if gotDir != outDir {
		t.Fatalf("expected outDir %s, got %s", outDir, gotDir)
	}
	if manifest.Schema != "wememo.open_export.v1" {
		t.Fatalf("unexpected schema: %s", manifest.Schema)
	}
	if manifest.MessageCount != 2 || manifest.ConvCount != 1 || manifest.UserCount != 2 {
		t.Fatalf("unexpected counts: %+v", manifest)
	}
	if manifest.MediaCount != 1 {
		t.Fatalf("expected 1 deduplicated media file, got %d", manifest.MediaCount)
	}

	// Verify messages.jsonl parses cleanly and img1/img2 share the same deduplicated relative path.
	jsonlFile, err := os.Open(filepath.Join(outDir, "messages.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer jsonlFile.Close()
	var parsedMsgs []Message
	sc := bufio.NewScanner(jsonlFile)
	for sc.Scan() {
		var m Message
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("invalid jsonl line: %v", err)
		}
		parsedMsgs = append(parsedMsgs, m)
	}
	if len(parsedMsgs) != 2 {
		t.Fatalf("expected 2 jsonl messages, got %d", len(parsedMsgs))
	}
	atts := parsedMsgs[1].Attachments
	if len(atts) != 4 {
		t.Fatalf("expected 4 attachment records, got %d", len(atts))
	}
	if atts[0].Path == "" || atts[0].Path != atts[1].Path {
		t.Fatalf("expected deduplicated path for identical images, got %q vs %q", atts[0].Path, atts[1].Path)
	}
	if atts[2].Path != "" || atts[3].Path != "" {
		t.Fatalf("expected video & symlink skipped in light mode, got %q and %q", atts[2].Path, atts[3].Path)
	}

	// Verify messages.csv starts with UTF-8 BOM and neutralizes formula-leading cells (=, +, @).
	csvRaw, err := os.ReadFile(filepath.Join(outDir, "messages.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(csvRaw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("messages.csv missing UTF-8 BOM")
	}
	csvRows, err := csv.NewReader(bytes.NewReader(csvRaw[3:])).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(csvRows) != 3 {
		t.Fatalf("expected 3 CSV rows (header + 2 msgs), got %d", len(csvRows))
	}
	// Columns: text=11, quote_sender=13, quote_text=14
	if !strings.HasPrefix(csvRows[1][11], "'=HYPERLINK") {
		t.Fatalf("expected neutralized formula cell, got %q", csvRows[1][11])
	}
	if csvRows[1][13] != "'@admin" {
		t.Fatalf("expected neutralized @quote_sender, got %q", csvRows[1][13])
	}
	if csvRows[1][14] != "'+cmd|'/C calc'!A0" {
		t.Fatalf("expected neutralized +quote_text, got %q", csvRows[1][14])
	}

	// Verify archive.sqlite has 4 populated tables.
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(outDir, "archive.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for table, want := range map[string]int{
		"users":         2,
		"conversations": 1,
		"messages":      2,
		"attachments":   4,
	} {
		var cnt int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&cnt); err != nil {
			t.Fatalf("query table %s: %v", table, err)
		}
		if cnt != want {
			t.Fatalf("table %s expected %d rows, got %d", table, want, cnt)
		}
	}

	// Verify viewer.html escapes </script> and parses cleanly.
	htmlBytes, err := os.ReadFile(filepath.Join(outDir, "viewer.html"))
	if err != nil {
		t.Fatal(err)
	}
	htmlStr := string(htmlBytes)
	startMarker := `<script id="wememo-data" type="application/json">`
	sIdx := strings.Index(htmlStr, startMarker)
	if sIdx < 0 {
		t.Fatalf("viewer.html missing wememo-data script tag")
	}
	rest := htmlStr[sIdx+len(startMarker):]
	eIdx := strings.Index(rest, `</script>`)
	if eIdx < 0 {
		t.Fatalf("viewer.html missing closing script tag")
	}
	embeddedJSON := rest[:eIdx]
	if strings.Contains(embeddedJSON, "</script>") || strings.Contains(embeddedJSON, "<!--") {
		t.Fatalf("embedded JSON contains unescaped HTML breakout sequence")
	}
	var payload struct {
		Manifest OpenExportManifest   `json:"manifest"`
		Senders  map[string][2]string `json:"senders"`
		Messages []viewerMessage      `json:"messages"`
	}
	if err := json.Unmarshal([]byte(embeddedJSON), &payload); err != nil {
		t.Fatalf("embedded viewer.html JSON invalid: %v", err)
	}
	if len(payload.Messages) != 2 || !strings.Contains(payload.Messages[0].Text, "</script>") {
		t.Fatalf("round-tripped viewer.html JSON lost original text payload: %+v", payload.Messages)
	}
	if payload.Senders["1001"][0] != "张三" || payload.Senders["1001"][1] != "研发部" {
		t.Fatalf("expected active sender dictionary in viewer.html, got %+v", payload.Senders)
	}
}

func TestExportCancelCleansPartialFilesAndStaleManifest(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "reexport")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Seed a stale manifest.json from an older export.
	staleManifest := filepath.Join(outDir, "manifest.json")
	if err := os.WriteFile(staleManifest, []byte(`{"schema":"wememo.open_export.v1"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	src := &fakeSource{
		cancelAfterN: 1,
		convs:        []Conversation{{ConvID: "1", Title: "群", Type: "group"}},
		messages: []Message{
			{ID: "1", ConvID: "1", ConvTitle: "群", ConvType: "group", TS: 100, Time: "2025-01-01 00:01:40", Type: "text", Text: "first"},
			{ID: "2", ConvID: "1", ConvTitle: "群", ConvType: "group", TS: 200, Time: "2025-01-01 00:03:20", Type: "text", Text: "second"},
		},
	}

	_, _, err := Export(context.Background(), src, OpenExportRequest{
		TargetDir:     outDir,
		IncludeCSV:    true,
		IncludeSQLite: true,
		IncludeHTML:   true,
	}, nil)
	if err == nil {
		t.Fatalf("expected cancellation error")
	}
	for _, name := range []string{"manifest.json", "messages.jsonl", "messages.csv", "archive.sqlite", "viewer.html"} {
		if _, serr := os.Stat(filepath.Join(outDir, name)); !os.IsNotExist(serr) {
			t.Fatalf("expected partial/stale %s to be removed on cancel, stat err=%v", name, serr)
		}
	}
}

func TestViewerHTMLEmbedsAllMessagesCompactly(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "full_viewer")
	msgs := make([]Message, 0, 5)
	for i := 1; i <= 5; i++ {
		msgs = append(msgs, Message{
			ID:         strconv.Itoa(i),
			ConvID:     "1",
			ConvTitle:  "历史群",
			ConvType:   "group",
			TS:         int64(1700000000 + i*60),
			Time:       "2023-11-15 00:00:00",
			SenderID:   "1001",
			SenderName: "张三",
			SenderDept: "研发部",
			Type:       "text",
			Text:       "历史消息 " + strconv.Itoa(i),
		})
	}
	src := &fakeSource{
		users: []User{
			{UID: "1001", Name: "张三", Dept: "研发部"},
			{UID: "9999", Name: "未发言同事", Dept: "其他部"},
		},
		convs:    []Conversation{{ConvID: "1", Title: "历史群", Type: "group", Members: []string{"1001", "9999"}}},
		messages: msgs,
	}

	manifest, _, err := Export(context.Background(), src, OpenExportRequest{
		TargetDir:   outDir,
		IncludeHTML: true,
	}, nil)
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}
	if manifest.MessageCount != 5 {
		t.Fatalf("expected 5 exported messages, got %+v", manifest)
	}

	htmlBytes, err := os.ReadFile(filepath.Join(outDir, "viewer.html"))
	if err != nil {
		t.Fatal(err)
	}
	htmlStr := string(htmlBytes)
	startMarker := `<script id="wememo-data" type="application/json">`
	rest := htmlStr[strings.Index(htmlStr, startMarker)+len(startMarker):]
	embeddedJSON := rest[:strings.Index(rest, `</script>`)]
	var payload struct {
		Manifest      OpenExportManifest   `json:"manifest"`
		Senders       map[string][2]string `json:"senders"`
		Conversations []Conversation       `json:"conversations"`
		Messages      []viewerMessage      `json:"messages"`
	}
	if err := json.Unmarshal([]byte(embeddedJSON), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 5 || payload.Messages[0].ID != "1" || payload.Messages[4].ID != "5" {
		t.Fatalf("expected all 5 messages embedded without truncation, got %d", len(payload.Messages))
	}
	if _, leakedUnused := payload.Senders["9999"]; leakedUnused {
		t.Fatalf("unused org user 9999 should not bloat viewer.html senders map")
	}
	if len(payload.Conversations) != 1 || len(payload.Conversations[0].Members) != 0 {
		t.Fatalf("expected compact conversation without redundant member UID list")
	}
}

func TestParseFilterDateValidation(t *testing.T) {
	if _, err := parseFilter(OpenExportRequest{StartDate: "2026-05-10", EndDate: "2026-05-01"}); err == nil {
		t.Fatalf("expected error when startDate > endDate")
	}
	f, err := parseFilter(OpenExportRequest{
		ConvLIDs:  []string{"100", " 200 "},
		StartDate: "2026-01-01",
		EndDate:   "2026-01-02",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(f.ConvLIDs) != 2 || f.StartUnix <= 0 || f.EndUnix <= f.StartUnix {
		t.Fatalf("unexpected filter: %+v", f)
	}
	if _, err := parseFilter(OpenExportRequest{ConvLIDs: []string{"invalid"}}); err == nil {
		t.Fatalf("expected error on invalid ConvLIDs instead of widening scope to all conversations")
	}
	if _, err := parseFilter(OpenExportRequest{ConvLIDs: []string{"0"}}); err == nil {
		t.Fatalf("expected error on zero ConvLID")
	}
}

func TestExportSpecialCharsInDirAndFilenamesAndEmptyUsers(t *testing.T) {
	tmp := t.TempDir()
	// Folder with #, %, and space to verify SQLite URI percent-encoding
	outDir := filepath.Join(tmp, "Export #1 100%20 backup")
	srcImg := filepath.Join(tmp, "pic.jpg")
	if err := os.WriteFile(srcImg, []byte("fake-jpeg-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := sanitizeExportFilename("需求#2%20.jpg?w=800", srcImg); strings.ContainsAny(got, "#%?:") || !strings.HasSuffix(got, ".jpg") {
		t.Fatalf("sanitizeExportFilename failed to sanitize ext/stem: got %q", got)
	}
	if got := sanitizeExportFilename("doc.pdf:1", srcImg); strings.ContainsAny(got, ":") || !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("sanitizeExportFilename leaked colon in ext: got %q", got)
	}

	src := &fakeSource{
		users: nil, // verify users.json writes [] instead of null
		convs: []Conversation{{ConvID: "10", Title: "特殊路径群", Type: "group"}},
		messages: []Message{
			{
				ID:         "1",
				ConvID:     "10",
				ConvTitle:  "特殊路径群",
				ConvType:   "group",
				TS:         1770000000,
				Time:       "2026-02-02 10:00:00",
				SenderID:   "",
				SenderName: "系统通知员",
				Type:       "image",
				Attachments: []Attachment{
					{Kind: "image", Name: "报告#1%20.jpg?w=800", SourcePath: srcImg},
				},
			},
		},
	}

	manifest, dir, err := Export(context.Background(), src, OpenExportRequest{
		TargetDir:     outDir,
		IncludeSQLite: true,
		IncludeHTML:   true,
		MediaMode:     MediaModeLight,
	}, nil)
	if err != nil {
		t.Fatalf("Export to special-char dir failed: %v", err)
	}
	if manifest.MessageCount != 1 || manifest.MediaCount != 1 {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}

	// Verify archive.sqlite landed inside outDir (not truncated at #).
	sqlitePath := filepath.Join(dir, "archive.sqlite")
	if _, err := os.Stat(sqlitePath); err != nil {
		t.Fatalf("expected archive.sqlite inside special-char dir: %v", err)
	}
	uri, err := sqliteFileURI(sqlitePath)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var cnt int
	if err := db.QueryRow("SELECT COUNT(*) FROM messages").Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("archive.sqlite messages count = %d (err=%v), want 1", cnt, err)
	}

	// Verify users.json is [] not null.
	usersRaw, err := os.ReadFile(filepath.Join(dir, "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(usersRaw)) != "[]" {
		t.Fatalf("expected users.json to be [], got %q", string(usersRaw))
	}

	// Verify empty-SenderID message kept SenderName ("sn") in viewer.html.
	vm := toViewerMessage(src.messages[0])
	if vm.SenderName != "系统通知员" {
		t.Fatalf("expected SenderName preserved when SenderID is empty, got %+v", vm)
	}
}
