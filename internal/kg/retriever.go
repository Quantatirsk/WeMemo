package kg

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// cypherFilter splits equality predicates that RelateDB's vector indexes can push down
// INLINE into `VECTOR INDEX <idx> FOR $qv WHERE ...` (232x faster on conv_id, 85x on ym)
// from outer predicates (such as `ym STARTS WITH $year`).
type cypherFilter struct {
	inlineWhere string // placed inside VECTOR INDEX ... WHERE ...
	outerWhere  string // placed in MATCH ... WHERE ...
	params      map[string]any
}

func buildNodeFilter(alias string, req SearchReq, modality string, limit int) cypherFilter {
	params := map[string]any{"lim": limit}
	var inlineClauses []string
	var outerClauses []string

	if modality != "" && modality != "all" {
		inlineClauses = append(inlineClauses, alias+".modality = $mod")
		outerClauses = append(outerClauses, alias+".modality = $mod")
		params["mod"] = modality
	}
	if cid := strings.TrimSpace(req.ConvLID); cid != "" {
		inlineClauses = append(inlineClauses, alias+".conv_id = $conv_id")
		outerClauses = append(outerClauses, alias+".conv_id = $conv_id")
		params["conv_id"] = cid
	}
	if yr := strings.TrimSpace(req.Year); yr != "" {
		if len(yr) == 7 && yr[4] == '-' {
			// Exact YYYY-MM engages RelateDB's WITH [ym] inline pre-filter (85x faster).
			inlineClauses = append(inlineClauses, alias+".ym = $ym_exact")
			outerClauses = append(outerClauses, alias+".ym = $ym_exact")
			params["ym_exact"] = yr
		} else {
			outerClauses = append(outerClauses, alias+".ym STARTS WITH $year")
			params["year"] = yr
		}
	}

	inlineWhere := ""
	if len(inlineClauses) > 0 {
		inlineWhere = "WHERE " + strings.Join(inlineClauses, " AND ")
	}
	outerWhere := ""
	if len(outerClauses) > 0 {
		outerWhere = "WHERE " + strings.Join(outerClauses, " AND ")
	}
	return cypherFilter{inlineWhere: inlineWhere, outerWhere: outerWhere, params: params}
}

// buildSearchClause builds a RelateDB v1.7 SEARCH clause pushing equality predicates inline into VECTOR INDEX.
func buildSearchClause(
	alias, vecIdx, ftIdx string,
	vecWeight, ftWeight float64,
	qVec []float64,
	ftQuery string,
	inlineWhere string,
	candLim int,
	params map[string]any,
) (clause string, isWRRF bool, reason string) {
	vecFilter := ""
	if inlineWhere != "" {
		w := strings.TrimSpace(inlineWhere)
		if !strings.HasPrefix(strings.ToUpper(w), "WHERE ") {
			w = "WHERE " + w
		}
		vecFilter = " " + w
	}
	switch {
	case len(qVec) > 0 && ftQuery != "" && ftIdx != "":
		params["qv"] = qVec
		params["ft"] = ftQuery
		params["cand"] = candLim
		return fmt.Sprintf(`SEARCH %s IN (
			COMBINE (
				VECTOR INDEX %s FOR $qv%s LIMIT $cand WEIGHT %.2f,
				FULLTEXT INDEX %s FOR $ft LIMIT $cand WEIGHT %.2f
			) USING WRRF
		) SCORE AS score`, alias, vecIdx, vecFilter, vecWeight, ftIdx, ftWeight), true, "混合检索 (向量 + 全文 WRRF)"
	case len(qVec) > 0:
		params["qv"] = qVec
		return fmt.Sprintf("SEARCH %s IN (VECTOR INDEX %s FOR $qv%s LIMIT $lim) SCORE AS score", alias, vecIdx, vecFilter), false, "语义向量匹配"
	case ftQuery != "" && ftIdx != "":
		params["ft"] = ftQuery
		return fmt.Sprintf("SEARCH %s IN (FULLTEXT INDEX %s FOR $ft LIMIT $lim) SCORE AS score", alias, ftIdx), false, "全文关键词匹配"
	default:
		return "", false, ""
	}
}

// search executes unified 5-modality vector, fulltext, or graph-constrained hybrid WRRF search.
func search(ctx context.Context, client *relateClient, embedder *embedClient, ds DataSource, selfUID string, req SearchReq) (SearchResult, error) {
	t0 := time.Now()
	if client == nil {
		return SearchResult{}, errors.New("知识图谱引擎未启动")
	}
	queryText := strings.TrimSpace(req.Query)
	imgB64 := strings.TrimSpace(req.ImageBase64)
	if queryText == "" && imgB64 == "" {
		return SearchResult{Items: []Hit{}}, nil
	}

	limit := req.Limit
	if limit <= 0 || limit > 80 {
		limit = 24
	}
	modality := strings.ToLower(strings.TrimSpace(req.Modality))
	if modality == "" {
		modality = "all"
	}
	switch modality {
	case "all", "episode", "image", "audio", "video", "file":
	default:
		return SearchResult{Items: []Hit{}}, fmt.Errorf("不支持的检索模态 %q（支持: all, episode, image, audio, video, file）", modality)
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "hybrid"
	}

	var (
		qVec         []float64
		usedVector   bool
		usedFulltext bool
		fallbackNote string
	)

	if mode != "fulltext" && embedder != nil {
		if imgB64 != "" {
			rawImg, err := decodeBase64Payload(imgB64)
			if err != nil {
				return SearchResult{}, fmt.Errorf("解析检索图片失败: %w", err)
			}
			v, err := embedder.EmbedImageBytes(ctx, rawImg, queryText)
			if err != nil {
				return SearchResult{}, fmt.Errorf("图片向量编码失败: %w", err)
			}
			qVec = v
			usedVector = true
		} else if queryText != "" {
			v, err := embedder.EmbedText(ctx, queryText)
			if err == nil && len(v) > 0 {
				qVec = v
				usedVector = true
			} else if err != nil {
				if mode == "vector" {
					fallbackNote = "向量服务不可达，无法执行纯向量检索"
				} else {
					fallbackNote = "向量服务不可达，已自动降级为图谱全文检索"
				}
			}
		}
	}

	ftQuery := ""
	if mode != "vector" && queryText != "" && imgB64 == "" {
		ftQuery = buildFulltextQuery(queryText)
		if ftQuery != "" {
			usedFulltext = true
		}
	}

	if !usedVector && !usedFulltext {
		return SearchResult{
			Items:        []Hit{},
			ElapsedMs:    time.Since(t0).Milliseconds(),
			Mode:         mode,
			FallbackNote: fallbackNote,
		}, nil
	}

	// Execute eligible modality branches concurrently for low tail latency.
	var (
		wg        sync.WaitGroup
		epHits    []Hit
		epErr     error
		docHits   []Hit
		docErr    error
		assetHits []Hit
		assetErr  error
	)

	var egoConvs map[string]struct{}
	if req.EgoOnly && selfUID != "" && (modality != "episode") {
		egoConvs = loadEgoConvIDs(ctx, client, selfUID)
	}

	if modality == "all" || modality == "episode" {
		epLimit := limit
		if modality == "all" {
			epLimit = max(12, limit/2+4)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			epHits, epErr = searchEpisodes(ctx, client, ds, selfUID, qVec, ftQuery, req, epLimit)
		}()
	}

	if modality == "all" || modality == "file" {
		docLimit := limit
		if modality == "all" {
			docLimit = max(8, limit/3+2)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			fetchLim := docLimit
			if req.EgoOnly && selfUID != "" {
				fetchLim = max(48, docLimit*4)
			}
			hits, err := searchDocUnits(ctx, client, ds, qVec, ftQuery, req, fetchLim)
			if err == nil && req.EgoOnly && selfUID != "" {
				hits = filterEgoHits(hits, selfUID, egoConvs, docLimit)
			}
			docHits, docErr = hits, err
		}()
	}

	if modality == "all" || modality == "image" || modality == "audio" || modality == "video" || modality == "file" {
		assetLimit := limit
		if modality == "all" {
			assetLimit = max(12, limit/2+4)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			fetchLim := assetLimit
			if req.EgoOnly && selfUID != "" {
				fetchLim = max(48, assetLimit*4)
			}
			hits, err := searchAssets(ctx, client, ds, qVec, ftQuery, modality, req, fetchLim)
			if err == nil && req.EgoOnly && selfUID != "" {
				hits = filterEgoHits(hits, selfUID, egoConvs, assetLimit)
			}
			assetHits, assetErr = hits, err
		}()
	}

	wg.Wait()
	if epErr != nil {
		return SearchResult{}, epErr
	}
	if assetErr != nil {
		return SearchResult{}, assetErr
	}
	if docErr != nil && fallbackNote == "" {
		fallbackNote = "文档切片索引暂不可用，已回退到文件级匹配"
	}

	hits := make([]Hit, 0, len(epHits)+len(docHits)+len(assetHits))
	hits = append(hits, epHits...)

	seenDocAssets := make(map[string]struct{}, len(docHits))
	for _, dh := range docHits {
		hits = append(hits, dh)
		if dh.AssetID != "" {
			seenDocAssets[dh.AssetID] = struct{}{}
		}
	}
	for _, ah := range assetHits {
		if ah.Modality == "file" {
			if _, alreadyRich := seenDocAssets[ah.ID]; alreadyRich {
				continue
			}
		}
		hits = append(hits, ah)
	}

	sort.Slice(hits, func(i, j int) bool {
		si, sj := hits[i].Score, hits[j].Score
		if hits[i].IsFavorited {
			si += 0.03
		}
		if hits[j].IsFavorited {
			sj += 0.03
		}
		if si != sj {
			return si > sj
		}
		return hits[i].SendTime > hits[j].SendTime
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}

	return SearchResult{
		Items:        hits,
		ElapsedMs:    time.Since(t0).Milliseconds(),
		Mode:         mode,
		UsedVector:   usedVector,
		UsedFulltext: usedFulltext,
		FallbackNote: fallbackNote,
	}, nil
}

func searchEpisodes(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	selfUID string,
	qVec []float64,
	ftQuery string,
	req SearchReq,
	limit int,
) ([]Hit, error) {
	flt := buildNodeFilter("e", req, "", limit)
	matchHead := "MATCH (e:Episode)"
	if uid := strings.TrimSpace(req.SenderUID); uid != "" {
		matchHead = "MATCH (:Person {uid: $sender_uid})-[:PARTICIPATED_IN]->(e:Episode)"
		flt.params["sender_uid"] = uid
	} else if req.EgoOnly && selfUID != "" {
		matchHead = "MATCH (:Person {uid: $self_uid})-[:PARTICIPATED_IN]->(e:Episode)"
		flt.params["self_uid"] = selfUID
	}

	// Only push outer WHERE when we cannot rely solely on inline vector WHERE (i.e. fulltext / WRRF / prefix year).
	outerWhere := flt.outerWhere
	if len(qVec) > 0 && ftQuery == "" && flt.inlineWhere != "" && flt.outerWhere == flt.inlineWhere {
		outerWhere = ""
	}
	searchClause, isWRRF, matchReason := buildSearchClause("e", "ep_vec_idx", "ep_ft_idx", 0.65, 0.35, qVec, ftQuery, flt.inlineWhere, max(30, limit*3), flt.params)
	if searchClause == "" {
		return nil, nil
	}

	cypher := fmt.Sprintf(`
		%s
		%s
		%s
		RETURN e.ep_id AS id, e.conv_id AS conv_id, e.conv_title AS conv_title,
		       e.modality AS modality, e.first_msg_lid AS msg_lid, e.end_ts AS ts,
		       e.snippet AS snippet, COALESCE(e.is_favorited, false) AS fav, score
		ORDER BY score DESC
		LIMIT $lim
	`, matchHead, outerWhere, searchClause)

	qr, err := client.Query(ctx, cypher, flt.params)
	if err != nil {
		if isWRRF {
			return searchEpisodes(ctx, client, ds, selfUID, qVec, "", req, limit)
		}
		return nil, err
	}

	out := make([]Hit, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		convID := asString(r["conv_id"])
		msgID := asString(r["msg_lid"])
		ts := asInt64(r["ts"])
		convTitle := asString(r["conv_title"])
		snippet := asString(r["snippet"])
		timeText := FormatUnixBeijing(ts)
		senderName := ""

		if ds != nil {
			cid, _ := strconv.ParseInt(convID, 10, 64)
			mid, _ := strconv.ParseInt(msgID, 10, 64)
			if ct, sn, snp, tt := ds.LookupSnippet(cid, mid); ct != "" || snp != "" {
				if ct != "" {
					convTitle = ct
				}
				if sn != "" {
					senderName = sn
				}
				if snippet == "" && snp != "" {
					snippet = snp
				}
				if tt != "" {
					timeText = tt
				}
			}
		}

		score := asFloat64(r["score"])
		if isWRRF {
			score = normalizeWRRFScore(score)
		}

		out = append(out, Hit{
			Kind:        "episode",
			Modality:    asString(r["modality"]),
			ID:          asString(r["id"]),
			Score:       score,
			ConvLID:     convID,
			ConvTitle:   convTitle,
			SenderName:  senderName,
			MsgLID:      msgID,
			SendTime:    ts,
			TimeText:    timeText,
			Snippet:     redactSnippet(snippet),
			IsFavorited: asBool(r["fav"]),
			MatchReason: matchReason,
		})
	}
	return out, nil
}

func searchAssets(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	qVec []float64,
	ftQuery string,
	modality string,
	req SearchReq,
	limit int,
) ([]Hit, error) {
	flt := buildNodeFilter("a", req, modality, limit)
	matchHead := "MATCH (a:Asset)"
	if uid := strings.TrimSpace(req.SenderUID); uid != "" {
		matchHead = "MATCH (:Person {uid: $sender_uid})-[:SENT_ASSET]->(a:Asset)"
		flt.params["sender_uid"] = uid
	}

	effectiveFT := ftQuery
	if len(qVec) > 0 {
		effectiveFT = ""
	}
	outerWhere := flt.outerWhere
	if len(qVec) > 0 && effectiveFT == "" && flt.inlineWhere != "" && flt.outerWhere == flt.inlineWhere {
		outerWhere = ""
	}
	searchClause, _, _ := buildSearchClause("a", "asset_vec_idx", "asset_ft_idx", 1.0, 0.0, qVec, effectiveFT, flt.inlineWhere, limit, flt.params)
	if searchClause == "" {
		return nil, nil
	}
	matchReason := "全模态跨媒检索"
	if len(qVec) == 0 {
		matchReason = "文件名/上下文匹配"
	}

	cypher := fmt.Sprintf(`
		%s
		%s
		%s
		RETURN a.asset_id AS id, a.modality AS modality, a.conv_id AS conv_id,
		       a.conv_title AS conv_title, a.sender_uid AS sender_uid, a.sender_name AS sender_name,
		       a.msg_lid AS msg_lid, a.send_time AS ts, a.file_name AS file_name,
		       a.file_ext AS file_ext, a.local_path AS local_path,
		       a.audio_wav_path AS audio_wav_path, a.context_text AS ctx_text,
		       COALESCE(a.is_favorited, false) AS fav, score
		ORDER BY score DESC
		LIMIT $lim
	`, matchHead, outerWhere, searchClause)

	qr, err := client.Query(ctx, cypher, flt.params)
	if err != nil {
		return nil, err
	}

	out := make([]Hit, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		mod := asString(r["modality"])
		localPath := asString(r["local_path"])
		wavPath := asString(r["audio_wav_path"])
		mediaURL := ""
		if ds != nil {
			if mod == "audio" && wavPath != "" {
				mediaURL = ds.ResolveMediaURL(wavPath)
			} else if localPath != "" {
				mediaURL = ds.ResolveMediaURL(localPath)
			}
		}
		fname := asString(r["file_name"])
		snippet := redactSnippet(asString(r["ctx_text"]))
		if snippet == "" {
			switch mod {
			case "image":
				snippet = "聊天图片 · " + fname
			case "audio":
				snippet = "语音消息（零 ASR 跨模态命中）"
			case "video":
				snippet = "聊天视频（音视频联合命中） · " + fname
			default:
				snippet = fname
			}
		}
		ts := asInt64(r["ts"])
		id := asString(r["id"])
		out = append(out, Hit{
			Kind:        "asset",
			Modality:    mod,
			ID:          id,
			AssetID:     id,
			Score:       asFloat64(r["score"]),
			ConvLID:     asString(r["conv_id"]),
			ConvTitle:   asString(r["conv_title"]),
			SenderUID:   asString(r["sender_uid"]),
			SenderName:  asString(r["sender_name"]),
			MsgLID:      asString(r["msg_lid"]),
			SendTime:    ts,
			TimeText:    FormatUnixBeijing(ts),
			Snippet:     snippet,
			MediaURL:    mediaURL,
			LocalPath:   localPath,
			FileName:    fname,
			FileExt:     asString(r["file_ext"]),
			IsFavorited: asBool(r["fav"]),
			MatchReason: matchReason,
		})
	}
	return out, nil
}

func searchDocUnits(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	qVec []float64,
	ftQuery string,
	req SearchReq,
	limit int,
) ([]Hit, error) {
	candLim := max(30, limit*4)
	flt := buildNodeFilter("u", req, "", candLim)
	matchHead := "MATCH (u:DocUnit)"
	if uid := strings.TrimSpace(req.SenderUID); uid != "" {
		matchHead = "MATCH (:Person {uid: $sender_uid})-[:SENT_ASSET]->(:Asset)-[:HAS_UNIT]->(u:DocUnit)"
		flt.params["sender_uid"] = uid
	}
	outerWhere := flt.outerWhere
	if len(qVec) > 0 && ftQuery == "" && flt.inlineWhere != "" && flt.outerWhere == flt.inlineWhere {
		outerWhere = ""
	}
	searchClause, isWRRF, _ := buildSearchClause("u", "doc_vec_idx", "doc_ft_idx", 0.70, 0.30, qVec, ftQuery, flt.inlineWhere, candLim, flt.params)
	if searchClause == "" {
		return nil, nil
	}

	cypher := fmt.Sprintf(`
		%s
		%s
		%s
		RETURN u.unit_id AS id, u.asset_id AS asset_id, u.conv_id AS conv_id,
		       u.conv_title AS conv_title, u.sender_uid AS sender_uid, u.sender_name AS sender_name,
		       u.msg_lid AS msg_lid, u.send_time AS ts, u.file_name AS file_name,
		       u.file_ext AS file_ext, u.local_path AS local_path,
		       u.unit_kind AS unit_kind, u.page_num AS page_num, u.snippet AS snippet, score
		ORDER BY score DESC
		LIMIT $lim
	`, matchHead, outerWhere, searchClause)

	qr, err := client.Query(ctx, cypher, flt.params)
	if err != nil {
		if isWRRF {
			return searchDocUnits(ctx, client, ds, qVec, "", req, limit)
		}
		return nil, err
	}

	seenAsset := make(map[string]struct{}, limit)
	out := make([]Hit, 0, limit)
	for _, r := range qr.Rows {
		assetID := asString(r["asset_id"])
		if assetID != "" {
			if _, dup := seenAsset[assetID]; dup {
				continue
			}
			seenAsset[assetID] = struct{}{}
		}
		localPath := asString(r["local_path"])
		mediaURL := ""
		if ds != nil && localPath != "" {
			mediaURL = ds.ResolveMediaURL(localPath)
		}
		unitKind := asString(r["unit_kind"])
		pageNum := asInt(r["page_num"])
		reason := "文档正文混合命中"
		switch unitKind {
		case "visual_page":
			reason = fmt.Sprintf("扫描页视觉命中 · 第 %d 页", pageNum)
		case "embedded_image":
			reason = "文档内嵌图表视觉命中"
		}
		score := asFloat64(r["score"])
		if isWRRF {
			score = normalizeWRRFScore(score)
		}
		ts := asInt64(r["ts"])
		out = append(out, Hit{
			Kind:        "doc_unit",
			Modality:    "file",
			ID:          asString(r["id"]),
			AssetID:     assetID,
			Score:       score,
			ConvLID:     asString(r["conv_id"]),
			ConvTitle:   asString(r["conv_title"]),
			SenderUID:   asString(r["sender_uid"]),
			SenderName:  asString(r["sender_name"]),
			MsgLID:      asString(r["msg_lid"]),
			SendTime:    ts,
			TimeText:    FormatUnixBeijing(ts),
			Snippet:     redactSnippet(asString(r["snippet"])),
			MediaURL:    mediaURL,
			LocalPath:   localPath,
			FileName:    asString(r["file_name"]),
			FileExt:     asString(r["file_ext"]),
			UnitKind:    unitKind,
			PageNum:     pageNum,
			MatchReason: reason,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// isBotExpertRow filters out WeCom system bots (e.g. 微盘 / 成员 11006 / 提醒 / 文件传输助手).
func isBotExpertRow(uid, name, convTitle string, isBot bool) bool {
	if isBot || uid == "" || uid == "11006" {
		return true
	}
	for _, s := range []string{strings.ToLower(name), strings.ToLower(convTitle)} {
		for _, kw := range []string{"微盘", "文件传输助手", "提醒", "小助手", "移动oa", "新版oa", "企业邮箱", "智能客服", "健康上报", "微信团队"} {
			if strings.Contains(s, kw) {
				return true
			}
		}
	}
	return false
}

// findTopicExperts executes concurrent 3-modality recall across Episode (`ep_vec_idx`),
// DocUnit (`doc_vec_idx`), and Asset (`asset_vec_idx`) with empirically calibrated guardrails:
//   1. Bot & system conversation exclusion (blocks 微盘/11006 noise)
//   2. Relevance floor on DocUnit & Asset (`s >= max(0.82, top1 - 0.05)` in RelateDB score)
//   3. Per-person stem/MD5 dedup so re-uploading drafts doesn't inflate score linearly
//   4. Role classification splitting `output` (产出型) / `dual` (双核型) / `discuss` (推进型)
func findTopicExperts(
	ctx context.Context,
	client *relateClient,
	embedder *embedClient,
	selfUID string,
	topic string,
	year string,
	limit int,
) (ExpertResp, error) {
	return findTopicExpertsWithVec(ctx, client, embedder, nil, selfUID, topic, year, limit)
}

func findTopicExpertsWithVec(
	ctx context.Context,
	client *relateClient,
	embedder *embedClient,
	precomputedVec []float64,
	selfUID string,
	topic string,
	year string,
	limit int,
) (ExpertResp, error) {
	t0 := time.Now()
	topic = strings.TrimSpace(topic)
	year = strings.TrimSpace(year)
	if client == nil {
		return ExpertResp{}, errors.New("知识图谱引擎未启动")
	}
	if topic == "" {
		return ExpertResp{Topic: topic, Year: year, Experts: []TopicExpert{}}, nil
	}
	if limit <= 0 || limit > 30 {
		limit = 10
	}

	qVec := precomputedVec
	if len(qVec) == 0 && embedder != nil {
		if v, eerr := embedder.EmbedText(ctx, topic); eerr == nil && len(v) > 0 {
			qVec = v
		}
	}
	ftQuery := ""
	if len(qVec) == 0 {
		ftQuery = buildFulltextQuery(topic)
		if ftQuery == "" {
			return ExpertResp{Topic: topic, Year: year, Experts: []TopicExpert{}, ElapsedMs: time.Since(t0).Milliseconds()}, nil
		}
	}

	var (
		wg        sync.WaitGroup
		epQR      *queryResult
		docQR     *queryResult
		assetQR   *queryResult
		epErr     error
	)

	makeParams := func(extra map[string]any) map[string]any {
		p := map[string]any{}
		if len(qVec) > 0 {
			p["qv"] = qVec
		} else {
			p["ft"] = ftQuery
		}
		if year != "" {
			p["year"] = year
		}
		for k, v := range extra {
			p[k] = v
		}
		return p
	}

	yearClause := func(alias string) string {
		if year == "" {
			return ""
		}
		return "WHERE " + alias + ".ym STARTS WITH $year"
	}

	// Branch 1: Episodes (discussion & coordination signals)
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := "SEARCH e IN (VECTOR INDEX ep_vec_idx FOR $qv LIMIT 60) SCORE AS score"
		if len(qVec) == 0 {
			sc = "SEARCH e IN (FULLTEXT INDEX ep_ft_idx FOR $ft LIMIT 60) SCORE AS score"
		}
		cypher := fmt.Sprintf(`
			MATCH (e:Episode)
			%s
			%s
			WITH e, score
			OPTIONAL MATCH (e)-[:IN_CONVERSATION]->(c:Conversation)
			WHERE NOT COALESCE(c.is_bot, false) AND COALESCE(c.category, 'group') IN ['dm', 'group']
			MATCH (p:Person)-[part:PARTICIPATED_IN]->(e)
			RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept,
			       COALESCE(p.l2_dept, '') AS l2_dept, COALESCE(p.job, '') AS job,
			       e.ep_id AS ep_id, e.conv_id AS conv_id, e.conv_title AS conv_title,
			       e.first_msg_lid AS msg_lid, e.end_ts AS ts, e.snippet AS snippet,
			       COALESCE(part.msg_count, 1) AS msg_cnt, COALESCE(c.is_bot, false) AS is_bot, score
			ORDER BY score DESC
			LIMIT 240
		`, yearClause("e"), sc)
		epQR, epErr = client.Query(ctx, cypher, makeParams(nil))
	}()

	// Branch 2: DocUnits (authored / shared substantive document chunks & PDF visual pages)
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := "SEARCH u IN (VECTOR INDEX doc_vec_idx FOR $qv LIMIT 80) SCORE AS score"
		if len(qVec) == 0 {
			sc = "SEARCH u IN (FULLTEXT INDEX doc_ft_idx FOR $ft LIMIT 80) SCORE AS score"
		}
		cypher := fmt.Sprintf(`
			MATCH (u:DocUnit)
			%s
			%s
			WITH u, score
			OPTIONAL MATCH (a:Asset {asset_id: u.asset_id})
			OPTIONAL MATCH (p:Person {uid: u.sender_uid})
			OPTIONAL MATCH (c:Conversation {conv_id: u.conv_id})
			RETURN u.sender_uid AS uid, COALESCE(p.name, u.sender_name, '') AS name,
			       COALESCE(p.dept, '') AS dept, COALESCE(p.l2_dept, '') AS l2_dept, COALESCE(p.job, '') AS job,
			       u.asset_id AS asset_id, COALESCE(a.stem, '') AS stem, COALESCE(a.md5, '') AS md5,
			       u.file_name AS file_name, u.conv_id AS conv_id, u.conv_title AS conv_title,
			       u.msg_lid AS msg_lid, u.send_time AS ts, u.unit_kind AS unit_kind,
			       u.page_num AS page_num, COALESCE(c.is_bot, false) AS is_bot, score
			ORDER BY score DESC
			LIMIT 80
		`, yearClause("u"), sc)
		docQR, _ = client.Query(ctx, cypher, makeParams(nil))
	}()

	// Branch 3: Multimodal Assets (images / audio / video / files)
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := "SEARCH a IN (VECTOR INDEX asset_vec_idx FOR $qv LIMIT 60) SCORE AS score"
		if len(qVec) == 0 {
			sc = "SEARCH a IN (FULLTEXT INDEX asset_ft_idx FOR $ft LIMIT 60) SCORE AS score"
		}
		cypher := fmt.Sprintf(`
			MATCH (a:Asset)
			%s
			%s
			WITH a, score
			OPTIONAL MATCH (p:Person {uid: a.sender_uid})
			OPTIONAL MATCH (c:Conversation {conv_id: a.conv_id})
			RETURN a.sender_uid AS uid, COALESCE(p.name, a.sender_name, '') AS name,
			       COALESCE(p.dept, '') AS dept, COALESCE(p.l2_dept, '') AS l2_dept, COALESCE(p.job, '') AS job,
			       a.asset_id AS asset_id, a.modality AS modality, COALESCE(a.stem, '') AS stem,
			       COALESCE(a.md5, '') AS md5, a.file_name AS file_name, a.conv_id AS conv_id,
			       a.conv_title AS conv_title, a.msg_lid AS msg_lid, a.send_time AS ts,
			       COALESCE(c.is_bot, false) AS is_bot, score
			ORDER BY score DESC
			LIMIT 60
		`, yearClause("a"), sc)
		assetQR, _ = client.Query(ctx, cypher, makeParams(nil))
	}()

	wg.Wait()
	if epErr != nil && docQR == nil && assetQR == nil {
		return ExpertResp{}, epErr
	}

	type docAgg struct {
		fileName  string
		convTitle string
		convID    string
		msgLID    string
		ts        int64
		maxScore  float64
		unitCount int
	}
	type personAcc struct {
		uid          string
		name         string
		dept         string
		l2Dept       string
		job          string
		epSeen       map[string]struct{}
		docByKey     map[string]*docAgg // dedup by stem or md5 or asset_id
		assetSeen    map[string]struct{}
		convFreq     map[string]int
		discussScore float64
		outputScore  float64
		docUnitHits  int
		evidence     []ExpertEvidence
	}
	people := make(map[string]*personAcc)
	getOrNew := func(uid, name, dept, l2, job string) *personAcc {
		acc, ok := people[uid]
		if !ok {
			acc = &personAcc{
				uid:       uid,
				name:      name,
				dept:      dept,
				l2Dept:    l2,
				job:       job,
				epSeen:    make(map[string]struct{}),
				docByKey:  make(map[string]*docAgg),
				assetSeen: make(map[string]struct{}),
				convFreq:  make(map[string]int),
			}
			people[uid] = acc
		}
		if acc.name == "" && name != "" {
			acc.name = name
		}
		if acc.dept == "" && dept != "" {
			acc.dept = dept
		}
		if acc.l2Dept == "" && l2 != "" {
			acc.l2Dept = l2
		}
		if acc.job == "" && job != "" {
			acc.job = job
		}
		return acc
	}

	// Process Episode rows
	if epQR != nil {
		for _, r := range epQR.Rows {
			uid := asString(r["uid"])
			name := asString(r["name"])
			convTitle := asString(r["conv_title"])
			if isBotExpertRow(uid, name, convTitle, asBool(r["is_bot"])) {
				continue
			}
			epID := asString(r["ep_id"])
			acc := getOrNew(uid, name, asString(r["dept"]), asString(r["l2_dept"]), asString(r["job"]))
			if _, dup := acc.epSeen[epID]; dup {
				continue
			}
			acc.epSeen[epID] = struct{}{}
			if convTitle != "" {
				acc.convFreq[convTitle]++
			}
			s := asFloat64(r["score"])
			if len(qVec) == 0 {
				s = normalizeWRRFScore(s)
			}
			msgCnt := min(10, max(1, asInt(r["msg_cnt"])))
			acc.discussScore += s * (1.0 + math.Log2(1.0+float64(msgCnt))*0.25)
			if len(acc.evidence) < 6 {
				acc.evidence = append(acc.evidence, ExpertEvidence{
					Kind:      "episode",
					Title:     truncateRunes(redactSnippet(asString(r["snippet"])), 72),
					ConvTitle: convTitle,
					ConvLID:   asString(r["conv_id"]),
					MsgLID:    asString(r["msg_lid"]),
					TimeText:  FormatUnixBeijing(asInt64(r["ts"])),
					Score:     math.Round(s*1000) / 1000,
				})
			}
		}
	}

	// Process DocUnit rows with Track B relevance floor: s >= max(0.82, top1 - 0.05)
	if docQR != nil && len(docQR.Rows) > 0 {
		topDocScore := asFloat64(docQR.Rows[0]["score"])
		docFloor := 0.0
		if len(qVec) > 0 {
			docFloor = math.Max(0.82, topDocScore-0.05)
		}
		for _, r := range docQR.Rows {
			s := asFloat64(r["score"])
			if len(qVec) > 0 && s < docFloor {
				continue
			}
			uid := asString(r["uid"])
			name := asString(r["name"])
			convTitle := asString(r["conv_title"])
			if isBotExpertRow(uid, name, convTitle, asBool(r["is_bot"])) {
				continue
			}
			acc := getOrNew(uid, name, asString(r["dept"]), asString(r["l2_dept"]), asString(r["job"]))
			acc.docUnitHits++
			if convTitle != "" {
				acc.convFreq[convTitle]++
			}
			// Dedup per person by normalized stem (collapsing V1/V2 drafts) -> md5 -> asset_id
			dedupKey := strings.TrimSpace(asString(r["stem"]))
			if dedupKey == "" {
				dedupKey = strings.TrimSpace(asString(r["md5"]))
			}
			if dedupKey == "" {
				dedupKey = asString(r["asset_id"])
			}
			da, exists := acc.docByKey[dedupKey]
			if !exists {
				da = &docAgg{
					fileName:  asString(r["file_name"]),
					convTitle: convTitle,
					convID:    asString(r["conv_id"]),
					msgLID:    asString(r["msg_lid"]),
					ts:        asInt64(r["ts"]),
					maxScore:  s,
				}
				acc.docByKey[dedupKey] = da
			} else if s > da.maxScore {
				da.maxScore = s
				da.fileName = asString(r["file_name"])
				da.convTitle = convTitle
				da.convID = asString(r["conv_id"])
				da.msgLID = asString(r["msg_lid"])
				da.ts = asInt64(r["ts"])
			}
			da.unitCount++
		}
	}

	// Process Asset rows (multimodal images/audio/video/unindexed files) with relevance floor
	if assetQR != nil && len(assetQR.Rows) > 0 {
		topAssetScore := asFloat64(assetQR.Rows[0]["score"])
		assetFloor := 0.0
		if len(qVec) > 0 {
			assetFloor = math.Max(0.80, topAssetScore-0.06)
		}
		for _, r := range assetQR.Rows {
			s := asFloat64(r["score"])
			if len(qVec) > 0 && s < assetFloor {
				continue
			}
			uid := asString(r["uid"])
			name := asString(r["name"])
			convTitle := asString(r["conv_title"])
			if isBotExpertRow(uid, name, convTitle, asBool(r["is_bot"])) {
				continue
			}
			assetID := asString(r["asset_id"])
			mod := asString(r["modality"])
			acc := getOrNew(uid, name, asString(r["dept"]), asString(r["l2_dept"]), asString(r["job"]))
			dedupKey := strings.TrimSpace(asString(r["stem"]))
			if dedupKey == "" {
				dedupKey = strings.TrimSpace(asString(r["md5"]))
			}
			if dedupKey == "" {
				dedupKey = assetID
			}
			if _, dupDoc := acc.docByKey[dedupKey]; dupDoc {
				continue // already richly counted via DocUnit
			}
			if _, dupAst := acc.assetSeen[dedupKey]; dupAst {
				continue
			}
			acc.assetSeen[dedupKey] = struct{}{}
			weight := 0.75
			if mod == "image" || mod == "audio" || mod == "video" {
				weight = 0.90
			}
			acc.outputScore += s * weight
			if convTitle != "" {
				acc.convFreq[convTitle]++
			}
			if len(acc.evidence) < 6 {
				title := asString(r["file_name"])
				if title == "" {
					title = "[" + mod + "资产]"
				}
				acc.evidence = append(acc.evidence, ExpertEvidence{
					Kind:      "asset",
					Title:     truncateRunes(title, 72),
					ConvTitle: convTitle,
					ConvLID:   asString(r["conv_id"]),
					MsgLID:    asString(r["msg_lid"]),
					TimeText:  FormatUnixBeijing(asInt64(r["ts"])),
					Score:     math.Round(s*1000) / 1000,
				})
			}
		}
	}

	// Finalize per-person scores (doc_weight = 1.6 with log-damped unit depth)
	const docWeight = 1.6
	allExperts := make([]TopicExpert, 0, len(people))
	for _, acc := range people {
		// Fold deduplicated docs into outputScore + prioritized doc evidence
		docsList := make([]*docAgg, 0, len(acc.docByKey))
		for _, da := range acc.docByKey {
			docsList = append(docsList, da)
			acc.outputScore += da.maxScore * docWeight * (1.0 + math.Log2(1.0+float64(da.unitCount))*0.20)
		}
		sort.Slice(docsList, func(i, j int) bool { return docsList[i].maxScore > docsList[j].maxScore })

		ev := make([]ExpertEvidence, 0, 3)
		for i := 0; i < len(docsList) && len(ev) < 2; i++ {
			da := docsList[i]
			ev = append(ev, ExpertEvidence{
				Kind:      "doc",
				Title:     truncateRunes(da.fileName, 72),
				ConvTitle: da.convTitle,
				ConvLID:   da.convID,
				MsgLID:    da.msgLID,
				TimeText:  FormatUnixBeijing(da.ts),
				Score:     math.Round(da.maxScore*1000) / 1000,
			})
		}
		for _, e := range acc.evidence {
			if len(ev) >= 3 {
				break
			}
			ev = append(ev, e)
		}

		totalScore := acc.discussScore + acc.outputScore
		if totalScore <= 0 {
			continue
		}

		role := "discuss"
		roleLabel := "推进型 · 讨论协调"
		outRatio := acc.outputScore / totalScore
		switch {
		case acc.outputScore > 0 && (outRatio >= 0.62 || len(acc.epSeen) == 0):
			role = "output"
			roleLabel = "产出型 · 文档资料"
		case acc.outputScore > 0 && acc.discussScore > 0 && outRatio >= 0.25:
			role = "dual"
			roleLabel = "双核型 · 讨论+产出"
		}

		topConv := ""
		topConvN := 0
		for ct, n := range acc.convFreq {
			if n > topConvN || (n == topConvN && ct < topConv) {
				topConvN = n
				topConv = ct
			}
		}
		sampleConv, sampleMsg := "", ""
		if len(ev) > 0 {
			sampleConv = ev[0].ConvLID
			sampleMsg = ev[0].MsgLID
		}

		allExperts = append(allExperts, TopicExpert{
			UID:          acc.uid,
			Name:         acc.name,
			Dept:         acc.dept,
			L2Dept:       firstNonEmpty(acc.l2Dept, acc.dept),
			Job:          acc.job,
			Role:         role,
			RoleLabel:    roleLabel,
			EpisodeHits:  len(acc.epSeen),
			DocHits:      len(acc.docByKey),
			DocUnitHits:  acc.docUnitHits,
			AssetHits:    len(acc.docByKey) + len(acc.assetSeen),
			DiscussScore: math.Round(acc.discussScore*100) / 100,
			OutputScore:  math.Round(acc.outputScore*100) / 100,
			Score:        math.Round(totalScore*100) / 100,
			TopConvTitle: topConv,
			SampleMsgID:  sampleMsg,
			SampleConvID: sampleConv,
			Evidence:     ev,
		})
	}

	// Prefer colleagues over self when peers exist (avoid trivial self-dominance in expert discovery).
	experts := allExperts
	if selfUID != "" {
		peers := make([]TopicExpert, 0, len(allExperts))
		for _, ex := range allExperts {
			if ex.UID != selfUID {
				peers = append(peers, ex)
			}
		}
		if len(peers) > 0 {
			experts = peers
		}
	}

	sort.Slice(experts, func(i, j int) bool {
		if experts[i].Score != experts[j].Score {
			return experts[i].Score > experts[j].Score
		}
		if experts[i].DocHits != experts[j].DocHits {
			return experts[i].DocHits > experts[j].DocHits
		}
		return experts[i].UID < experts[j].UID
	})
	if len(experts) > limit {
		experts = experts[:limit]
	}

	return ExpertResp{
		Topic:     topic,
		Year:      year,
		Experts:   experts,
		ElapsedMs: time.Since(t0).Milliseconds(),
	}, nil
}

// normalizeWRRFScore rescales RelateDB's k=60 WRRF score (theoretical top ≈ 1/61 ≈ 0.01639)
// into [0, 1] so WRRF hits merge fairly alongside pure vector cosine hits (0..1).
func normalizeWRRFScore(raw float64) float64 {
	if raw <= 0 {
		return 0
	}
	scaled := raw * 61.0
	if scaled > 1.0 {
		return 1.0
	}
	return scaled
}

func decodeBase64Payload(s string) ([]byte, error) {
	if idx := strings.Index(s, ","); idx >= 0 && strings.HasPrefix(strings.ToLower(s[:idx]), "data:") {
		s = s[idx+1:]
	}
	s = strings.TrimSpace(s)
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil {
		return raw, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func loadEgoConvIDs(ctx context.Context, client *relateClient, selfUID string) map[string]struct{} {
	convs := make(map[string]struct{})
	if client == nil || selfUID == "" {
		return convs
	}
	if qr, err := client.Query(ctx, `
		MATCH (:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)
		RETURN DISTINCT e.conv_id AS cid
	`, map[string]any{"suid": selfUID}); err == nil && qr != nil {
		for _, r := range qr.Rows {
			if cid := asString(r["cid"]); cid != "" {
				convs[cid] = struct{}{}
			}
		}
	}
	return convs
}

func filterEgoHits(hits []Hit, selfUID string, egoConvs map[string]struct{}, limit int) []Hit {
	if len(hits) == 0 || selfUID == "" {
		return hits
	}
	out := make([]Hit, 0, min(len(hits), max(1, limit)))
	for _, h := range hits {
		if h.SenderUID == selfUID {
			out = append(out, h)
		} else if _, ok := egoConvs[h.ConvLID]; ok {
			out = append(out, h)
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}
