package kg

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wememo/internal/graphalgo"
	"wememo/internal/localai"
	"wememo/internal/redact"
)

func TestTokenizeLexicalAndFulltextQuery(t *testing.T) {
	lex := tokenizeLexical("关于召开数智化审计平台 v1.7.1 推进会的通知")
	if lex == "" {
		t.Fatal("expected non-empty lexical_text")
	}
	if !strings.Contains(lex, "tk") {
		t.Fatalf("expected atomic tk<hash> tokens for CJK bigrams, got %q", lex)
	}
	// Ensure identical CJK phrase produces identical tokens at index and query time.
	q := buildFulltextQuery("数智化审计平台")
	if q == "" {
		t.Fatal("expected non-empty fulltext query")
	}
	matched := false
	for _, tok := range strings.Fields(q) {
		if tok == "OR" {
			continue
		}
		if strings.Contains(lex, tok) {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("expected fulltext query tokens %q to overlap lexical_text %q", q, lex)
	}
}

func TestNormalizeFileStem(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"20260616以数智化审计提升集团效能V2.docx", "以数智化审计提升集团效能"},
		{"20260628以数智化审计提升集团效能_v4.docx", "以数智化审计提升集团效能"},
		{"数智化需求说明书(2).pdf", "数智化需求说明书"},
		{"短.txt", ""},
	}
	for _, tc := range cases {
		got := normalizeFileStem(tc.in)
		if got != tc.want {
			t.Errorf("normalizeFileStem(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMP4ValidationAndAudioProbe(t *testing.T) {
	jpegPoster := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	if isValidMP4Bytes(jpegPoster) {
		t.Fatal("JPEG thumbnail masquerading as .mp4 must be rejected")
	}
	validSilent := []byte{0, 0, 0, 20, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0, 'v', 'i', 'd', 'e'}
	if !isValidMP4Bytes(validSilent) {
		t.Fatal("expected valid ftyp MP4")
	}
	if mp4HasAudioTrack(validSilent) {
		t.Fatal("expected silent MP4 without soun/mp4a atom")
	}
	validWithAudio := append(append([]byte{}, validSilent...), []byte("soun")...)
	if !mp4HasAudioTrack(validWithAudio) {
		t.Fatal("expected audio track detection when soun atom present")
	}
}

func TestPrepareImageForEmbedResizesLargePNG(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1600, 800))
	for y := 0; y < 800; y++ {
		for x := 0; x < 1600; x++ {
			img.Set(x, y, color.RGBA{R: 38, G: 131, B: 245, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, img); err != nil {
		t.Fatal(err)
	}
	outBytes, mimeType, err := prepareImageForEmbed(raw.Bytes())
	if err != nil {
		t.Fatalf("prepareImageForEmbed failed: %v", err)
	}
	if mimeType != "image/jpeg" {
		t.Fatalf("mimeType = %q, want image/jpeg", mimeType)
	}
	decoded, _, err := image.Decode(bytes.NewReader(outBytes))
	if err != nil {
		t.Fatalf("decode output jpeg failed: %v", err)
	}
	if decoded.Bounds().Dx() != maxEmbedImageEdge || decoded.Bounds().Dy() != 384 {
		t.Fatalf("unexpected resized dims: %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}
}

// deterministicTestVec maps keywords into orthogonal basis directions for reproducible E2E vector tests.
func deterministicTestVec(text string, dim int) []float64 {
	v := make([]float64, dim)
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "审计") || strings.Contains(lower, "audit") || strings.Contains(lower, "image"):
		v[0] = 1.0
		v[1] = 0.2
	case strings.Contains(lower, "食堂") || strings.Contains(lower, "午饭") || strings.Contains(lower, "audio"):
		v[2] = 1.0
		v[3] = 0.2
	case strings.Contains(lower, "招标") || strings.Contains(lower, "采购"):
		v[4] = 1.0
		v[5] = 0.2
	default:
		v[6] = 1.0
	}
	var sum float64
	for _, x := range v {
		sum += x * x
	}
	inv := 1.0 / math.Sqrt(sum)
	for i := range v {
		v[i] *= inv
	}
	return v
}

type mockDataSource struct {
	mu          sync.RWMutex
	selfUID     int64
	meta        SourceMetadata
	msgs        []SourceMessage
	members     []SourceConvMember
	cacheDigest string
}

func (m *mockDataSource) SelfUID() int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.selfUID
}

func (m *mockDataSource) ExportKGMetadata(_ context.Context) (SourceMetadata, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	meta := m.meta
	if meta.SelfUID == 0 {
		meta.SelfUID = m.selfUID
	}
	return meta, nil
}

func (m *mockDataSource) LookupReplyLatency(_, _, _ int64) (int, int, int) {
	return 32, 48, 12
}

func (m *mockDataSource) ExportKGDelta(_ context.Context, afterLID int64) ([]SourceMessage, []SourceConvMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []SourceMessage
	for _, msg := range m.msgs {
		if msg.LID > afterLID {
			out = append(out, msg)
		}
	}
	members := append([]SourceConvMember(nil), m.members...)
	return out, members, nil
}

func (m *mockDataSource) MediaCacheFingerprint() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cacheDigest
}

func (m *mockDataSource) ExportCachedMediaAssets(_ context.Context, upToLID int64, knownCachedLIDs map[int64]struct{}) ([]SourceMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []SourceMessage
	for _, msg := range m.msgs {
		if msg.LID > upToLID {
			continue
		}
		if _, ok := knownCachedLIDs[msg.LID]; ok {
			continue
		}
		hasLocal := (msg.MediaPath != "" && !msg.IsPosterOnly) || msg.AudioWavPath != ""
		if !hasLocal {
			continue
		}
		out = append(out, msg)
	}
	return out, nil
}

func (m *mockDataSource) ResolveMediaURL(localPath string) string {
	if localPath == "" {
		return ""
	}
	return "http://127.0.0.1:9999/media?path=" + filepath.Base(localPath)
}

func (m *mockDataSource) LookupSnippet(convLID, msgLID int64) (string, string, string, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, msg := range m.msgs {
		if msg.ConvLID == convLID && msg.LID == msgLID {
			return msg.ConvTitle, msg.SenderName, msg.Text, FormatUnixBeijing(msg.SendTime)
		}
	}
	return "", "", "", ""
}

func TestManagerEndToEndWithRealRelateDB(t *testing.T) {
	bin := resolveRelateBinary()
	if bin == "" {
		t.Skip("bundled relate binary not available in this environment")
	}

	const testDim = 16
	// Spin up a local OpenAI/WeMM-compatible mock embedding server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "wemm-embedding-omni"}},
			})
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		dim := testDim
		if d, ok := req["dimensions"].(float64); ok && int(d) > 0 {
			dim = int(d)
		}
		var data []map[string]any
		if inputs, ok := req["input"].([]any); ok {
			for i, item := range inputs {
				data = append(data, map[string]any{
					"index":     i,
					"embedding": deterministicTestVec(asString(item), dim),
				})
			}
		} else if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
			rawBytes, _ := json.Marshal(msgs)
			rawStr := string(rawBytes)
			hint := rawStr
			if strings.Contains(rawStr, "image_url") {
				hint = "审计 image"
			} else if strings.Contains(rawStr, "audio_url") {
				hint = "午饭 audio"
			}
			data = append(data, map[string]any{
				"index":     0,
				"embedding": deterministicTestVec(hint, dim),
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	tmpDir := t.TempDir()
	// Create a real tiny PNG and a valid WAV file for multimodal ingestion testing.
	imgPath := filepath.Join(tmpDir, "arch_diagram.png")
	{
		img := image.NewRGBA(image.Rect(0, 0, 32, 32))
		var b bytes.Buffer
		_ = png.Encode(&b, img)
		_ = os.WriteFile(imgPath, b.Bytes(), 0o600)
	}
	wavPath := filepath.Join(tmpDir, "voice.silk.wav")
	{
		wav := make([]byte, 64)
		copy(wav[0:4], "RIFF")
		copy(wav[8:12], "WAVE")
		_ = os.WriteFile(wavPath, wav, 0o600)
	}
	docPath := filepath.Join(tmpDir, "20261215数智化审计方案V2.md")
	_ = os.WriteFile(docPath, []byte("# 数智化审计方案 V2\n\n本方案重点解决跨部门数据穿透式监督与模型自动化预警问题。"), 0o600)

	now := time.Now().Unix()
	ds := &mockDataSource{
		selfUID: 10,
		meta: SourceMetadata{
			SelfUID: 10,
			Departments: []SourceDepartment{
				{DeptID: 1, ParentID: 0, Name: "总公司", Level: 1, L2Name: "总公司", Path: "总公司"},
				{DeptID: 2, ParentID: 1, Name: "数智审计部", Level: 2, L2Name: "数智审计部", Path: "总公司 / 数智审计部"},
				{DeptID: 3, ParentID: 1, Name: "采购部", Level: 2, L2Name: "采购部", Path: "总公司 / 采购部"},
			},
			Persons: []SourcePerson{
				{UID: 10, Name: "张三", DeptID: 2, Dept: "数智审计部", L2Dept: "数智审计部", Job: "负责人"},
				{UID: 20, Name: "李四", DeptID: 2, Dept: "数智审计部", L2Dept: "数智审计部", Job: "架构师"},
				{UID: 30, Name: "王五", DeptID: 3, Dept: "采购部", L2Dept: "采购部", Job: "采购主管"},
			},
			Conversations: []SourceConversation{
				{ConvLID: 1001, Title: "数智化审计平台项目群", Category: "group", MemberCount: 3, SelfMsgRatio: 0.5},
				{ConvLID: 1002, Title: "采购与后勤协同群", Category: "group", MemberCount: 3, SelfMsgRatio: 0.5},
			},
			FavoritedMsgLIDs: map[int64]int64{4: now - 1700},
		},
		members: []SourceConvMember{
			{ConvLID: 1001, UID: 10, Name: "张三", DeptID: 2, Dept: "数智审计部", L2Dept: "数智审计部", Job: "负责人"},
			{ConvLID: 1001, UID: 20, Name: "李四", DeptID: 2, Dept: "数智审计部", L2Dept: "数智审计部", Job: "架构师"},
			{ConvLID: 1002, UID: 10, Name: "张三", DeptID: 2, Dept: "数智审计部", L2Dept: "数智审计部", Job: "负责人"},
			{ConvLID: 1002, UID: 30, Name: "王五", DeptID: 3, Dept: "采购部", L2Dept: "采购部", Job: "采购主管"},
		},
		msgs: []SourceMessage{
			{
				LID: 1, ConvLID: 1001, ConvTitle: "数智化审计平台项目群", ConvCategory: "group",
				SenderUID: 10, SenderName: "张三", SenderDeptID: 2, SenderDept: "数智审计部", SenderL2Dept: "数智审计部",
				Kind: "文本", SendTime: now - 3600,
				Text:        "请大家今天评审数智化审计平台架构方案，重点核对数据对接进度。",
				MentionUIDs: []int64{20},
			},
			{
				LID: 2, ConvLID: 1001, ConvTitle: "数智化审计平台项目群", ConvCategory: "group",
				SenderUID: 20, SenderName: "李四", SenderDeptID: 2, SenderDept: "数智审计部", SenderL2Dept: "数智审计部",
				Kind: "图片", SendTime: now - 3550,
				Text:       "这是最新的审计架构图",
				ReplyToUID: 10,
				MediaPath:  imgPath, MediaName: "arch_diagram.png", MediaMD5: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
			{
				LID: 3, ConvLID: 1001, ConvTitle: "数智化审计平台项目群", ConvCategory: "group",
				SenderUID: 10, SenderName: "张三", SenderDeptID: 2, SenderDept: "数智审计部", SenderL2Dept: "数智审计部",
				Kind: "文件", SendTime: now - 3500,
				MediaName: "20261201数智化审计方案V1.md", MediaMD5: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			},
			{
				LID: 4, ConvLID: 1001, ConvTitle: "数智化审计平台项目群", ConvCategory: "group",
				SenderUID: 20, SenderName: "李四", SenderDeptID: 2, SenderDept: "数智审计部", SenderL2Dept: "数智审计部",
				Kind: "文件", SendTime: now - 1800,
				MediaPath: docPath, MediaName: "20261215数智化审计方案V2.md", MediaMD5: "cccccccccccccccccccccccccccccccc",
			},
			{
				LID: 5, ConvLID: 1002, ConvTitle: "采购与后勤协同群", ConvCategory: "group",
				SenderUID: 10, SenderName: "张三", SenderDeptID: 2, SenderDept: "数智审计部", SenderL2Dept: "数智审计部",
				Kind: "file",
			},
		},
	}
	// Replace msg 5 with clean file & image cascade + msg 6 voice
	ds.msgs[4] = SourceMessage{
		LID: 5, ConvLID: 1002, ConvTitle: "采购与后勤协同群", ConvCategory: "group",
		SenderUID: 10, SenderName: "张三", SenderDeptID: 2, SenderDept: "数智审计部", SenderL2Dept: "数智审计部",
		Kind: "文件", SendTime: now - 1700,
		MediaPath: docPath, MediaName: "20261215数智化审计方案V2.md", MediaMD5: "cccccccccccccccccccccccccccccccc",
	}
	ds.msgs = append(ds.msgs, SourceMessage{
		LID: 6, ConvLID: 1002, ConvTitle: "采购与后勤协同群", ConvCategory: "group",
		SenderUID: 30, SenderName: "王五", SenderDeptID: 3, SenderDept: "采购部", SenderL2Dept: "采购部",
		Kind: "语音", SendTime: now - 1600,
		AudioWavPath: wavPath, MediaName: "voice.silk.wav",
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral port failed: %v", err)
	}
	mcpPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.EmbedMode = "remote"
	cfg.EnableMCP = true
	cfg.MCPPort = mcpPort
	cfg.Endpoint = srv.URL
	cfg.Dimensions = testDim

	mgr := NewManager(ManagerOptions{
		BaseDir:         filepath.Join(tmpDir, "kg_store"),
		DataSource:      ds,
		InitialConfig:   cfg,
		DisableAutoSync: true,
	})
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := mgr.OpenLive(ctx, "test_profile"); err != nil {
		t.Fatalf("OpenLive failed: %v", err)
	}
	if err := mgr.StartSync(ctx, false); err != nil {
		t.Fatalf("StartSync failed: %v", err)
	}
	// Wait for async sync completion.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		st := mgr.Status(ctx, false)
		if !st.Sync.Running && (st.Sync.Stage == "done" || st.Sync.Stage == "error") {
			if st.Sync.Stage == "error" {
				t.Fatalf("sync failed: %s", st.Sync.LastError)
			}
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	st := mgr.Status(ctx, true)
	if st.State != "ready" || !st.EndpointHealthy {
		t.Fatalf("unexpected KG status: %+v", st)
	}
	if st.Counts.Episodes < 2 || st.Counts.Departments < 3 || st.Counts.EmbeddedImages < 1 || st.Counts.EmbeddedAudios < 1 || st.Counts.DocUnits < 1 {
		t.Fatalf("expected episodes + departments + embedded image + embedded audio + doc units, got %+v", st.Counts)
	}

	// 1. Unified hybrid WRRF search with inline pre-filter (conv_id)
	res, err := mgr.Search(ctx, SearchReq{Query: "穿透式监督模型预警", Modality: "file", ConvLID: "1001", Mode: "hybrid", Limit: 10})
	if err != nil {
		t.Fatalf("Search(file/doc_unit) failed: %v", err)
	}
	if len(res.Items) == 0 || res.Items[0].Kind != "doc_unit" {
		t.Fatalf("expected doc_unit hit for indexed document content, got %+v", res.Items)
	}

	resAll, err := mgr.Search(ctx, SearchReq{Query: "数智化审计架构", Modality: "all", EgoOnly: true, Mode: "hybrid", Limit: 10})
	if err != nil {
		t.Fatalf("Search(all) failed: %v", err)
	}
	if len(resAll.Items) == 0 || !resAll.UsedVector || !resAll.UsedFulltext {
		t.Fatalf("expected hybrid hits, got %+v", resAll)
	}

	// 2. Zero-ASR voice search
	audioRes, err := mgr.Search(ctx, SearchReq{Query: "午饭", Modality: "audio", Mode: "vector", Limit: 5})
	if err != nil {
		t.Fatalf("Search(audio) failed: %v", err)
	}
	if len(audioRes.Items) == 0 || audioRes.Items[0].Modality != "audio" {
		t.Fatalf("expected audio hit, got %+v", audioRes.Items)
	}

	// 3. 3-Modality Topic Expert Finder
	exp, err := mgr.FindExperts(ctx, "数智化审计", "", 5)
	if err != nil {
		t.Fatalf("FindExperts failed: %v", err)
	}
	if len(exp.Experts) == 0 {
		t.Fatalf("expected topic experts, got %+v", exp)
	}

	// 4. Unified v2 Intelligence (Topics, 6-Axis Archetypes, Visual Taxonomy, Doc Lineages, Cascades, Ego SNA + Caching)
	intel, err := mgr.Intelligence(ctx, "", "ego", true)
	if err != nil {
		t.Fatalf("Intelligence failed: %v", err)
	}
	if !intel.Ready || intel.AnalyzedEpisodes < 1 || len(intel.Topics) == 0 {
		t.Fatalf("expected ready v2 intelligence with topics, got %+v", intel)
	}
	if !intel.ArchetypesAvailable || len(intel.Archetypes) != 6 {
		t.Fatalf("expected 6 enterprise archetypes, got available=%v len=%d (%s)", intel.ArchetypesAvailable, len(intel.Archetypes), intel.ArchetypesNote)
	}
	if len(intel.Assets.SemanticLineages) == 0 {
		t.Fatalf("expected V1->V2 document version lineage, got %+v", intel.Assets)
	}
	if len(intel.Assets.Cascades) == 0 {
		t.Fatalf("expected multi-sender file cascade (李四->张三 across 1001->1002), got %+v", intel.Assets)
	}
	if len(intel.SNA.Collaborators) == 0 {
		t.Fatalf("expected ego collaborators, got %+v", intel.SNA)
	}
	// Second call must hit persistent analytics cache (0ms).
	cachedIntel, err := mgr.Intelligence(ctx, "", "ego", false)
	if err != nil || !cachedIntel.CacheHit {
		t.Fatalf("expected cache hit on second Intelligence call, got err=%v cacheHit=%v", err, cachedIntel.CacheHit)
	}

	// 4b. On-demand Topic Dossier & Person Collab Drilldown
	dos, err := mgr.QueryTopicDossier(ctx, TopicDossierReq{Query: "数智化审计", Scope: "ego", Limit: 10})
	if err != nil || len(dos.Timeline) == 0 {
		t.Fatalf("QueryTopicDossier failed: err=%v dos=%+v", err, dos)
	}
	pcol, err := mgr.PersonCollab(ctx, "20", "")
	if err != nil || !pcol.Ready || pcol.SharedEpisodes == 0 || pcol.SelfReplyMedSec != 32 {
		t.Fatalf("PersonCollab failed: err=%v pcol=%+v", err, pcol)
	}

	// 4c. Live Read-Only RelateDB Follower seam (consumed by internal/mcpgateway)
	mcpURL, mcpUser, mcpPass, stopFollower, ferr := mgr.StartReadOnlyFollower(ctx)
	if ferr != nil || mcpURL == "" || mcpUser == "" || mcpPass == "" || stopFollower == nil {
		t.Fatalf("StartReadOnlyFollower failed: url=%q err=%v", mcpURL, ferr)
	}
	stopFollower()
}

func TestV2TopicDiscoveryArchetypesLouvainAndRedaction(t *testing.T) {
	// 1. Secret & HTML redaction check
	if got := redact.Snippet("API key is sk-proj1234567890abcdef1234 and <div>hello</div>"); strings.Contains(got, "sk-proj") || strings.Contains(got, "<div>") {
		t.Fatalf("redact.Snippet leaked secret or HTML: %q", got)
	}

	// 2. RelateDB cosine convention round-trip check
	if got := relateSimToCos(cosToRelateSim(0.45)); math.Abs(got-0.45) > 1e-9 {
		t.Fatalf("relateSimToCos roundtrip failed: got %f", got)
	}

	// 3. Modality-centered Topic Discovery + 6-Axis Excess-Mass Archetype Scoring + Monthly Evolution
	eps := []episodeRecord{
		{EpID: "ep_1", YM: "2026-10", ConvID: "1", ConvTitle: "运维告警群", ConvCategory: "group", Modality: "text", MsgLID: "1", MsgCount: 4, Snippet: "线上服务宕机报错紧急修复", Vec: normalizeVec([]float64{1, 0, 0, 0, 0, 0}, 0)},
		{EpID: "ep_2", YM: "2026-10", ConvID: "1", ConvTitle: "运维告警群", ConvCategory: "group", Modality: "text", MsgLID: "2", MsgCount: 3, Snippet: "数据库异常报警定位排查", Vec: normalizeVec([]float64{0.98, 0.2, 0, 0, 0, 0}, 0)},
		{EpID: "ep_3", YM: "2026-10", ConvID: "1", ConvTitle: "运维告警群", ConvCategory: "group", Modality: "text", MsgLID: "3", MsgCount: 5, Snippet: "核心接口超时应急处理", Vec: normalizeVec([]float64{0.95, 0.3, 0, 0, 0, 0}, 0)},
		{EpID: "ep_4", YM: "2026-11", ConvID: "2", ConvTitle: "架构评审群", ConvCategory: "group", Modality: "text", MsgLID: "4", MsgCount: 4, Snippet: "架构设计评审方案最终定稿", Vec: normalizeVec([]float64{0, 0, 1, 0, 0, 0}, 0)},
		{EpID: "ep_5", YM: "2026-11", ConvID: "2", ConvTitle: "架构评审群", ConvCategory: "group", Modality: "text", MsgLID: "5", MsgCount: 4, Snippet: "技术选型拍板通过审批", Vec: normalizeVec([]float64{0, 0, 0.98, 0.2, 0, 0}, 0)},
		{EpID: "ep_6", YM: "2026-11", ConvID: "2", ConvTitle: "架构评审群", ConvCategory: "group", Modality: "text", MsgLID: "6", MsgCount: 3, Snippet: "系统设计文档复盘沉淀", Vec: normalizeVec([]float64{0, 0, 0.95, 0.3, 0, 0}, 0)},
	}
	preprocessEpisodeVectors(eps, 6)

	months, topics, _, drifts := discoverTopicEvolution(eps, 6, nil)
	if len(months) != 2 || months[0] != "2026-10" || months[1] != "2026-11" {
		t.Fatalf("unexpected months: %v", months)
	}
	if len(topics) != 2 {
		t.Fatalf("expected 2 topic clusters, got %d (%+v)", len(topics), topics)
	}
	if len(drifts) != 1 || drifts[0].DriftPct < 80 {
		t.Fatalf("expected high semantic drift between orthogonal months, got %+v", drifts)
	}

	anchors := map[string][]float64{
		"investigation": normalizeVec([]float64{0, 0, 0, 0, 1, 0}, 0),
		"decision":      normalizeVec([]float64{0, 0, 1, 0, 0, 0}, 0),
		"delivery":      normalizeVec([]float64{0, 1, 0, 0, 0, 0}, 0),
		"liaison":       normalizeVec([]float64{0, 0, 0, 1, 0, 0}, 0),
		"knowledge":     normalizeVec([]float64{0, 0, 0, 0, 0, 1}, 0),
		"urgent":        normalizeVec([]float64{1, 0, 0, 0, 0, 0}, 0),
	}
	scores, yearly, monthly := scoreEnterpriseArchetypes(eps, months, anchors)
	if len(scores) != 6 || len(yearly) != 1 || len(monthly) != 2 {
		t.Fatalf("expected 6 archetype scores, 1 yearly & 2 monthly points, got %d / %d / %d", len(scores), len(yearly), len(monthly))
	}
	if monthly[0].DominantKey != "urgent" || monthly[1].DominantKey != "decision" {
		t.Fatalf("unexpected monthly dominant archetypes: %+v", monthly)
	}

	// 4. Louvain & Brandes Betweenness sanity test (2 cliques joined by bridge node 2)
	adj := [][]weightedEdge{
		{{To: 1, W: 5}, {To: 2, W: 5}},
		{{To: 0, W: 5}, {To: 2, W: 5}},
		{{To: 0, W: 5}, {To: 1, W: 5}, {To: 3, W: 2}},
		{{To: 2, W: 2}, {To: 4, W: 5}, {To: 5, W: 5}},
		{{To: 3, W: 5}, {To: 5, W: 5}},
		{{To: 3, W: 5}, {To: 4, W: 5}},
	}
	comms := graphalgo.Louvain(6, adj, 0.85)
	if comms[0] != comms[1] || comms[4] != comms[5] || comms[0] == comms[5] {
		t.Fatalf("expected 2 clean Louvain communities, got %v", comms)
	}
	bc := graphalgo.BrandesBetweenness(6, adj)
	if bc[2] <= bc[0] || bc[3] <= bc[5] {
		t.Fatalf("expected bridge nodes 2 & 3 to hold highest Brandes betweenness, got %v", bc)
	}
}

func TestNormalizeAutoSyncMinutes(t *testing.T) {
	if got := NormalizeConfig(Config{AutoSyncMinutes: 0}).AutoSyncMinutes; got != 30 {
		t.Fatalf("unset/0 AutoSyncMinutes = %d, want 30", got)
	}
	if got := NormalizeConfig(Config{AutoSyncMinutes: -1}).AutoSyncMinutes; got != -1 {
		t.Fatalf("disabled AutoSyncMinutes = %d, want -1", got)
	}
	if got := NormalizeConfig(Config{AutoSyncMinutes: 1}).AutoSyncMinutes; got != 5 {
		t.Fatalf("too-small AutoSyncMinutes = %d, want 5", got)
	}
	if got := NormalizeConfig(Config{AutoSyncMinutes: 60}).AutoSyncMinutes; got != 60 {
		t.Fatalf("valid AutoSyncMinutes = %d, want 60", got)
	}

	var tr workloadETATracker
	tr.setPlan(1008, 0, 0, 0, 0)
	t0 := time.Now()
	tr.advance(t0, 8)
	if got := tr.etaText(t0); got != "" {
		t.Fatalf("expected empty ETA on baseline cold-boot batch, got %q", got)
	}
	// 100 more text items in 2.5s => 40 units/s => 900 remaining / 40 = 22.5s => rounded to 25s.
	tr.advance(t0.Add(2500*time.Millisecond), 100)
	if got := tr.etaText(t0.Add(2500 * time.Millisecond)); got != "预计约剩 25 秒" {
		t.Fatalf("unexpected short ETA: %q", got)
	}
	// Multi-modality upfront weighting: 108 text episodes + 200 upcoming slow images (108 + 200*6.5 = 1408 units).
	var multi workloadETATracker
	multi.setPlan(108, 0, 0, 200, 0)
	multi.advance(t0, 8)
	multi.advance(t0.Add(2500*time.Millisecond), 100) // 40 units/s; remaining = 1300 image units => 32.5s -> 35s
	if got := multi.etaText(t0.Add(2500 * time.Millisecond)); got != "预计约剩 35 秒" {
		t.Fatalf("expected upfront vision weight in total ETA, got %q", got)
	}
	// Sliding window adaptation: after 25s of slower 10 units/s throughput, old 40 units/s anchor is pruned.
	var win workloadETATracker
	win.setPlan(2000, 0, 0, 0, 0)
	win.advance(t0, 10)
	win.advance(t0.Add(3*time.Second), 120) // 40 units/s early burst
	for sec := 4; sec <= 28; sec++ {
		win.advance(t0.Add(time.Duration(sec)*time.Second), 10) // drops to 10 units/s
		_ = win.etaText(t0.Add(time.Duration(sec) * time.Second))
	}
	// Remaining at t=28s: 2000 - (10 + 120 + 25*10) = 1620 units @ 10 units/s => ~162s (~3 分钟), NOT ~40s!
	if got := win.etaText(t0.Add(28 * time.Second)); got != "预计约剩 3 分钟" {
		t.Fatalf("expected 15s sliding window to adapt to 10 units/s (~3 分钟), got %q", got)
	}
	if got := formatTotalETA(840); got != "预计约剩 14 分钟" {
		t.Fatalf("unexpected minute ETA: %q", got)
	}
	if got := formatTotalETA(3900); got != "预计约剩 1 小时 5 分钟" {
		t.Fatalf("unexpected hour ETA: %q", got)
	}
}

func TestAutoSyncBackfillsNewlyCachedMediaAndFastPath(t *testing.T) {
	bin := resolveRelateBinary()
	if bin == "" {
		t.Skip("bundled relate binary not available in this environment")
	}

	const testDim = 16
	var embedCalls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "wemm-embedding-omni"}},
			})
		case "/v1/embeddings":
			embedCalls.Add(1)
			var req struct {
				Input    any `json:"input"`
				Messages any `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			var texts []string
			switch v := req.Input.(type) {
			case string:
				texts = []string{v}
			case []any:
				for _, item := range v {
					raw, _ := json.Marshal(item)
					texts = append(texts, string(raw))
				}
			}
			if len(texts) == 0 && req.Messages != nil {
				raw, _ := json.Marshal(req.Messages)
				texts = []string{string(raw)}
			}
			data := make([]map[string]any, 0, len(texts))
			for i, txt := range texts {
				data = append(data, map[string]any{
					"index":     i,
					"embedding": deterministicTestVec(txt, testDim),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmpDir := t.TempDir()
	imgPath := filepath.Join(tmpDir, "later_downloaded.png")
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = png.Encode(f, img)
	_ = f.Close()

	docPath := filepath.Join(tmpDir, "later_downloaded_report.md")
	if err := os.WriteFile(docPath, []byte("# 审计补算测试文档\n\n这份文档在首次同步时还未下载到本地，后续下载后应被定时自动增量同步自动发现并切片向量化。\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	ds := &mockDataSource{
		cacheDigest: "v1:0:0",
		members: []SourceConvMember{
			{ConvLID: 2001, UID: 10, Name: "张三", Dept: "审计部"},
		},
		msgs: []SourceMessage{
			{
				LID: 1, ConvLID: 2001, ConvTitle: "测试群", ConvCategory: "group",
				SenderUID: 10, SenderName: "张三", SenderDept: "审计部",
				Kind: "文本", SendTime: now - 3600, Text: "请查收审计截图和报告",
			},
			{
				// Initially NOT cached locally!
				LID: 2, ConvLID: 2001, ConvTitle: "测试群", ConvCategory: "group",
				SenderUID: 10, SenderName: "张三", SenderDept: "审计部",
				Kind: "图片", SendTime: now - 3590, MediaName: "later_downloaded.png", MediaMD5: "11111111111111111111111111111111",
			},
			{
				// Initially NOT cached locally!
				LID: 3, ConvLID: 2001, ConvTitle: "测试群", ConvCategory: "group",
				SenderUID: 10, SenderName: "张三", SenderDept: "审计部",
				Kind: "文件", SendTime: now - 3580, MediaName: "later_downloaded_report.md", MediaMD5: "22222222222222222222222222222222",
			},
		},
	}

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.EmbedMode = "remote"
	cfg.EnableMCP = false
	cfg.AutoSyncMinutes = 30
	cfg.Endpoint = srv.URL
	cfg.Dimensions = testDim

	mgr := NewManager(ManagerOptions{
		BaseDir:                  filepath.Join(tmpDir, "kg_store"),
		DataSource:               ds,
		InitialConfig:            cfg,
		AutoSyncInitialDelay:     80 * time.Millisecond,
		AutoSyncIntervalOverride: 150 * time.Millisecond,
	})
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	if err := mgr.OpenLive(ctx, "auto_sync_profile"); err != nil {
		t.Fatalf("OpenLive failed: %v", err)
	}

	// 1. Wait for the automatic initial sync to index the 3 messages (image & file still uncached).
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st := mgr.Status(ctx, false)
		if st.Sync.LastSyncedID == 3 && !st.Sync.Running {
			if st.Counts.EmbeddedEpisodes != 1 || st.Counts.EmbeddedImages != 0 || st.Counts.DocUnits != 0 {
				t.Fatalf("unexpected initial counts before local cache download: %+v", st.Counts)
			}
			if st.NextAutoSyncText == "" {
				t.Fatalf("expected NextAutoSyncText to be populated when auto-sync is enabled")
			}
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 2. Verify zero-waste fast-path: wait two full ticks with no changes and confirm 0 new embedding calls.
	callsBeforeIdle := embedCalls.Load()
	time.Sleep(380 * time.Millisecond)
	if callsAfterIdle := embedCalls.Load(); callsAfterIdle != callsBeforeIdle {
		t.Fatalf("expected zero embedding calls during idle auto-sync ticks, got before=%d after=%d", callsBeforeIdle, callsAfterIdle)
	}

	// 3. Simulate user later downloading BOTH the image and the document into WeCom's local cache!
	ds.mu.Lock()
	ds.msgs[1].MediaPath = imgPath
	ds.msgs[2].MediaPath = docPath
	ds.cacheDigest = "v2:2:1024"
	ds.mu.Unlock()

	// 4. Wait for the periodic auto-sync loop to discover & backfill both without any manual action!
	deadline = time.Now().Add(10 * time.Second)
	var finalSt Status
	for time.Now().Before(deadline) {
		finalSt = mgr.Status(ctx, false)
		if finalSt.Counts.EmbeddedImages == 1 && finalSt.Counts.DocUnits >= 1 {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if finalSt.Counts.EmbeddedImages != 1 || finalSt.Counts.DocUnits < 1 {
		t.Fatalf("expected periodic auto-sync to backfill newly cached image & document, got counts=%+v sync=%+v", finalSt.Counts, finalSt.Sync)
	}
}

func TestEmbedClientOpenAICompatURLAndAPIKeyAuth(t *testing.T) {
	// 1. Endpoint normalization with and without /v1 or /v1/embeddings.
	for _, tc := range []struct {
		raw      string
		wantEmb  string
		wantMods string
	}{
		{"http://127.0.0.1:18004", "http://127.0.0.1:18004/v1/embeddings", "http://127.0.0.1:18004/v1/models"},
		{"https://api.example.com/v1/", "https://api.example.com/v1/embeddings", "https://api.example.com/v1/models"},
		{"https://api.example.com/v1/embeddings", "https://api.example.com/v1/embeddings", "https://api.example.com/v1/models"},
	} {
		ec := newCloudEmbedder(Config{Endpoint: tc.raw, Model: "test-emb", Dimensions: 16})
		if got := ec.apiURL("embeddings"); got != tc.wantEmb {
			t.Fatalf("apiURL(embeddings) for %q = %q, want %q", tc.raw, got, tc.wantEmb)
		}
		if got := ec.apiURL("models"); got != tc.wantMods {
			t.Fatalf("apiURL(models) for %q = %q, want %q", tc.raw, got, tc.wantMods)
		}
	}

	// 2. Server where /v1/models returns 200 without auth, but /v1/embeddings requires Bearer API Key.
	const wantKey = "sk-test-secret-key"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "wemm-omni"}}})
		case "/v1/embeddings":
			if r.Header.Get("Authorization") != "Bearer "+wantKey {
				http.Error(w, "invalid api key", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"index": 0, "embedding": deterministicTestVec("ping", 16)}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	badClient := newCloudEmbedder(Config{Endpoint: srv.URL + "/v1", Model: "wemm-omni", Dimensions: 16, APIKey: "sk-wrong"})
	badRes := badClient.ProbeWithAuthCheck(context.Background())
	if badRes.Healthy || !strings.Contains(badRes.Error, "401") {
		t.Fatalf("expected 401 auth failure for wrong API key, got %+v", badRes)
	}

	goodClient := newCloudEmbedder(Config{Endpoint: srv.URL + "/v1", Model: "wemm-omni", Dimensions: 16, APIKey: wantKey})
	goodRes := goodClient.ProbeWithAuthCheck(context.Background())
	if !goodRes.Healthy {
		t.Fatalf("expected valid API key to pass ProbeWithAuthCheck, got %+v", goodRes)
	}

	// 3. Server without /v1/models (404) must still succeed via /v1/embeddings fallback with Bearer auth.
	srvNoModels := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+wantKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"index": 0, "embedding": deterministicTestVec("ping", 16)}},
		})
	}))
	defer srvNoModels.Close()

	fbClient := newCloudEmbedder(Config{Endpoint: srvNoModels.URL + "/v1", Model: "wemm-omni", Dimensions: 16, APIKey: wantKey})
	fbRes := fbClient.ProbeWithAuthCheck(context.Background())
	if !fbRes.Healthy {
		t.Fatalf("expected /v1/embeddings fallback probe to pass when /v1/models returns 404, got %+v", fbRes)
	}
}

func TestEmbedderNonV1ProvidersAndBatchValidation(t *testing.T) {
	// 1. Non-/v1 OpenAI-compatible provider URLs (e.g. Volcengine Ark /api/v3, Zhipu /api/paas/v4)
	cases := []struct {
		in   string
		want string
	}{
		{"http://127.0.0.1:18004", "http://127.0.0.1:18004/v1/embeddings"},
		{"https://api.example.com/v1", "https://api.example.com/v1/embeddings"},
		{"https://api.example.com/v1/embeddings", "https://api.example.com/v1/embeddings"},
		{"https://ark.cn-beijing.volces.com/api/v3/embeddings", "https://ark.cn-beijing.volces.com/api/v3/embeddings"},
		{"https://open.bigmodel.cn/api/paas/v4", "https://open.bigmodel.cn/api/paas/v4/embeddings"},
	}
	for _, tc := range cases {
		c := newCloudEmbedder(Config{Endpoint: tc.in, Model: "m", Dimensions: 16})
		if got := c.apiURL("embeddings"); got != tc.want {
			t.Fatalf("apiURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// 2. Omitted index falls back sequentially; duplicate index and undersized vector are rejected.
	mode := "omit_index"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "omit_index":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"embedding": deterministicTestVec("a", 16)},
					{"embedding": deterministicTestVec("b", 16)},
				},
			})
		case "dup_index":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"index": 0, "embedding": deterministicTestVec("a", 16)},
					{"index": 0, "embedding": deterministicTestVec("b", 16)},
				},
			})
		case "undersized":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"index": 0, "embedding": deterministicTestVec("a", 8)},
				},
			})
		}
	}))
	defer srv.Close()

	c := newCloudEmbedder(Config{Endpoint: srv.URL, Model: "m", Dimensions: 16})
	vecs, err := c.EmbedTexts(context.Background(), []string{"a", "b"})
	if err != nil || len(vecs) != 2 || len(vecs[0]) != 16 || len(vecs[1]) != 16 {
		t.Fatalf("omit_index failed: err=%v len=%d", err, len(vecs))
	}
	mode = "dup_index"
	if _, err := c.EmbedTexts(context.Background(), []string{"a", "b"}); err == nil {
		t.Fatal("expected error for duplicate index in batch embedding response")
	}
	mode = "undersized"
	if _, err := c.EmbedTexts(context.Background(), []string{"a"}); err == nil {
		t.Fatal("expected error for undersized embedding vector")
	}
}

func TestBuildEpisodesSkipsEmptyMultiMessageBurst(t *testing.T) {
	now := time.Now().Unix()
	msgs := []SourceMessage{
		{LID: 1, ConvLID: 10, ConvTitle: "群", SenderUID: 1, SenderName: "甲", Kind: "表情", SendTime: now, Text: ""},
		{LID: 2, ConvLID: 10, ConvTitle: "群", SenderUID: 2, SenderName: "乙", Kind: "表情", SendTime: now + 5, Text: ""},
		{LID: 3, ConvLID: 10, ConvTitle: "群", SenderUID: 1, SenderName: "甲", Kind: "红包", SendTime: now + 10, Text: ""},
	}
	eps, _, _, _ := buildEpisodesAndAssets(msgs, 1)
	if len(eps) != 0 {
		t.Fatalf("expected 0 episodes for empty non-media burst, got %+v", eps)
	}
}

func TestAnalyticsCacheConcurrentRaceAndPersistence(t *testing.T) {
	dir := t.TempDir()
	cache := newAnalyticsCache(dir)
	ds := &mockDataSource{}

	base := IntelligenceResp{
		Ready: true,
		Year:  "2026",
		Scope: "ego",
		Topics: []TopicDossier{{
			ID:        0,
			Label:     "审计专项",
			TopDocs:   []DossierDoc{{AssetID: "d1", LocalPath: "/tmp/a.pdf"}},
			TopImages: []DossierImage{{AssetID: "i1", LocalPath: "/tmp/b.png"}},
		}},
		Assets: AssetIntelligence{
			VisualTaxonomy: []VisualCategoryBucket{{
				Key:     "table_chart",
				Samples: []VisualSample{{AssetID: "v1", LocalPath: "/tmp/c.png"}},
			}},
			DocResonances: []DocResonanceItem{{AssetID: "r1", LocalPath: "/tmp/d.docx"}},
		},
	}
	cache.Put(100, 1700000000, "2026", "ego", base)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				got, ok := cache.Get(100, 1700000000, "2026", "ego", ds)
				if !ok || !got.CacheHit || len(got.Topics) != 1 {
					t.Errorf("reader %d unexpected cache get: ok=%v", id, ok)
					return
				}
				// Mutating returned slice must not race with concurrent Put/Get.
				got.Topics[0].TopDocs[0].MediaURL = "mutated"
			}
		}(g)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				cache.Put(100, 1700000000, "2026", "ego", base)
			}
		}(g)
	}
	wg.Wait()

	// Fresh cache instance must cleanly reload the atomically persisted JSON.
	reloaded := newAnalyticsCache(dir)
	got, ok := reloaded.Get(100, 1700000000, "2026", "ego", ds)
	if !ok || len(got.Topics) != 1 || got.Topics[0].Label != "审计专项" {
		t.Fatalf("failed to reload persisted analytics cache: ok=%v got=%+v", ok, got)
	}
}

func TestTopicDossierCypherEgoFilterAndOfflineAnchors(t *testing.T) {
	qVec := []float64{0.6, 0.8}

	// 1. Ego inline filter must include WHERE keyword
	cypherEgo, paramsEgo := buildTopicDossierEpisodeCypher("ego", "10001", "2026", qVec, "审计", 20, 160)
	if !strings.Contains(cypherEgo, "FOR $qv WHERE e.has_self = true LIMIT") {
		t.Fatalf("missing WHERE in ego inline vector search: %s", cypherEgo)
	}
	if !strings.Contains(cypherEgo, "e.has_self = true") || paramsEgo["year"] != "2026" {
		t.Fatalf("expected ego + year outer filter for WRRF, got cypher=%s params=%v", cypherEgo, paramsEgo)
	}

	// 2. Month filter (YYYY-MM) with scope="all" must include WHERE e.ym = $ym
	cypherYM, paramsYM := buildTopicDossierEpisodeCypher("all", "", "2026-03", qVec, "", 20, 160)
	if !strings.Contains(cypherYM, "FOR $qv WHERE e.ym = $ym LIMIT") || paramsYM["ym"] != "2026-03" {
		t.Fatalf("missing WHERE in YYYY-MM inline vector search: %s (params=%v)", cypherYM, paramsYM)
	}

	// 3. EgoOnly hit filtering must strip documents/images from non-ego conversations
	egoConvs := map[string]struct{}{"c_mine": {}}
	hits := []Hit{
		{ID: "h1", ConvLID: "c_broadcast", SenderUID: "99999"},
		{ID: "h2", ConvLID: "c_mine", SenderUID: "20001"},
		{ID: "h3", ConvLID: "c_other", SenderUID: "10001"},
	}
	filtered := filterEgoHits(hits, "10001", egoConvs, 10)
	if len(filtered) != 2 || filtered[0].ID != "h2" || filtered[1].ID != "h3" {
		t.Fatalf("filterEgoHits leaked non-ego hit: %+v", filtered)
	}

	// 4. Year bounds helper (Beijing UTC+8)
	loc := time.FixedZone("CST", 8*3600)
	minY, maxY := yearScopeBoundsBeijing("2026")
	if minY <= 0 || maxY <= minY || time.Unix(minY, 0).In(loc).Format("2006-01-02") != "2026-01-01" {
		t.Fatalf("unexpected yearScopeBoundsBeijing(2026): %d..%d", minY, maxY)
	}
	minM, maxM := yearScopeBoundsBeijing("2026-03")
	if time.Unix(minM, 0).In(loc).Format("2006-01-02") != "2026-03-01" || time.Unix(maxM, 0).In(loc).Format("2006-01-02") != "2026-04-01" {
		t.Fatalf("unexpected yearScopeBoundsBeijing(2026-03): %d..%d", minM, maxM)
	}

	// 5. Offline persisted anchor reuse when embedder is nil
	storeDir := t.TempDir()
	cfg := Config{Model: "wemm-test", Dimensions: 4}
	prompts := make([]string, len(enterpriseArchetypes))
	for i, s := range enterpriseArchetypes {
		prompts[i] = s.Prompt
	}
	key := anchorPromptKey("arch", cfg, prompts)
	seed := make(map[string][]float64, len(enterpriseArchetypes))
	for _, s := range enterpriseArchetypes {
		seed[s.Key] = []float64{1, 0, 0, 0}
	}
	ac := newAnchorCache()
	ac.saveDiskLocked(storeDir, key, seed)

	mgr := &Manager{storePath: storeDir, anchors: newAnchorCache()}
	loaded, err := mgr.resolveArchetypeAnchors(context.Background(), nil, cfg)
	if err != nil || len(loaded) != len(enterpriseArchetypes) {
		t.Fatalf("offline resolveArchetypeAnchors failed: err=%v len=%d", err, len(loaded))
	}
}

func TestLlamaServerProtocolAdapterAndLocalDownloadResume(t *testing.T) {
	// 1. Mock llama-server / Unsloth Desktop server exposing /props + /v1/embeddings
	const marker = "<__media_test_123__>"
	var gotTextPrompt string
	var gotImgPrompt string
	var gotImgDataLen int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/props":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"media_marker": marker,
				"build_info":   "unsloth-studio/1.0",
				"modalities":   map[string]any{"vision": true, "audio": false},
			})
		case "/v1/embeddings":
			var body struct {
				Input []any `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(body.Input) == 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch v := body.Input[0].(type) {
			case string:
				gotTextPrompt = v
			case map[string]any:
				gotImgPrompt, _ = v["prompt_string"].(string)
				if arr, ok := v["multimodal_data"].([]any); ok {
					gotImgDataLen = len(arr)
				}
			}
			vec := make([]float64, 1024)
			vec[0] = 3.0
			vec[1] = 4.0
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"index": 0, "embedding": vec}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ec := newCloudEmbedder(Config{Endpoint: srv.URL, Dimensions: 512})
	filteredMods := ec.FilterAssetModalities(context.Background(), []string{"image", "audio", "video", "file"})
	if len(filteredMods) != 2 || filteredMods[0] != "image" || filteredMods[1] != "file" {
		t.Fatalf("expected /props llama protocol to filter out audio/video modalities, got %v", filteredMods)
	}
	if _, aerr := ec.EmbedAudioWAV(context.Background(), "/nonexistent.wav"); !errors.Is(aerr, errModalityUnsupported) {
		t.Fatalf("expected errModalityUnsupported for audio when modalities.audio=false, got %v", aerr)
	}

	tVec, err := ec.EmbedText(context.Background(), "审计整改清单")
	if err != nil || len(tVec) != 512 {
		t.Fatalf("EmbedText failed: err=%v len=%d", err, len(tVec))
	}
	if gotTextPrompt != "<|im_start|>user\n审计整改清单<|im_end|>" {
		t.Fatalf("unexpected wrapped text prompt: %q", gotTextPrompt)
	}

	// Build minimal valid 2x2 PNG bytes in memory
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	iVec, err := ec.EmbedImageBytes(context.Background(), pngBuf.Bytes(), "报销审批单")
	if err != nil || len(iVec) != 512 {
		t.Fatalf("EmbedImageBytes failed: err=%v len=%d", err, len(iVec))
	}
	wantImgPrompt := "<|im_start|>user\n<|vision_start|>" + marker + "<|vision_end|>\n报销审批单<|im_end|>"
	if gotImgPrompt != wantImgPrompt || gotImgDataLen != 1 {
		t.Fatalf("unexpected multimodal payload: prompt=%q dataLen=%d", gotImgPrompt, gotImgDataLen)
	}

	// 2. HTTP Range 206 resumable download + SHA-256 verification
	payload := bytes.Repeat([]byte("wememo-r2-test-chunk-"), 2048)
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	dlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "test.bin", time.Now(), bytes.NewReader(payload))
	}))
	defer dlSrv.Close()

	tmpDir := t.TempDir()
	dest := filepath.Join(tmpDir, "test.bin")
	// Pre-seed partial first half to verify Range 206 resume.
	if err := os.WriteFile(dest+".wememo.part", payload[:len(payload)/2], 0o644); err != nil {
		t.Fatalf("seed .wememo.part: %v", err)
	}
	if err := localai.DownloadFileWithResume(context.Background(), []string{dlSrv.URL + "/test.bin"}, dest, wantSHA, nil); err != nil {
		t.Fatalf("DownloadFileWithResume failed: %v", err)
	}
	gotBytes, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("resumed file mismatch: err=%v len=%d want=%d", err, len(gotBytes), len(payload))
	}

	// Verify DeleteLocalAI deletes only WeMM-0.9B files and preserves unrelated files,
	// strictly isolated from any real host HF/ModelScope cache.
	fakeRoot := t.TempDir()
	t.Setenv("HF_HUB_CACHE", filepath.Join(fakeRoot, "isolated-hf-hub"))
	t.Setenv("MODELSCOPE_CACHE", filepath.Join(fakeRoot, "isolated-ms-hub"))
	fakeRT := filepath.Join(fakeRoot, "runtime", localai.PinnedLlamaVersion)
	fakeModelDir := filepath.Join(fakeRoot, "custom-models")
	_ = os.MkdirAll(fakeRT, 0o755)
	_ = os.MkdirAll(fakeModelDir, 0o755)
	_ = os.WriteFile(filepath.Join(fakeRT, "llama-server"), []byte("bin"), 0o755)
	_ = os.WriteFile(filepath.Join(fakeModelDir, localWeMMLangFile), []byte("gguf"), 0o644)
	_ = os.WriteFile(filepath.Join(fakeModelDir, "other-model.gguf"), []byte("keep"), 0o644)
	if err := DeleteLocalAI(fakeRoot, fakeModelDir, true); err != nil {
		t.Fatalf("DeleteLocalAI: %v", err)
	}
	if _, err := os.Stat(fakeRT); !os.IsNotExist(err) {
		t.Fatal("expected private runtime dir to be removed")
	}
	if _, err := os.Stat(filepath.Join(fakeModelDir, localWeMMLangFile)); !os.IsNotExist(err) {
		t.Fatal("expected target WeMM GGUF in fakeModelDir to be removed")
	}
	if _, err := os.Stat(filepath.Join(fakeModelDir, "other-model.gguf")); err != nil {
		t.Fatal("DeleteLocalAI must not delete unrelated models")
	}

	// 3. Verify CPU fallback explicitly passes --device none so broken GPU/Vulkan drivers are bypassed.
	cpuArgs, cpuMode := buildLocalLlamaArgs("/tmp/model.gguf", "/tmp/mmproj.gguf", 18080, false)
	foundDevNone := false
	for i := 0; i+1 < len(cpuArgs); i++ {
		if cpuArgs[i] == "--device" && cpuArgs[i+1] == "none" {
			foundDevNone = true
			break
		}
	}
	if cpuMode != "cpu" || !foundDevNone {
		t.Fatalf("expected CPU fallback args (mode=cpu) to include --device none, got mode=%q args=%v", cpuMode, cpuArgs)
	}

	// 5. Concurrent SetCustomModelDir + Status + cold EnsureRunning race/deadlock test.
	runner := newLocalEmbedRunner(t.TempDir(), "")
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(3)
		dir := filepath.Join(tmpDir, "dir-"+string(rune('a'+i)))
		go func(d string) {
			defer wg.Done()
			runner.SetCustomModelDir(d)
		}(dir)
		go func() {
			defer wg.Done()
			_ = runner.Status(LocalAIInstallProgress{})
		}()
		go func() {
			defer wg.Done()
			_, _, err := runner.EnsureRunning(context.Background())
			if err == nil {
				t.Error("expected error when runtime binary is absent")
			}
		}()
	}
	wg.Wait()

	// 6. Transient network error on dead endpoint must NOT poison protocol detection cache once endpoint recovers.
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := deadSrv.URL
	deadSrv.Close() // immediately unreachable
	ecRetry := newCloudEmbedder(Config{Endpoint: deadURL, Model: "WeMM-0.9B", Dimensions: 512})
	// While unreachable, FilterAssetModalities falls back safely without caching a broken protocol probe.
	if mods := ecRetry.FilterAssetModalities(context.Background(), []string{"image", "audio"}); len(mods) != 2 {
		t.Fatalf("expected unreachable server not to permanently drop modalities, got %v", mods)
	}
	ecRetry.protoMu.Lock()
	poisoned := ecRetry.protoChecked
	ecRetry.protoMu.Unlock()
	if poisoned {
		t.Fatal("detectProtocol must not cache protoChecked=true after a network failure")
	}
}

func TestLiveLocalAIInstallAndEmbed(t *testing.T) {
	if os.Getenv("WEMEMO_LIVE_LOCAL_AI") != "1" {
		t.Skip("set WEMEMO_LIVE_LOCAL_AI=1 to run live R2 + llama-server + WeMM-0.9B smoke test")
	}
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Reuses existing HF cache model if present; downloads llama-server from live R2 CDN.
	if err := installLocalAI(ctx, root, "", nil); err != nil {
		t.Fatalf("installLocalAI: %v", err)
	}
	runner := newLocalEmbedRunner(root, "")
	defer runner.Stop()

	st := runner.Status(LocalAIInstallProgress{Stage: "done"})
	if !st.Ready || !st.RuntimeInstalled || !st.ModelInstalled || !st.VisionInstalled {
		t.Fatalf("expected Ready local AI status, got %+v", st)
	}

	ec := newLocalLlamaEmbedder(runner, 512, nil)

	tv, err := ec.EmbedText(ctx, "年度审计整改清单与财务复核报告")
	if err != nil || len(tv) != 512 {
		t.Fatalf("live local EmbedText failed: err=%v len=%d", err, len(tv))
	}

	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 4), G: uint8(y * 4), B: 180, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	iv, err := ec.EmbedImageBytes(ctx, pngBuf.Bytes(), "测试图片")
	if err != nil || len(iv) != 512 {
		t.Fatalf("live local EmbedImageBytes failed: err=%v len=%d", err, len(iv))
	}
	after := runner.Status(LocalAIInstallProgress{Stage: "done"})
	t.Logf("LIVE LOCAL AI OK: runtime=%s model=%s accel=%s text_dim=%d img_dim=%d",
		after.RuntimeVersion, after.ModelFile, after.AccelMode, len(tv), len(iv))
}

func TestClearStoreAndVectorSpaceMismatchRebuild(t *testing.T) {
	bin := resolveRelateBinary()
	if bin == "" {
		t.Skip("bundled relate binary not available in this environment")
	}

	var curDim atomic.Int64
	curDim.Store(16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "model-test"}}})
		case "/v1/embeddings":
			var req struct {
				Input any `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			var texts []string
			switch v := req.Input.(type) {
			case string:
				texts = []string{v}
			case []any:
				for _, item := range v {
					raw, _ := json.Marshal(item)
					texts = append(texts, string(raw))
				}
			}
			dim := int(curDim.Load())
			data := make([]map[string]any, 0, len(texts))
			for i, txt := range texts {
				data = append(data, map[string]any{
					"index":     i,
					"embedding": deterministicTestVec(txt, dim),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Now().Unix()
	ds := &mockDataSource{
		members: []SourceConvMember{{ConvLID: 3001, UID: 10, Name: "张三", Dept: "技术部"}},
		msgs: []SourceMessage{
			{
				LID: 1, ConvLID: 3001, ConvTitle: "架构群", ConvCategory: "group",
				SenderUID: 10, SenderName: "张三", SenderDept: "技术部",
				Kind: "文本", SendTime: now - 120, Text: "测试清空与向量重建机制",
			},
		},
	}

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.EnableMCP = false
	cfg.EmbedMode = "remote"
	cfg.Endpoint = srv.URL
	cfg.Model = "model-a"
	cfg.Dimensions = 16
	cfg.AutoSyncMinutes = 30

	mgr := NewManager(ManagerOptions{
		BaseDir:                  filepath.Join(t.TempDir(), "kg_store"),
		DataSource:               ds,
		InitialConfig:            cfg,
		AutoSyncInitialDelay:     120 * time.Millisecond,
		AutoSyncIntervalOverride: 200 * time.Millisecond,
	})
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	if err := mgr.OpenLive(ctx, "clear_rebuild_profile"); err != nil {
		t.Fatalf("OpenLive failed: %v", err)
	}
	if err := mgr.StartSync(ctx, false); err != nil {
		t.Fatalf("initial StartSync failed: %v", err)
	}
	waitIdle := func() Status {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			st := mgr.Status(ctx, false)
			if !st.Sync.Running && st.Sync.Stage != "scan" {
				return st
			}
			time.Sleep(40 * time.Millisecond)
		}
		return mgr.Status(ctx, false)
	}
	st := waitIdle()
	if st.Counts.EmbeddedEpisodes != 1 || st.IndexMismatch || st.IndexedEmbedSpec != "remote:model-a:16" {
		t.Fatalf("unexpected initial status: counts=%+v mismatch=%v spec=%q", st.Counts, st.IndexMismatch, st.IndexedEmbedSpec)
	}

	// Seed an anchor cache file and in-memory anchor state to verify ClearStore purges both.
	mgr.anchors.mu.Lock()
	mgr.anchors.entries["stale-key"] = map[string][]float64{"urgent": {1, 0}}
	mgr.anchors.saveDiskLocked(st.StorePath, "stale-key", map[string][]float64{"urgent": {1, 0}})
	mgr.anchors.mu.Unlock()

	// 1. Same dimension (16), different model -> must detect mismatch and block incremental sync!
	cfgSameDimOtherModel := cfg
	cfgSameDimOtherModel.Model = "model-b"
	if err := mgr.Configure(ctx, cfgSameDimOtherModel); err != nil {
		t.Fatalf("Configure same-dim other-model should keep store readable, got err=%v", err)
	}
	stMismatch := mgr.Status(ctx, false)
	if !stMismatch.IndexMismatch || stMismatch.IndexedEmbedSpec != "remote:model-a:16" {
		t.Fatalf("expected same-dim model mismatch, got mismatch=%v spec=%q", stMismatch.IndexMismatch, stMismatch.IndexedEmbedSpec)
	}
	if err := mgr.StartSync(ctx, false); !errors.Is(err, ErrIndexMismatch) {
		t.Fatalf("expected incremental StartSync to reject ErrIndexMismatch, got %v", err)
	}

	// 2. Different dimension (32) -> Configure reports ErrIndexMismatch and exposes IndexMismatch=true.
	curDim.Store(32)
	cfgNewDim := cfg
	cfgNewDim.Model = "model-b"
	cfgNewDim.Dimensions = 32
	if err := mgr.Configure(ctx, cfgNewDim); !errors.Is(err, ErrIndexMismatch) {
		t.Fatalf("expected Configure on 32-dim over 16-dim store to return ErrIndexMismatch, got %v", err)
	}
	stDimErr := mgr.Status(ctx, false)
	if !stDimErr.IndexMismatch || stDimErr.State != "error" {
		t.Fatalf("expected error+mismatch status, got state=%q mismatch=%v", stDimErr.State, stDimErr.IndexMismatch)
	}

	// 3. ClearStore deletes the DB directory completely (0 B, state=empty) without triggering auto-sync!
	if err := mgr.ClearStore(ctx); err != nil {
		t.Fatalf("ClearStore failed: %v", err)
	}
	time.Sleep(250 * time.Millisecond) // longer than AutoSyncInitialDelay to confirm no auto-rebuild fired
	stClean := mgr.Status(ctx, false)
	if stClean.State != "empty" || stClean.IndexMismatch || stClean.Counts.StoreBytes != 0 || stClean.Counts.Episodes != 0 || stClean.Counts.EmbeddedEpisodes != 0 {
		t.Fatalf("expected 0-byte empty state after ClearStore, got state=%q mismatch=%v counts=%+v", stClean.State, stClean.IndexMismatch, stClean.Counts)
	}
	if stClean.IndexedEmbedSpec != "" {
		t.Fatalf("expected empty IndexedEmbedSpec after ClearStore, got %q", stClean.IndexedEmbedSpec)
	}
	if _, err := os.Stat(stClean.StorePath); !os.IsNotExist(err) {
		t.Fatalf("expected storePath to be completely deleted on ClearStore, err=%v", err)
	}
	mgr.anchors.mu.Lock()
	remainingAnchors := len(mgr.anchors.entries)
	mgr.anchors.mu.Unlock()
	if remainingAnchors != 0 {
		t.Fatalf("expected in-memory anchor cache cleared, got %d entries", remainingAnchors)
	}

	// Saving config while empty must keep disk at 0 B until user explicitly starts sync.
	if err := mgr.Configure(ctx, cfgNewDim); err != nil {
		t.Fatalf("Configure while empty should succeed, got %v", err)
	}
	if _, err := os.Stat(stClean.StorePath); !os.IsNotExist(err) {
		t.Fatalf("expected storePath to remain deleted after Configure while empty, err=%v", err)
	}

	// 4. Starting sync (even normal incremental StartSync(false)) initializes a brand-new 32-dim DB cleanly!
	if err := mgr.StartSync(ctx, false); err != nil {
		t.Fatalf("StartSync after ClearStore failed: %v", err)
	}
	stRebuilt := waitIdle()
	if stRebuilt.State != "ready" || stRebuilt.Counts.EmbeddedEpisodes != 1 || stRebuilt.IndexMismatch || stRebuilt.IndexedEmbedSpec != "remote:model-b:32" {
		t.Fatalf("unexpected rebuilt status: state=%q counts=%+v mismatch=%v spec=%q", stRebuilt.State, stRebuilt.Counts, stRebuilt.IndexMismatch, stRebuilt.IndexedEmbedSpec)
	}
}

func TestSkipLowSemanticEpisodesAndStrictQ4ModelResolution(t *testing.T) {
	// 1. Verify chatter / placeholder classifier skips low-semantic messages while preserving real work discussions.
	skipCases := [][]string{
		{"收到老板，辛苦啦！[抱拳][玫瑰]", "好的李总，我马上看下~", "+1"},
		{"早上好大家！", "早安[太阳]"},
		{"在吗王老师？", "发你了请查收"},
		{"[抱拳][强]", "666"},
	}
	for _, tc := range skipCases {
		if !shouldSkipEpisodeEmbedding(tc) {
			t.Fatalf("expected chatter episode %v to be skipped from vector embedding", tc)
		}
	}

	keepCases := [][]string{
		{"预算批了"},
		{"张总批了"},
		{"收到，下午三点去财务核对预算"},
		{"接口报错 502 看下"},
		{"密码是 Admin2026"},
		{"收到老板", "顺便把离线部署方案发下"},
	}
	for _, tc := range keepCases {
		if shouldSkipEpisodeEmbedding(tc) {
			t.Fatalf("expected substantive episode %v NOT to be skipped", tc)
		}
	}

	// 2. Verify buildEpisodesAndAssets marks pure-media placeholder & chatter episodes EmbedSkip=true
	// while keeping their Episode graph records and lexical fulltext tokens intact.
	now := time.Now().Unix()
	msgs := []SourceMessage{
		// Window 1: pure media without text -> graph node kept, EmbedSkip = true
		{LID: 1, ConvLID: 500, ConvTitle: "研发群", SenderUID: 1, SenderName: "张三", Kind: "文件", MediaName: "架构设计V3.pdf", SendTime: now - 3600},
		// Window 2: multi-person chatter chain -> graph node kept, EmbedSkip = true
		{LID: 2, ConvLID: 500, ConvTitle: "研发群", SenderUID: 2, SenderName: "李四", Kind: "文本", Text: "收到老板，辛苦啦[抱拳]", SendTime: now - 1800},
		{LID: 3, ConvLID: 500, ConvTitle: "研发群", SenderUID: 3, SenderName: "王五", Kind: "文本", Text: "好的我马上看下~", SendTime: now - 1780},
		// Window 3: substantive discussion -> EmbedSkip = false
		{LID: 4, ConvLID: 500, ConvTitle: "研发群", SenderUID: 1, SenderName: "张三", Kind: "文本", Text: "下周二评审离线 Q4_K_M 量化部署方案", SendTime: now - 600},
	}
	eps, _, _, _ := buildEpisodesAndAssets(msgs, 1)
	if len(eps) != 3 {
		t.Fatalf("expected all 3 episodes preserved in graph, got %d", len(eps))
	}
	if !eps[0].EmbedSkip || eps[0].Snippet != "[多模态媒体消息]" || !strings.Contains(eps[0].LexicalText, tokenizeLexical("架构设计")) {
		t.Fatalf("expected pure-media episode to skip embedding while retaining lexical filename, got %+v", eps[0])
	}
	if !eps[1].EmbedSkip || eps[1].FullText != "" || !strings.Contains(eps[1].Snippet, "收到老板") {
		t.Fatalf("expected chatter chain episode to skip embedding while retaining snippet, got %+v", eps[1])
	}
	if eps[2].EmbedSkip || !strings.Contains(eps[2].FullText, "Q4_K_M") {
		t.Fatalf("expected substantive episode to keep embedding text, got %+v", eps[2])
	}

	// 3. Verify strict language-Q4_K_M.gguf model resolution (never falls back to Q6_K).
	if localWeMMLangFile != "language-Q4_K_M.gguf" {
		t.Fatalf("expected default local model to be language-Q4_K_M.gguf, got %q", localWeMMLangFile)
	}
	isoRoot := t.TempDir()
	t.Setenv("HF_HUB_CACHE", filepath.Join(isoRoot, "hf-hub"))
	t.Setenv("MODELSCOPE_CACHE", filepath.Join(isoRoot, "ms-hub"))
	customDir := filepath.Join(isoRoot, "custom")
	_ = os.MkdirAll(customDir, 0o755)
	// Create a >500 MiB sparse Q6_K file: must NOT be accepted.
	q6File, err := os.Create(filepath.Join(customDir, "language-Q6_K.gguf"))
	if err != nil {
		t.Fatalf("create sparse Q6 file: %v", err)
	}
	_ = q6File.Truncate(520 << 20)
	_ = q6File.Close()
	if _, gotLang, _, _ := resolveLocalModelFiles(isoRoot, customDir); gotLang != "" {
		t.Fatalf("expected Q6_K to be ignored when Q4_K_M is required, got %q", gotLang)
	}
	// Create a >500 MiB sparse Q4_K_M file: must be resolved.
	q4File, err := os.Create(filepath.Join(customDir, "language-Q4_K_M.gguf"))
	if err != nil {
		t.Fatalf("create sparse Q4 file: %v", err)
	}
	_ = q4File.Truncate(520 << 20)
	_ = q4File.Close()
	if _, gotLang, _, _ := resolveLocalModelFiles(isoRoot, customDir); filepath.Base(gotLang) != "language-Q4_K_M.gguf" {
		t.Fatalf("expected language-Q4_K_M.gguf to be resolved, got %q", gotLang)
	}
}

func TestPauseAndResumeSyncFromBreakpoint(t *testing.T) {
	if resolveRelateBinary() == "" {
		t.Skip("relate binary not present in workspace")
	}

	const testDim = 16
	firstBatchGate := make(chan struct{})
	secondBatchEntered := make(chan struct{})
	var batchCalls atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "pause-model"}}})
		case "/v1/embeddings":
			var req struct {
				Input []string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			n := max(1, len(req.Input))
			callNum := batchCalls.Add(1)
			if callNum == 2 {
				select {
				case <-secondBatchEntered:
				default:
					close(secondBatchEntered)
				}
				select {
				case <-firstBatchGate:
				case <-r.Context().Done():
					w.WriteHeader(http.StatusRequestTimeout)
					return
				}
			}
			data := make([]map[string]any, n)
			for i := 0; i < n; i++ {
				vec := make([]float64, testDim)
				vec[0] = 1.0
				data[i] = map[string]any{"index": i, "embedding": vec}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	now := time.Now().Unix()
	var msgs []SourceMessage
	// Create 20 distinct episodes (> embedTextBatch=16 so batch 1 completes 16 episodes and batch 2 blocks for pause).
	for i := 0; i < 20; i++ {
		msgs = append(msgs, SourceMessage{
			LID:        int64(i + 1),
			ConvLID:    4001,
			ConvTitle:  "架构评审群",
			SenderUID:  10,
			SenderName: "张三",
			Kind:       "文本",
			SendTime:   now - int64((25-i)*1200),
			Text:       "系统架构设计与离线向量索引性能评审方案批次 " + string(rune('A'+i)),
		})
	}
	ds := &mockDataSource{
		selfUID: 10,
		msgs:    msgs,
	}

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.EmbedMode = "remote"
	cfg.EnableMCP = false
	cfg.Endpoint = srv.URL
	cfg.Dimensions = testDim

	mgr := NewManager(ManagerOptions{
		BaseDir:         filepath.Join(t.TempDir(), "kg_pause_store"),
		DataSource:      ds,
		InitialConfig:   cfg,
		DisableAutoSync: true,
	})
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	if err := mgr.OpenLive(ctx, "pause_profile"); err != nil {
		t.Fatalf("OpenLive failed: %v", err)
	}
	if err := mgr.StartSync(ctx, false); err != nil {
		t.Fatalf("StartSync failed: %v", err)
	}

	// Wait until batch 1 (16 episodes) has completed and batch 2 (remaining 4 episodes) is in flight, then pause!
	select {
	case <-secondBatchEntered:
	case <-ctx.Done():
		t.Fatal("timed out waiting for second embedding batch")
	}
	mgr.CancelSync()

	deadline := time.Now().Add(8 * time.Second)
	var stPaused Status
	for time.Now().Before(deadline) {
		stPaused = mgr.Status(ctx, false)
		if !stPaused.Sync.Running && stPaused.Sync.Stage == "paused" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if stPaused.Sync.Stage != "paused" {
		t.Fatalf("expected paused stage after CancelSync, got %+v", stPaused.Sync)
	}
	if stPaused.Counts.EmbeddedEpisodes != 16 || stPaused.Counts.PendingEpisodes != 4 {
		t.Fatalf("expected 16 embedded and 4 pending episodes on pause, got %+v", stPaused.Counts)
	}

	// Unblock gate and resume from breakpoint: only the remaining 4 episodes should be embedded!
	close(firstBatchGate)
	if err := mgr.StartSync(ctx, false); err != nil {
		t.Fatalf("resume StartSync failed: %v", err)
	}
	var stDone Status
	for time.Now().Before(deadline) {
		stDone = mgr.Status(ctx, false)
		if !stDone.Sync.Running && stDone.Sync.Stage == "done" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if stDone.Sync.Stage != "done" || stDone.Counts.EmbeddedEpisodes != 20 || stDone.Counts.PendingEpisodes != 0 {
		t.Fatalf("expected all 20 episodes embedded with 0 pending after resume, got sync=%+v counts=%+v", stDone.Sync, stDone.Counts)
	}
}

type memEmbedAdapter struct {
	dim     int
	badText string
	dead    bool
}

func (m *memEmbedAdapter) Probe(context.Context) probeResult {
	if m.dead {
		return probeResult{Error: "unreachable"}
	}
	return probeResult{Healthy: true, ModelName: "mem-embed"}
}
func (m *memEmbedAdapter) ProbeWithAuthCheck(ctx context.Context) probeResult { return m.Probe(ctx) }
func (m *memEmbedAdapter) FilterAssetModalities(_ context.Context, req []string) []string {
	return req
}
func (m *memEmbedAdapter) MediaConcurrency() int { return 2 }
func (m *memEmbedAdapter) EmbedTexts(_ context.Context, texts []string) ([][]float64, error) {
	if m.dead {
		return nil, errors.New("connection refused")
	}
	out := make([][]float64, len(texts))
	for i, txt := range texts {
		if m.badText != "" && txt == m.badText {
			return nil, errors.New("prompt exceeds context slot")
		}
		out[i] = deterministicTestVec(txt, m.dim)
	}
	return out, nil
}
func (m *memEmbedAdapter) EmbedText(ctx context.Context, text string) ([]float64, error) {
	vecs, err := m.EmbedTexts(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	return vecs[0], nil
}
func (m *memEmbedAdapter) EmbedTextBatchStream(
	ctx context.Context,
	items []textBatchItem,
	onBatch func(encoded []encodedTextItem, batchLen int) error,
) (string, error) {
	return runTextBatchStream(ctx, 4, items, m.EmbedTexts, m.EmbedText, onBatch)
}
func (m *memEmbedAdapter) EmbedImageFile(_ context.Context, _, text string) ([]float64, error) {
	return deterministicTestVec("img:"+text, m.dim), nil
}
func (m *memEmbedAdapter) EmbedAssetImage(ctx context.Context, path, hint string) ([]float64, error) {
	return m.EmbedImageFile(ctx, path, hint)
}
func (m *memEmbedAdapter) EmbedImageBytes(_ context.Context, _ []byte, text string) ([]float64, error) {
	return deterministicTestVec("bytes:"+text, m.dim), nil
}
func (m *memEmbedAdapter) EmbedAudioWAV(_ context.Context, path string) ([]float64, error) {
	return deterministicTestVec("wav:"+path, m.dim), nil
}
func (m *memEmbedAdapter) EmbedVideoMP4(_ context.Context, path string) ([]float64, error) {
	return deterministicTestVec("mp4:"+path, m.dim), nil
}

func TestEmbedderPortBatchFallbackAndLocalCapabilities(t *testing.T) {
	var port embedderPort = &memEmbedAdapter{dim: 16, badText: "POISON_ITEM"}
	items := []textBatchItem{
		{ID: "1", Text: "正常架构评审记录"},
		{ID: "2", Text: "POISON_ITEM"},
		{ID: "3", Text: "整改进度双周同步"},
	}
	var recovered []encodedTextItem
	warn, err := port.EmbedTextBatchStream(context.Background(), items, func(encoded []encodedTextItem, batchLen int) error {
		if batchLen != 3 {
			t.Fatalf("expected batchLen=3, got %d", batchLen)
		}
		recovered = append(recovered, encoded...)
		return nil
	})
	if err != nil || len(recovered) != 2 || warn == "" {
		t.Fatalf("expected single poison item recovery (2 ok + warning), got err=%v len=%d warn=%q", err, len(recovered), warn)
	}

	// Unreachable runtime must fail fast instead of silently succeeding with 0 vectors.
	deadPort := &memEmbedAdapter{dim: 16, dead: true}
	if _, derr := deadPort.EmbedTextBatchStream(context.Background(), items, nil); derr == nil {
		t.Fatal("expected dead embedder to fail fast")
	}

	// Local llama adapter deterministically filters audio/video modalities without waking subprocess.
	localPort := newLocalLlamaEmbedder(newLocalEmbedRunner(t.TempDir(), ""), 512, nil)
	mods := localPort.FilterAssetModalities(context.Background(), []string{"image", "audio", "video", "file"})
	if len(mods) != 2 || mods[0] != "image" || mods[1] != "file" {
		t.Fatalf("unexpected local modalities: %v", mods)
	}
}

func TestTopicDiscoveryPreservesCompoundProperNounsWithoutMidWordChopping(t *testing.T) {
	// Regression test for "三峡集团数智化审计平台" previously being chopped into "数智化审计 · 三峡集团数".
	eps := []episodeRecord{
		{EpID: "ep_a1", YM: "2026-10", ConvID: "101", ConvTitle: "数智化审计工作组", ConvCategory: "group", Modality: "text", MsgLID: "1", MsgCount: 4, Snippet: "关于开展三峡集团数智化审计平台建设方案评审的通知", Vec: normalizeVec([]float64{1, 0.05, 0, 0, 0, 0}, 0)},
		{EpID: "ep_a2", YM: "2026-10", ConvID: "101", ConvTitle: "数智化审计工作组", ConvCategory: "group", Modality: "text", MsgLID: "2", MsgCount: 5, Snippet: "三峡集团数智化审计平台消费OA系统非结构化数据接口联调", Vec: normalizeVec([]float64{0.99, 0.08, 0, 0, 0, 0}, 0)},
		{EpID: "ep_a3", YM: "2026-10", ConvID: "101", ConvTitle: "数智化审计工作组", ConvCategory: "group", Modality: "text", MsgLID: "3", MsgCount: 3, Snippet: "推进三峡集团数智化审计平台一期上线测试与非结构化数据接入", Vec: normalizeVec([]float64{0.98, 0.12, 0, 0, 0, 0}, 0)},
		{EpID: "ep_a4", YM: "2026-10", ConvID: "102", ConvTitle: "集团公司数字化工作联络群", ConvCategory: "group", Modality: "text", MsgLID: "4", MsgCount: 4, Snippet: "请报送三峡集团数智化审计平台本周总体进展情况", Vec: normalizeVec([]float64{0.97, 0.15, 0, 0, 0, 0}, 0)},
		{EpID: "ep_a5", YM: "2026-10", ConvID: "102", ConvTitle: "集团公司数字化工作联络群", ConvCategory: "group", Modality: "text", MsgLID: "5", MsgCount: 3, Snippet: "三峡集团数字化工作台账已同步汇总", Vec: normalizeVec([]float64{0.96, 0.18, 0, 0, 0, 0}, 0)},
		{EpID: "ep_b1", YM: "2026-11", ConvID: "201", ConvTitle: "境外资产专项工作群", ConvCategory: "group", Modality: "text", MsgLID: "6", MsgCount: 4, Snippet: "境外资产审计承诺书签字盖章纸质版已归档", Vec: normalizeVec([]float64{0, 0, 1, 0.05, 0, 0}, 0)},
		{EpID: "ep_b2", YM: "2026-11", ConvID: "201", ConvTitle: "境外资产专项工作群", ConvCategory: "group", Modality: "text", MsgLID: "7", MsgCount: 4, Snippet: "请核查境外资产审计承诺书与整改底稿清单", Vec: normalizeVec([]float64{0, 0, 0.99, 0.09, 0, 0}, 0)},
		{EpID: "ep_b3", YM: "2026-11", ConvID: "201", ConvTitle: "境外资产专项工作群", ConvCategory: "group", Modality: "text", MsgLID: "8", MsgCount: 3, Snippet: "境外资产审计承诺书终稿复核无误", Vec: normalizeVec([]float64{0, 0, 0.98, 0.12, 0, 0}, 0)},
	}
	preprocessEpisodeVectors(eps, 6)
	_, topics, _, _ := discoverTopicEvolution(eps, 6, nil)
	if len(topics) != 2 {
		t.Fatalf("expected 2 topics, got %d (%+v)", len(topics), topics)
	}
	primary := topics[0]
	if !strings.Contains(primary.Label, "三峡集团数智化审计平台") {
		t.Fatalf("expected complete compound phrase '三峡集团数智化审计平台' in primary label, got label=%q keywords=%v", primary.Label, primary.Keywords)
	}
	for _, chopped := range []string{"三峡集团数", "峡集团数智", "团数智化审", "智化审计平", "化审计平台"} {
		for _, kw := range primary.Keywords {
			if kw == chopped {
				t.Fatalf("chopped mid-word fragment %q leaked into keywords: %v (label=%q)", chopped, primary.Keywords, primary.Label)
			}
		}
	}
}

func TestIncrementalSync64BitSnowflakeWatermarkNoDuplicateResync(t *testing.T) {
	bin := resolveRelateBinary()
	if bin == "" {
		t.Skip("bundled relate binary not available in this environment")
	}

	// 7720612028818747614 (> 2^62) rounds DOWN to 7720612028818747392 (-222) when converted through IEEE-754 float64!
	const (
		prevSnowflakeLID = int64(7720612028818746100)
		tailSnowflakeLID = int64(7720612028818747614)
	)
	if int64(float64(tailSnowflakeLID)) >= tailSnowflakeLID {
		t.Fatalf("test setup expects float64(tailSnowflakeLID) to round down")
	}

	ds := &mockDataSource{
		selfUID:     10001,
		cacheDigest: "v1:snowflake",
		msgs: []SourceMessage{
			{LID: prevSnowflakeLID, ConvLID: 901, ConvTitle: "数智化审计工作组", ConvCategory: "group", SenderUID: 10001, SenderName: "我", Kind: "文本", SendTime: 1734000000, Text: "三峡集团数智化审计平台一期测试方案评审"},
			{LID: tailSnowflakeLID, ConvLID: 901, ConvTitle: "数智化审计工作组", ConvCategory: "group", SenderUID: 20001, SenderName: "同事甲", Kind: "文件", SendTime: 1734003600, Text: "三峡集团数智化审计平台测试报告.pdf", MediaName: "三峡集团数智化审计平台测试报告.pdf"},
		},
	}

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.EmbedMode = "remote"
	cfg.Endpoint = "http://127.0.0.1:1"
	cfg.Dimensions = 16
	cfg.AutoSyncMinutes = -1

	mgr := NewManager(ManagerOptions{
		BaseDir:         t.TempDir(),
		DataSource:      ds,
		InitialConfig:   cfg,
		DisableAutoSync: true,
	})
	mgr.mu.Lock()
	mgr.embedder = &memEmbedAdapter{dim: 16}
	mgr.mu.Unlock()
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := mgr.OpenLive(ctx, "snowflake_profile"); err != nil {
		t.Fatalf("OpenLive failed: %v", err)
	}
	if err := mgr.StartSync(ctx, false); err != nil {
		t.Fatalf("first StartSync failed: %v", err)
	}
	waitDone := func() Status {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			st := mgr.Status(ctx, false)
			if !st.Sync.Running && st.Sync.Stage == "done" {
				return st
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for sync done; status=%+v", mgr.Status(ctx, false))
		return Status{}
	}

	st1 := waitDone()
	if st1.Sync.LastSyncedID != tailSnowflakeLID {
		t.Fatalf("expected exact 64-bit LastSyncedID=%d, got %d", tailSnowflakeLID, st1.Sync.LastSyncedID)
	}

	// Re-open live store to verify RelateDB SyncMeta watermark hydration preserves all 64 bits.
	if err := mgr.OpenLive(ctx, "snowflake_profile"); err != nil {
		t.Fatalf("re-OpenLive failed: %v", err)
	}
	stReopen := mgr.Status(ctx, false)
	if stReopen.Sync.LastSyncedID != tailSnowflakeLID {
		t.Fatalf("expected exact 64-bit LastSyncedID=%d after reopen, got %d", tailSnowflakeLID, stReopen.Sync.LastSyncedID)
	}

	// Second incremental sync with zero new messages MUST hit zero-waste no-op ("索引已是最新"), NOT re-sync 1 message!
	if err := mgr.StartSync(ctx, false); err != nil {
		t.Fatalf("second StartSync failed: %v", err)
	}
	st2 := waitDone()
	if st2.Sync.StageLabel != "索引已是最新" || strings.Contains(st2.Sync.Detail, "新增 1 条消息") {
		t.Fatalf("expected zero-waste no-op on second incremental sync, got label=%q detail=%q", st2.Sync.StageLabel, st2.Sync.Detail)
	}
}

func TestLocalLlamaOpenAIImageEmbedAndVisionFiltering(t *testing.T) {
	// 1. Mock llama-server b13494: accepts OpenAI multimodal content array on /v1/embeddings
	//    and rejects legacy hardcoded "<__media__>" prompt_string (simulating randomized media_marker).
	var seenContentParts [][]map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1/embeddings" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			Input []map[string]any `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Input) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		item := body.Input[0]
		if _, legacy := item["prompt_string"]; legacy {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":500,"message":"Failed to tokenize prompt","type":"server_error"}}`))
			return
		}
		rawParts, ok := item["content"].([]any)
		if !ok || len(rawParts) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		parts := make([]map[string]any, 0, len(rawParts))
		for _, p := range rawParts {
			if m, ok := p.(map[string]any); ok {
				parts = append(parts, m)
			}
		}
		seenContentParts = append(seenContentParts, parts)
		vec := make([]float64, 1024)
		vec[0] = 3.0
		vec[1] = 4.0
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"index": 0, "embedding": vec}},
		})
	}))
	defer srv.Close()

	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	jpegBytes, mimeType, err := prepareImageForEmbed(pngBuf.Bytes())
	if err != nil {
		t.Fatalf("prepareImageForEmbed: %v", err)
	}

	// Image-only call (e.g. PDF visual page)
	vec1, err := doLlamaOpenAIImageEmbed(context.Background(), srv.Client(), srv.URL, "", "WeMM-Embedding-Omni-0.9B-GGUF", 512, mimeType, jpegBytes, "")
	if err != nil || len(vec1) != 512 {
		t.Fatalf("image-only doLlamaOpenAIImageEmbed failed: err=%v len=%d", err, len(vec1))
	}
	// Image + Chinese context text call (e.g. chat image asset)
	vec2, err := doLlamaOpenAIImageEmbed(context.Background(), srv.Client(), srv.URL, "", "WeMM-Embedding-Omni-0.9B-GGUF", 512, mimeType, jpegBytes, "审计架构图")
	if err != nil || len(vec2) != 512 {
		t.Fatalf("image+text doLlamaOpenAIImageEmbed failed: err=%v len=%d", err, len(vec2))
	}
	if len(seenContentParts) != 2 || len(seenContentParts[0]) != 1 || len(seenContentParts[1]) != 2 {
		t.Fatalf("unexpected content parts structure: %+v", seenContentParts)
	}
	if seenContentParts[0][0]["type"] != "image_url" {
		t.Fatalf("expected first part type=image_url, got %+v", seenContentParts[0][0])
	}
	if seenContentParts[1][1]["type"] != "text" || seenContentParts[1][1]["text"] != "审计架构图" {
		t.Fatalf("expected second part fused text, got %+v", seenContentParts[1][1])
	}

	// 2. Local llama adapter omits "image" when language model is installed without mmproj.gguf.
	textOnlyRoot := t.TempDir()
	t.Setenv("HF_HUB_CACHE", filepath.Join(textOnlyRoot, "hf-hub"))
	t.Setenv("MODELSCOPE_CACHE", filepath.Join(textOnlyRoot, "ms-hub"))
	modelDir := filepath.Join(textOnlyRoot, "custom")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatalf("mkdir modelDir: %v", err)
	}
	langF, err := os.Create(filepath.Join(modelDir, localWeMMLangFile))
	if err != nil {
		t.Fatalf("create language gguf: %v", err)
	}
	_ = langF.Truncate(520 << 20)
	_ = langF.Close()

	textOnlyPort := newLocalLlamaEmbedder(newLocalEmbedRunner(textOnlyRoot, modelDir), 512, nil)
	if mods := textOnlyPort.FilterAssetModalities(context.Background(), []string{"image", "audio", "video", "file"}); len(mods) != 1 || mods[0] != "file" {
		t.Fatalf("expected text-only local model to filter out image/audio/video, got %v", mods)
	}
	if _, ierr := textOnlyPort.EmbedImageBytes(context.Background(), pngBuf.Bytes(), ""); !errors.Is(ierr, errModalityUnsupported) {
		t.Fatalf("expected errModalityUnsupported without mmproj.gguf, got %v", ierr)
	}
	// Adding mmproj.gguf restores image support immediately.
	mmF, err := os.Create(filepath.Join(modelDir, localWeMMVisionFile))
	if err != nil {
		t.Fatalf("create mmproj gguf: %v", err)
	}
	_ = mmF.Truncate(60 << 20)
	_ = mmF.Close()
	if mods := textOnlyPort.FilterAssetModalities(context.Background(), []string{"image", "audio", "video", "file"}); len(mods) != 2 || mods[0] != "image" || mods[1] != "file" {
		t.Fatalf("expected vision-enabled local model to allow image+file, got %v", mods)
	}

	// 3. Remote llama-server restart with rotated media_marker auto-refreshes /props and retries once.
	var activeMarker atomic.Value
	activeMarker.Store("<__media_boot1__>")
	var propsHits atomic.Int32
	rotSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/props":
			propsHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"media_marker": activeMarker.Load().(string),
				"modalities":   map[string]any{"vision": true, "audio": false},
			})
		case "/v1/embeddings":
			var body struct {
				Input []map[string]any `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			ps, _ := body.Input[0]["prompt_string"].(string)
			if !strings.Contains(ps, activeMarker.Load().(string)) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"code":500,"message":"Failed to tokenize prompt"}}`))
				return
			}
			vec := make([]float64, 512)
			vec[0] = 1.0
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"index": 0, "embedding": vec}},
			})
		}
	}))
	defer rotSrv.Close()

	ec := newCloudEmbedder(Config{Endpoint: rotSrv.URL, Dimensions: 512})
	if _, err := ec.EmbedImageBytes(context.Background(), pngBuf.Bytes(), "首次"); err != nil {
		t.Fatalf("initial remote llama image embed failed: %v", err)
	}
	// Simulate remote llama-server restart with a new randomized media_marker.
	activeMarker.Store("<__media_boot2__>")
	if _, err := ec.EmbedImageBytes(context.Background(), pngBuf.Bytes(), "重启后"); err != nil {
		t.Fatalf("expected auto-refresh after remote media_marker rotation, got %v", err)
	}
	if propsHits.Load() < 2 {
		t.Fatalf("expected /props refresh on rotated marker, got %d hits", propsHits.Load())
	}
}

type testLocalLikeEmbedAdapter struct {
	memEmbedAdapter
	probeCalls atomic.Int32
	imgErr     error
	badImgPath string
}

func (a *testLocalLikeEmbedAdapter) Probe(ctx context.Context) probeResult {
	a.probeCalls.Add(1)
	return a.memEmbedAdapter.Probe(ctx)
}

func (a *testLocalLikeEmbedAdapter) FilterAssetModalities(_ context.Context, req []string) []string {
	return filterLlamaModalities(req, true, false)
}

func (a *testLocalLikeEmbedAdapter) EmbedAssetImage(ctx context.Context, path, hint string) ([]float64, error) {
	if a.imgErr != nil {
		return nil, a.imgErr
	}
	if a.badImgPath != "" && path == a.badImgPath {
		return nil, errors.New("embedding HTTP 400: failed to load image")
	}
	return a.memEmbedAdapter.EmbedAssetImage(ctx, path, hint)
}

func TestIncrementalSyncNoReindexWithUnsupportedModalitiesAndImageFailFast(t *testing.T) {
	bin := resolveRelateBinary()
	if bin == "" {
		t.Skip("bundled relate binary not available in this environment")
	}

	mediaDir := t.TempDir()
	goodImg := filepath.Join(mediaDir, "good.png")
	badImg := filepath.Join(mediaDir, "corrupt.png")
	wavFile := filepath.Join(mediaDir, "voice.wav")
	mp4File := filepath.Join(mediaDir, "clip.mp4")

	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	_ = os.WriteFile(goodImg, pngBuf.Bytes(), 0o644)
	_ = os.WriteFile(badImg, []byte("not-an-image"), 0o644)
	_ = os.WriteFile(wavFile, []byte("RIFF0000WAVE"), 0o644)
	_ = os.WriteFile(mp4File, []byte("0000ftypmp42"), 0o644)

	ds := &mockDataSource{
		selfUID:     10001,
		cacheDigest: "v1:media",
		msgs: []SourceMessage{
			{LID: 101, ConvLID: 501, ConvTitle: "项目群", ConvCategory: "group", SenderUID: 10001, SenderName: "我", Kind: "图片", SendTime: 1735000000, Text: "[图片]", MediaName: "good.png", MediaPath: goodImg},
			{LID: 102, ConvLID: 501, ConvTitle: "项目群", ConvCategory: "group", SenderUID: 20001, SenderName: "同事", Kind: "图片", SendTime: 1735000060, Text: "[图片]", MediaName: "corrupt.png", MediaPath: badImg},
			{LID: 103, ConvLID: 501, ConvTitle: "项目群", ConvCategory: "group", SenderUID: 20001, SenderName: "同事", Kind: "语音", SendTime: 1735000120, Text: "[语音]", AudioWavPath: wavFile},
			{LID: 104, ConvLID: 501, ConvTitle: "项目群", ConvCategory: "group", SenderUID: 20001, SenderName: "同事", Kind: "视频", SendTime: 1735000180, Text: "[视频]", MediaName: "clip.mp4", MediaPath: mp4File},
		},
	}

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.EmbedMode = "remote"
	cfg.Endpoint = "http://127.0.0.1:1"
	cfg.Dimensions = 16
	cfg.AutoSyncMinutes = -1
	cfg.IndexImages = true
	cfg.IndexAudio = true
	cfg.IndexVideo = true

	adapter := &testLocalLikeEmbedAdapter{
		memEmbedAdapter: memEmbedAdapter{dim: 16},
		badImgPath:      badImg,
	}
	mgr := NewManager(ManagerOptions{
		BaseDir:         t.TempDir(),
		DataSource:      ds,
		InitialConfig:   cfg,
		DisableAutoSync: true,
	})
	mgr.mu.Lock()
	mgr.embedder = adapter
	mgr.mu.Unlock()
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := mgr.OpenLive(ctx, "media_fastpath"); err != nil {
		t.Fatalf("OpenLive failed: %v", err)
	}
	waitTerminal := func() Status {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			st := mgr.Status(ctx, false)
			if !st.Sync.Running && (st.Sync.Stage == "done" || st.Sync.Stage == "error") {
				return st
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for sync terminal state; status=%+v", mgr.Status(ctx, false))
		return Status{}
	}

	// Sync 1: embeds good.png, marks corrupt.png embed_failed=true, ignores unsupported local audio/video.
	if err := mgr.StartSync(ctx, false); err != nil {
		t.Fatalf("sync 1 StartSync: %v", err)
	}
	st1 := waitTerminal()
	if st1.Sync.Stage != "done" || st1.Counts.EmbeddedImages != 1 {
		t.Fatalf("expected sync 1 done with 1 embedded image, got stage=%q err=%q counts=%+v", st1.Sync.Stage, st1.Sync.LastError, st1.Counts)
	}

	// Sync 2: with cached audio/video + permanently failed corrupt.png still in RelateDB,
	// zero-waste fast-path MUST trigger immediately without even probing the embedder!
	probesBefore := adapter.probeCalls.Load()
	if err := mgr.StartSync(ctx, false); err != nil {
		t.Fatalf("sync 2 StartSync: %v", err)
	}
	st2 := waitTerminal()
	if st2.Sync.Stage != "done" || st2.Sync.StageLabel != "索引已是最新" {
		t.Fatalf("expected zero-waste no-op on sync 2, got stage=%q label=%q detail=%q", st2.Sync.Stage, st2.Sync.StageLabel, st2.Sync.Detail)
	}
	if adapter.probeCalls.Load() != probesBefore {
		t.Fatalf("expected zero-waste fast-path to skip embedder.Probe, probe calls increased %d -> %d", probesBefore, adapter.probeCalls.Load())
	}

	// Sync 3: add a new valid image while embedder fails with HTTP 500 -> MUST fail fast with Stage="error"
	// instead of silently pretending sync succeeded with 0 embedded media!
	newImg := filepath.Join(mediaDir, "new.png")
	_ = os.WriteFile(newImg, pngBuf.Bytes(), 0o644)
	ds.msgs = append(ds.msgs, SourceMessage{
		LID: 105, ConvLID: 501, ConvTitle: "项目群", ConvCategory: "group", SenderUID: 10001, SenderName: "我", Kind: "图片", SendTime: 1735000900, Text: "[图片]", MediaName: "new.png", MediaPath: newImg,
	})
	adapter.imgErr = errors.New("embedding HTTP 500: Failed to tokenize prompt")
	if err := mgr.StartSync(ctx, false); err != nil {
		t.Fatalf("sync 3 StartSync: %v", err)
	}
	st3 := waitTerminal()
	if st3.Sync.Stage != "error" || !strings.Contains(st3.Sync.LastError, "HTTP 500") {
		t.Fatalf("expected sync 3 to fail fast on systemic HTTP 500, got stage=%q err=%q", st3.Sync.Stage, st3.Sync.LastError)
	}
}
