package analytics

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"wememo/internal/protobuf"
)

// --- Protobuf test encoders (synthetic fixtures only) ---

func appendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func pbVarintField(num int, v uint64) []byte {
	var b []byte
	b = appendVarint(b, uint64(num<<3|0))
	b = appendVarint(b, v)
	return b
}

func pbBytesField(num int, data []byte) []byte {
	var b []byte
	b = appendVarint(b, uint64(num<<3|2))
	b = appendVarint(b, uint64(len(data)))
	return append(b, data...)
}

func encodeRichTextPB(segments ...[]byte) []byte {
	var out []byte
	for _, seg := range segments {
		out = append(out, pbBytesField(1, seg)...)
	}
	return out
}

func segText(s string) []byte {
	inner := pbBytesField(1, []byte(s))
	var item []byte
	item = append(item, pbVarintField(1, 0)...)
	item = append(item, pbBytesField(2, inner)...)
	return item
}

func segEmoji(tag string) []byte {
	inner := pbBytesField(1, []byte(tag))
	var item []byte
	item = append(item, pbVarintField(1, 3)...)
	item = append(item, pbBytesField(2, inner)...)
	return item
}

func segMention(uid int64, display string) []byte {
	var inner []byte
	inner = append(inner, pbVarintField(1, uint64(uid))...)
	if display != "" {
		inner = append(inner, pbBytesField(2, []byte(display))...)
	}
	var item []byte
	item = append(item, pbVarintField(1, 5)...)
	item = append(item, pbBytesField(2, inner)...)
	return item
}

func encodeMixed123PB(text string) []byte {
	rt := encodeRichTextPB(segText(text))
	var item []byte
	item = append(item, pbVarintField(5, 2)...)
	item = append(item, pbBytesField(101, rt)...)
	return pbBytesField(1, item)
}

func encodeAnnouncement570PB(text string) []byte {
	blk := pbBytesField(2, []byte(text))
	return pbBytesField(1, blk)
}

func encodeMemberBin(uids ...int64) []byte {
	var out []byte
	for i, uid := range uids {
		var pb []byte
		pb = append(pb, pbVarintField(1, uint64(uid))...)
		pb = append(pb, pbVarintField(2, uint64(1700000000+i*100))...)
		out = append(out, 0x02)
		out = appendVarint(out, uint64(len(pb)))
		out = append(out, pb...)
	}
	return out
}

func bjtTS(year int, month time.Month, day, hour, min, sec int) int64 {
	return time.Date(year, month, day, hour, min, sec, 0, BeijingTZ).Unix()
}

func TestWordFrequenciesV2(t *testing.T) {
	msgs := []string{
		"请查收最新的审计报告和合同方案 https://example.com/abc123 [呲牙] @林知夏",
		"我的审计报告已经提交审核了，这个方案很好，使用了 SQLite 引擎",
		"合同方案的细节需要再确认一下审计报告，SQLite 性能非常稳定",
		"智能体工作流已经接入数据平台，大模型推理速度提升明显",
		"智能体工作流测试通过，数据平台监控指标正常，deadbeef12345678",
		"哈哈哈哈，今天天气不错，好的收到谢谢",
		"我 的 了 啊 吗 呢 吧 a b c 1 2 34567",
	}

	freqs := WordFrequencies(msgs)
	if len(freqs) == 0 {
		t.Fatalf("expected non-empty word frequencies")
	}

	found := make(map[string]int, len(freqs))
	forbidden := map[string]bool{
		"的": true, "了": true, "我": true, "一下": true, "这个": true,
		"好的": true, "收到": true, "谢谢": true, "今天": true, "哈哈": true,
		"http": true, "https": true, "deadbeef12345678": true, "呲牙": true, "林知夏": true,
	}

	for _, row := range freqs {
		w := row.Word
		c := row.Count
		if utf8.RuneCountInString(w) < 2 {
			t.Fatalf("WordFrequencies must NEVER emit single-character token, got %q", w)
		}
		if forbidden[w] {
			t.Fatalf("WordFrequencies must exclude stop/URL/emoji/mention/hash token, got %q", w)
		}
		if c <= 0 {
			t.Fatalf("expected positive count for %q, got %d", w, c)
		}
		found[w] = c
	}

	for _, want := range []string{"审计", "报告", "方案", "合同", "SQLite"} {
		if found[want] < 2 {
			t.Errorf("expected substantive term %q with count >= 2, got %d (all=%v)", want, found[want], found)
		}
	}
}

func TestWireDecoders(t *testing.T) {
	users := map[int64]string{
		2001: "林知夏",
		2002: "周明远",
	}

	rich := encodeRichTextPB(
		segMention(2001, ""),
		segText(" 收到，方案已更新 "),
		segEmoji("[呲牙]"),
	)
	kind, txt := classifyAndExtractMessage(2, rich, "", users)
	if kind != "文本" || txt != "@林知夏 收到，方案已更新 [呲牙]" {
		t.Fatalf("unexpected rich text decode: kind=%q txt=%q", kind, txt)
	}

	// Single-segment fast path
	simple := encodeRichTextPB(segText("没问题"))
	kind, txt = classifyAndExtractMessage(0, simple, "", users)
	if kind != "文本" || txt != "没问题" {
		t.Fatalf("unexpected simple text decode: kind=%q txt=%q", kind, txt)
	}

	// Mixed 123
	kind, txt = classifyAndExtractMessage(123, encodeMixed123PB("图文方案说明"), "", users)
	if kind != "文本" || txt != "图文方案说明" {
		t.Fatalf("unexpected ct=123 decode: kind=%q txt=%q", kind, txt)
	}

	// Announcement 570 (rich block & JSON fallback)
	kind, txt = classifyAndExtractMessage(570, encodeAnnouncement570PB("本周五下午评审会议"), "", users)
	if kind != "文本" || txt != "本周五下午评审会议" {
		t.Fatalf("unexpected ct=570 block decode: kind=%q txt=%q", kind, txt)
	}
	json570 := pbBytesField(2, []byte(`{"text":"全员数智化试点启动","attribs":""}`))
	kind, txt = classifyAndExtractMessage(570, json570, "", users)
	if kind != "文本" || txt != "全员数智化试点启动" {
		t.Fatalf("unexpected ct=570 json decode: kind=%q txt=%q", kind, txt)
	}

	// VMCONTENT fallback when content is empty
	kind, txt = classifyAndExtractMessage(2, nil, "来自索引表的回退文本", users)
	if kind != "文本" || txt != "来自索引表的回退文本" {
		t.Fatalf("unexpected VMCONTENT fallback: kind=%q txt=%q", kind, txt)
	}

	// Media and system classifications
	cases := []struct {
		ct   int
		want string
	}{
		{48, "图片"}, {14, "图片"}, {7, "图片"}, {101, "图片"},
		{15, "文件"}, {221, "文件"}, {8, "文件"}, {102, "文件"},
		{29, "表情"}, {16, "语音"}, {17, "视频"},
		{13, "链接"}, {35, "链接"}, {38, "链接"}, {520, "链接"}, {565, "链接"}, {78, "链接"},
		{4, "合并转发"},
		{1002, "系统消息"}, {1011, "系统消息"}, {502, "系统消息"}, {503, "服务消息"},
	}
	for _, tc := range cases {
		got, _ := classifyAndExtractMessage(tc.ct, nil, "", users)
		if got != tc.want {
			t.Errorf("ct=%d: got kind %q, want %q", tc.ct, got, tc.want)
		}
	}

	// member_bin parsing
	uids := parseMemberBin(encodeMemberBin(1001, 2001, 2002), 16)
	if len(uids) != 3 || uids[0] != 1001 || uids[1] != 2001 || uids[2] != 2002 {
		t.Fatalf("unexpected member_bin uids: %v", uids)
	}
}

func createSyntheticDBs(t *testing.T, dir string) (infoPath, sessionPath string, infoDB, sessionDB *sql.DB) {
	t.Helper()
	infoPath = filepath.Join(dir, "Info.db")
	sessionPath = filepath.Join(dir, "Session.db")

	var err error
	infoDB, err = sql.Open("sqlite", infoPath)
	if err != nil {
		t.Fatalf("open Info.db: %v", err)
	}
	sessionDB, err = sql.Open("sqlite", sessionPath)
	if err != nil {
		t.Fatalf("open Session.db: %v", err)
	}

	_, err = sessionDB.Exec(`
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, name LONGVARCHAR);
		CREATE TABLE SaaSUserData (rid INTEGER, saas_vid INTEGER, attr INTEGER);
		INSERT INTO USER (RID, name) VALUES
			(10001, '我方用户'),
			(20001, '林知夏'),
			(20002, '周明远'),
			(20003, '陈思齐');
		INSERT INTO SaaSUserData (rid, saas_vid, attr) VALUES (10001, 10001, 0);
	`)
	if err != nil {
		t.Fatalf("seed Session.db: %v", err)
	}

	_, err = infoDB.Exec(`
		CREATE TABLE CONVERSATION (
			LID INTEGER PRIMARY KEY,
			RID INTEGER,
			name LONGVARCHAR,
			conversationtype INTEGER,
			member_bin BLOB
		);
		CREATE TABLE MESSAGE (
			LID INTEGER PRIMARY KEY,
			RID INTEGER,
			message_type INTEGER,
			conv_id INTEGER,
			seq INTEGER,
			sender_id INTEGER,
			content_type INTEGER,
			send_time INTEGER,
			flag INTEGER,
			content BLOB
		);
		CREATE TABLE VMCONTENT_content (
			docid INTEGER PRIMARY KEY,
			c0content TEXT
		);
		CREATE INDEX MESSAGE_INDEX ON MESSAGE (conv_id, message_type, send_time, content_type, RID);
	`)
	if err != nil {
		t.Fatalf("seed Info.db schema: %v", err)
	}

	// Conversations with real 63-bit Snowflake LIDs (including 3 IEEE-754 float64 colliding LIDs!)
	// to verify lossless string chatID penetration through JSON!
	unnamedMembers := encodeMemberBin(10001, 20002, 20003)
	convStmt, err := infoDB.Prepare(`INSERT INTO CONVERSATION (LID, RID, name, conversationtype, member_bin) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatal(err)
	}
	convs := []struct {
		lid, rid int64
		name     string
		ct       int
		members  []byte
	}{
		{7553852506404138667, 20001, "", 0, nil},            // DM resolved via Session.db -> 林知夏 (collides in float64!)
		{7553852506404138592, 20002, "周明远", 0, nil},         // DM explicit name (collides in float64!)
		{7553852506404138540, 90001, "数智化协同组", 1, nil},      // Named group (collides in float64!)
		{7553852506404139202, 90002, "", 1, unnamedMembers}, // Unnamed group -> synthesized from member_bin ("周明远、陈思齐")
		{301, 80001, "文件传输助手", 0, nil},                      // Bot title on convType=0 -> excluded from dmRank/friends
		{302, 80002, "审批应用通知", 6, nil},                      // Enterprise App convType=6 -> excluded from dmRank/friends
		{303, 80003, "云盘系统频道", 3, nil},                      // System channel convType=3 -> excluded from dmRank/friends
		{304, 80004, "应用提醒", 7, nil},                        // App reminder convType=7 -> excluded from dmRank/friends
	}
	for _, c := range convs {
		if _, err := convStmt.Exec(c.lid, c.rid, c.name, c.ct, c.members); err != nil {
			t.Fatal(err)
		}
	}
	convStmt.Close()

	msgStmt, err := infoDB.Prepare(`INSERT INTO MESSAGE (LID, RID, message_type, conv_id, seq, sender_id, content_type, send_time, flag, content) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatal(err)
	}
	defer msgStmt.Close()

	lid := int64(1)
	addMsg := func(msgType int, convID, senderID int64, ct int, ts int64, incoming bool, content []byte) int64 {
		flag := int64(0x02)
		if incoming {
			flag |= 0x10
		}
		cur := lid
		lid++
		if _, err := msgStmt.Exec(cur, cur, msgType, convID, cur, senderID, ct, ts, flag, content); err != nil {
			t.Fatalf("insert message %d: %v", cur, err)
		}
		return cur
	}

	const self = int64(10001)
	const lin = int64(20001)
	const zhou = int64(20002)
	const chen = int64(20003)

	// --- Year 2025 message (for multi-year span verification) ---
	addMsg(0, lin, self, 2, bjtTS(2025, 12, 31, 10, 0, 0), false, encodeRichTextPB(segText("年末审计报告方案已归档")))
	addMsg(0, lin, lin, 2, bjtTS(2025, 12, 31, 10, 5, 0), true, encodeRichTextPB(segText("收到，辛苦了")))

	// --- Year 2026 messages (covering all 6 chapters & every media bucket) ---
	// 3-day consecutive streak: 2026-03-02 (Mon), 2026-03-03 (Tue), 2026-03-04 (Wed)
	// Day 1 (2026-03-02 Mon): early morning + laughter pair + burst minute + media buckets
	addMsg(0, lin, self, 2, bjtTS(2026, 3, 2, 7, 15, 0), false, encodeRichTextPB(segText("早安，审计报告初稿已整理完毕 [呲牙]")))
	addMsg(0, lin, lin, 2, bjtTS(2026, 3, 2, 7, 20, 0), true, encodeRichTextPB(segText("哈哈哈太快了吧，请发一下方案")))
	addMsg(0, lin, self, 2, bjtTS(2026, 3, 2, 7, 22, 0), false, encodeRichTextPB(segText("哈哈收到！")))
	// Burst minute (3 sent msgs in 10:30)
	addMsg(0, lin, self, 2, bjtTS(2026, 3, 2, 10, 30, 5), false, encodeRichTextPB(segText("收到")))
	addMsg(0, lin, self, 15, bjtTS(2026, 3, 2, 10, 30, 20), false, nil)  // sent file
	addMsg(0, lin, self, 48, bjtTS(2026, 3, 2, 10, 30, 45), false, nil)  // sent photo
	// Received file & photo
	addMsg(0, lin, lin, 221, bjtTS(2026, 3, 2, 10, 35, 0), true, nil)    // received cloud file
	addMsg(0, lin, lin, 14, bjtTS(2026, 3, 2, 10, 36, 0), true, nil)     // received legacy photo
	// Other media sent: sticker(29), voice(16), video(17), link(13), forward(4), mixed(123), announce(570)
	addMsg(0, lin, self, 29, bjtTS(2026, 3, 2, 14, 0, 0), false, nil)    // emoji
	addMsg(0, lin, self, 16, bjtTS(2026, 3, 2, 14, 1, 0), false, nil)    // voice
	addMsg(0, lin, self, 17, bjtTS(2026, 3, 2, 14, 2, 0), false, nil)    // video
	addMsg(0, lin, self, 13, bjtTS(2026, 3, 2, 14, 3, 0), false, nil)    // link
	addMsg(0, lin, self, 4, bjtTS(2026, 3, 2, 14, 4, 0), false, nil)     // forward
	// System/revoked message (ignored from sent/calendar/weekdays, counted in total)
	addMsg(0, lin, self, 1011, bjtTS(2026, 3, 2, 14, 5, 0), false, []byte("该消息已被撤回"))

	// Day 2 (2026-03-03 Tue): VMCONTENT_content fallback + DM with 周明远 + Named Group
	vmLID := addMsg(0, zhou, self, 2, bjtTS(2026, 3, 3, 9, 0, 0), false, nil) // empty content -> VMCONTENT_content
	if _, err := infoDB.Exec(`INSERT INTO VMCONTENT_content (docid, c0content) VALUES (?, ?)`, vmLID, "合同方案和审计报告需要同步评审"); err != nil {
		t.Fatal(err)
	}
	addMsg(0, zhou, zhou, 2, bjtTS(2026, 3, 3, 9, 10, 0), true, encodeRichTextPB(segText("没问题，上午对齐")))
	addMsg(1, 90001, self, 123, bjtTS(2026, 3, 3, 15, 0, 0), false, encodeMixed123PB("数智化架构方案评审材料请查收"))
	addMsg(1, 90001, chen, 2, bjtTS(2026, 3, 3, 15, 5, 0), true, encodeRichTextPB(segText("已收到，感谢")))

	// Day 3 (2026-03-04 Wed): Unnamed group + Late-night message + Follow-up
	addMsg(1, 90002, self, 570, bjtTS(2026, 3, 4, 11, 0, 0), false, encodeAnnouncement570PB("项目合同评审日程通知"))
	addMsg(1, 90002, zhou, 2, bjtTS(2026, 3, 4, 11, 5, 0), true, encodeRichTextPB(segText("好的")))
	addMsg(0, lin, self, 2, bjtTS(2026, 3, 4, 23, 30, 0), false, encodeRichTextPB(segText("今晚把审计报告终版搞定")))
	// Late-night after midnight (01:20 on 2026-03-05 -> latest night timestamp; followed by 01:40)
	addMsg(0, lin, self, 2, bjtTS(2026, 3, 5, 1, 20, 0), false, encodeRichTextPB(segText("收到")))
	addMsg(0, lin, self, 2, bjtTS(2026, 3, 5, 1, 40, 0), false, encodeRichTextPB(segText("晚安")))
	// Note: 2026-03-05 makes it a 4-day consecutive streak (03-02..03-05)!

	// Bot & App channels (must NOT appear in dmRank/friends/rooms!)
	addMsg(0, 80001, self, 2, bjtTS(2026, 3, 2, 16, 0, 0), false, encodeRichTextPB(segText("备忘录材料")))
	addMsg(0, 80001, 80001, 2, bjtTS(2026, 3, 2, 16, 1, 0), true, encodeRichTextPB(segText("已同步")))
	addMsg(6, 80002, 80002, 38, bjtTS(2026, 3, 2, 16, 2, 0), true, nil)
	addMsg(3, 80003, 80003, 565, bjtTS(2026, 3, 2, 16, 3, 0), true, nil)
	addMsg(7, 80004, 80004, 38, bjtTS(2026, 3, 2, 16, 4, 0), true, nil)

	// Undated message (0 < send_time <= MinValidTimestamp)
	addMsg(0, lin, self, 2, 12345, false, encodeRichTextPB(segText("无效时间戳")))

	return infoPath, sessionPath, infoDB, sessionDB
}

func TestBuildFromDB_CompleteSixChapters(t *testing.T) {
	dir := t.TempDir()
	_, _, infoDB, sessionDB := createSyntheticDBs(t, dir)
	defer infoDB.Close()
	defer sessionDB.Close()

	// selfUID == 0 tests auto-detection!
	stats, err := BuildFromDB(infoDB, sessionDB, 0)
	if err != nil {
		t.Fatalf("BuildFromDB failed: %v", err)
	}

	if stats.Version != CurrentStatsVersion {
		t.Fatalf("Version = %d, want %d", stats.Version, CurrentStatsVersion)
	}
	if !stats.Links {
		t.Fatalf("expected Links=true")
	}
	if stats.Undated != 1 {
		t.Fatalf("Undated = %d, want 1", stats.Undated)
	}
	if stats.First != "2025-12-31" || stats.Last != "2026-03-05" {
		t.Fatalf("unexpected date span: first=%q last=%q", stats.First, stats.Last)
	}
	if stats.Span != 65 {
		t.Fatalf("Span = %d, want 65 (2025-12-31..2026-03-05 inclusive)", stats.Span)
	}
	if stats.Chats != 8 {
		t.Fatalf("Chats = %d, want 8", stats.Chats)
	}

	// Verify 2026 bucket & EVERY single required frontend JSON field!
	rawJSON, err := json.Marshal(stats)
	if err != nil {
		t.Fatalf("json.Marshal(stats): %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	yearsObj, ok := decoded["years"].(map[string]any)
	if !ok {
		t.Fatalf("missing years map in JSON")
	}
	if _, ok := yearsObj["2025"]; !ok {
		t.Fatalf("expected 2025 year bucket")
	}
	y2026JSON, ok := yearsObj["2026"].(map[string]any)
	if !ok {
		t.Fatalf("expected 2026 year bucket")
	}

	requiredYearKeys := []string{
		"heat", "cloud", "late", "nextAfter", "lateType", "firstSent", "early", "quick",
		"dmRank", "peakChats", "peakHr", "peakHrN", "burstAt", "burstN", "total", "allDays",
		"count", "first", "last", "sent", "chars", "active", "peak", "streak", "hours",
		"months", "words", "faces", "night", "dm", "groups", "friends", "rooms", "text",
		"photos", "files", "emoji", "voice", "videos", "inFiles", "inPhotos", "allDM",
		"allRooms", "weekdays", "hourDayGrid", "dayCalendar",
	}
	for _, k := range requiredYearKeys {
		if _, exists := y2026JSON[k]; !exists {
			t.Errorf("missing required per-year JSON key %q", k)
		}
	}

	y2026 := stats.Years["2026"]

	// Media counters
	if got := y2026.Files; got != 1 {
		t.Errorf("files = %d, want 1", got)
	}
	if got := y2026.InFiles; got != 1 {
		t.Errorf("inFiles = %d, want 1", got)
	}
	if got := y2026.Photos; got != 1 {
		t.Errorf("photos = %d, want 1", got)
	}
	if got := y2026.InPhotos; got != 1 {
		t.Errorf("inPhotos = %d, want 1", got)
	}
	if got := y2026.Emoji; got != 1 {
		t.Errorf("emoji = %d, want 1", got)
	}
	if got := y2026.Voice; got != 1 {
		t.Errorf("voice = %d, want 1", got)
	}
	if got := y2026.Videos; got != 1 {
		t.Errorf("videos = %d, want 1", got)
	}
	// Sent text: 2026-03-02 (4 texts incl bot memo), 03-03 (2: vmFallback + ct=123), 03-04 (2: ct=570 + night), 03-05 (2) = 10
	if got := y2026.Text; got != 10 {
		t.Errorf("text = %d, want 10", got)
	}

	// Streak (2026-03-02 .. 2026-03-05 = 4 days)
	streak := y2026.Streak
	if streak.Days != 4 || streak.Start != "2026-03-02" || streak.End != "2026-03-05" {
		t.Errorf("unexpected streak: %+v", streak)
	}

	// Rhythm: hours, months, weekdays, hourDayGrid, dayCalendar
	hours := y2026.Hours
	if len(hours) != 24 || hours[10] != 3 || hours[7] != 2 || hours[1] != 2 || hours[23] != 1 {
		t.Errorf("unexpected hours distribution: %v", hours)
	}
	months := y2026.Months
	if len(months) != 12 || months[2] != y2026.Sent {
		t.Errorf("unexpected months: %v (sent=%v)", months, y2026.Sent)
	}
	weekdays := y2026.Weekdays
	if len(weekdays) != 7 || weekdays[0] == 0 || weekdays[1] == 0 || weekdays[2] == 0 || weekdays[3] == 0 {
		t.Errorf("unexpected weekdays (Mon..Thu should be >0): %v", weekdays)
	}
	grid := y2026.HourDayGrid
	if len(grid) != 7 || len(grid[0]) != 24 {
		t.Fatalf("unexpected hourDayGrid dims: %dx%d", len(grid), len(grid[0]))
	}
	cal := y2026.DayCalendar
	// Note: revoked ct=1011 on 2026-03-02 must NOT be in dayCalendar!
	if cal["2026-03-05"] != 2 {
		t.Errorf("dayCalendar[2026-03-05] = %d, want 2", cal["2026-03-05"])
	}
	if cal["2026-03-02"] <= 0 {
		t.Errorf("expected positive dayCalendar[2026-03-02]")
	}

	// Night & Early & Burst
	if y2026.Night != 3 {
		t.Errorf("night = %d, want 3 (23:30, 01:20, 01:40)", y2026.Night)
	}
	if y2026.Late != "2026-03-05 01:40" {
		t.Errorf("late = %q, want 2026-03-05 01:40", y2026.Late)
	}
	if y2026.Early != "2026-03-02 07:15" {
		t.Errorf("early = %q, want 2026-03-02 07:15", y2026.Early)
	}
	if y2026.BurstAt != "2026-03-02 10:30" || y2026.BurstN != 3 {
		t.Errorf("burst = (%q, %v), want (2026-03-02 10:30, 3)", y2026.BurstAt, y2026.BurstN)
	}

	// Contacts: 63-bit CONVERSATION.LID lossless string penetration + bot/app exclusion!
	dmRank := y2026.DMRank
	if len(dmRank) != 2 {
		t.Fatalf("dmRank len = %d, want 2 (林知夏 & 周明远; bots/apps excluded), got %+v", len(dmRank), dmRank)
	}
	if dmRank[0].ChatID != "7553852506404138667" || dmRank[0].Name != "林知夏" {
		t.Errorf("dmRank[0] = %+v, want chatID=\"7553852506404138667\", name=林知夏", dmRank[0])
	}
	if dmRank[1].ChatID != "7553852506404138592" || dmRank[1].Name != "周明远" {
		t.Errorf("dmRank[1] = %+v, want chatID=\"7553852506404138592\", name=周明远", dmRank[1])
	}

	friends := y2026.Friends
	if len(friends) != 2 {
		t.Fatalf("friends len = %d, want 2, got %+v", len(friends), friends)
	}
	if friends[0].ChatID != "7553852506404138667" || friends[1].ChatID != "7553852506404138592" {
		t.Errorf("friends chatIDs mismatch: %+v", friends)
	}

	// Heat: mutual laughter on 2026-03-02 with 林知夏 (LID=7553852506404138667)
	heat := y2026.Heat
	foundLinLaugh := false
	for _, h := range heat {
		if h.ChatID == "7553852506404138667" {
			if len(h.Laugh) == 12 && h.Laugh[2] == 1 {
				foundLinLaugh = true
			}
		}
	}
	if !foundLinLaugh {
		t.Errorf("expected mutual laughter day in March for LID=7553852506404138667 in heat, got %+v", heat)
	}

	// Rooms: named group (LID=7553852506404138540) + unnamed group synthesized from member_bin (LID=7553852506404139202)
	rooms := y2026.Rooms
	if len(rooms) != 2 {
		t.Fatalf("rooms len = %d, want 2, got %+v", len(rooms), rooms)
	}
	roomsByID := map[string]string{}
	for _, r := range rooms {
		roomsByID[r.ChatID] = r.Name
	}
	if roomsByID["7553852506404138540"] != "数智化协同组" {
		t.Errorf("room 7553852506404138540 name = %q, want 数智化协同组", roomsByID["7553852506404138540"])
	}
	if roomsByID["7553852506404139202"] != "周明远、陈思齐" {
		t.Errorf("room 7553852506404139202 synthesized name = %q, want 周明远、陈思齐", roomsByID["7553852506404139202"])
	}

	// Verify JSON round-trip preserves exact 63-bit string chatIDs (no IEEE-754 float64 rounding!)
	jsonDMRank := y2026JSON["dmRank"].([]any)
	if got := jsonDMRank[0].(map[string]any)["chatId"].(string); got != "7553852506404138667" {
		t.Fatalf("JSON dmRank[0] chatID = %q, want 7553852506404138667", got)
	}
	if got := jsonDMRank[1].(map[string]any)["chatId"].(string); got != "7553852506404138592" {
		t.Fatalf("JSON dmRank[1] chatID = %q, want 7553852506404138592", got)
	}
	jsonFriends := y2026JSON["friends"].([]any)
	if got := jsonFriends[0].(map[string]any)["chatId"].(string); got != "7553852506404138667" {
		t.Fatalf("JSON friends[0] chatID = %q, want 7553852506404138667", got)
	}
	jsonHeat := y2026JSON["heat"].([]any)
	if got := jsonHeat[0].(map[string]any)["chatId"].(string); got != "7553852506404138667" {
		t.Fatalf("JSON heat[0] chatID = %q, want 7553852506404138667", got)
	}
	jsonRooms := y2026JSON["rooms"].([]any)
	jsonRoomIDs := map[string]bool{}
	for _, r := range jsonRooms {
		jsonRoomIDs[r.(map[string]any)["chatId"].(string)] = true
	}
	if !jsonRoomIDs["7553852506404138540"] || !jsonRoomIDs["7553852506404139202"] {
		t.Fatalf("JSON rooms lost 63-bit string IDs: %+v", jsonRoomIDs)
	}

	// Cloud, Quick Replies, Faces
	cloud := y2026.Cloud
	if len(cloud) == 0 {
		t.Fatalf("expected non-empty cloud")
	}
	for _, row := range cloud {
		if utf8.RuneCountInString(row.Word) < 2 {
			t.Fatalf("cloud emitted single-char token %q", row.Word)
		}
	}
	quick := y2026.Quick
	if len(quick) == 0 || quick[0].Word != "收到" || quick[0].Count != 2 {
		t.Errorf("unexpected quick replies: %+v", quick)
	}
	for _, row := range quick {
		if utf8.RuneCountInString(row.Word) < 2 {
			t.Fatalf("quick emitted single-char token %q", row.Word)
		}
	}
	faces := y2026.Faces
	if len(faces) == 0 || faces[0].Word != "呲牙" || faces[0].Count != 1 {
		t.Errorf("unexpected faces: %+v", faces)
	}
}

func TestLoadOrBuildCache_HitInvalidationAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	infoPath, sessionPath, infoDB, sessionDB := createSyntheticDBs(t, dir)
	defer infoDB.Close()
	defer sessionDB.Close()

	cachePath := filepath.Join(dir, "cache", "insights_cache.json")
	fp1 := ComputeDBFingerprint(infoPath, sessionPath)
	if fp1 == "" {
		t.Fatalf("expected non-empty DB fingerprint")
	}

	// 1. Cold build & save
	fresh, err := LoadOrBuildCache(cachePath, fp1, infoDB, sessionDB, 0)
	if err != nil {
		t.Fatalf("cold LoadOrBuildCache: %v", err)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected cache file created at %s: %v", cachePath, err)
	}

	// 2. Warm cache hit — passing nil DBs proves zero SQL queries run!
	t0 := time.Now()
	cached, err := LoadOrBuildCache(cachePath, fp1, nil, nil, 0)
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatalf("warm cache hit failed: %v", err)
	}
	if elapsed > 100*time.Millisecond {
		t.Errorf("cache hit unexpectedly slow: %v", elapsed)
	}
	freshJSON, _ := json.Marshal(fresh)
	cachedJSON, _ := json.Marshal(cached)
	if string(freshJSON) != string(cachedJSON) {
		t.Fatalf("cached JSON differs from fresh JSON:\nfresh:  %s\ncached: %s", freshJSON, cachedJSON)
	}

	// 3. Fingerprint invalidation after DB update
	if _, err := infoDB.Exec(
		`INSERT INTO MESSAGE (LID, RID, message_type, conv_id, seq, sender_id, content_type, send_time, flag, content) VALUES (?, ?, 0, 20001, 999, 10001, 2, ?, 2, ?)`,
		999, 999, bjtTS(2026, 4, 1, 10, 0, 0), encodeRichTextPB(segText("新增季度审计报告")),
	); err != nil {
		t.Fatal(err)
	}
	fp2 := fp1 + "|v2"
	rebuilt, err := LoadOrBuildCache(cachePath, fp2, infoDB, sessionDB, 0)
	if err != nil {
		t.Fatalf("rebuilt LoadOrBuildCache: %v", err)
	}
	if rebuilt.Total != fresh.Total+1 {
		t.Fatalf("expected rebuilt.Total=%d, got %d", fresh.Total+1, rebuilt.Total)
	}

	// 4. Stale cache versions (version=1, version=2) or corrupt JSON recover cleanly
	for _, staleVer := range []int{1, 2} {
		if err := os.WriteFile(cachePath, []byte(fmt.Sprintf(`{"fingerprint":%q,"version":%d,"years":{"2026":{}}}`, fp2, staleVer)), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, ok := LoadCache(cachePath, fp2); ok {
			t.Fatalf("expected version=%d cache to be rejected", staleVer)
		}
	}
	recovered, err := LoadOrBuildCache(cachePath, fp2, infoDB, sessionDB, 0)
	if err != nil || recovered.Version != CurrentStatsVersion {
		t.Fatalf("failed to recover from stale cache version: err=%v stats=%+v", err, recovered)
	}

	if err := os.WriteFile(cachePath, []byte(`{corrupt json`), 0o644); err != nil {
		t.Fatal(err)
	}
	recovered2, err := LoadOrBuildCache(cachePath, fp2, infoDB, sessionDB, 0)
	if err != nil || recovered2.Total != rebuilt.Total {
		t.Fatalf("failed to recover from corrupt cache: err=%v stats=%+v", err, recovered2)
	}

	// 5. Concurrent reads & builds
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			fp := fp2
			if idx%3 == 0 {
				fp = fmt.Sprintf("concurrent-fp-%d", idx)
			}
			if _, err := LoadOrBuildCache(cachePath, fp, infoDB, sessionDB, 10001); err != nil {
				t.Errorf("concurrent LoadOrBuildCache %d: %v", idx, err)
			}
		}(i)
	}
	wg.Wait()
}

func TestBuildFromDB_EdgeCasesAndNextAfter(t *testing.T) {
	if _, err := BuildFromDB(nil, nil, 0); err == nil {
		t.Fatalf("expected error on nil infoDB")
	}

	// Minimal Info.db WITHOUT VMCONTENT_content and with sessionDB == nil
	dbPath := filepath.Join(t.TempDir(), "minimal.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1) // verifies zero nested-query deadlock!

	_, err = db.Exec(`
		CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, name TEXT, conversationtype INTEGER, member_bin BLOB);
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, RID INTEGER, message_type INTEGER, conv_id INTEGER, seq INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, flag INTEGER, content BLOB);
		INSERT INTO CONVERSATION VALUES (42, 30001, '张明', 0, NULL);
	`)
	if err != nil {
		t.Fatal(err)
	}

	// Empty MESSAGE table -> error
	if _, err := BuildFromDB(db, nil, 0); err == nil {
		t.Fatalf("expected error on empty MESSAGE table")
	}

	// Insert late-night 04:30 followed by morning 05:10 (same Beijing day, within 5400s -> nextAfter!)
	_, err = db.Exec(`INSERT INTO MESSAGE VALUES
		(1, 1, 0, 30001, 1, 10001, 2, ?, 2, ?),
		(2, 2, 0, 30001, 2, 10001, 2, ?, 2, ?),
		(3, 3, 0, 30001, 3, 30001, 2, ?, 18, ?)`,
		bjtTS(2026, 6, 15, 4, 30, 0), encodeRichTextPB(segText("凌晨提交部署方案")),
		bjtTS(2026, 6, 15, 5, 10, 0), encodeRichTextPB(segText("早班验证通过")),
		bjtTS(2026, 6, 15, 5, 15, 0), encodeRichTextPB(segText("辛苦了")),
	)
	if err != nil {
		t.Fatal(err)
	}

	stats, err := BuildFromDB(db, nil, 0)
	if err != nil {
		t.Fatalf("BuildFromDB minimal: %v", err)
	}
	y := stats.Years["2026"]
	if y.Late != "2026-06-15 04:30" {
		t.Errorf("late = %q, want 2026-06-15 04:30", y.Late)
	}
	if y.NextAfter != "2026-06-15 05:10" {
		t.Errorf("nextAfter = %q, want 2026-06-15 05:10", y.NextAfter)
	}
	if y.LateType != "文本" {
		t.Errorf("lateType = %q, want 文本", y.LateType)
	}
	dmRank := y.DMRank
	if len(dmRank) != 1 || dmRank[0].ChatID != "42" {
		t.Errorf("expected CONVERSATION.LID=\"42\" in dmRank, got %+v", dmRank)
	}
}

func TestWordFrequenciesV2_LargeCorpusAccessorVariety(t *testing.T) {
	// >= 20 messages activates strict Accessor Variety (leftDiv >= 2 && rightDiv >= 2) and substring absorption.
	msgs := make([]string, 0, 30)
	prefixes := []string{"查看", "推进", "更新", "核对", "同步", "评审"}
	suffixes := []string{"进展", "结果", "内容", "详情", "安排", "计划"}
	for i := 0; i < 24; i++ {
		p := prefixes[i%len(prefixes)]
		s := suffixes[(i/2)%len(suffixes)]
		// "数据治理" appears with 6 distinct left and 6 distinct right neighbors;
		// "独孤片段" appears only in one fixed template so its accessor variety stays 1 and should be filtered out.
		msgs = append(msgs, fmt.Sprintf("%s数据治理%s，固定前缀独孤片段固定后缀", p, s))
	}

	freqs := WordFrequencies(msgs)
	got := map[string]int{}
	for _, row := range freqs {
		w := row.Word
		if utf8.RuneCountInString(w) < 2 {
			t.Fatalf("emitted single-char token %q", w)
		}
		got[w] = row.Count
	}
	if got["数据治理"] != 24 {
		t.Errorf("expected 数据治理 count=24, got %d (all=%v)", got["数据治理"], got)
	}
	if got["独孤片段"] > 0 {
		t.Errorf("expected fixed-context phrase 独孤片段 filtered by Accessor Variety, got %d", got["独孤片段"])
	}
	// Substring absorption: "据治" inside "数据治理" must be absorbed!
	if got["据治"] > 0 {
		t.Errorf("expected broken interior fragment 据治 absorbed by 数据治理, got %d", got["据治"])
	}
}

func TestWordFrequencies_CaseInsensitiveURLStripping(t *testing.T) {
	msgs := []string{
		"请看文档 HTTPS://UPPER.EXAMPLE.COM/AlphaBeta 和 HTTP://MIXED.TEST/GammaDelta 审计报告",
		"再次确认 HTTP://UPPER.EXAMPLE.COM/AlphaBeta 审计报告",
	}
	freqs := WordFrequencies(msgs)
	for _, row := range freqs {
		w := row.Word
		if w == "AlphaBeta" || w == "GammaDelta" || w == "UPPER" || w == "MIXED" || w == "EXAMPLE" {
			t.Fatalf("uppercase URL token leaked into WordFrequencies: %q (all=%v)", w, freqs)
		}
	}
}

func TestBuildFromDB_RevokedUndatedAndDuplicateConvTypes(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "audit_fixes.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = db.Exec(`
		CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, name TEXT, conversationtype INTEGER, member_bin BLOB);
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, RID INTEGER, message_type INTEGER, conv_id INTEGER, seq INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, flag INTEGER, content BLOB);
		INSERT INTO CONVERSATION VALUES
			(501, 30001, '赵一', 0, NULL),
			(502, 30002, '仅无日期会话', 0, NULL),
			(503, 30003, '仅系统消息会话', 0, NULL);
	`)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Normal dated DM messages with 赵一 (conv_id=30001, msg_type=0) + duplicate msg_type=2 resolving to same meta.lid=501
	// 2. Revoked ct=2 message with FlagRevoked (0x20) containing unique laughter & keyword that MUST NOT leak!
	// 3. send_time=0 and send_time IS NULL rows (undated!) on conv 30002 (undated-only conv must NOT inflate Chats/allDM)
	// 4. System-only conv 30003 (must NOT inflate Chats/allDM)
	_, err = db.Exec(`INSERT INTO MESSAGE VALUES
		(1, 1, 0, 30001, 1, 10001, 2, ?, ?, ?),
		(2, 2, 0, 30001, 2, 30001, 2, ?, ?, ?),
		(3, 3, 2, 30001, 3, 10001, 2, ?, ?, ?),
		(4, 4, 0, 30001, 4, 10001, 2, ?, ?, ?),
		(5, 5, 0, 30002, 1, 10001, 2, 0, ?, ?),
		(6, 6, 0, 30002, 2, 10001, 2, NULL, ?, ?),
		(7, 7, 0, 30003, 1, 10001, 1011, ?, ?, ?)`,
		bjtTS(2026, 7, 1, 10, 0, 0), int64(0x02), encodeRichTextPB(segText("正常审计报告确认")),
		bjtTS(2026, 7, 1, 10, 5, 0), int64(0x12), encodeRichTextPB(segText("收到方案")),
		bjtTS(2026, 7, 2, 11, 0, 0), int64(0x02), encodeRichTextPB(segText("同会话不同消息类型")),
		bjtTS(2026, 7, 3, 12, 0, 0), int64(0x02|protobuf.FlagRevoked), encodeRichTextPB(segText("哈哈哈绝密撤回词条绝密撤回词条")),
		int64(0x02), encodeRichTextPB(segText("零时间戳消息")),
		int64(0x02), encodeRichTextPB(segText("空时间戳消息")),
		bjtTS(2026, 7, 4, 9, 0, 0), int64(0x02), []byte("系统提示"),
	)
	if err != nil {
		t.Fatal(err)
	}

	stats, err := BuildFromDB(db, nil, 10001)
	if err != nil {
		t.Fatalf("BuildFromDB: %v", err)
	}

	// Revoked row #4 is skipped completely: Total = 6 (rows 1,2,3,5,6,7), Undated = 2 (rows 5,6).
	if stats.Total != 6 {
		t.Fatalf("stats.Total = %d, want 6 (revoked excluded)", stats.Total)
	}
	if stats.Undated != 2 {
		t.Fatalf("stats.Undated = %d, want 2 (send_time=0 and NULL)", stats.Undated)
	}
	// Only conv 501 has dated non-ignored messages (conv 502 undated-only, conv 503 system-only, msg_type=0&2 merged into chatID=501).
	if stats.Chats != 1 {
		t.Fatalf("stats.Chats = %d, want 1", stats.Chats)
	}

	y2026 := stats.Years["2026"]
	if got := y2026.AllDM; got != 1 {
		t.Fatalf("allDM = %d, want 1", got)
	}
	if got := y2026.Sent; got != 2 {
		t.Fatalf("sent = %d, want 2 (rows 1 and 3; revoked row 4 excluded)", got)
	}
	cal := y2026.DayCalendar
	if cal["2026-07-03"] != 0 {
		t.Fatalf("revoked message day 2026-07-03 leaked into dayCalendar: %v", cal)
	}
	for _, row := range y2026.Cloud {
		if w := row.Word; w == "绝密撤回" || w == "撤回词条" || w == "绝密" {
			t.Fatalf("revoked message token %q leaked into word cloud: %v", w, y2026.Cloud)
		}
	}
	dmRank := y2026.DMRank
	if len(dmRank) != 1 || dmRank[0].ChatID != "501" || dmRank[0].Total != 3 {
		t.Fatalf("expected merged single dmRank row for chatID=501 with total=3, got %+v", dmRank)
	}
}

func TestLoadOrBuildCache_Mode0600AndSaveFailureGraceful(t *testing.T) {
	dir := t.TempDir()
	infoPath, sessionPath, infoDB, sessionDB := createSyntheticDBs(t, dir)
	defer infoDB.Close()
	defer sessionDB.Close()

	fp := ComputeDBFingerprint(infoPath, sessionPath)
	cachePath := filepath.Join(dir, "secure_cache", "insights.json")
	if _, err := LoadOrBuildCache(cachePath, fp, infoDB, sessionDB, 0); err != nil {
		t.Fatalf("LoadOrBuildCache: %v", err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(cachePath)
		if err != nil {
			t.Fatalf("stat cache: %v", err)
		}
		if perm := st.Mode().Perm(); perm != 0o600 {
			t.Fatalf("cache file mode = %#o, want 0600", perm)
		}
	}

	// Force SaveCache failure by making the parent path a regular file instead of a directory.
	blocker := filepath.Join(dir, "not_a_dir")
	if err := os.WriteFile(blocker, []byte("block"), 0o600); err != nil {
		t.Fatal(err)
	}
	badCachePath := filepath.Join(blocker, "insights.json")
	stats, err := LoadOrBuildCache(badCachePath, fp, infoDB, sessionDB, 0)
	if err != nil || stats == nil || stats.Total == 0 {
		t.Fatalf("LoadOrBuildCache should still return freshly computed stats when SaveCache fails, got err=%v stats=%+v", err, stats)
	}
}

func BenchmarkBuildFromDB_130k(b *testing.B) {
	dir := b.TempDir()
	infoPath := filepath.Join(dir, "Info.db")
	sessionPath := filepath.Join(dir, "Session.db")

	infoDB, err := sql.Open("sqlite", infoPath)
	if err != nil {
		b.Fatal(err)
	}
	defer infoDB.Close()
	sessionDB, err := sql.Open("sqlite", sessionPath)
	if err != nil {
		b.Fatal(err)
	}
	defer sessionDB.Close()

	_, _ = sessionDB.Exec(`CREATE TABLE USER (RID INTEGER PRIMARY KEY, name LONGVARCHAR);`)
	txU, _ := sessionDB.Begin()
	stU, _ := txU.Prepare(`INSERT INTO USER VALUES (?, ?)`)
	for i := 1; i <= 2000; i++ {
		_, _ = stU.Exec(int64(10000+i), fmt.Sprintf("同事%04d", i))
	}
	stU.Close()
	_ = txU.Commit()

	_, _ = infoDB.Exec(`
		PRAGMA synchronous = OFF;
		PRAGMA journal_mode = MEMORY;
		CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, name LONGVARCHAR, conversationtype INTEGER, member_bin BLOB);
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, RID INTEGER, message_type INTEGER, conv_id INTEGER, seq INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, flag INTEGER, content BLOB);
		CREATE INDEX MESSAGE_INDEX ON MESSAGE (conv_id, message_type, send_time, content_type, RID);
	`)

	tx, _ := infoDB.Begin()
	stC, _ := tx.Prepare(`INSERT INTO CONVERSATION VALUES (?, ?, ?, ?, NULL)`)
	for c := 1; c <= 200; c++ {
		ct := 0
		if c > 140 {
			ct = 1
		}
		_, _ = stC.Exec(int64(c), int64(20000+c), fmt.Sprintf("会话%03d", c), ct)
	}
	stC.Close()

	samples := [][]byte{
		encodeRichTextPB(segText("请查收最新的审计报告和合同方案，今天下午开会对齐")),
		encodeRichTextPB(segText("收到，没问题")),
		encodeRichTextPB(segText("智能体工作流测试已经上线部署 [呲牙]")),
		encodeRichTextPB(segText("好的，辛苦了，稍等我同步一下数据平台指标")),
		encodeRichTextPB(segText("哈哈哈太快了吧，这个架构方案很清晰")),
	}

	stM, _ := tx.Prepare(`INSERT INTO MESSAGE VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	baseTS := bjtTS(2024, 1, 1, 8, 0, 0)
	const totalRows = 130_000
	for i := 1; i <= totalRows; i++ {
		c := (i % 200) + 1
		convID := int64(20000 + c)
		msgType := 0
		if c > 140 {
			msgType = 1
		}
		sender := int64(10001)
		flag := int64(0x02)
		if i%2 == 0 {
			sender = convID
			flag = 0x12
		}
		ct := 2
		var payload []byte
		switch i % 10 {
		case 0:
			ct = 15
		case 1:
			ct = 48
		case 9:
			ct = 1011
		default:
			payload = samples[i%len(samples)]
		}
		ts := baseTS + int64(i)*600
		_, _ = stM.Exec(int64(i), int64(i), msgType, convID, int64(i), sender, ct, ts, flag, payload)
	}
	stM.Close()
	_ = tx.Commit()

	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		st, err := BuildFromDB(infoDB, sessionDB, 0)
		if err != nil {
			b.Fatal(err)
		}
		if st.Total != totalRows {
			b.Fatalf("got total=%d want %d", st.Total, totalRows)
		}
	}
}
