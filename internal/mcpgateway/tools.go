package mcpgateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"wememo/internal/engine"
	"wememo/internal/kg"
)

// CanonicalCitation is the unified citation envelope emitted by all local MCP tools so downstream
// agents (e.g. wememo-agent) never need per-tool field-name guessing across camelCase/snake_case dialects.
type CanonicalCitation struct {
	Kind       string `json:"kind"` // "chat" | "document"
	ConvLID    string `json:"conv_id"`
	MsgLID     string `json:"msg_lid"`
	ConvTitle  string `json:"conv_title,omitempty"`
	SenderName string `json:"sender_name,omitempty"`
	TimeText   string `json:"time,omitempty"`
	FileName   string `json:"file_name,omitempty"`
	Snippet    string `json:"snippet,omitempty"`
}

// ReadDocumentReq requests paginated full Markdown extraction of a cached archive attachment.
type ReadDocumentReq struct {
	MsgLID      string `json:"msg_lid,omitempty"`
	ConvLID     string `json:"conv_id,omitempty"`
	FileName    string `json:"file_name,omitempty"`
	OffsetChars int    `json:"offset_chars,omitempty"`
	MaxChars    int    `json:"max_chars,omitempty"`
}

// ReadDocumentResp returns a paginated slice of extracted Markdown plus canonical citation metadata.
type ReadDocumentResp struct {
	ConvLID     string              `json:"conv_id"`
	ConvTitle   string              `json:"conv_title"`
	MsgLID      string              `json:"msg_lid"`
	SenderName  string              `json:"sender_name,omitempty"`
	TimeText    string              `json:"time,omitempty"`
	FileName    string              `json:"file_name"`
	Format      string              `json:"format"`
	Route       string              `json:"route"`
	PageCount   int                 `json:"page_count,omitempty"`
	TotalChars  int                 `json:"total_chars"`
	OffsetChars int                 `json:"offset_chars"`
	Returned    int                 `json:"returned_chars"`
	HasMore     bool                `json:"has_more"`
	NextOffset  int                 `json:"next_offset,omitempty"`
	Content     string              `json:"content"`
	Warnings    []string            `json:"warnings,omitempty"`
	Citations   []CanonicalCitation `json:"citations,omitempty"`
}

type chatContextToolMessage struct {
	MsgLID        string `json:"msg_lid"`
	SenderUID     string `json:"sender_uid,omitempty"`
	SenderName    string `json:"sender_name"`
	TimeText      string `json:"time"`
	Kind          string `json:"kind"`
	Text          string `json:"text"`
	QuoteText     string `json:"quote,omitempty"`
	FileName      string `json:"file_name,omitempty"`
	FileExt       string `json:"file_ext,omitempty"`
	SizeBytes     int64  `json:"size_bytes,omitempty"`
	HasAttachment bool   `json:"has_attachment,omitempty"`
}

type chatContextToolResp struct {
	ConvLID     string                   `json:"conv_id"`
	ConvTitle   string                   `json:"conv_title"`
	Category    string                   `json:"category,omitempty"`
	Total       int                      `json:"total"`
	Offset      int                      `json:"offset"`
	HasBefore   bool                     `json:"has_before"`
	HasAfter    bool                     `json:"has_after"`
	AnchorIndex int                      `json:"anchor_index"`
	Items       []chatContextToolMessage `json:"items"`
	Citations   []CanonicalCitation      `json:"citations,omitempty"`
}

type toolEntry struct {
	Name    string
	Spec    map[string]any
	Execute func(ctx context.Context, args map[string]any) (any, error)
}

func (g *Gateway) toolRegistry(kgAvailable bool) []toolEntry {
	entries := make([]toolEntry, 0, 5)
	if g.archive != nil || g.kg != nil {
		entries = append(entries, toolEntry{
			Name:    "search",
			Spec:    searchToolSpec(),
			Execute: g.execSearch,
		})
	}
	if g.archive != nil {
		entries = append(entries,
			toolEntry{
				Name:    "read_chat",
				Spec:    readChatToolSpec(),
				Execute: g.execReadChat,
			},
			toolEntry{
				Name:    "read_document",
				Spec:    readDocumentToolSpec(),
				Execute: g.execReadDocument,
			},
		)
	}
	if kgAvailable && g.kg != nil {
		entries = append(entries,
			toolEntry{
				Name:    "topic_dossier",
				Spec:    topicDossierToolSpec(),
				Execute: g.execTopicDossier,
			},
			toolEntry{
				Name:    "person_profile",
				Spec:    personProfileToolSpec(),
				Execute: g.execPersonProfile,
			},
		)
	}
	return entries
}

// ReadDocument resolves an archive attachment strictly from ArchiveReader (never arbitrary paths)
// and returns a bounded, path-redacted Markdown page via docindex.Extractor.
func (g *Gateway) ReadDocument(ctx context.Context, req ReadDocumentReq) (ReadDocumentResp, error) {
	if g == nil || g.archive == nil {
		return ReadDocumentResp{}, errors.New("文档数据源未就绪")
	}
	var msgID, convID int64
	if s := strings.TrimSpace(req.MsgLID); s != "" {
		parsed, perr := strconv.ParseInt(s, 10, 64)
		if perr != nil || parsed <= 0 {
			return ReadDocumentResp{}, fmt.Errorf("无效的消息编号 msg_lid: %q", s)
		}
		msgID = parsed
	}
	if s := strings.TrimSpace(req.ConvLID); s != "" {
		parsed, perr := strconv.ParseInt(s, 10, 64)
		if perr != nil || parsed <= 0 {
			return ReadDocumentResp{}, fmt.Errorf("无效的会话编号 conv_id: %q", s)
		}
		convID = parsed
	}
	info, ok := g.archive.ResolveMessageAttachment(msgID, convID, strings.TrimSpace(req.FileName))
	if !ok || strings.TrimSpace(info.LocalPath) == "" {
		return ReadDocumentResp{}, errors.New("未找到已缓存的本地附件文件（可能尚未在企微中下载到本地）")
	}
	page, err := g.docExtractor.ReadMarkdownPage(ctx, info.LocalPath, info.FileName, req.OffsetChars, req.MaxChars)
	if err != nil {
		return ReadDocumentResp{}, err
	}
	resp := ReadDocumentResp{
		ConvLID:     info.ConvLID,
		ConvTitle:   info.ConvTitle,
		MsgLID:      info.MsgLID,
		SenderName:  info.SenderName,
		TimeText:    info.TimeText,
		FileName:    info.FileName,
		Format:      page.Format,
		Route:       page.Route,
		PageCount:   page.PageCount,
		TotalChars:  page.TotalChars,
		OffsetChars: page.OffsetChars,
		Returned:    page.Returned,
		HasMore:     page.HasMore,
		NextOffset:  page.NextOffset,
		Content:     page.Content,
		Warnings:    page.Warnings,
	}
	if info.ConvLID != "" && info.MsgLID != "" {
		resp.Citations = []CanonicalCitation{{
			Kind:       "document",
			ConvLID:    info.ConvLID,
			MsgLID:     info.MsgLID,
			ConvTitle:  info.ConvTitle,
			SenderName: info.SenderName,
			TimeText:   info.TimeText,
			FileName:   info.FileName,
			Snippet:    clipCitation(page.Content, info.FileName, 160),
		}}
	}
	return resp, nil
}

func (g *Gateway) searchWithFallback(ctx context.Context, req kg.SearchReq) (kg.SearchResult, error) {
	if ctx.Err() != nil {
		return kg.SearchResult{}, ctx.Err()
	}
	mod := strings.ToLower(strings.TrimSpace(req.Modality))
	canFallback := mod == "" || mod == "all" || mod == "episode"

	if g.kg != nil && g.kg.IsReady() {
		res, err := g.kg.Search(ctx, req)
		if err == nil {
			if len(res.Items) > 0 || !canFallback || g.archive == nil {
				return res, nil
			}
			if g.kg.HasIndexedEpisodes(ctx) {
				return res, nil
			}
		} else {
			if ctx.Err() != nil {
				return kg.SearchResult{}, ctx.Err()
			}
			if !canFallback || g.archive == nil {
				return kg.SearchResult{}, err
			}
		}
	} else if !canFallback || g.archive == nil {
		return kg.SearchResult{}, errors.New("请先在「拾光」设置中启用索引并完成构建")
	}

	t0 := time.Now()
	hits := g.archive.SearchArchiveMessages(req.Query, req.ConvLID, req.SenderUID, req.Year, req.Limit)
	items := make([]kg.Hit, len(hits))
	for i, h := range hits {
		items[i] = kg.Hit{
			Kind:        "message",
			Modality:    "text",
			ID:          "msg_" + h.MsgLID,
			Score:       1,
			ConvLID:     h.ConvLID,
			ConvTitle:   h.ConvTitle,
			SenderUID:   h.SenderUID,
			SenderName:  h.SenderName,
			MsgLID:      h.MsgLID,
			TimeText:    h.TimeText,
			Snippet:     h.Snippet,
			FileName:    h.FileName,
			MatchReason: "聊天原文关键词匹配",
		}
	}
	return kg.SearchResult{
		Mode:         "sqlite_fallback",
		UsedVector:   false,
		UsedFulltext: true,
		FallbackNote: "当前尚未完成拾光图谱索引，已自动回退到聊天原文关键词检索",
		ElapsedMs:    time.Since(t0).Milliseconds(),
		Items:        items,
	}, nil
}

func (g *Gateway) execSearch(ctx context.Context, args map[string]any) (any, error) {
	q := strings.TrimSpace(asString(args["query"]))
	if q == "" {
		return nil, errors.New("参数 query 不能为空")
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
		return nil, fmt.Errorf("invalid modality %q", modality)
	}
	res, err := g.searchWithFallback(ctx, kg.SearchReq{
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
		return nil, err
	}
	cleanItems := make([]map[string]any, 0, len(res.Items))
	cites := make([]CanonicalCitation, 0, len(res.Items))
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
		if it.ConvLID != "" && it.MsgLID != "" {
			kind := "chat"
			if it.FileName != "" || it.Modality == "file" {
				kind = "document"
			}
			cites = append(cites, CanonicalCitation{
				Kind:       kind,
				ConvLID:    it.ConvLID,
				MsgLID:     it.MsgLID,
				ConvTitle:  it.ConvTitle,
				SenderName: it.SenderName,
				TimeText:   it.TimeText,
				FileName:   it.FileName,
				Snippet:    clipCitation(it.Snippet, it.FileName, 140),
			})
		}
	}
	out := map[string]any{
		"count":         len(cleanItems),
		"mode":          res.Mode,
		"used_vector":   res.UsedVector,
		"used_fulltext": res.UsedFulltext,
		"fallback_note": res.FallbackNote,
		"elapsed_ms":    res.ElapsedMs,
		"items":         cleanItems,
	}
	if len(cites) > 0 {
		out["citations"] = cites
	}
	return out, nil
}

func (g *Gateway) execReadChat(_ context.Context, args map[string]any) (any, error) {
	if g.archive == nil {
		return nil, errors.New("read_chat 未就绪")
	}
	convID := strings.TrimSpace(asString(args["conv_id"]))
	convName := strings.TrimSpace(asString(args["conv_name"]))
	if convID == "" && convName == "" {
		return nil, errors.New("请提供 conv_id 或 conv_name 参数")
	}
	_, hasOffset := args["offset"]
	raw := g.archive.ReadChatContext(engine.ChatContextReq{
		ConvLID:      convID,
		ConvName:     convName,
		AnchorMsgLID: strings.TrimSpace(asString(args["msg_lid"])),
		Query:        strings.TrimSpace(asString(args["query"])),
		Sender:       strings.TrimSpace(asString(args["sender"])),
		Year:         asInt(args["year"]),
		Month:        asInt(args["month"]),
		Day:          asInt(args["day"]),
		Offset:       asInt(args["offset"]),
		HasOffset:    hasOffset,
		Limit:        asInt(args["limit"]),
	})
	if convID == "" && convName != "" && raw.ConvLID == "" && len(raw.Items) == 0 {
		return nil, fmt.Errorf("未找到名称包含「%s」的会话，请先用 search 检索确认会话", convName)
	}
	items := make([]chatContextToolMessage, len(raw.Items))
	cites := make([]CanonicalCitation, 0, len(raw.Items))
	for i, it := range raw.Items {
		items[i] = chatContextToolMessage{
			MsgLID:        it.MsgLID,
			SenderUID:     it.SenderUID,
			SenderName:    it.SenderName,
			TimeText:      it.TimeText,
			Kind:          it.Kind,
			Text:          it.Text,
			QuoteText:     it.QuoteText,
			FileName:      it.FileName,
			FileExt:       it.FileExt,
			SizeBytes:     it.SizeBytes,
			HasAttachment: it.HasAttachment,
		}
		if raw.ConvLID != "" && it.MsgLID != "" && (strings.TrimSpace(it.Text) != "" || strings.TrimSpace(it.FileName) != "") {
			kind := "chat"
			if it.FileName != "" {
				kind = "document"
			}
			cites = append(cites, CanonicalCitation{
				Kind:       kind,
				ConvLID:    raw.ConvLID,
				MsgLID:     it.MsgLID,
				ConvTitle:  raw.ConvTitle,
				SenderName: it.SenderName,
				TimeText:   it.TimeText,
				FileName:   it.FileName,
				Snippet:    clipCitation(it.Text, it.FileName, 140),
			})
		}
	}
	return chatContextToolResp{
		ConvLID:     raw.ConvLID,
		ConvTitle:   raw.ConvTitle,
		Category:    raw.Category,
		Total:       raw.Total,
		Offset:      raw.Offset,
		HasBefore:   raw.HasBefore,
		HasAfter:    raw.HasAfter,
		AnchorIndex: raw.AnchorIndex,
		Items:       items,
		Citations:   cites,
	}, nil
}

func (g *Gateway) execReadDocument(ctx context.Context, args map[string]any) (any, error) {
	msgLID := strings.TrimSpace(asString(args["msg_lid"]))
	fileName := strings.TrimSpace(asString(args["file_name"]))
	if msgLID == "" && fileName == "" {
		return nil, errors.New("请提供 msg_lid 或 file_name 参数")
	}
	return g.ReadDocument(ctx, ReadDocumentReq{
		MsgLID:      msgLID,
		ConvLID:     strings.TrimSpace(asString(args["conv_id"])),
		FileName:    fileName,
		OffsetChars: asInt(args["offset_chars"]),
		MaxChars:    asInt(args["max_chars"]),
	})
}

func (g *Gateway) execTopicDossier(ctx context.Context, args map[string]any) (any, error) {
	if g.kg == nil {
		return nil, errors.New("topic_dossier 未就绪")
	}
	q := strings.TrimSpace(asString(args["query"]))
	if q == "" {
		return nil, errors.New("参数 query 不能为空")
	}
	lim := asInt(args["limit"])
	if lim <= 0 {
		lim = 15
	}
	res, err := g.kg.QueryTopicDossier(ctx, kg.TopicDossierReq{
		Query: q,
		Year:  strings.TrimSpace(asString(args["year"])),
		Scope: strings.TrimSpace(asString(args["scope"])),
		Limit: lim,
	})
	if err != nil {
		return nil, err
	}
	cites := make([]CanonicalCitation, 0, len(res.Docs)+len(res.Timeline))
	for i := range res.Docs {
		res.Docs[i].LocalPath = ""
		res.Docs[i].MediaURL = ""
		if res.Docs[i].ConvLID != "" && res.Docs[i].MsgLID != "" {
			cites = append(cites, CanonicalCitation{
				Kind:       "document",
				ConvLID:    res.Docs[i].ConvLID,
				MsgLID:     res.Docs[i].MsgLID,
				ConvTitle:  res.Docs[i].ConvTitle,
				SenderName: res.Docs[i].SenderName,
				TimeText:   res.Docs[i].TimeText,
				FileName:   res.Docs[i].FileName,
				Snippet:    clipCitation(res.Docs[i].Snippet, res.Docs[i].FileName, 140),
			})
		}
	}
	for _, tl := range res.Timeline {
		if tl.ConvLID != "" && tl.MsgLID != "" {
			cites = append(cites, CanonicalCitation{
				Kind:      "chat",
				ConvLID:   tl.ConvLID,
				MsgLID:    tl.MsgLID,
				ConvTitle: tl.ConvTitle,
				TimeText:  tl.TimeText,
				Snippet:   clipCitation(tl.Snippet, "", 140),
			})
		}
	}
	for i := range res.Images {
		res.Images[i].LocalPath = ""
		res.Images[i].MediaURL = ""
	}
	for i := range res.Media {
		res.Media[i].MediaURL = ""
	}
	res.Monthly = nil
	return attachCitations(res, cites), nil
}

func (g *Gateway) execPersonProfile(ctx context.Context, args map[string]any) (any, error) {
	if g.kg == nil {
		return nil, errors.New("person_profile 未就绪")
	}
	uidOrName := strings.TrimSpace(asString(args["uid"]))
	if uidOrName == "" {
		uidOrName = strings.TrimSpace(asString(args["name"]))
	}
	if uidOrName == "" {
		return nil, errors.New("请提供 uid 或 name 参数")
	}
	res, err := g.kg.PersonCollab(ctx, uidOrName, strings.TrimSpace(asString(args["year"])))
	if err != nil {
		return nil, err
	}
	cites := make([]CanonicalCitation, 0, len(res.ExchangedFiles)+len(res.Workstreams))
	for i := range res.ExchangedFiles {
		res.ExchangedFiles[i].LocalPath = ""
		res.ExchangedFiles[i].MediaURL = ""
		if res.ExchangedFiles[i].ConvLID != "" && res.ExchangedFiles[i].MsgLID != "" {
			sender := res.Name
			if res.ExchangedFiles[i].Direction == "out" {
				sender = ""
			}
			cites = append(cites, CanonicalCitation{
				Kind:       "document",
				ConvLID:    res.ExchangedFiles[i].ConvLID,
				MsgLID:     res.ExchangedFiles[i].MsgLID,
				ConvTitle:  res.ExchangedFiles[i].ConvTitle,
				SenderName: sender,
				TimeText:   res.ExchangedFiles[i].TimeText,
				FileName:   res.ExchangedFiles[i].FileName,
				Snippet:    clipCitation(res.ExchangedFiles[i].FileName, "", 140),
			})
		}
	}
	for _, ws := range res.Workstreams {
		if ws.SampleConvID != "" && ws.SampleMsgID != "" {
			cites = append(cites, CanonicalCitation{
				Kind:      "chat",
				ConvLID:   ws.SampleConvID,
				MsgLID:    ws.SampleMsgID,
				ConvTitle: ws.TopConvTitle,
				Snippet:   clipCitation(ws.SampleSnippet, ws.Label, 140),
			})
		}
	}
	for i := range res.ExchangedImages {
		res.ExchangedImages[i].LocalPath = ""
		res.ExchangedImages[i].MediaURL = ""
	}
	res.Monthly = nil
	return attachCitations(res, cites), nil
}

func attachCitations(payload any, cites []CanonicalCitation) any {
	if len(cites) == 0 {
		return payload
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return payload
	}
	var mp map[string]any
	if json.Unmarshal(raw, &mp) != nil || mp == nil {
		return payload
	}
	mp["citations"] = cites
	return mp
}

func clipCitation(primary, fallback string, maxRunes int) string {
	s := strings.TrimSpace(primary)
	if s == "" {
		s = strings.TrimSpace(fallback)
	}
	s = strings.Join(strings.Fields(s), " ")
	return truncateRunes(s, maxRunes)
}

func readOnlyToolAnnotations() map[string]any {
	return map[string]any{
		"readOnlyHint":    true,
		"destructiveHint": false,
		"idempotentHint":  true,
		"openWorldHint":   false,
	}
}

func searchToolSpec() map[string]any {
	return map[string]any{
		"name": "search",
		"description": "Search WeMemo enterprise chat history using multimodal vectors fused with CJK fulltext search (WRRF). " +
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

func readChatToolSpec() map[string]any {
	return map[string]any{
		"name": "read_chat",
		"description": "Read full, un-truncated raw chat messages inside a conversation (by conv_id or conv_name). " +
			"Pass msg_lid to inspect messages before and after a specific hit, omit msg_lid to read the latest messages, " +
			"or filter by query / sender / year / month / day. Returns exact quotes, sender names, timestamps, msg_lid, and attached file names.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"conv_id":   map[string]any{"type": "string", "description": "Conversation ID (conv_id / convLid) to read (preferred when known)."},
				"conv_name": map[string]any{"type": "string", "description": "Conversation title or DM colleague name substring when conv_id is not yet known."},
				"msg_lid":   map[string]any{"type": "string", "description": "Optional anchor message LID to center the surrounding window around."},
				"query":     map[string]any{"type": "string", "description": "Optional keyword filter within this conversation."},
				"sender":    map[string]any{"type": "string", "description": "Optional sender name substring or numeric UID filter."},
				"year":      map[string]any{"type": "integer", "description": "Optional Beijing year filter (e.g. 2026)."},
				"month":     map[string]any{"type": "integer", "minimum": 1, "maximum": 12, "description": "Optional month filter (1-12)."},
				"day":       map[string]any{"type": "integer", "minimum": 1, "maximum": 31, "description": "Optional day filter (1-31)."},
				"offset":    map[string]any{"type": "integer", "description": "Optional 0-based message offset for paging through older history (negative means latest tail)."},
				"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 80, "default": 30, "description": "Number of messages to return (default 30, max 80)."},
			},
		},
		"annotations": readOnlyToolAnnotations(),
	}
}

func readDocumentToolSpec() map[string]any {
	return map[string]any{
		"name": "read_document",
		"description": "Read the full extracted Markdown text of an attached document (PDF, DOCX, DOC, PPTX, PPT, XLSX, XLS, ODT, RTF, EPUB, TXT, MD, CSV, JSON) " +
			"from the archive using WeMemo's built-in AnyDoc engine. Identify the attachment by msg_lid (preferred, from search or read_chat) " +
			"or by file_name (optionally scoped by conv_id). Supports reading large documents page-by-page via offset_chars and max_chars.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"msg_lid":      map[string]any{"type": "string", "description": "Message LID carrying the file attachment (preferred)."},
				"conv_id":      map[string]any{"type": "string", "description": "Optional conversation ID when resolving by file_name."},
				"file_name":    map[string]any{"type": "string", "description": "Optional file name (or substring) to locate if msg_lid is not yet known."},
				"offset_chars": map[string]any{"type": "integer", "minimum": 0, "default": 0, "description": "Character offset to continue reading long documents."},
				"max_chars":    map[string]any{"type": "integer", "minimum": 500, "maximum": 30000, "default": 5500, "description": "Maximum characters to return per call (default 5500)."},
			},
		},
		"annotations": readOnlyToolAnnotations(),
	}
}

func topicDossierToolSpec() map[string]any {
	return map[string]any{
		"name": "topic_dossier",
		"description": "Assemble a cross-modal project/topic dossier and identify top domain experts (distinguishing output-heavy document authors from discussion coordinators). " +
			"Returns chronological discussion timeline, linked documents & scanned PDF pages, and ranked 3-modality experts.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "Project, milestone, technology, or business topic to assemble into a dossier / find experts for."},
				"year":  map[string]any{"type": "string", "description": "Optional Beijing year filter (e.g. '2026')."},
				"scope": map[string]any{"type": "string", "enum": []string{"ego", "all"}, "default": "ego"},
				"limit": map[string]any{"type": "integer", "minimum": 5, "maximum": 40, "default": 15},
			},
			"required": []string{"query"},
		},
		"annotations": readOnlyToolAnnotations(),
	}
}

func personProfileToolSpec() map[string]any {
	return map[string]any{
		"name": "person_profile",
		"description": "Inspect collaboration history between the current user and a specific colleague (by uid or name): " +
			"directed @/reply counts, median DM reply latency, semantically clustered shared workstreams, and mutually exchanged files.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"uid":  map[string]any{"type": "string", "description": "Colleague Person.uid (preferred when known)."},
				"name": map[string]any{"type": "string", "description": "Colleague name (exact or substring) when uid is not yet known."},
				"year": map[string]any{"type": "string", "description": "Optional Beijing year filter (e.g. '2026')."},
			},
		},
		"annotations": readOnlyToolAnnotations(),
	}
}
