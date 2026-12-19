package mcpgateway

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
	"sync"
	"time"

	"wememo/internal/docindex"
	"wememo/internal/engine"
	"wememo/internal/kg"
	"wememo/internal/localai"
)

// GenerateToken mints a cryptographically random 256-bit (64 hex chars) Bearer token.
func GenerateToken() string {
	return localai.RandomHex(32)
}

// ArchiveReader is the narrow archive seam needed by read_chat, read_document, and fallback search.
type ArchiveReader interface {
	ReadChatContext(req engine.ChatContextReq) engine.ChatContextResp
	ResolveMessageAttachment(msgLID, convLID int64, fileName string) (engine.MessageAttachmentInfo, bool)
	SearchArchiveMessages(query, convLID, sender, year string, limit int) []engine.ArchiveSearchHit
}

// Upstream describes an optional read-only RelateDB MCP follower process.
type Upstream struct {
	URL  string
	User string
	Pass string
	Stop func()
}

// KGReader is the optional semantic knowledge-graph seam for 5-modality search, dossiers, profiles,
// and live read-only Cypher/schema proxying.
type KGReader interface {
	IsReady() bool
	HasIndexedEpisodes(ctx context.Context) bool
	Search(ctx context.Context, req kg.SearchReq) (kg.SearchResult, error)
	QueryTopicDossier(ctx context.Context, req kg.TopicDossierReq) (kg.TopicDossierResp, error)
	PersonCollab(ctx context.Context, uidOrName, year string) (kg.PersonCollabResp, error)
	StartReadOnlyFollower(ctx context.Context) (Upstream, error)
}

// Options configures a standalone read-only MCP Gateway.
type Options struct {
	Archive      ArchiveReader
	KG           KGReader
	DocExtractor *docindex.Extractor
}

// ExternalStatus reports the active external loopback MCP endpoint state.
type ExternalStatus struct {
	URL      string
	Token    string
	ReadOnly bool
	Error    string
}

// Gateway is the standalone read-only Streamable HTTP MCP gateway for both external clients
// (Claude Desktop / Cursor / Windsurf) and WeMemo's built-in Pi Agent assistant.
type Gateway struct {
	mu           sync.Mutex
	archive      ArchiveReader
	kg           KGReader
	docExtractor *docindex.Extractor
	closed       bool
	gen          uint64

	extProxy    *mcpProxy
	extUpstream Upstream
	extErr      string
	extToken    string

	intProxy    *mcpProxy
	intUpstream Upstream
}

// New constructs a standalone read-only MCP Gateway (0 active listeners until enabled or ensured).
func New(opts Options) *Gateway {
	ext := opts.DocExtractor
	if ext == nil {
		ext = docindex.NewExtractor()
	}
	return &Gateway{
		archive:      opts.Archive,
		kg:           opts.KG,
		docExtractor: ext,
	}
}

// ExternalStatus returns the currently running external MCP endpoint URL, token, and any startup error.
func (g *Gateway) ExternalStatus() ExternalStatus {
	if g == nil {
		return ExternalStatus{ReadOnly: true}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	st := ExternalStatus{
		ReadOnly: true,
		Error:    g.extErr,
		Token:    g.extToken,
	}
	if g.extProxy != nil {
		st.URL = g.extProxy.url
		st.Token = g.extProxy.token
	}
	return st
}

// InvalidateUpstream closes all active listeners and read-only followers so subsequent calls
// attach cleanly to any reopened or rebuilt KG store.
func (g *Gateway) InvalidateUpstream() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.gen++
	extP := g.extProxy
	extU := g.extUpstream
	intP := g.intProxy
	intU := g.intUpstream
	g.extProxy = nil
	g.extUpstream = Upstream{}
	g.intProxy = nil
	g.intUpstream = Upstream{}
	g.extErr = ""
	g.mu.Unlock()

	closeProxyAndUpstream(extP, extU)
	closeProxyAndUpstream(intP, intU)
}

// Close permanently stops all external and internal MCP listeners and read-only followers.
func (g *Gateway) Close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.closed = true
	g.gen++
	extP := g.extProxy
	extU := g.extUpstream
	intP := g.intProxy
	intU := g.intUpstream
	g.extProxy = nil
	g.extUpstream = Upstream{}
	g.intProxy = nil
	g.intUpstream = Upstream{}
	g.extErr = ""
	g.mu.Unlock()

	closeProxyAndUpstream(extP, extU)
	closeProxyAndUpstream(intP, intU)
}

func closeProxyAndUpstream(p *mcpProxy, up Upstream) {
	if p != nil {
		p.Close()
	}
	if up.Stop != nil {
		up.Stop()
	}
}

// ReconcileExternal starts, reloads, or stops the external hardened loopback MCP listener.
// When enabled is true and KG is ready, it attaches a live read-only RelateDB follower for
// `read_cypher` / `get_schema`; otherwise it runs standalone over archive tools.
func (g *Gateway) ReconcileExternal(ctx context.Context, enabled bool, port int, bearerToken string) ExternalStatus {
	if g == nil {
		return ExternalStatus{ReadOnly: true}
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return ExternalStatus{ReadOnly: true}
	}
	g.gen++
	startGen := g.gen
	oldExtP := g.extProxy
	oldExtU := g.extUpstream
	oldIntP := g.intProxy
	oldIntU := g.intUpstream
	g.extProxy = nil
	g.extUpstream = Upstream{}
	g.intProxy = nil
	g.intUpstream = Upstream{}
	g.extErr = ""
	g.extToken = strings.TrimSpace(bearerToken)
	kgReader := g.kg
	g.mu.Unlock()

	closeProxyAndUpstream(oldExtP, oldExtU)
	closeProxyAndUpstream(oldIntP, oldIntU)

	if !enabled {
		return g.ExternalStatus()
	}

	var (
		up      Upstream
		errText string
	)
	if kgReader != nil && kgReader.IsReady() {
		u, err := kgReader.StartReadOnlyFollower(ctx)
		if err != nil {
			errText = fmt.Sprintf("只读 MCP 服务启动失败: %v", err)
		} else {
			up = u
		}
	}

	var p *mcpProxy
	if errText == "" {
		var perr error
		p, perr = startMCPProxy(port, bearerToken, up.URL, up.User, up.Pass, g.toolRegistry(kgReader != nil && kgReader.IsReady()))
		if perr != nil {
			if up.Stop != nil {
				up.Stop()
			}
			up = Upstream{}
			errText = fmt.Sprintf("只读 MCP 代理端口绑定失败: %v", perr)
		}
	}

	g.mu.Lock()
	if g.closed || g.gen != startGen {
		g.mu.Unlock()
		closeProxyAndUpstream(p, up)
		return g.ExternalStatus()
	}
	g.extProxy = p
	g.extUpstream = up
	g.extErr = errText
	if p != nil {
		g.extToken = p.token
	}
	g.mu.Unlock()
	return g.ExternalStatus()
}

// EnsureInternal guarantees a local authenticated Streamable HTTP MCP endpoint for WeMemo's
// built-in Pi Agent assistant, reusing the external gateway if running or starting an internal one.
func (g *Gateway) EnsureInternal(ctx context.Context) (string, string, error) {
	if g == nil {
		return "", "", errors.New("只读 MCP 网关未初始化")
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return "", "", errors.New("只读 MCP 网关已关闭")
	}
	if g.extProxy != nil {
		u, tok := g.extProxy.url, g.extProxy.token
		g.mu.Unlock()
		return u, tok, nil
	}
	kgReady := g.kg != nil && g.kg.IsReady()
	if g.intProxy != nil && (!kgReady || g.intUpstream.URL != "") {
		u, tok := g.intProxy.url, g.intProxy.token
		g.mu.Unlock()
		return u, tok, nil
	}
	startGen := g.gen
	kgReader := g.kg
	g.mu.Unlock()

	var up Upstream
	if kgReady && kgReader != nil {
		if u, err := kgReader.StartReadOnlyFollower(ctx); err == nil {
			up = u
		}
	}

	p, err := startMCPProxy(0, "", up.URL, up.User, up.Pass, g.toolRegistry(kgReady && up.URL != ""))
	if err != nil {
		if up.Stop != nil {
			up.Stop()
		}
		return "", "", fmt.Errorf("启动内置 MCP 服务失败: %w", err)
	}

	var oldP *mcpProxy
	var oldU Upstream
	g.mu.Lock()
	if g.closed || g.gen != startGen {
		g.mu.Unlock()
		closeProxyAndUpstream(p, up)
		return "", "", context.Canceled
	}
	if g.extProxy != nil {
		u, tok := g.extProxy.url, g.extProxy.token
		g.mu.Unlock()
		closeProxyAndUpstream(p, up)
		return u, tok, nil
	}
	if g.intProxy != nil && (g.intUpstream.URL != "" || up.URL == "") {
		u, tok := g.intProxy.url, g.intProxy.token
		g.mu.Unlock()
		closeProxyAndUpstream(p, up)
		return u, tok, nil
	}
	oldP, oldU = g.intProxy, g.intUpstream
	g.intProxy = p
	g.intUpstream = up
	u, tok := p.url, p.token
	g.mu.Unlock()

	closeProxyAndUpstream(oldP, oldU)
	return u, tok, nil
}

// ProbeExternal probes the running external hardened MCP proxy with `initialize` + `tools/list`.
func (g *Gateway) ProbeExternal(ctx context.Context) ProbeResp {
	if g == nil {
		return ProbeResp{ReadOnly: true, Tools: []ToolInfo{}, Error: "只读 MCP 网关未初始化"}
	}
	st := g.ExternalStatus()
	if st.URL == "" && st.Error != "" {
		return ProbeResp{ReadOnly: true, Tools: []ToolInfo{}, Error: st.Error}
	}
	return ProbeServer(ctx, st.URL, st.Token)
}

const wememoMCPInstructions = `WeMemo (企微拾光) Read-Only Knowledge Graph & Multimodal Intelligence MCP Gateway.

Tool selection:
- Use search for semantic, keyword, or 5-modality (chat episodes, zero-OCR images, zero-ASR audio, videos, PDF/Office document chunks & scanned visual pages) queries. Supports ego_only, conv_id, sender_uid, and year filtering.
- Use read_chat to read full, un-truncated raw chat messages inside a conversation (by conv_id or conv_name), either surrounding a specific msg_lid or reading the latest/filtered messages. Always verify exact wording before quoting decisions.
- Use read_document to read the complete full text (Markdown) of an attached PDF, Word (.docx/.doc), Excel (.xlsx/.xls), PowerPoint (.pptx/.ppt), or plain-text file using WeMemo's built-in AnyDoc engine, by msg_lid (preferred) or file_name. Supports pagination via offset_chars and max_chars.
- Use topic_dossier to assemble a cross-modal project/topic dossier (chronological timeline, linked docs/PDF pages, and 3-modality domain experts separating output-heavy authors from discussion coordinators).
- Use person_profile to inspect collaboration history with a specific colleague (by uid or name): shared workstreams, directed @/reply counts, median DM reply latency, and mutually exchanged files.
- Use read_cypher and get_schema (when available) for custom structured graph analytics (Department hierarchy, exact counts, shortest paths). Always include LIMIT or aggregate.

Critical field & RelateDB conventions for read_cypher:
- NEVER run CONTAINS on *.lexical_text (it stores hashed CJK tokens tk<hex>). Use search, or filter Episode.snippet, DocUnit.snippet, Asset.file_name, Conversation.title, Person.name.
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
	tools []toolEntry,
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
		token = GenerateToken()
	}
	addr := ln.Addr().String()
	_, actualPort, _ := net.SplitHostPort(addr)
	allowedHosts := map[string]struct{}{
		addr:                     {},
		"localhost:" + actualPort: {},
	}

	byName := make(map[string]toolEntry, len(tools))
	toolSpecs := make([]any, 0, len(tools))
	for _, t := range tools {
		byName[t.Name] = t
		toolSpecs = append(toolSpecs, t.Spec)
	}

	upstreamClient := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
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

		if rpcReq.Method == "tools/call" {
			if entry, ok := byName[callName]; ok {
				if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
					w.Header().Set("Mcp-Session-Id", sid)
				}
				payload, toolErr := entry.Execute(r.Context(), callArgs)
				writeMCPToolResult(w, rpcReq.ID, payload, toolErr)
				return
			}
		}

		if strings.TrimSpace(upstreamURL) == "" {
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusOK)
				return
			}
			handleStandaloneMCPRequest(w, rpcReq.ID, rpcReq.Method, toolSpecs)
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
		enriched, ok := enrichUpstreamMCPResponse(rawResp, rpcReq.Method, callName, toolSpecs)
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

func enrichUpstreamMCPResponse(raw []byte, method, callName string, toolSpecs []any) ([]byte, bool) {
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
		cleaned := make([]any, 0, len(tools)+len(toolSpecs))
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
		cleaned = append(cleaned, toolSpecs...)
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

func handleStandaloneMCPRequest(
	w http.ResponseWriter,
	rpcID json.RawMessage,
	method string,
	toolSpecs []any,
) {
	if len(bytes.TrimSpace(rpcID)) == 0 || strings.HasPrefix(method, "notifications/") {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var idVal any
	_ = json.Unmarshal(rpcID, &idVal)
	writeResult := func(res any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      idVal,
			"result":  res,
		})
	}
	switch method {
	case "initialize":
		writeResult(map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "wememo-mcp",
				"version": "2.0.0",
			},
			"instructions": wememoMCPInstructions,
		})
	case "ping":
		writeResult(map[string]any{})
	case "tools/list":
		writeResult(map[string]any{
			"tools": toolSpecs,
		})
	case "tools/call":
		writeResult(map[string]any{
			"content": []map[string]any{{
				"type": "text",
				"text": "当前未启用拾光图谱，该工具暂不可用（请使用 search、read_chat 或 read_document）。",
			}},
			"isError": true,
		})
	default:
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      idVal,
			"error": map[string]any{
				"code":    -32601,
				"message": fmt.Sprintf("method not found: %s", method),
			},
		})
	}
}

func writeMCPToolResult(w http.ResponseWriter, rpcID json.RawMessage, payload any, toolErr error) {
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
	var idVal any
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
