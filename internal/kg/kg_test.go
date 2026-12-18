package kg

import (
	"bytes"
	"context"
	"encoding/json"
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

	"wememo/internal/platform"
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
	msgs        []SourceMessage
	members     []SourceConvMember
	cacheDigest string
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
		members: []SourceConvMember{
			{ConvLID: 1001, UID: 10, Name: "张三", Dept: "数智审计部"},
			{ConvLID: 1001, UID: 20, Name: "李四", Dept: "数智审计部"},
			{ConvLID: 1002, UID: 10, Name: "张三", Dept: "数智审计部"},
			{ConvLID: 1002, UID: 30, Name: "王五", Dept: "采购部"},
		},
		msgs: []SourceMessage{
			{
				LID: 1, ConvLID: 1001, ConvTitle: "数智化审计平台项目群", ConvCategory: "group",
				SenderUID: 10, SenderName: "张三", SenderDept: "数智审计部",
				Kind: "文本", SendTime: now - 3600,
				Text:        "请大家今天评审数智化审计平台架构方案，重点核对数据对接进度。",
				MentionUIDs: []int64{20},
			},
			{
				LID: 2, ConvLID: 1001, ConvTitle: "数智化审计平台项目群", ConvCategory: "group",
				SenderUID: 20, SenderName: "李四", SenderDept: "数智审计部",
				Kind: "图片", SendTime: now - 3550,
				Text:       "这是最新的审计架构图",
				ReplyToUID: 10,
				MediaPath:  imgPath, MediaName: "arch_diagram.png", MediaMD5: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
			{
				LID: 3, ConvLID: 1001, ConvTitle: "数智化审计平台项目群", ConvCategory: "group",
				SenderUID: 10, SenderName: "张三", SenderDept: "数智审计部",
				Kind: "文件", SendTime: now - 3500,
				MediaName: "20261201数智化审计方案V1.md", MediaMD5: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			},
			{
				LID: 4, ConvLID: 1001, ConvTitle: "数智化审计平台项目群", ConvCategory: "group",
				SenderUID: 20, SenderName: "李四", SenderDept: "数智审计部",
				Kind: "文件", SendTime: now - 1800,
				MediaPath: docPath, MediaName: "20261215数智化审计方案V2.md", MediaMD5: "cccccccccccccccccccccccccccccccc",
			},
			{
				LID: 5, ConvLID: 1002, ConvTitle: "采购与后勤协同群", ConvCategory: "group",
				SenderUID: 10, SenderName: "张三", SenderDept: "数智审计部",
				Kind: "图片", SendTime: now - 1700,
				MediaPath: imgPath, MediaName: "arch_diagram.png", MediaMD5: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
			{
				LID: 6, ConvLID: 1002, ConvTitle: "采购与后勤协同群", ConvCategory: "group",
				SenderUID: 30, SenderName: "王五", SenderDept: "采购部",
				Kind: "语音", SendTime: now - 1600,
				AudioWavPath: wavPath, MediaName: "voice.silk.wav",
			},
		},
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral port failed: %v", err)
	}
	mcpPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	cfg := DefaultConfig()
	cfg.Enabled = true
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
	if st.Counts.Episodes < 2 || st.Counts.EmbeddedImages < 1 || st.Counts.EmbeddedAudios < 1 || st.Counts.DocUnits < 1 {
		t.Fatalf("expected episodes + embedded image + embedded audio + doc units, got %+v", st.Counts)
	}

	// 1. Unified hybrid WRRF search (episodes + doc units + assets)
	res, err := mgr.Search(ctx, SearchReq{Query: "穿透式监督模型预警", Modality: "file", Mode: "hybrid", Limit: 10})
	if err != nil {
		t.Fatalf("Search(file/doc_unit) failed: %v", err)
	}
	if len(res.Items) == 0 || res.Items[0].Kind != "doc_unit" {
		t.Fatalf("expected doc_unit hit for indexed document content, got %+v", res.Items)
	}

	resAll, err := mgr.Search(ctx, SearchReq{Query: "数智化审计架构", Modality: "all", Mode: "hybrid", Limit: 10})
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

	// 3. SNA Insights & Version Lineage & MD5 Propagation
	ins, err := mgr.Insights(ctx)
	if err != nil {
		t.Fatalf("Insights failed: %v", err)
	}
	if len(ins.AssetPropagations) == 0 {
		t.Fatalf("expected cross-conv MD5 propagation hit, got %+v", ins)
	}
	if len(ins.VersionLineages) == 0 {
		t.Fatalf("expected V1->V2 document version lineage, got %+v", ins)
	}

	// 4. Topic Expert Finder
	exp, err := mgr.FindExperts(ctx, "数智化审计", 5)
	if err != nil {
		t.Fatalf("FindExperts failed: %v", err)
	}
	if len(exp.Experts) == 0 {
		t.Fatalf("expected topic experts, got %+v", exp)
	}

	// 4b. Phase 3 Semantic Insights (Topic Evolution River + 5-Axis Archetype Radar)
	sem, err := mgr.SemanticInsights(ctx, "")
	if err != nil {
		t.Fatalf("SemanticInsights failed: %v", err)
	}
	if !sem.Ready || sem.EpisodeCount < 2 || len(sem.Topics) == 0 {
		t.Fatalf("expected ready semantic insights with topic clusters, got %+v", sem)
	}
	if !sem.ArchetypesAvailable || len(sem.Archetypes) != 5 {
		t.Fatalf("expected 5 operational archetypes, got available=%v len=%d (%s)", sem.ArchetypesAvailable, len(sem.Archetypes), sem.ArchetypesNote)
	}

	// 4c. Phase 3 Live Read-Only Streamable HTTP MCP Proxy Probe & Security Enforcement
	mcpSt := mgr.Status(ctx, false)
	if mcpSt.MCPURL == "" || mcpSt.MCPToken == "" {
		t.Fatalf("expected MCPURL and MCPToken when EnableMCP=true, got %+v", mcpSt)
	}
	// Unauthenticated request must return 401
	if resp, herr := http.Post(mcpSt.MCPURL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)); herr == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated MCP request, got %d", resp.StatusCode)
		}
	}
	// Browser Origin header must be rejected with 403
	if req, rerr := http.NewRequest(http.MethodPost, mcpSt.MCPURL, strings.NewReader(`{}`)); rerr == nil {
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Authorization", "Bearer "+mcpSt.MCPToken)
		if resp, herr := http.DefaultClient.Do(req); herr == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("expected 403 for cross-origin MCP request, got %d", resp.StatusCode)
			}
		}
	}
	// DNS-rebinding Host header must be rejected with 403
	if req, rerr := http.NewRequest(http.MethodPost, mcpSt.MCPURL, strings.NewReader(`{}`)); rerr == nil {
		req.Host = "evil.example:17475"
		req.Header.Set("Authorization", "Bearer "+mcpSt.MCPToken)
		if resp, herr := http.DefaultClient.Do(req); herr == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("expected 403 for DNS-rebinding Host header, got %d", resp.StatusCode)
			}
		}
	}

	mcpRes := mgr.TestMCP(ctx)
	if !mcpRes.Reachable || len(mcpRes.Tools) < 4 {
		t.Fatalf("expected live read-only MCP endpoint with 4 gateway tools, got %+v", mcpRes)
	}
	toolMap := make(map[string]MCPToolInfo, len(mcpRes.Tools))
	for _, tool := range mcpRes.Tools {
		toolMap[tool.Name] = tool
		if strings.Contains(strings.ToLower(tool.Name), "write") {
			t.Fatalf("read-only MCP must NOT expose write tools, got %q", tool.Name)
		}
		if strings.Contains(tool.Description, "get_ontology") {
			t.Fatalf("tool %q must not contain dangling get_ontology reference: %q", tool.Name, tool.Description)
		}
	}
	if _, ok := toolMap["wememo_hybrid_search"]; !ok {
		t.Fatalf("expected wememo_hybrid_search in real RelateDB MCP tools, got %+v", mcpRes.Tools)
	}
	if _, ok := toolMap["wememo_find_experts"]; !ok {
		t.Fatalf("expected wememo_find_experts in real RelateDB MCP tools, got %+v", mcpRes.Tools)
	}
}

func TestSemanticTopicEvolutionAndArchetypeScoring(t *testing.T) {
	// 6 episodes spanning 2 months across 2 clearly orthogonal semantic domains.
	eps := []embeddedEpisodeRow{
		{EpID: "ep_1", YM: "2026-10", ConvID: "1", ConvTitle: "运维告警群", MsgLID: "1", Snippet: "线上服务宕机报错紧急修复", Vec: normalizeVec([]float64{1, 0, 0, 0}, 0)},
		{EpID: "ep_2", YM: "2026-10", ConvID: "1", ConvTitle: "运维告警群", MsgLID: "2", Snippet: "数据库异常报警定位排查", Vec: normalizeVec([]float64{0.98, 0.2, 0, 0}, 0)},
		{EpID: "ep_3", YM: "2026-10", ConvID: "1", ConvTitle: "运维告警群", MsgLID: "3", Snippet: "核心接口超时应急处理", Vec: normalizeVec([]float64{0.95, 0.3, 0, 0}, 0)},
		{EpID: "ep_4", YM: "2026-11", ConvID: "2", ConvTitle: "架构评审群", MsgLID: "4", Snippet: "架构设计评审方案最终定稿", Vec: normalizeVec([]float64{0, 0, 1, 0}, 0)},
		{EpID: "ep_5", YM: "2026-11", ConvID: "2", ConvTitle: "架构评审群", MsgLID: "5", Snippet: "技术选型拍板通过审批", Vec: normalizeVec([]float64{0, 0, 0.98, 0.2}, 0)},
		{EpID: "ep_6", YM: "2026-11", ConvID: "2", ConvTitle: "架构评审群", MsgLID: "6", Snippet: "系统设计文档复盘沉淀", Vec: normalizeVec([]float64{0, 0, 0.95, 0.3}, 0)},
	}
	centerCorpus(eps, 4)

	months, topics, drifts := computeTopicEvolution(eps, 4)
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
		"incident":      normalizeVec([]float64{1, 0, 0, 0}, 0),
		"decision":      normalizeVec([]float64{0, 0, 1, 0}, 0),
		"delivery":      normalizeVec([]float64{0, 1, 0, 0}, 0),
		"collaboration": normalizeVec([]float64{0, 0, 0, 1}, 0),
		"knowledge":     normalizeVec([]float64{0, 0.5, 0.5, 0}, 0),
	}
	scores := scoreArchetypes(eps, anchors)
	if len(scores) != 5 {
		t.Fatalf("expected 5 archetype scores, got %d", len(scores))
	}
	if scores[0].TopEpisodes[0].ConvTitle != "运维告警群" {
		t.Fatalf("expected incident top episode from 运维告警群, got %+v", scores[0].TopEpisodes)
	}
	if scores[1].TopEpisodes[0].ConvTitle != "架构评审群" {
		t.Fatalf("expected decision top episode from 架构评审群, got %+v", scores[1].TopEpisodes)
	}
}

func TestNormalizeAutoSyncMinutes(t *testing.T) {
	if got := platform.NormalizeKGConfig(platform.KGConfig{AutoSyncMinutes: 0}).AutoSyncMinutes; got != 30 {
		t.Fatalf("unset/0 AutoSyncMinutes = %d, want 30", got)
	}
	if got := platform.NormalizeKGConfig(platform.KGConfig{AutoSyncMinutes: -1}).AutoSyncMinutes; got != -1 {
		t.Fatalf("disabled AutoSyncMinutes = %d, want -1", got)
	}
	if got := platform.NormalizeKGConfig(platform.KGConfig{AutoSyncMinutes: 1}).AutoSyncMinutes; got != 5 {
		t.Fatalf("too-small AutoSyncMinutes = %d, want 5", got)
	}
	if got := platform.NormalizeKGConfig(platform.KGConfig{AutoSyncMinutes: 60}).AutoSyncMinutes; got != 60 {
		t.Fatalf("valid AutoSyncMinutes = %d, want 60", got)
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
		ec := newEmbedClient(Config{Endpoint: tc.raw, Model: "test-emb", Dimensions: 16})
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

	badClient := newEmbedClient(Config{Endpoint: srv.URL + "/v1", Model: "wemm-omni", Dimensions: 16, APIKey: "sk-wrong"})
	badRes := badClient.ProbeWithAuthCheck(context.Background())
	if badRes.Healthy || !strings.Contains(badRes.Error, "401") {
		t.Fatalf("expected 401 auth failure for wrong API key, got %+v", badRes)
	}

	goodClient := newEmbedClient(Config{Endpoint: srv.URL + "/v1", Model: "wemm-omni", Dimensions: 16, APIKey: wantKey})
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

	fbClient := newEmbedClient(Config{Endpoint: srvNoModels.URL + "/v1", Model: "wemm-omni", Dimensions: 16, APIKey: wantKey})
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
		c := newEmbedClient(Config{Endpoint: tc.in, Model: "m", Dimensions: 16})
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

	c := newEmbedClient(Config{Endpoint: srv.URL, Model: "m", Dimensions: 16})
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

func TestProbeMCPServerRejectsJSONRPCErrorAndNeverReturnsNilTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"error":   map[string]any{"code": -32600, "message": "Invalid session"},
		})
	}))
	defer srv.Close()

	res := probeMCPServer(context.Background(), srv.URL, "")
	if res.Reachable || !strings.Contains(res.Error, "Invalid session") {
		t.Fatalf("expected JSON-RPC error to fail probe, got %+v", res)
	}
	raw, err := json.Marshal(res)
	if err != nil || strings.Contains(string(raw), `"tools":null`) {
		t.Fatalf("expected non-null tools JSON array, got %s (err=%v)", raw, err)
	}
}

func TestBuildEpisodesSkipsEmptyMultiMessageBurst(t *testing.T) {
	now := time.Now().Unix()
	msgs := []SourceMessage{
		{LID: 1, ConvLID: 10, ConvTitle: "群", SenderUID: 1, SenderName: "甲", Kind: "表情", SendTime: now, Text: ""},
		{LID: 2, ConvLID: 10, ConvTitle: "群", SenderUID: 2, SenderName: "乙", Kind: "表情", SendTime: now + 5, Text: ""},
		{LID: 3, ConvLID: 10, ConvTitle: "群", SenderUID: 1, SenderName: "甲", Kind: "红包", SendTime: now + 10, Text: ""},
	}
	eps, _, _, _ := buildEpisodesAndAssets(msgs)
	if len(eps) != 0 {
		t.Fatalf("expected 0 episodes for empty non-media burst, got %+v", eps)
	}
}
