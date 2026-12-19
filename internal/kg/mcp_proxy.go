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

const wememoMCPInstructions = `WeMemo (企微拾光) v2 Read-Only Knowledge Graph & Multimodal Intelligence MCP Gateway (RelateDB v1.7 + WeMM-Embedding-Omni-3B).

Tool selection:
- Use wememo_hybrid_search for semantic, keyword, or 5-modality (chat episodes, zero-OCR images, zero-ASR audio, videos, PDF/Office document chunks & scanned visual pages) queries. Supports ego_only filtering.
- Use wememo_find_experts for 3-modality expert discovery fusing chat episodes + DocUnits + assets, separating output-heavy authors from discussion coordinators.
- Use wememo_topic_dossier to build an instant cross-modal dossier (chronological timeline, linked docs/PDF pages, screenshots, audio/video, and experts) for any project or business topic.
- Use wememo_person_profile to inspect collaboration history, monthly intensity, semantic workstreams, reply latency, and mutually exchanged files with a specific colleague.
- Use wememo_workspace_overview to get a cached macro intelligence digest (Louvain project dossiers, 6-axis work archetypes, top ego collaborators, L2 organizational unit collaboration matrix, visual taxonomy, and high-resonance docs).
- Use read_cypher for custom structured graph analytics (Department hierarchy, exact filters, shortest paths). Always include LIMIT or aggregate.

Critical field & RelateDB conventions for read_cypher:
- NEVER run CONTAINS on *.lexical_text (it stores hashed CJK tokens tk<hex>). Use wememo_hybrid_search, or filter Episode.snippet, DocUnit.snippet, Asset.file_name, Conversation.title, Person.name.
- RelateDB vector.similarity.cosine(a, b) and SEARCH SCORE return Neo4j-rescaled (1 + cos) / 2 in [0, 1], NOT raw [-1, 1].
- Always push equality filters (conv_id, modality, exact YYYY-MM ym) INLINE into SEARCH ... IN (VECTOR INDEX ... WHERE ...) for 85x-232x speedup.
- Filter bot/system noise via NOT COALESCE(c.is_bot, false) AND c.category IN ['dm', 'group'].`

const wememoSchemaFieldGuide = `
--- WeMemo v2 Field Semantics & Graph Schema ---
• lexical_text (Episode / Asset / DocUnit): Internal hashed CJK tokens (tk<hex>). DO NOT run CONTAINS on lexical_text.
• embedding (Episode / Asset / DocUnit): 512-dim WeMM-Embedding-Omni-3B FLOAT16 vector. RelateDB vector.similarity.cosine returns (1+cos)/2 in [0,1].
• Timestamps: start_ts, end_ts, send_time are Unix epoch seconds; ym is Beijing "YYYY-MM".
• Node labels:
  - Department(dept_id, parent_id, name, level, l2_name, path)
  - Person(uid, name, dept_id, dept, l2_dept, job)
  - Conversation(conv_id, title, category, is_bot, is_broadcast, is_sticky, is_exited, member_count, self_msg_ratio)
  - Episode(ep_id, conv_id, conv_title, conv_category, modality, ym, start_ts, end_ts, first_msg_lid, msg_count, participant_count, has_self, self_msg_count, is_favorited, snippet)
  - Asset(asset_id, conv_id, conv_title, conv_category, sender_uid, sender_name, sender_l2_dept, msg_lid, send_time, ym, modality, file_name, file_ext, stem, md5, size_bytes, is_favorited, context_text)
  - DocUnit(unit_id, asset_id, conv_id, conv_title, sender_name, msg_lid, send_time, ym, file_name, unit_kind[text|visual_page|embedded_image], page_num, snippet)
  - SyncMeta(key, last_lid, last_sync_unix, dimensions, schema_version, meta_version, self_uid)
• Relationships:
  - (Department)-[:PARENT_OF]->(Department)
  - (Person)-[:IN_DEPT {job}]->(Department)
  - (Person)-[:MEMBER_OF]->(Conversation)
  - (Person)-[:PARTICIPATED_IN {msg_count}]->(Episode)
  - (Episode)-[:IN_CONVERSATION]->(Conversation)
  - (Person)-[:MENTIONED {ep_id, ts}]->(Person)
  - (Person)-[:REPLIED_TO {ep_id, ts}]->(Person)
  - (Episode)-[:SHARED_ASSET]->(Asset)
  - (Person)-[:SENT_ASSET]->(Asset)
  - (Asset)-[:HAS_UNIT]->(DocUnit)`

var reDanglingOntologyRef = regexp.MustCompile(`(?i)\s*Prefer\s+` + "`?" + `get_ontology` + "`?" + `[^.]*\.`)

// mcpGatewayHooks connects WeMemo's v2 semantic/multimodal/SNA Go engines to the local MCP gateway.
type mcpGatewayHooks struct {
	Search            func(ctx context.Context, req SearchReq) (SearchResult, error)
	FindExperts       func(ctx context.Context, topic, year string, limit int) (ExpertResp, error)
	QueryTopicDossier func(ctx context.Context, req TopicDossierReq) (TopicDossierResp, error)
	PersonCollab      func(ctx context.Context, uid, year string) (PersonCollabResp, error)
	Intelligence      func(ctx context.Context, year, scope string, forceRefresh bool) (IntelligenceResp, error)
}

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

	isLocalTool := func(name string) bool {
		switch name {
		case "wememo_hybrid_search", "wememo_find_experts", "wememo_topic_dossier", "wememo_person_profile", "wememo_workspace_overview":
			return true
		default:
			return false
		}
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := allowedHosts[strings.ToLower(strings.TrimSpace(r.Host))]; !ok {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if strings.TrimSpace(r.Header.Get("Origin")) != "" {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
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

		if rpcReq.Method == "tools/call" && isLocalTool(callName) {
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
		cleaned := make([]any, 0, len(tools)+5)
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
				mp["description"] = desc + " Includes WeMemo v2 field semantics (Department tree, is_bot/has_self flags, and RelateDB (1+cos)/2 cosine scale)."
			}
			cleaned = append(cleaned, mp)
		}
		if hooks.Search != nil {
			cleaned = append(cleaned, wememoHybridSearchToolSpec())
		}
		if hooks.FindExperts != nil {
			cleaned = append(cleaned, wememoFindExpertsToolSpec())
		}
		if hooks.QueryTopicDossier != nil {
			cleaned = append(cleaned, wememoTopicDossierToolSpec())
		}
		if hooks.PersonCollab != nil {
			cleaned = append(cleaned, wememoPersonProfileToolSpec())
		}
		if hooks.Intelligence != nil {
			cleaned = append(cleaned, wememoWorkspaceOverviewToolSpec())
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

func readOnlyToolAnnotations() map[string]any {
	return map[string]any{
		"readOnlyHint":    true,
		"destructiveHint": false,
		"idempotentHint":  true,
		"openWorldHint":   false,
	}
}

func wememoHybridSearchToolSpec() map[string]any {
	return map[string]any{
		"name": "wememo_hybrid_search",
		"description": "Search WeMemo enterprise chat history using WeMM-Embedding-Omni-3B 512-dim vectors fused with CJK fulltext search (WRRF). " +
			"Covers chat episodes, images (zero-OCR), voice messages (zero-ASR), videos, and indexed document chunks / scanned PDF pages.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query":      map[string]any{"type": "string", "description": "Natural-language description or keywords (Chinese or English)."},
				"modality":   map[string]any{"type": "string", "enum": []string{"all", "episode", "image", "audio", "video", "file"}, "default": "all"},
				"mode":       map[string]any{"type": "string", "enum": []string{"hybrid", "vector", "fulltext"}, "default": "hybrid"},
				"year":       map[string]any{"type": "string", "description": "Optional Beijing year or YYYY-MM filter, e.g. '2026' or '2026-10'."},
				"conv_id":    map[string]any{"type": "string", "description": "Optional Conversation.conv_id filter (inline pre-filtered)."},
				"sender_uid": map[string]any{"type": "string", "description": "Optional Person.uid filter."},
				"ego_only":   map[string]any{"type": "boolean", "default": false, "description": "When true, restricts Episode recall to conversations the current user participated in."},
				"limit":      map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 15},
			},
			"required": []string{"query"},
		},
		"annotations": readOnlyToolAnnotations(),
	}
}

func wememoFindExpertsToolSpec() map[string]any {
	return map[string]any{
		"name": "wememo_find_experts",
		"description": "Find top domain experts for a topic using 3-modality fusion (Episode + DocUnit + Asset), " +
			"distinguishing output-heavy document authors (产出型) from discussion coordinators (推进型) and dual contributors (双核型).",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"topic": map[string]any{"type": "string", "description": "Topic, project name, technology, or domain keyword."},
				"year":  map[string]any{"type": "string", "description": "Optional Beijing year filter (e.g. '2026')."},
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "default": 8},
			},
			"required": []string{"topic"},
		},
		"annotations": readOnlyToolAnnotations(),
	}
}

func wememoTopicDossierToolSpec() map[string]any {
	return map[string]any{
		"name": "wememo_topic_dossier",
		"description": "Assemble an instant cross-modal project/topic dossier: chronological discussion timeline, " +
			"monthly volume, linked documents & scanned PDF pages, related screenshots, audio/video highlights, and 3-modality experts.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "Project, milestone, or business topic to assemble into a cross-modal dossier."},
				"year":  map[string]any{"type": "string", "description": "Optional Beijing year filter (e.g. '2026')."},
				"scope": map[string]any{"type": "string", "enum": []string{"ego", "all"}, "default": "ego"},
				"limit": map[string]any{"type": "integer", "minimum": 5, "maximum": 40, "default": 15},
			},
			"required": []string{"query"},
		},
		"annotations": readOnlyToolAnnotations(),
	}
}

func wememoPersonProfileToolSpec() map[string]any {
	return map[string]any{
		"name": "wememo_person_profile",
		"description": "Inspect collaboration intelligence between the current user and a specific colleague (by Person.uid): " +
			"monthly intensity curve, directed @/reply counts, median DM reply latency, semantically clustered shared workstreams, and exchanged files.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"uid":  map[string]any{"type": "string", "description": "Colleague Person.uid."},
				"year": map[string]any{"type": "string", "description": "Optional Beijing year filter (e.g. '2026')."},
			},
			"required": []string{"uid"},
		},
		"annotations": readOnlyToolAnnotations(),
	}
}

func wememoWorkspaceOverviewToolSpec() map[string]any {
	return map[string]any{
		"name": "wememo_workspace_overview",
		"description": "Retrieve the high-level v2 intelligence overview for a year and perspective ('ego' or 'all'): " +
			"Louvain cross-group project dossiers, 6-axis work archetypes + monthly evolution, top collaborators, L2 organizational collaboration matrix, high-resonance docs, and zero-OCR visual taxonomy summary.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"year":  map[string]any{"type": "string", "description": "Optional Beijing year (e.g. '2026'). Omit for full-archive overview."},
				"scope": map[string]any{"type": "string", "enum": []string{"ego", "all"}, "default": "ego"},
			},
		},
		"annotations": readOnlyToolAnnotations(),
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
			writeToolResult(nil, fmt.Errorf("invalid modality %q", modality))
			return
		}
		res, err := hooks.Search(ctx, SearchReq{
			Query:     q,
			Modality:  modality,
			Mode:      strings.TrimSpace(asString(args["mode"])),
			Year:      strings.TrimSpace(asString(args["year"])),
			ConvLID:   strings.TrimSpace(asString(args["conv_id"])),
			SenderUID: strings.TrimSpace(asString(args["sender_uid"])),
			EgoOnly:   asBool(args["ego_only"]),
			Limit:     lim,
		})
		if err != nil {
			writeToolResult(nil, err)
			return
		}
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
			if it.IsFavorited {
				row["is_favorited"] = true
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
		res, err := hooks.FindExperts(ctx, topic, strings.TrimSpace(asString(args["year"])), lim)
		if err != nil {
			writeToolResult(nil, err)
			return
		}
		writeToolResult(res, nil)

	case "wememo_topic_dossier":
		if hooks.QueryTopicDossier == nil {
			writeToolResult(nil, errors.New("wememo_topic_dossier 未就绪"))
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
		res, err := hooks.QueryTopicDossier(ctx, TopicDossierReq{
			Query: q,
			Year:  strings.TrimSpace(asString(args["year"])),
			Scope: strings.TrimSpace(asString(args["scope"])),
			Limit: lim,
		})
		if err != nil {
			writeToolResult(nil, err)
			return
		}
		// Strip local disk paths & loopback media URLs before handing to external MCP agents.
		for i := range res.Docs {
			res.Docs[i].LocalPath = ""
			res.Docs[i].MediaURL = ""
		}
		for i := range res.Images {
			res.Images[i].LocalPath = ""
			res.Images[i].MediaURL = ""
		}
		for i := range res.Media {
			res.Media[i].MediaURL = ""
		}
		writeToolResult(res, nil)

	case "wememo_person_profile":
		if hooks.PersonCollab == nil {
			writeToolResult(nil, errors.New("wememo_person_profile 未就绪"))
			return
		}
		uid := strings.TrimSpace(asString(args["uid"]))
		if uid == "" {
			writeToolResult(nil, errors.New("参数 uid 不能为空"))
			return
		}
		res, err := hooks.PersonCollab(ctx, uid, strings.TrimSpace(asString(args["year"])))
		if err != nil {
			writeToolResult(nil, err)
			return
		}
		for i := range res.ExchangedFiles {
			res.ExchangedFiles[i].LocalPath = ""
			res.ExchangedFiles[i].MediaURL = ""
		}
		for i := range res.ExchangedImages {
			res.ExchangedImages[i].LocalPath = ""
			res.ExchangedImages[i].MediaURL = ""
		}
		writeToolResult(res, nil)

	case "wememo_workspace_overview":
		if hooks.Intelligence == nil {
			writeToolResult(nil, errors.New("wememo_workspace_overview 未就绪"))
			return
		}
		res, err := hooks.Intelligence(ctx, strings.TrimSpace(asString(args["year"])), strings.TrimSpace(asString(args["scope"])), false)
		if err != nil {
			writeToolResult(nil, err)
			return
		}
		// Return a token-efficient structured digest without loopback URLs / raw local file paths.
		topicBriefs := make([]map[string]any, 0, len(res.Topics))
		for _, t := range res.Topics {
			docs := make([]string, 0, len(t.TopDocs))
			for _, d := range t.TopDocs {
				docs = append(docs, d.FileName)
			}
			drivers := make([]string, 0, len(t.Drivers))
			for _, dr := range t.Drivers {
				drivers = append(drivers, dr.Name)
			}
			topicBriefs = append(topicBriefs, map[string]any{
				"label":          t.Label,
				"count":          t.Count,
				"share":          t.Share,
				"peak_month":     t.PeakMonth,
				"top_conv":       t.TopConvTitle,
				"drivers":        drivers,
				"top_docs":       docs,
				"sample_snippet": t.SampleSnippet,
			})
		}
		visSummary := make([]map[string]any, 0, len(res.Assets.VisualTaxonomy))
		for _, v := range res.Assets.VisualTaxonomy {
			visSummary = append(visSummary, map[string]any{
				"key": v.Key, "label": v.Label, "count": v.Count, "share": v.Share,
			})
		}
		topResDocs := make([]map[string]any, 0, min(6, len(res.Assets.DocResonances)))
		for i := 0; i < len(res.Assets.DocResonances) && i < 6; i++ {
			d := res.Assets.DocResonances[i]
			topResDocs = append(topResDocs, map[string]any{
				"file_name": d.FileName, "tier": d.Tier, "episodes": d.EpisodeCount, "convs": d.ConvCount, "time": d.TimeText,
			})
		}
		writeToolResult(map[string]any{
			"year":                 res.Year,
			"scope":                res.Scope,
			"analyzed_episodes":    res.AnalyzedEpisodes,
			"noise_filtered_count": res.NoiseFilteredCount,
			"topics":               topicBriefs,
			"archetypes":           res.Archetypes,
			"top_collaborators":    res.SNA.Collaborators[:min(8, len(res.SNA.Collaborators))],
			"top_brokers":          res.SNA.Brokers[:min(6, len(res.SNA.Brokers))],
			"dept_matrix":          res.SNA.DeptMatrix[:min(8, len(res.SNA.DeptMatrix))],
			"visual_taxonomy":      visSummary,
			"resonance_summary":    res.Assets.ResonanceSummary,
			"top_resonance_docs":   topResDocs,
			"cache_hit":            res.CacheHit,
		}, nil)

	default:
		writeToolResult(nil, fmt.Errorf("unknown local tool: %s", name))
	}
}
