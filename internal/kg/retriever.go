package kg

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// cypherFilter centralizes common conversation / year / modality WHERE predicates across Episode, Asset, and DocUnit queries.
type cypherFilter struct {
	where  string
	params map[string]any
}

func buildNodeFilter(alias string, req SearchReq, modality string, limit int) cypherFilter {
	params := map[string]any{"lim": limit}
	var clauses []string
	if modality != "" && modality != "all" {
		clauses = append(clauses, alias+".modality = $mod")
		params["mod"] = modality
	}
	if cid := strings.TrimSpace(req.ConvLID); cid != "" {
		clauses = append(clauses, alias+".conv_id = $conv_id")
		params["conv_id"] = cid
	}
	if yr := strings.TrimSpace(req.Year); yr != "" {
		clauses = append(clauses, alias+".ym STARTS WITH $year")
		params["year"] = yr
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	return cypherFilter{where: where, params: params}
}

// search executes unified 5-modality vector, fulltext, or graph-constrained hybrid WRRF search.
func search(ctx context.Context, client *relateClient, embedder *embedClient, ds DataSource, req SearchReq) (SearchResult, error) {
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

	hits := make([]Hit, 0)

	if modality == "all" || modality == "episode" {
		epLimit := limit
		if modality == "all" {
			epLimit = max(12, limit/2+4)
		}
		epHits, err := searchEpisodes(ctx, client, ds, qVec, ftQuery, req, epLimit)
		if err != nil {
			return SearchResult{}, err
		}
		hits = append(hits, epHits...)
	}

	seenDocAssets := make(map[string]struct{})
	if modality == "all" || modality == "file" {
		docLimit := limit
		if modality == "all" {
			docLimit = max(8, limit/3+2)
		}
		docHits, err := searchDocUnits(ctx, client, ds, qVec, ftQuery, req, docLimit)
		if err != nil && fallbackNote == "" {
			fallbackNote = "文档切片索引暂不可用，已回退到文件级匹配"
		}
		for _, dh := range docHits {
			hits = append(hits, dh)
			if dh.AssetID != "" {
				seenDocAssets[dh.AssetID] = struct{}{}
			}
		}
	}

	if modality == "all" || modality == "image" || modality == "audio" || modality == "video" || modality == "file" {
		assetLimit := limit
		if modality == "all" {
			assetLimit = max(12, limit/2+4)
		}
		assetHits, err := searchAssets(ctx, client, ds, qVec, ftQuery, modality, req, assetLimit)
		if err != nil {
			return SearchResult{}, err
		}
		for _, ah := range assetHits {
			if ah.Modality == "file" {
				if _, alreadyRich := seenDocAssets[ah.ID]; alreadyRich {
					continue
				}
			}
			hits = append(hits, ah)
		}
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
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

// buildSearchClause builds a RelateDB v1.7.1 SEARCH clause for WRRF hybrid, vector-only, or fulltext-only queries.
func buildSearchClause(alias, vecIdx, ftIdx string, vecWeight, ftWeight float64, qVec []float64, ftQuery string, candLim int, params map[string]any) (clause string, isWRRF bool, reason string) {
	switch {
	case len(qVec) > 0 && ftQuery != "" && ftIdx != "":
		params["qv"] = qVec
		params["ft"] = ftQuery
		params["cand"] = candLim
		return fmt.Sprintf(`SEARCH %s IN (
			COMBINE (
				VECTOR INDEX %s FOR $qv LIMIT $cand WEIGHT %.2f,
				FULLTEXT INDEX %s FOR $ft LIMIT $cand WEIGHT %.2f
			) USING WRRF
		) SCORE AS score`, alias, vecIdx, vecWeight, ftIdx, ftWeight), true, "混合检索 (向量 + 全文 WRRF)"
	case len(qVec) > 0:
		params["qv"] = qVec
		return fmt.Sprintf("SEARCH %s IN (VECTOR INDEX %s FOR $qv LIMIT $lim) SCORE AS score", alias, vecIdx), false, "语义向量匹配"
	case ftQuery != "" && ftIdx != "":
		params["ft"] = ftQuery
		return fmt.Sprintf("SEARCH %s IN (FULLTEXT INDEX %s FOR $ft LIMIT $lim) SCORE AS score", alias, ftIdx), false, "全文关键词匹配"
	default:
		return "", false, ""
	}
}

func searchEpisodes(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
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
	}
	searchClause, isWRRF, matchReason := buildSearchClause("e", "ep_vec_idx", "ep_ft_idx", 0.65, 0.35, qVec, ftQuery, max(30, limit*3), flt.params)
	if searchClause == "" {
		return nil, nil
	}

	cypher := fmt.Sprintf(`
		%s
		%s
		%s
		RETURN e.ep_id AS id, e.conv_id AS conv_id, e.conv_title AS conv_title,
		       e.modality AS modality, e.first_msg_lid AS msg_lid, e.end_ts AS ts,
		       e.snippet AS snippet, score
		ORDER BY score DESC
		LIMIT $lim
	`, matchHead, flt.where, searchClause)

	qr, err := client.Query(ctx, cypher, flt.params)
	if err != nil {
		if isWRRF {
			return searchEpisodes(ctx, client, ds, qVec, "", req, limit)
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
			Snippet:     snippet,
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

	// Assets prefer pure multimodal vector search when query embedding exists, falling back to fulltext only when offline.
	effectiveFT := ftQuery
	if len(qVec) > 0 {
		effectiveFT = ""
	}
	searchClause, _, _ := buildSearchClause("a", "asset_vec_idx", "asset_ft_idx", 1.0, 0.0, qVec, effectiveFT, limit, flt.params)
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
		       a.audio_wav_path AS audio_wav_path, a.context_text AS ctx_text, score
		ORDER BY score DESC
		LIMIT $lim
	`, matchHead, flt.where, searchClause)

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
		snippet := asString(r["ctx_text"])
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
	searchClause, isWRRF, _ := buildSearchClause("u", "doc_vec_idx", "doc_ft_idx", 0.70, 0.30, qVec, ftQuery, candLim, flt.params)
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
	`, matchHead, flt.where, searchClause)

	qr, err := client.Query(ctx, cypher, flt.params)
	if err != nil {
		if isWRRF {
			return searchDocUnits(ctx, client, ds, qVec, "", req, limit)
		}
		return nil, err
	}

	// Deduplicate by asset_id keeping the highest-scoring unit (best page/chart/paragraph) per document.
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
			Snippet:     asString(r["snippet"]),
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

// queryInsights runs SNA collaboration pairs, cross-group bridges, MD5 propagation, and version lineage queries.
func queryInsights(ctx context.Context, client *relateClient) (InsightsResp, error) {
	t0 := time.Now()
	if client == nil {
		return InsightsResp{}, errors.New("知识图谱引擎未启动")
	}
	resp := InsightsResp{
		TopPairs:          []CollabPair{},
		Bridges:           []BridgePerson{},
		AssetPropagations: []AssetPropagation{},
		VersionLineages:   []VersionLineage{},
	}

	qrPairs, err := client.Query(ctx, `
		MATCH (p1:Person)-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(p2:Person)
		WHERE p1.uid < p2.uid AND e.participant_count <= 15
		WITH p1, p2, count(DISTINCT e) AS shared_eps
		WHERE shared_eps >= 2
		OPTIONAL MATCH (p1)-[m:MENTIONED]-(p2)
		WITH p1, p2, shared_eps, count(DISTINCT m) AS mentions
		OPTIONAL MATCH (p1)-[r:REPLIED_TO]-(p2)
		WITH p1, p2, shared_eps, mentions, count(DISTINCT r) AS replies
		RETURN p1.uid AS uid1, p1.name AS name1, p2.uid AS uid2, p2.name AS name2,
		       shared_eps, mentions, replies,
		       (shared_eps * 2 + mentions * 3 + replies * 4) AS score
		ORDER BY score DESC
		LIMIT 15
	`, nil)
	if err != nil {
		return resp, fmt.Errorf("查询协作关系失败: %w", err)
	}
	for _, r := range qrPairs.Rows {
		resp.TopPairs = append(resp.TopPairs, CollabPair{
			UID1:           asString(r["uid1"]),
			Name1:          asString(r["name1"]),
			UID2:           asString(r["uid2"]),
			Name2:          asString(r["name2"]),
			SharedEpisodes: asInt(r["shared_eps"]),
			Mentions:       asInt(r["mentions"]),
			Replies:        asInt(r["replies"]),
			Score:          asInt(r["score"]),
		})
	}

	qr, err := client.Query(ctx, `
		MATCH (p:Person)-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation)
		WITH p, count(DISTINCT c) AS conv_cnt, count(DISTINCT e) AS ep_cnt
		WHERE conv_cnt >= 2
		OPTIONAL MATCH (p)-[:SENT_ASSET]->(a:Asset)
		WITH p, conv_cnt, ep_cnt, count(DISTINCT a) AS asset_cnt
		OPTIONAL MATCH ()-[m:MENTIONED]->(p)
		WITH p, conv_cnt, ep_cnt, asset_cnt, count(DISTINCT m) AS mentioned_cnt
		RETURN p.uid AS uid, p.name AS name, p.dept AS dept,
		       conv_cnt, ep_cnt, asset_cnt, mentioned_cnt
		ORDER BY conv_cnt DESC, ep_cnt DESC
		LIMIT 15
	`, nil)
	if err != nil {
		return InsightsResp{}, fmt.Errorf("查询跨群枢纽失败: %w", err)
	}
	for _, r := range qr.Rows {
		resp.Bridges = append(resp.Bridges, BridgePerson{
			UID:          asString(r["uid"]),
			Name:         asString(r["name"]),
			Dept:         asString(r["dept"]),
			ConvCount:    asInt(r["conv_cnt"]),
			EpisodeCount: asInt(r["ep_cnt"]),
			AssetCount:   asInt(r["asset_cnt"]),
			MentionedCnt: asInt(r["mentioned_cnt"]),
		})
	}

	qr, err = client.Query(ctx, `
		MATCH (a:Asset)
		WHERE a.md5 <> ''
		WITH a.md5 AS md5, a ORDER BY a.send_time ASC
		WITH md5,
		     collect(a) AS items,
		     collect(DISTINCT a.conv_title) AS convs,
		     count(a) AS share_cnt
		WHERE size(convs) >= 2
		RETURN md5,
		       items[0].file_name AS file_name,
		       items[0].modality AS modality,
		       size(convs) AS conv_cnt,
		       share_cnt,
		       convs[0] AS origin_conv,
		       convs[1..] AS target_convs,
		       items[0].send_time AS first_ts,
		       items[size(items)-1].send_time AS last_ts,
		       items[0].msg_lid AS sample_msg,
		       items[0].conv_id AS sample_conv
		ORDER BY conv_cnt DESC, share_cnt DESC
		LIMIT 12
	`, nil)
	if err != nil {
		return InsightsResp{}, fmt.Errorf("查询文件传播链路失败: %w", err)
	}
	for _, r := range qr.Rows {
		resp.AssetPropagations = append(resp.AssetPropagations, AssetPropagation{
			MD5:         asString(r["md5"]),
			FileName:    asString(r["file_name"]),
			Modality:    asString(r["modality"]),
			ConvCount:   asInt(r["conv_cnt"]),
			ShareCount:  asInt(r["share_cnt"]),
			OriginConv:  asString(r["origin_conv"]),
			TargetConvs: asStringSlice(r["target_convs"]),
			FirstTime:   FormatUnixBeijing(asInt64(r["first_ts"])),
			LastTime:    FormatUnixBeijing(asInt64(r["last_ts"])),
			SampleMsgID: asString(r["sample_msg"]),
			SampleConv:  asString(r["sample_conv"]),
		})
	}

	qr, err = client.Query(ctx, `
		MATCH (a:Asset)
		WHERE a.modality = 'file' AND a.stem <> ''
		WITH a.stem AS stem, a.file_ext AS ext, a ORDER BY a.send_time ASC
		WITH stem, ext,
		     collect(DISTINCT a.file_name) AS files,
		     collect(DISTINCT a.conv_id) AS convs,
		     min(a.send_time) AS first_ts,
		     max(a.send_time) AS last_ts,
		     collect(a) AS items
		WHERE size(files) >= 2
		RETURN stem, ext, size(files) AS ver_cnt, size(convs) AS conv_cnt,
		       files[0..8] AS files, first_ts, last_ts,
		       items[size(items)-1].msg_lid AS latest_msg,
		       items[size(items)-1].conv_id AS latest_conv
		ORDER BY ver_cnt DESC, last_ts DESC
		LIMIT 12
	`, nil)
	if err != nil {
		return InsightsResp{}, fmt.Errorf("查询文档版本谱系失败: %w", err)
	}
	for _, r := range qr.Rows {
		resp.VersionLineages = append(resp.VersionLineages, VersionLineage{
			Stem:         asString(r["stem"]),
			FileExt:      asString(r["ext"]),
			VersionCount: asInt(r["ver_cnt"]),
			ConvCount:    asInt(r["conv_cnt"]),
			Files:        asStringSlice(r["files"]),
			FirstTime:    FormatUnixBeijing(asInt64(r["first_ts"])),
			LastTime:     FormatUnixBeijing(asInt64(r["last_ts"])),
			LatestMsgID:  asString(r["latest_msg"]),
			LatestConvID: asString(r["latest_conv"]),
		})
	}

	resp.ElapsedMs = time.Since(t0).Milliseconds()
	return resp, nil
}

const expertCypherTemplate = `
	MATCH (e:Episode)
	%s
	WITH e, score
	MATCH (p:Person)-[part:PARTICIPATED_IN]->(e)
	WITH p,
	     collect(e) AS eps,
	     count(DISTINCT e) AS ep_hits,
	     sum(score * (1.0 + coalesce(part.msg_count, 1) * 0.15)) AS raw_score,
	     collect(e.conv_title)[0] AS top_conv,
	     collect(e.first_msg_lid)[0] AS sample_msg,
	     collect(e.conv_id)[0] AS sample_conv
	UNWIND eps AS ep
	OPTIONAL MATCH (ep)-[:SHARED_ASSET]->(a:Asset)<-[:SENT_ASSET]-(p)
	WITH p, ep_hits, raw_score, top_conv, sample_msg, sample_conv, count(DISTINCT a) AS asset_hits
	RETURN p.uid AS uid, p.name AS name, p.dept AS dept,
	       ep_hits, asset_hits,
	       (raw_score + asset_hits * 0.8) AS score,
	       top_conv, sample_msg, sample_conv
	ORDER BY score DESC
	LIMIT $lim
`

// findTopicExperts embeds a topic query and ranks people by semantic episode participation and asset output.
func findTopicExperts(ctx context.Context, client *relateClient, embedder *embedClient, topic string, limit int) (ExpertResp, error) {
	t0 := time.Now()
	topic = strings.TrimSpace(topic)
	if client == nil {
		return ExpertResp{}, errors.New("知识图谱引擎未启动")
	}
	if topic == "" {
		return ExpertResp{Topic: topic, Experts: []TopicExpert{}}, nil
	}
	if limit <= 0 || limit > 30 {
		limit = 10
	}

	var qr *queryResult
	var err error
	if embedder != nil {
		if qVec, eerr := embedder.EmbedText(ctx, topic); eerr == nil && len(qVec) > 0 {
			cypher := fmt.Sprintf(expertCypherTemplate, "SEARCH e IN (VECTOR INDEX ep_vec_idx FOR $qv LIMIT 40) SCORE AS score")
			qr, err = client.Query(ctx, cypher, map[string]any{"qv": qVec, "lim": limit})
			if err != nil && ctx.Err() != nil {
				return ExpertResp{}, err
			}
		}
	}
	if qr == nil {
		ft := buildFulltextQuery(topic)
		if ft == "" {
			if err != nil {
				return ExpertResp{}, err
			}
			return ExpertResp{Topic: topic, Experts: []TopicExpert{}, ElapsedMs: time.Since(t0).Milliseconds()}, nil
		}
		cypher := fmt.Sprintf(expertCypherTemplate, "SEARCH e IN (FULLTEXT INDEX ep_ft_idx FOR $ft LIMIT 40) SCORE AS score")
		qr, err = client.Query(ctx, cypher, map[string]any{"ft": ft, "lim": limit})
	}
	if err != nil {
		return ExpertResp{}, err
	}

	experts := make([]TopicExpert, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		experts = append(experts, TopicExpert{
			UID:          asString(r["uid"]),
			Name:         asString(r["name"]),
			Dept:         asString(r["dept"]),
			EpisodeHits:  asInt(r["ep_hits"]),
			AssetHits:    asInt(r["asset_hits"]),
			Score:        asFloat64(r["score"]),
			TopConvTitle: asString(r["top_conv"]),
			SampleMsgID:  asString(r["sample_msg"]),
			SampleConvID: asString(r["sample_conv"]),
		})
	}

	return ExpertResp{
		Topic:     topic,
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
