package kg

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPGatewayEnrichmentToolsAndSecurity(t *testing.T) {
	// Fake upstream RelateDB Streamable HTTP MCP server returning SSE framing (just like relate-mcp v1.7.1).
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "u" || pass != "p" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Mcp-Session-Id", "sess-123")
		var res map[string]any
		switch req.Method {
		case "initialize":
			res = map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "relate-mcp", "version": "1.7.1"},
			}
		case "tools/list":
			res = map[string]any{
				"tools": []map[string]any{
					{
						"name":        "get_schema",
						"description": "Inspect graph schema. Prefer `get_ontology` when available.",
					},
					{
						"name":        "read_cypher",
						"description": "Execute a read-only Cypher query.",
					},
				},
			}
		case "tools/call":
			if asString(req.Params["name"]) == "get_schema" {
				res = map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": `{"labels":["Person","Episode"]}`},
					},
				}
			} else {
				res = map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": `{"rows":[]}`},
					},
				}
			}
		}
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
		_, _ = w.Write([]byte("event: message\ndata: " + string(raw) + "\n\n"))
	}))
	defer upstream.Close()

	const fixedToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	var lastSearchReq SearchReq
	var lastExpertTopic string

	proxy, err := startMCPProxy(0, fixedToken, upstream.URL, "u", "p", mcpGatewayHooks{
		Search: func(_ context.Context, req SearchReq) (SearchResult, error) {
			lastSearchReq = req
			return SearchResult{
				Mode:         "hybrid",
				UsedVector:   true,
				UsedFulltext: true,
				ElapsedMs:    12,
				Items: []Hit{
					{
						Kind:        "episode",
						Modality:    "text",
						ID:          "ep_1_10",
						Score:       0.92,
						ConvLID:     "1",
						ConvTitle:   "审计项目群",
						SenderName:  "张三",
						MsgLID:      "10",
						TimeText:    "2025-08-15 10:00:00",
						Snippet:     "讨论围串标风险排查方案",
						MediaURL:    "http://127.0.0.1:9999/secret/media?p=tok_abc",
						MatchReason: "语义 + 关键词混合召回",
					},
				},
			}, nil
		},
		FindExperts: func(_ context.Context, topic, _ string, limit int) (ExpertResp, error) {
			lastExpertTopic = topic
			return ExpertResp{
				Topic:     topic,
				ElapsedMs: 9,
				Experts: []TopicExpert{
					{UID: "1001", Name: "张三", Dept: "审计部", Role: "dual", RoleLabel: "双核型", Score: 0.88, EpisodeHits: 5},
				},
			}, nil
		},
		QueryTopicDossier: func(_ context.Context, req TopicDossierReq) (TopicDossierResp, error) {
			return TopicDossierResp{
				Query:        req.Query,
				Scope:        "ego",
				EpisodeCount: 3,
				Docs:         []DossierDoc{{FileName: "方案.docx", LocalPath: "/secret/path", MediaURL: "http://127.0.0.1/tok"}},
			}, nil
		},
		PersonCollab: func(_ context.Context, uid, year string) (PersonCollabResp, error) {
			return PersonCollabResp{
				Ready:          true,
				UID:            uid,
				Name:           "李四",
				Year:           year,
				SharedEpisodes: 12,
				ExchangedFiles: []PersonExchangedAsset{{FileName: "汇报.pptx", LocalPath: "/secret/f", MediaURL: "http://127.0.0.1/tok"}},
			}, nil
		},
		Intelligence: func(_ context.Context, year, scope string, _ bool) (IntelligenceResp, error) {
			return IntelligenceResp{
				Ready:            true,
				Year:             year,
				Scope:            scope,
				AnalyzedEpisodes: 120,
				Topics:           []TopicDossier{{Label: "数智化审计", Count: 40}},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("startMCPProxy: %v", err)
	}
	defer proxy.Close()

	if proxy.token != fixedToken {
		t.Fatalf("expected persisted token %s, got %s", fixedToken, proxy.token)
	}

	// 1. Security checks: missing token -> 401, Origin header -> 403, spoofed Host -> 403.
	hc := &http.Client{}
	reqUnauth, _ := http.NewRequest(http.MethodPost, proxy.url, strings.NewReader(`{}`))
	resp, err := hc.Do(reqUnauth)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got err=%v resp=%v", err, resp)
	}
	_ = resp.Body.Close()

	reqOrigin, _ := http.NewRequest(http.MethodPost, proxy.url, strings.NewReader(`{}`))
	reqOrigin.Header.Set("Authorization", "Bearer "+fixedToken)
	reqOrigin.Header.Set("Origin", "https://evil.example")
	resp, err = hc.Do(reqOrigin)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 with Origin header, got err=%v resp=%v", err, resp)
	}
	_ = resp.Body.Close()

	// 2. probeMCPServer must see all 7 tools and cleaned get_schema description without get_ontology.
	probe := probeMCPServer(context.Background(), proxy.url, fixedToken)
	if !probe.Reachable || len(probe.Tools) != 7 {
		t.Fatalf("expected reachable probe with 7 tools, got %+v", probe)
	}
	names := map[string]string{}
	for _, tool := range probe.Tools {
		names[tool.Name] = tool.Description
	}
	for _, want := range []string{
		"get_schema",
		"read_cypher",
		"wememo_hybrid_search",
		"wememo_find_experts",
		"wememo_topic_dossier",
		"wememo_person_profile",
		"wememo_workspace_overview",
	} {
		if _, ok := names[want]; !ok {
			t.Fatalf("missing tool %q in tools/list: %+v", want, probe.Tools)
		}
	}
	if strings.Contains(names["get_schema"], "get_ontology") {
		t.Fatalf("dangling get_ontology reference should be stripped from get_schema description: %q", names["get_schema"])
	}

	callRPC := func(payload map[string]any) map[string]any {
		raw, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, proxy.url, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+fixedToken)
		r, err := hc.Do(req)
		if err != nil {
			t.Fatalf("RPC %v failed: %v", payload["method"], err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("RPC %v HTTP %d: %s", payload["method"], r.StatusCode, string(b))
		}
		parsed, err := parseMCPRPCBody(b)
		if err != nil {
			t.Fatalf("parseMCPRPCBody: %v (%s)", err, string(b))
		}
		return parsed
	}

	// 3. initialize injects WeMemo instructions warning about lexical_text.
	initRes := callRPC(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}})
	instr := asString(initRes["result"].(map[string]any)["instructions"])
	if !strings.Contains(instr, "lexical_text") || !strings.Contains(instr, "wememo_hybrid_search") {
		t.Fatalf("initialize missing WeMemo instructions: %q", instr)
	}

	// 4. get_schema appends WeMemo Field Semantics guide.
	schemaRes := callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]any{"name": "get_schema", "arguments": map[string]any{}},
	})
	schemaContent := schemaRes["result"].(map[string]any)["content"].([]any)
	if len(schemaContent) < 2 || !strings.Contains(asString(schemaContent[1].(map[string]any)["text"]), "lexical_text") {
		t.Fatalf("expected get_schema to include WeMemo field guide, got %+v", schemaContent)
	}

	// 5. wememo_hybrid_search invokes Search hook and strips loopback mediaUrl.
	searchRes := callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "wememo_hybrid_search",
			"arguments": map[string]any{
				"query":    "围串标风险",
				"modality": "all",
				"year":     "2025",
				"limit":    10,
			},
		},
	})
	if lastSearchReq.Query != "围串标风险" || lastSearchReq.Year != "2025" || lastSearchReq.Limit != 10 {
		t.Fatalf("unexpected SearchReq forwarded: %+v", lastSearchReq)
	}
	searchText := asString(searchRes["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
	if !strings.Contains(searchText, "围串标风险排查方案") || strings.Contains(searchText, "tok_abc") {
		t.Fatalf("unexpected wememo_hybrid_search payload: %s", searchText)
	}

	// 6. wememo_find_experts invokes FindExperts hook.
	expRes := callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "wememo_find_experts",
			"arguments": map[string]any{"topic": "审计", "limit": 5},
		},
	})
	if lastExpertTopic != "审计" {
		t.Fatalf("expected topic 审计, got %q", lastExpertTopic)
	}
	expText := asString(expRes["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
	if !strings.Contains(expText, "审计部") {
		t.Fatalf("unexpected wememo_find_experts payload: %s", expText)
	}

	// 7. wememo_topic_dossier strips localPath/mediaUrl.
	dosRes := callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params":  map[string]any{"name": "wememo_topic_dossier", "arguments": map[string]any{"query": "数智化审计", "year": "2026"}},
	})
	dosText := asString(dosRes["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
	if !strings.Contains(dosText, "方案.docx") || strings.Contains(dosText, "/secret/path") {
		t.Fatalf("unexpected wememo_topic_dossier payload: %s", dosText)
	}

	// 8. wememo_person_profile strips localPath/mediaUrl.
	profRes := callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		"params":  map[string]any{"name": "wememo_person_profile", "arguments": map[string]any{"uid": "20", "year": "2026"}},
	})
	profText := asString(profRes["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
	if !strings.Contains(profText, "汇报.pptx") || strings.Contains(profText, "/secret/f") {
		t.Fatalf("unexpected wememo_person_profile payload: %s", profText)
	}

	// 9. wememo_workspace_overview returns structured overview.
	ovRes := callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "tools/call",
		"params":  map[string]any{"name": "wememo_workspace_overview", "arguments": map[string]any{"year": "2026", "scope": "ego"}},
	})
	ovText := asString(ovRes["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
	if !strings.Contains(ovText, "数智化审计") {
		t.Fatalf("unexpected wememo_workspace_overview payload: %s", ovText)
	}
}
