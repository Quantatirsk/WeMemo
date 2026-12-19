package glimmer

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func appendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}
func pbVarintField(num int, v uint64) []byte {
	return appendVarint(appendVarint(nil, uint64(num<<3|0)), v)
}
func pbBytesField(num int, data []byte) []byte {
	b := appendVarint(nil, uint64(num<<3|2))
	b = appendVarint(b, uint64(len(data)))
	return append(b, data...)
}
func encodeRichTextPB(text string) []byte {
	inner := pbBytesField(1, []byte(text))
	item := append(pbVarintField(1, 0), pbBytesField(2, inner)...)
	return pbBytesField(1, item)
}
func encodeFilePB(name, md5 string) []byte {
	b := pbBytesField(2, []byte(name))
	if md5 != "" {
		b = append(b, pbBytesField(10, []byte(md5))...)
	}
	return b
}
func bjt(y int, m time.Month, d, hr, mn int) int64 {
	return time.Date(y, m, d, hr, mn, 0, 0, BeijingTZ).Unix()
}

func seedSyntheticGlimmerDBs(t *testing.T, dir string) (string, string, *sql.DB, *sql.DB) {
	t.Helper()
	infoPath := filepath.Join(dir, "Info.db")
	sessPath := filepath.Join(dir, "Session.db")
	infoDB, err := sql.Open("sqlite", infoPath)
	if err != nil {
		t.Fatal(err)
	}
	sessDB, err := sql.Open("sqlite", sessPath)
	if err != nil {
		t.Fatal(err)
	}

	_, err = sessDB.Exec(`
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, name LONGVARCHAR);
		CREATE TABLE DEPARTMENT (RID INTEGER PRIMARY KEY, name LONGVARCHAR, parent_RID INTEGER);
		CREATE TABLE MYHEAD (UID INTEGER, departmentid INTEGER);
		CREATE TABLE SaaSUserData (rid INTEGER, saas_vid INTEGER, attr INTEGER);
		INSERT INTO DEPARTMENT VALUES (1, '总部', 0), (10, '审计管理处', 1), (20, '审计三处', 1), (30, '信息中心', 1);
		INSERT INTO USER VALUES (10001, '我'), (20001, '林知夏'), (20002, '周明远'), (20003, '顾言之');
		INSERT INTO MYHEAD VALUES (10001, 10), (20001, 10), (20002, 20), (20003, 30);
		INSERT INTO SaaSUserData VALUES (10001, 10001, 0);
	`)
	if err != nil {
		t.Fatal(err)
	}

	_, err = infoDB.Exec(`
		CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, name LONGVARCHAR, conversationtype INTEGER, member_bin BLOB);
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, RID INTEGER, message_type INTEGER, conv_id INTEGER, seq INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, flag INTEGER, content BLOB);
		INSERT INTO CONVERSATION VALUES
			(7001, 20001, '林知夏', 0, NULL),
			(7002, 20002, '周明远', 0, NULL),
			(7003, 20003, '顾言之', 0, NULL),
			(9001, 90001, '数智化审计工作组', 1, NULL),
			(9002, 90002, '整改推进协调群', 1, NULL);
	`)
	if err != nil {
		t.Fatal(err)
	}

	stmt, err := infoDB.Prepare(`INSERT INTO MESSAGE VALUES (?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()

	lid := int64(1)
	add := func(mt int, cid, sid int64, ct int, ts int64, inc bool, blob []byte) {
		flag := int64(2)
		if inc {
			flag |= 16
		}
		if _, err := stmt.Exec(lid, lid, mt, cid, lid, sid, ct, ts, flag, blob); err != nil {
			t.Fatal(err)
		}
		lid++
	}

	// 2024: 整改跟踪 with 周明远
	for m := 1; m <= 12; m++ {
		ts := bjt(2024, time.Month(m), 10, 10, 0)
		add(0, 20002, 10001, 2, ts, false, encodeRichTextPB("经济责任审计整改底稿核查清单已更新，请复核"))
		add(0, 20002, 20002, 2, ts+180, true, encodeRichTextPB("收到，马上核查整改底稿"))
		add(1, 90002, 10001, 2, ts+600, false, encodeRichTextPB("整改推进节点请各位按期反馈进度"))
		add(1, 90002, 20002, 2, ts+900, true, encodeRichTextPB("审计三处整改台账已完成"))
		add(1, 90002, 20001, 2, ts+1200, true, encodeRichTextPB("管理处已同步汇总"))
	}
	// File version lineage + MD5 cascade
	add(1, 90002, 10001, 15, bjt(2024, 5, 10, 11, 0), false, encodeFilePB("20240510审计平台需求方案_初稿.docx", "md5a"))
	add(1, 90001, 20003, 15, bjt(2025, 3, 12, 14, 0), true, encodeFilePB("审计平台需求方案_v2.pdf", "md5b"))
	add(0, 20001, 10001, 15, bjt(2025, 3, 12, 15, 0), false, encodeFilePB("审计平台需求方案_v2.pdf", "md5b"))

	// 2025-2026: 数智化大模型 with 林知夏 + 顾言之
	for _, y := range []int{2025, 2026} {
		for m := 1; m <= 12; m++ {
			ts := bjt(y, time.Month(m), 15, 15, 0)
			add(0, 20001, 10001, 2, ts, false, encodeRichTextPB("数智化审计平台大模型报告PPT初稿已完成 [呲牙]"))
			add(0, 20001, 20001, 2, ts+120, true, encodeRichTextPB("哈哈哈太好了，下午会议室评审"))
			add(1, 90001, 10001, 2, ts+300, false, encodeRichTextPB("大模型推理部署与知识图谱接口测试通过"))
			add(1, 90001, 20003, 2, ts+420, true, encodeRichTextPB("信息中心已部署新版本模型"))
			add(1, 90001, 20001, 2, ts+540, true, encodeRichTextPB("论坛申报材料终稿已归档"))
		}
	}
	// Late night sample
	add(0, 20001, 10001, 2, bjt(2026, 6, 15, 1, 35), false, encodeRichTextPB("紧急报错已修复，今晚先到这"))

	return infoPath, sessPath, infoDB, sessDB
}

func TestBuildBaseStoreAndThreeCapabilityLevels(t *testing.T) {
	dir := t.TempDir()
	infoPath, sessPath, infoDB, sessDB := seedSyntheticGlimmerDBs(t, dir)
	defer infoDB.Close()
	defer sessDB.Close()

	cachePath := filepath.Join(dir, "glimmer_base_v5.json")
	fp := ComputeDBFingerprint(infoPath, sessPath)
	store, err := LoadOrBuildBaseStore(cachePath, fp, infoDB, sessDB, 10001, false)
	if err != nil {
		t.Fatalf("LoadOrBuildBaseStore: %v", err)
	}
	if len(store.Years) != 3 || store.Years[0] != "2026" {
		t.Fatalf("unexpected years: %v", store.Years)
	}
	if len(store.Months) != 36 {
		t.Fatalf("expected 36 continuous months, got %d", len(store.Months))
	}
	if len(store.People) < 3 {
		t.Fatalf("expected >=3 people, got %d", len(store.People))
	}
	if store.Self.L2Dept != "审计管理处" {
		t.Fatalf("expected self L2Dept 审计管理处, got %q", store.Self.L2Dept)
	}

	// Verify disk cache hit
	cached, ok := LoadBaseCache(cachePath, fp)
	if !ok || cached.TotalMessages != store.TotalMessages {
		t.Fatalf("expected cache hit matching total messages")
	}

	// Level 1: Base (no KG) - full history
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, BeijingTZ)
	arcBase := AssembleArchive(store, "all", nil, now)
	if !arcBase.HasData || arcBase.Capability.Level != SourceBase {
		t.Fatalf("L1 base archive invalid: hasData=%v level=%s", arcBase.HasData, arcBase.Capability.Level)
	}
	if arcBase.Sources.Archetypes != SourceApprox {
		t.Fatalf("expected L1 archetypes source=approx, got %s", arcBase.Sources.Archetypes)
	}
	if len(arcBase.Eras) < 2 {
		t.Fatalf("expected >=2 eras detected over 3-year shift, got %d", len(arcBase.Eras))
	}
	if len(arcBase.Topics.Topics) == 0 {
		t.Fatalf("expected L1 lexical topics non-empty")
	}
	if len(arcBase.Assets.Lineages) == 0 || !arcBase.Assets.Lineages[0].CrossFormat {
		t.Fatalf("expected cross-format stem lineage (.docx->.pdf), got %+v", arcBase.Assets.Lineages)
	}
	if len(arcBase.Assets.Cascades) == 0 {
		t.Fatalf("expected MD5 cascade detected, got 0")
	}
	if len(arcBase.Moments.OnThisDay) == 0 {
		t.Fatalf("expected OnThisDay for 06-15")
	}
	if len(arcBase.Signature.Stats) != 6 {
		t.Fatalf("expected 6 signature stats, got %d", len(arcBase.Signature.Stats))
	}

	// Single-year scope ("2026")
	arc2026 := AssembleArchive(store, "2026", nil, now)
	if arc2026.Scope != "2026" || arc2026.Overview.Messages <= 0 || arc2026.Overview.Messages >= arcBase.Overview.Messages {
		t.Fatalf("unexpected 2026 scope counts: %d vs all %d", arc2026.Overview.Messages, arcBase.Overview.Messages)
	}

	// Level 2: Graph-Offline with persisted anchors
	kgL2 := &KGEnrichment{
		Capability: Capability{Level: SourceGraph, KGState: "ready", EmbeddingOnline: false, KGEpisodes: 500},
		Topics: []Topic{
			{ID: 0, Label: "数智化审计 · 大模型", Monthly: make([]float64, len(store.Months)), Total: 120, Share: 0.6},
		},
		TopicMonths:     store.Months,
		ArchetypesReady: true,
		ArchetypeYears:  store.ArchByYear,
		VisualReady:     true,
		VisualTotal:     10,
		VisualClassified: 8,
		VisualBuckets:   []VisualBucket{{Key: "table_chart", Label: "报表 / 数据看板", Count: 5, Share: 0.5}},
	}
	kgL2.Topics[0].Monthly[len(store.Months)-1] = 20
	arcL2 := AssembleArchive(store, "all", kgL2, now)
	if arcL2.Capability.Level != SourceGraph || arcL2.Sources.Topics != SourceGraph || arcL2.Sources.Archetypes != SourceGraph || arcL2.Sources.Assets != SourceGraph {
		t.Fatalf("L2 sources mismatch: %+v", arcL2.Sources)
	}

	// Level 3: Semantic full
	kgL3 := *kgL2
	kgL3.Capability = Capability{Level: SourceSemantic, KGState: "ready", EmbeddingOnline: true, KGEpisodes: 500}
	kgL3.MonthDrift = map[string]float64{"2025-01": 48.0}
	arcL3 := AssembleArchive(store, "all", &kgL3, now)
	if arcL3.Capability.Level != SourceSemantic || arcL3.Sources.Eras != SourceSemantic || arcL3.Sources.Topics != SourceSemantic {
		t.Fatalf("L3 sources mismatch: %+v", arcL3.Sources)
	}
}

func TestGlimmerUncappedTotalsRedactionAndOutOfOrderReplyLatency(t *testing.T) {
	dir := t.TempDir()
	infoPath := filepath.Join(dir, "Info.db")
	sessPath := filepath.Join(dir, "Session.db")
	infoDB, err := sql.Open("sqlite", infoPath)
	if err != nil {
		t.Fatalf("open Info.db: %v", err)
	}
	defer infoDB.Close()
	sessDB, err := sql.Open("sqlite", sessPath)
	if err != nil {
		t.Fatalf("open Session.db: %v", err)
	}
	defer sessDB.Close()

	_, _ = infoDB.Exec(`
		CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, name TEXT, conversationtype INTEGER, member_bin BLOB);
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, conv_id INTEGER, message_type INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, flag INTEGER, content BLOB);
	`)
	_, _ = sessDB.Exec(`
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE DEPARTMENT (RID INTEGER PRIMARY KEY, name TEXT, parent_RID INTEGER);
		CREATE TABLE MYHEAD (UID INTEGER, departmentid INTEGER);
	`)
	_, _ = sessDB.Exec(`INSERT INTO USER VALUES (10001, '我')`)
	_, _ = sessDB.Exec(`INSERT INTO DEPARTMENT VALUES (1, '总部', 0), (2, '科技部', 1)`)
	_, _ = sessDB.Exec(`INSERT INTO MYHEAD VALUES (10001, 2)`)

	bjt := func(y, m, d, h, min int) int64 {
		return time.Date(y, time.Month(m), d, h, min, 0, 0, BeijingTZ).Unix()
	}

	lid := int64(1)
	add := func(convType int, rid, sender int64, ts int64, mine bool, txt string) {
		flag := 16
		if mine {
			flag = 0
		}
		_, err := infoDB.Exec(`INSERT INTO MESSAGE VALUES (?, ?, ?, ?, 2, ?, ?, ?)`,
			lid, rid, convType, sender, ts, flag, encodeRichTextPB(txt))
		if err != nil {
			t.Fatalf("insert msg: %v", err)
		}
		lid++
	}

	// Create 45 distinct colleagues (>40 display cap) and 28 groups (>24 display cap).
	for i := 1; i <= 45; i++ {
		uid := int64(30000 + i)
		_, _ = sessDB.Exec(`INSERT INTO USER VALUES (?, ?)`, uid, fmt.Sprintf("同事%02d", i))
		_, _ = sessDB.Exec(`INSERT INTO MYHEAD VALUES (?, 2)`, uid)
		_, _ = infoDB.Exec(`INSERT INTO CONVERSATION VALUES (?, ?, ?, 0, NULL)`, int64(100+i), uid, fmt.Sprintf("同事%02d", i))
		// First colleague tests secret redaction + out-of-order DM timestamps for reply latency!
		if i == 1 {
			// Insert reply BEFORE incoming message (higher LID, earlier send_time for incoming) to verify chronological sort.
			add(0, uid, 10001, bjt(2026, 3, 10, 10, 10), true, "紧急故障已处理，临时密钥 sk-secret1234567890abcdef 和 Bearer eyJhbGciOiJIUzI1NiJ9123456789 已清理")
			add(0, uid, uid, bjt(2026, 3, 10, 10, 0), false, "请排查 password=SuperSecretPassword999 的报错")
		} else {
			add(0, uid, 10001, bjt(2026, 3, 10, 11, i%50), true, "项目进展同步确认一下")
			add(0, uid, uid, bjt(2026, 3, 10, 11, (i%50)+1), false, "好的没问题已收到")
		}
	}
	for g := 1; g <= 28; g++ {
		gid := int64(90000 + g)
		_, _ = infoDB.Exec(`INSERT INTO CONVERSATION VALUES (?, ?, ?, 1, NULL)`, int64(500+g), gid, fmt.Sprintf("项目群%02d", g))
		add(1, gid, 10001, bjt(2026, 4, 1, 14, g%50), true, "本周里程碑评审会议纪要已发出")
		add(1, gid, 30001, bjt(2026, 4, 1, 14, (g%50)+1), false, "收到已查看进度正常")
	}

	store, err := BuildBaseStore(infoDB, sessDB, 10001)
	if err != nil {
		t.Fatalf("BuildBaseStore: %v", err)
	}
	if store.TotalPeople != 45 {
		t.Fatalf("TotalPeople = %d, want 45", store.TotalPeople)
	}
	if store.TotalGroups != 28 {
		t.Fatalf("TotalGroups = %d, want 28", store.TotalGroups)
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, BeijingTZ)
	arcAll := AssembleArchive(store, "all", nil, now)
	if arcAll.Overview.People != 45 || arcAll.Overview.Groups != 28 {
		t.Fatalf("all-scope Overview capped: people=%d groups=%d, want 45 & 28", arcAll.Overview.People, arcAll.Overview.Groups)
	}
	if len(arcAll.Relations.People) != 40 || len(arcAll.Org.Groups) != 24 {
		t.Fatalf("expected display lists capped at 40 & 24, got %d & %d", len(arcAll.Relations.People), len(arcAll.Org.Groups))
	}
	arc2026 := AssembleArchive(store, "2026", nil, now)
	if arc2026.Overview.People != 45 || arc2026.Overview.Groups != 28 {
		t.Fatalf("2026-scope Overview capped: people=%d groups=%d, want 45 & 28", arc2026.Overview.People, arc2026.Overview.Groups)
	}

	// Verify out-of-order DM reply latency was measured (10 min = 600s).
	if len(store.Chrono) != 1 || store.Chrono[0].ReplyMedianSec != 600 {
		t.Fatalf("expected out-of-order DM reply median 600s, got %+v", store.Chrono)
	}

	// Verify zero raw secrets leaked into persisted BaseStore JSON.
	raw, err := json.Marshal(store)
	if err != nil {
		t.Fatalf("marshal store: %v", err)
	}
	blob := string(raw)
	for _, leak := range []string{"sk-secret1234567890abcdef", "eyJhbGciOiJIUzI1NiJ9123456789", "SuperSecretPassword999"} {
		if strings.Contains(blob, leak) {
			t.Fatalf("secret %q leaked into BaseStore JSON", leak)
		}
	}
}
