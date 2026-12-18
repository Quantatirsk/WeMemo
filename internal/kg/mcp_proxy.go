package kg

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// GenerateMCPToken mints a cryptographically random 256-bit (64 hex chars) Bearer token
// persisted in config.json (mode 0600) so external agents stay connected across restarts.
func GenerateMCPToken() string {
	return randomSecretHex(32)
}

const wememoMCPInstructions = `WeMemo (企微拾光) Read-Only Knowledge Graph MCP Gateway (RelateDB v1.7.1 + WeMM-Embedding-Omni-3B).

Tool selection:
- Use wememo_hybrid_search for semantic, natural-language, keyword, or multimodal (chat episodes, images zero-OCR, voice zero-ASR, videos, PDF/Word/Excel/PPT document chunks) queries. It automatically calls the local WeMM-Omni embedding model and CJK tokenizer.
- Use wememo_find_experts to find colleagues who know most about a topic, with evidence episodes.
- Use read_cypher for structured graph analytics (counts, timelines, collaboration networks, MD5 file propagation, exact filters). Always include LIMIT or aggregate.
- Use get_schema to inspect node labels, properties, and indexes. (Note: get_ontology is not enabled in RelateDB v1.7.1.)

Critical field semantics for read_cypher:
- NEVER run CONTAINS or regex on *.lexical_text: it stores internal hashed CJK bigram tokens (tk<hex>) for WeMemo's fulltext index and will return 0 hits for plain Chinese/English text. Use wememo_hybrid_search instead, or filter human-readable properties: Episode.snippet, Asset.file_name, Asset.context_text, Conversation.title, Person.name, DocUnit.snippet.
- *.embedding holds 512-dim FLOAT16 WeMM-Omni vectors. Do not inspect raw embedding arrays in Cypher; use wememo_hybrid_search for vector similarity.
- Timestamps (start_ts, end_ts, send_time) are Unix seconds; ym is Beijing time "YYYY-MM".
- Indexed lookup fields: Person.uid (unique), Person.name, Conversation.conv_id (unique), Conversation.title, Episode.conv_id/ym/modality, Asset.md5/modality/stem, DocUnit.asset_id.`

const wememoSchemaFieldGuide = `
--- WeMemo Field Semantics & Query Guide ---
• lexical_text (Episode / Asset / DocUnit): Internal hashed CJK tokens (tk<hex>). DO NOT use CONTAINS on lexical_text — use the wememo_hybrid_search tool for keyword/semantic search, or use Episode.snippet / DocUnit.snippet / Asset.file_name / Asset.context_text / Conversation.title in read_cypher.
• embedding (Episode / Asset / DocUnit): 512-dim WeMM-Embedding-Omni-3B FLOAT16 vector. Use wememo_hybrid_search or wememo_find_experts instead of querying raw vectors in Cypher.
• Timestamps: start_ts, end_ts, send_time are Unix epoch seconds; ym is Beijing "YYYY-MM".
• Node labels: Person(uid, name, dept), Conversation(conv_id, title, category), Episode(ep_id, conv_id, conv_title, modality, ym, start_ts, end_ts, first_msg_lid, msg_count, participant_count, snippet), Asset(asset_id, conv_id, conv_title, sender_uid, sender_name, msg_lid, send_time, ym, modality, file_name, file_ext, stem, md5, size_bytes, context_text), DocUnit(unit_id, asset_id, conv_id, conv_title, sender_name, msg_lid, send_time, ym, file_name, unit_kind[text|visual_page|embedded_image], page_num, snippet), SyncMeta(key, last_lid, last_sync_unix, dimensions).
• Relationships: (Person)-[:MEMBER_OF]->(Conversation), (Person)-[:PARTICIPATED_IN {msg_count}]->(Episode), (Episode)-[:IN_CONVERSATION]->(Conversation), (Person)-[:MENTIONED {ep_id, ts}]->(Person), (Person)-[:REPLIED_TO {ep_id, ts}]->(Person), (Episode)-[:SHARED_ASSET]->(Asset), (Person)-[:SENT_ASSET]->(Asset), (Asset)-[:HAS_UNIT]->(DocUnit).`

var reDanglingOntologyRef = regexp.MustCompile(`(?i)\s*Prefer\s+` + "`?" + `get_ontology` + "`?" + `[^.]*\.`)

// mcpGatewayHooks connects WeMemo's semantic/multimodal Go engines to the local MCP gateway.
type mcpGatewayHooks struct {
	Search      func(ctx context.Context, req SearchReq) (SearchResult, error)
	FindExperts func(ctx context.Context, topic string, limit int) (ExpertResp, error)
}

// mcpProxy fronts RelateDB's private ephemeral read-only MCP server on 127.0.0.1:<port>,
// blocking DNS rebinding (Host check), browser cross-origin calls (Origin rejection),
// and unauthenticated local clients (256-bit persistent Bearer token), while enriching the
// MCP surface with WeMemo's semantic/multimodal search, expert discovery, and schema guide.
type mcpProxy struct {
	ln    net.Listener
	srv   *http.Server
	url   string
	token string
}

func startMCPProxy(
	port int,
	bearerToken string,
	upstreamURL, upstreamUser, upstreamPass string,
	hooks mcpGatewayHooks,
) (*mcpProxy, error) {
	if port < 0 || port > 65535 {
		port = 0
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}

	token := strings.TrimSpace(bearerToken)
	if token == "" {
		token = GenerateMCPToken()
	}
	addr := ln.Addr().String()
	_, actualPort, _ := net.SplitHostPort(addr)
	allowedHosts := map[string]struct{}{
		addr:                     {},
		"localhost:" + actualPort: {},
	}

	upstreamClient := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. Block DNS rebinding by requiring exact loopback Host header.
		if _, ok := allowedHosts[strings.ToLower(strings.TrimSpace(r.Host))]; !ok {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		// 2. Reject browser-originated requests entirely (MCP clients are local native processes).
		if strings.TrimSpace(r.Header.Get("Origin")) != "" {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		// 3. Require valid 256-bit Bearer token.
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="wememo-mcp"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		gotTok := strings.TrimSpace(strings.TrimPrefix(auth, prefix))
		if len(gotTok) != len(token) || subtle.ConstantTimeCompare([]byte(gotTok), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost && r.Method != http.MethodDelete {
			w.Header().Set("Allow", "POST, DELETE")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}

		// Inspect JSON-RPC envelope on POST to serve WeMemo domain tools & enrich metadata.
		var rpcReq struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		var callName string
		var callArgs map[string]any
		if r.Method == http.MethodPost && len(bytes.TrimSpace(body)) > 0 {
			if json.Unmarshal(body, &rpcReq) == nil && rpcReq.Method == "tools/call" {
				var cp struct {
					Name      string         `json:"name"`
					Arguments map[string]any `json:"arguments"`
				}
				if json.Unmarshal(rpcReq.Params, &cp) == nil {
					callName = cp.Name
					callArgs = cp.Arguments
				}
			}
		}

		// Local WeMemo domain tools (semantic hybrid search + expert discovery).
		if rpcReq.Method == "tools/call" && (callName == "wememo_hybrid_search" || callName == "wememo_find_experts") {
			if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
				w.Header().Set("Mcp-Session-Id", sid)
			}
			handleLocalWeMemoTool(w, r.Context(), rpcReq.ID, callName, callArgs, hooks)
			return
		}

		upReq, err := http.NewRequestWithContext(r.Context(), r.Method, upstreamURL, bytes.NewReader(body))
		if err != nil {
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return
		}
		if r.Method == http.MethodPost {
			upReq.Header.Set("Content-Type", "application/json")
		}
		if acc := r.Header.Get("Accept"); acc != "" {
			upReq.Header.Set("Accept", acc)
		}
		if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
			upReq.Header.Set("Mcp-Session-Id", sid)
		}
		if upstreamUser != "" || upstreamPass != "" {
			upReq.SetBasicAuth(upstreamUser, upstreamPass)
		}

		resp, err := upstreamClient.Do(upReq)
		if err != nil {
			http.Error(w, "mcp upstream unavailable", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()

		ct := resp.Header.Get("Content-Type")
		if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
			w.Header().Set("Mcp-Session-Id", sid)
		}

		needEnrich := resp.StatusCode == http.StatusOK && (rpcReq.Method == "initialize" ||
			rpcReq.Method == "tools/list" ||
			(rpcReq.Method == "tools/call" && callName == "get_schema"))

		if !needEnrich {
			if ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, io.LimitReader(resp.Body, 16<<20))
			return
		}

		rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			http.Error(w, "mcp upstream read error", http.StatusBadGateway)
			return
		}
		enriched, ok := enrichUpstreamMCPResponse(rawResp, rpcReq.Method, callName, hooks)
		if !ok {
			if ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(rawResp)
			return
		}

		if strings.Contains(strings.ToLower(ct), "text/event-stream") {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(resp.StatusCode)
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", enriched)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(enriched)
	})

	p := &mcpProxy{
		ln:    ln,
		url:   "http://" + addr,
		token: token,
		srv: &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		},
	}
	go func() {
		if serr := p.srv.Serve(ln); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			// closed or exited
		}
	}()
	return p, nil
}

func (p *mcpProxy) Close() {
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_ = p.srv.Shutdown(ctx)
	_ = p.ln.Close()
}

func enrichUpstreamMCPResponse(raw []byte, method, callName string, hooks mcpGatewayHooks) ([]byte, bool) {
	msg, err := parseMCPRPCBody(raw)
	if err != nil || len(msg) == 0 {
		return nil, false
	}
	result, ok := msg["result"].(map[string]any)
	if !ok {
		return nil, false
	}

	switch method {
	case "initialize":
		prev := strings.TrimSpace(asString(result["instructions"]))
		if prev != "" {
			result["instructions"] = prev + "\n\n" + wememoMCPInstructions
		} else {
			result["instructions"] = wememoMCPInstructions
		}

	case "tools/list":
		tools, _ := result["tools"].([]any)
		cleaned := make([]any, 0, len(tools)+2)
		for _, item := range tools {
			mp, ok := item.(map[string]any)
			if !ok {
				cleaned = append(cleaned, item)
				continue
			}
			if asString(mp["name"]) == "get_schema" {
				desc := asString(mp["description"])
				desc = strings.TrimSpace(reDanglingOntologyRef.ReplaceAllString(desc, ""))
				if desc == "" {
					desc = "Inspect graph node labels, relationship types, properties, and indexes."
				}
				mp["description"] = desc + " Includes WeMemo field semantics (note: lexical_text is hashed internal tokens; use wememo_hybrid_search for semantic/keyword queries)."
			}
			cleaned = append(cleaned, mp)
		}
		if hooks.Search != nil {
			cleaned = append(cleaned, wememoHybridSearchToolSpec())
		}
		if hooks.FindExperts != nil {
			cleaned = append(cleaned, wememoFindExpertsToolSpec())
		}
		result["tools"] = cleaned

	case "tools/call":
		if callName == "get_schema" {
			content, _ := result["content"].([]any)
			content = append(content, map[string]any{
				"type": "text",
				"text": strings.TrimSpace(wememoSchemaFieldGuide),
			})
			result["content"] = content
		}
	}

	msg["result"] = result
	out, err := json.Marshal(msg)
	if err != nil {
		return nil, false
	}
	return out, true
}

func wememoHybridSearchToolSpec() map[string]any {
	return map[string]any{
		"name": "wememo_hybrid_search",
		"description": "Search WeMemo enterprise chat history using WeMM-Embedding-Omni-3B 512-dim semantic vectors fused with CJK fulltext search (WRRF). " +
			"Covers chat episodes, images (zero-OCR), voice messages (zero-ASR), videos, and indexed document chunks / scanned PDF pages. " +
			"Prefer this tool over read_cypher CONTAINS for any topic, semantic, keyword, or multimodal lookup.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Natural-language description or keywords to search (Chinese or English).",
				},
				"modality": map[string]any{
					"type":        "string",
					"enum":        []string{"all", "episode", "image", "audio", "video", "file"},
					"default":     "all",
					"description": "Filter by modality: all (default), episode (chat segments), image, audio, video, or file (includes DocUnit chunks & PDF visual pages).",
				},
				"mode": map[string]any{
					"type":        "string",
					"enum":        []string{"hybrid", "vector", "fulltext"},
					"default":     "hybrid",
					"description": "Retrieval mode: hybrid (WRRF vector+fulltext, recommended), vector (pure semantic), or fulltext (CJK bigram BM25).",
				},
				"year": map[string]any{
					"type":        "string",
					"description": "Optional Beijing year or year-month prefix filter, e.g. '2025' or '2025-08'.",
				},
				"conv_id": map[string]any{
					"type":        "string",
					"description": "Optional Conversation.conv_id to restrict search to one chat.",
				},
				"sender_uid": map[string]any{
					"type":        "string",
					"description": "Optional Person.uid to restrict search to one participant.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"maximum":     50,
					"default":     15,
					"description": "Maximum ranked hits to return (default 15, max 50).",
				},
			},
			"required": []string{"query"},
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   false,
		},
	}
}

func wememoFindExpertsToolSpec() map[string]any {
	return map[string]any{
		"name": "wememo_find_experts",
		"description": "Find the top colleagues who discussed a topic most actively in WeMemo chat history, " +
			"combining semantic vector recall with graph participation and returning evidence episodes.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"topic": map[string]any{
					"type":        "string",
					"description": "Topic, project name, technology, or domain keyword (e.g. '围串标审计', '供应链结算').",
				},
				"limit": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"maximum":     20,
					"default":     8,
					"description": "Maximum number of experts to return (default 8, max 20).",
				},
			},
			"required": []string{"topic"},
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   false,
		},
	}
}

func handleLocalWeMemoTool(
	w http.ResponseWriter,
	ctx context.Context,
	rpcID json.RawMessage,
	name string,
	args map[string]any,
	hooks mcpGatewayHooks,
) {
	writeToolResult := func(payload any, toolErr error) {
		var result map[string]any
		if toolErr != nil {
			result = map[string]any{
				"isError": true,
				"content": []map[string]any{
					{"type": "text", "text": toolErr.Error()},
				},
			}
		} else {
			b, err := json.Marshal(payload)
			if err != nil {
				result = map[string]any{
					"isError": true,
					"content": []map[string]any{{"type": "text", "text": err.Error()}},
				}
			} else {
				result = map[string]any{
					"isError": false,
					"content": []map[string]any{
						{"type": "text", "text": string(b)},
					},
					"structuredContent": payload,
				}
			}
		}
		var idVal any = nil
		if len(rpcID) > 0 {
			_ = json.Unmarshal(rpcID, &idVal)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      idVal,
			"result":  result,
		})
	}

	switch name {
	case "wememo_hybrid_search":
		if hooks.Search == nil {
			writeToolResult(nil, errors.New("wememo_hybrid_search 未就绪"))
			return
		}
		q := strings.TrimSpace(asString(args["query"]))
		if q == "" {
			writeToolResult(nil, errors.New("参数 query 不能为空"))
			return
		}
		lim := asInt(args["limit"])
		if lim <= 0 {
			lim = 15
		}
		if lim > 50 {
			lim = 50
		}
		modality := strings.ToLower(strings.TrimSpace(asString(args["modality"])))
		switch modality {
		case "", "all", "episode", "image", "audio", "video", "file":
		default:
			writeToolResult(nil, fmt.Errorf("invalid modality %q: expected one of all, episode, image, audio, video, file", modality))
			return
		}
		res, err := hooks.Search(ctx, SearchReq{
			Query:     q,
			Modality:  modality,
			Mode:      strings.TrimSpace(asString(args["mode"])),
			Year:      strings.TrimSpace(asString(args["year"])),
			ConvLID:   strings.TrimSpace(asString(args["conv_id"])),
			SenderUID: strings.TrimSpace(asString(args["sender_uid"])),
			Limit:     lim,
		})
		if err != nil {
			writeToolResult(nil, err)
			return
		}
		// Strip internal loopback mediaUrl / raw disk path to keep MCP payload clean & token-light.
		cleanItems := make([]map[string]any, 0, len(res.Items))
		for _, it := range res.Items {
			row := map[string]any{
				"kind":       it.Kind,
				"modality":   it.Modality,
				"id":         it.ID,
				"score":      it.Score,
				"conv_id":    it.ConvLID,
				"conv_title": it.ConvTitle,
				"msg_lid":    it.MsgLID,
				"time":       it.TimeText,
				"snippet":    it.Snippet,
			}
			if it.SenderName != "" {
				row["sender_name"] = it.SenderName
			}
			if it.SenderUID != "" {
				row["sender_uid"] = it.SenderUID
			}
			if it.FileName != "" {
				row["file_name"] = it.FileName
			}
			if it.UnitKind != "" {
				row["unit_kind"] = it.UnitKind
			}
			if it.PageNum > 0 {
				row["page_num"] = it.PageNum
			}
			if it.MatchReason != "" {
				row["match_reason"] = it.MatchReason
			}
			cleanItems = append(cleanItems, row)
		}
		writeToolResult(map[string]any{
			"count":         len(cleanItems),
			"mode":          res.Mode,
			"used_vector":   res.UsedVector,
			"used_fulltext": res.UsedFulltext,
			"fallback_note": res.FallbackNote,
			"elapsed_ms":    res.ElapsedMs,
			"items":         cleanItems,
		}, nil)

	case "wememo_find_experts":
		if hooks.FindExperts == nil {
			writeToolResult(nil, errors.New("wememo_find_experts 未就绪"))
			return
		}
		topic := strings.TrimSpace(asString(args["topic"]))
		if topic == "" {
			writeToolResult(nil, errors.New("参数 topic 不能为空"))
			return
		}
		lim := asInt(args["limit"])
		if lim <= 0 {
			lim = 8
		}
		if lim > 20 {
			lim = 20
		}
		res, err := hooks.FindExperts(ctx, topic, lim)
		if err != nil {
			writeToolResult(nil, err)
			return
		}
		writeToolResult(res, nil)

	default:
		writeToolResult(nil, fmt.Errorf("unknown local tool: %s", name))
	}
}
