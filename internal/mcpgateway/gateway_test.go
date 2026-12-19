package mcpgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wememo/internal/engine"
	"wememo/internal/kg"
)

type stubArchive struct {
	lastChatReq engine.ChatContextReq
	chatResp    engine.ChatContextResp
	attachment  engine.MessageAttachmentInfo
	attFound    bool
	fallback    []engine.ArchiveSearchHit
}

func (s *stubArchive) ReadChatContext(req engine.ChatContextReq) engine.ChatContextResp {
	s.lastChatReq = req
	if s.chatResp.ConvLID != "" || len(s.chatResp.Items) > 0 {
		return s.chatResp
	}
	return engine.ChatContextResp{
		ConvLID:   req.ConvLID,
		ConvTitle: "数智化审计工作组",
		Total:     1,
		Offset:    req.Offset,
		Items: []engine.ChatContextMessage{
			{MsgLID: "101", SenderName: "张敏", TimeText: "2026-10-15 10:00", Kind: "文本", Text: "二期联调结论已确认"},
		},
	}
}

func (s *stubArchive) ResolveMessageAttachment(int64, int64, string) (engine.MessageAttachmentInfo, bool) {
	return s.attachment, s.attFound
}

func (s *stubArchive) SearchArchiveMessages(string, string, string, string, int) []engine.ArchiveSearchHit {
	return s.fallback
}

type stubKG struct {
	ready       bool
	hasEpisodes bool
	upstreamURL string
	searchResp  kg.SearchResult
	dossierResp kg.TopicDossierResp
	collabResp  kg.PersonCollabResp
}

func (s *stubKG) IsReady() bool                       { return s.ready }
func (s *stubKG) HasIndexedEpisodes(context.Context) bool { return s.hasEpisodes }
func (s *stubKG) Search(context.Context, kg.SearchReq) (kg.SearchResult, error) {
	return s.searchResp, nil
}
func (s *stubKG) QueryTopicDossier(context.Context, kg.TopicDossierReq) (kg.TopicDossierResp, error) {
	return s.dossierResp, nil
}
func (s *stubKG) PersonCollab(context.Context, string, string) (kg.PersonCollabResp, error) {
	return s.collabResp, nil
}
func (s *stubKG) StartReadOnlyFollower(context.Context) (Upstream, error) {
	return Upstream{URL: s.upstreamURL, User: "wememo", Pass: "secret"}, nil
}

func TestGatewayEnrichmentToolsCitationsAndSecurity(t *testing.T) {
	// Fake upstream RelateDB MCP server returning get_schema (with dangling get_ontology text) + read_cypher.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rpc struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&rpc)
		w.Header().Set("Content-Type", "application/json")
		switch rpc.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpc.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"instructions":    "Base RelateDB instructions.",
				},
			})
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpc.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "get_schema", "description": "Inspect graph schema. Prefer get_ontology for semantics."},
						{"name": "read_cypher", "description": "Run read-only Cypher queries."},
					},
				},
			})
		case "tools/call":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpc.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": "Labels: Person, Episode"}},
				},
			})
		}
	}))
	defer upstream.Close()

	docPath := filepath.Join(t.TempDir(), "验收清单.md")
	if err := os.WriteFile(docPath, []byte("# 验收清单\n第14页联调截图由韦玮负责"), 0o600); err != nil {
		t.Fatal(err)
	}

	arch := &stubArchive{
		attFound: true,
		attachment: engine.MessageAttachmentInfo{
			ConvLID:    "1001",
			ConvTitle:  "数智化审计工作组",
			MsgLID:     "8801",
			SenderName: "李琼",
			TimeText:   "2026-10-15 14:20",
			FileName:   "验收清单.md",
			FileExt:    ".md",
			SizeBytes:  64,
			LocalPath:  docPath,
		},
	}
	kgStub := &stubKG{
		ready:       true,
		hasEpisodes: true,
		upstreamURL: upstream.URL,
		searchResp: kg.SearchResult{
			Mode:       "hybrid",
			UsedVector: true,
			Items: []kg.Hit{
				{ID: "ep_1", Kind: "episode", Modality: "text", ConvLID: "1001", ConvTitle: "审计群", MsgLID: "501", Snippet: "确认上线时间"},
			},
		},
		dossierResp: kg.TopicDossierResp{
			Query: "审计平台",
			Docs: []kg.DossierDoc{
				{ConvLID: "1001", MsgLID: "8801", FileName: "验收清单.md", LocalPath: "/secret/path/a.md", MediaURL: "http://127.0.0.1:9999/tok"},
			},
			Timeline: []kg.DossierTimelineItem{
				{ConvLID: "1001", MsgLID: "502", ConvTitle: "审计群", Snippet: "评审通过"},
			},
		},
		collabResp: kg.PersonCollabResp{
			UID:  "2001",
			Name: "韦玮",
			ExchangedFiles: []kg.PersonExchangedAsset{
				{ConvLID: "1001", MsgLID: "8801", FileName: "验收清单.md", LocalPath: "/secret/path/a.md", MediaURL: "http://127.0.0.1:9999/tok"},
			},
			Workstreams: []kg.PersonWorkstream{
				{Label: "二期验收", SampleConvID: "1001", SampleMsgID: "503", TopConvTitle: "审计群", SampleSnippet: "完成验收"},
			},
		},
	}

	gw := New(Options{Archive: arch, KG: kgStub})
	defer gw.Close()

	st := gw.ReconcileExternal(context.Background(), true, 0, "test-secret-token")
	if st.URL == "" || st.Error != "" {
		t.Fatalf("ReconcileExternal failed: %+v", st)
	}

	// 1. Security checks: Host rebinding -> 403, Origin -> 403, bad Bearer -> 401, GET -> 405.
	callRaw := func(method, host, origin, auth string, body string) *http.Response {
		req, _ := http.NewRequest(method, st.URL, strings.NewReader(body))
		if host != "" {
			req.Host = host
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("http request failed: %v", err)
		}
		return resp
	}
	if r := callRaw(http.MethodPost, "evil.example:8080", "", "Bearer test-secret-token", `{}`); r.StatusCode != http.StatusForbidden {
		r.Body.Close()
		t.Fatalf("expected 403 for forged Host, got %d", r.StatusCode)
	}
	if r := callRaw(http.MethodPost, "", "https://evil.example", "Bearer test-secret-token", `{}`); r.StatusCode != http.StatusForbidden {
		r.Body.Close()
		t.Fatalf("expected 403 for Origin header, got %d", r.StatusCode)
	}
	if r := callRaw(http.MethodPost, "", "", "Bearer wrong-token", `{}`); r.StatusCode != http.StatusUnauthorized {
		r.Body.Close()
		t.Fatalf("expected 401 for wrong token, got %d", r.StatusCode)
	}
	if r := callRaw(http.MethodGet, "", "", "Bearer test-secret-token", ``); r.StatusCode != http.StatusMethodNotAllowed {
		r.Body.Close()
		t.Fatalf("expected 405 for GET, got %d", r.StatusCode)
	}

	// 2. ProbeExternal validates initialize + tools/list enrichment (7 tools, no dangling get_ontology).
	probe := gw.ProbeExternal(context.Background())
	if !probe.Reachable || len(probe.Tools) != 7 {
		t.Fatalf("expected 7 enriched tools, got %+v", probe)
	}
	for _, tl := range probe.Tools {
		if strings.Contains(tl.Description, "get_ontology") {
			t.Fatalf("dangling get_ontology not scrubbed from %s: %s", tl.Name, tl.Description)
		}
	}

	// 3. Call topic_dossier & person_profile: verify canonical citations AND stripped local paths/URLs.
	callTool := func(name string, args map[string]any) map[string]any {
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		})
		resp := callRaw(http.MethodPost, "", "", "Bearer test-secret-token", string(payload))
		defer resp.Body.Close()
		var rpc map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&rpc); err != nil {
			t.Fatalf("decode %s: %v", name, err)
		}
		res := rpc["result"].(map[string]any)
		if res["isError"] == true {
			t.Fatalf("tool %s returned error: %+v", name, res)
		}
		content := res["content"].([]any)[0].(map[string]any)["text"].(string)
		if strings.Contains(content, "/secret/path") || strings.Contains(content, "127.0.0.1:9999") {
			t.Fatalf("tool %s leaked localPath or mediaURL: %s", name, content)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(content), &out); err != nil {
			t.Fatalf("unmarshal %s content: %v", name, err)
		}
		return out
	}

	dossierOut := callTool("topic_dossier", map[string]any{"query": "审计平台"})
	if cites, _ := dossierOut["citations"].([]any); len(cites) != 2 {
		t.Fatalf("expected 2 canonical citations on topic_dossier, got %+v", dossierOut["citations"])
	}
	personOut := callTool("person_profile", map[string]any{"uid": "2001"})
	if cites, _ := personOut["citations"].([]any); len(cites) != 2 {
		t.Fatalf("expected 2 canonical citations on person_profile, got %+v", personOut["citations"])
	}
	docOut := callTool("read_document", map[string]any{"msg_lid": "8801"})
	if !strings.Contains(asString(docOut["content"]), "第14页联调截图") {
		t.Fatalf("read_document missing expected markdown content: %+v", docOut)
	}
	if cites, _ := docOut["citations"].([]any); len(cites) != 1 {
		t.Fatalf("expected 1 canonical citation on read_document, got %+v", docOut["citations"])
	}
	// Verify explicit offset:0 propagates HasOffset=true to read_chat.
	_ = callTool("read_chat", map[string]any{"conv_id": "1001", "offset": 0})
	if !arch.lastChatReq.HasOffset || arch.lastChatReq.Offset != 0 {
		t.Fatalf("expected read_chat HasOffset=true Offset=0, got %+v", arch.lastChatReq)
	}
}

func TestGatewayStandaloneFallbackValidationAndClose(t *testing.T) {
	secretDir := filepath.Join(t.TempDir(), "secret_user_home_12345")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	badFile := filepath.Join(secretDir, "photo.png")
	if err := os.WriteFile(badFile, []byte{0x89, 'P', 'N', 'G'}, 0o600); err != nil {
		t.Fatal(err)
	}

	arch := &stubArchive{
		attFound: true,
		attachment: engine.MessageAttachmentInfo{
			MsgLID:    "88",
			ConvLID:   "10",
			FileName:  "photo.png",
			LocalPath: badFile,
		},
		fallback: []engine.ArchiveSearchHit{
			{ConvLID: "10", ConvTitle: "项目群", MsgLID: "99", Snippet: "原文命中关键词"},
		},
	}

	gw := New(Options{Archive: arch})
	defer gw.Close()

	// 1. Validation & path redaction on ReadDocument.
	if _, err := gw.ReadDocument(context.Background(), ReadDocumentReq{MsgLID: "not-a-number"}); err == nil {
		t.Fatalf("expected invalid msg_lid error")
	}
	if _, err := gw.ReadDocument(context.Background(), ReadDocumentReq{ConvLID: "-5"}); err == nil {
		t.Fatalf("expected negative conv_id error")
	}
	if _, err := gw.ReadDocument(context.Background(), ReadDocumentReq{MsgLID: "88"}); err == nil {
		t.Fatalf("expected unsupported document error")
	} else if strings.Contains(err.Error(), "secret_user_home_12345") {
		t.Fatalf("ReadDocument error leaked host path: %v", err)
	}

	// 2. Standalone internal gateway serves search fallback & returns tool error for KG-only tools.
	u, tok, err := gw.EnsureInternal(context.Background())
	if err != nil || u == "" || tok == "" {
		t.Fatalf("EnsureInternal failed: u=%q err=%v", u, err)
	}

	postRPC := func(method string, params map[string]any) map[string]any {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		req, _ := http.NewRequest(http.MethodPost, u, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("post %s: %v", method, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", method, err)
		}
		return out
	}

	cypherRes := postRPC("tools/call", map[string]any{"name": "read_cypher", "arguments": map[string]any{"query": "MATCH (n) RETURN n"}})
	if cypherRes["error"] != nil {
		t.Fatalf("expected MCP tool error instead of JSON-RPC error, got %+v", cypherRes)
	}
	if resMap, _ := cypherRes["result"].(map[string]any); resMap["isError"] != true {
		t.Fatalf("expected isError=true for KG-only tool in standalone mode, got %+v", cypherRes)
	}

	searchRes := postRPC("tools/call", map[string]any{"name": "search", "arguments": map[string]any{"query": "关键词"}})
	resText := searchRes["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(resText, "sqlite_fallback") || !strings.Contains(resText, "原文命中关键词") {
		t.Fatalf("expected standalone SQLite fallback search result, got %s", resText)
	}

	// 3. EnsureInternal after Close must fail cleanly without spawning a new proxy.
	gw.Close()
	if _, _, err := gw.EnsureInternal(context.Background()); err == nil {
		t.Fatalf("expected EnsureInternal to fail after Close")
	}
}

func TestProbeServerRejectsJSONRPCErrorAndNeverReturnsNilTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"error":   map[string]any{"code": -32600, "message": "Invalid session"},
		})
	}))
	defer srv.Close()

	res := ProbeServer(context.Background(), srv.URL, "")
	if res.Reachable || !strings.Contains(res.Error, "Invalid session") {
		t.Fatalf("expected JSON-RPC error to fail probe, got %+v", res)
	}
	raw, err := json.Marshal(res)
	if err != nil || strings.Contains(string(raw), `"tools":null`) {
		t.Fatalf("expected non-null tools JSON array, got %s (err=%v)", raw, err)
	}
}
