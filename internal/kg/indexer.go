package kg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"wememo/internal/docindex"
)

const (
	episodeGapSeconds = 600 // 10 minutes
	fusedGapSeconds   = 120 // ±2 minutes same-sender image+text fusion window
	unwindBatchSize   = 250
	embedTextBatch    = 16
	embedFlushChunk   = 100 // flush encoded vectors to RelateDB every N items for low RAM & cancel-resumability
	embedWorkers      = 4
)

var (
	reNoiseMsg = regexp.MustCompile(`^(\[?(好的|收到|ok|OK|嗯|嗯嗯|好|行|可以|谢谢|感谢|明白|了解|知道了|辛苦了|点赞|鼓掌|表情|图片|语音|视频|撤回)\]?|[0-9+\-!！。，,.？?~～\s]{1,6})$`)
	reVersion  = regexp.MustCompile(`(?i)([\s_\-\.]*(v|ver|version|版本)?[\s_\-\.]*\d+(\.\d+)*|[\s_\-\.]*\(\d+\)|[\s_\-\.]*(修订|终版|最终版|定稿|修改版|草稿|draft|final))$`)
	reDateLead = regexp.MustCompile(`^(20\d{2}[-_.]?\d{2}[-_.]?\d{2}[\s_\-\.]*)`)
)

type builtEpisode struct {
	EpID             string
	ConvID           string
	ConvTitle        string
	Modality         string // "text" | "mixed"
	YM               string
	StartTS          int64
	EndTS            int64
	FirstMsgLID      string
	ParticipantCount int
	MsgCount         int
	Snippet          string
	FullText         string
	LexicalText      string
	FusedImagePath   string
	Participants     map[int64]int
}

type builtAsset struct {
	AssetID      string
	EpID         string
	ConvID       string
	ConvTitle    string
	SenderUID    string
	SenderName   string
	MsgLID       string
	SendTime     int64
	YM           string
	Modality     string // "image" | "audio" | "video" | "file"
	FileName     string
	FileExt      string
	Stem         string
	MD5          string
	LocalPath    string
	AudioWavPath string
	SizeBytes    int64
	ContextText  string
	LexicalText  string
}

type edgeMention struct {
	SrcUID string
	DstUID string
	EpID   string
	TS     int64
}

type edgeReply struct {
	SrcUID string
	DstUID string
	EpID   string
	TS     int64
}

type progressEmitter func(stage, label string, pct, done, total int, detail string)

func runIncrementalSync(
	ctx context.Context,
	client *relateClient,
	embedder *embedClient,
	ds DataSource,
	cfg Config,
	docOpts docindex.Options,
	fullRebuild bool,
	isAuto bool,
	report func(SyncProgress),
) (SyncProgress, bool, error) {
	emit := func(stage, label string, pct, done, total int, detail string) {
		if report != nil {
			report(SyncProgress{
				Running:    true,
				Stage:      stage,
				StageLabel: label,
				Percent:    pct,
				Done:       done,
				Total:      total,
				Detail:     detail,
			})
		}
	}

	if !isAuto {
		emit("scan", "准备图谱结构与增量水位", 2, 0, 0, "检查 RelateDB 索引与同步水位")
	}
	if err := client.EnsureSchema(ctx, cfg.Dimensions); err != nil {
		return SyncProgress{}, false, err
	}
	if fullRebuild {
		// Reset retry flags so previously skipped/failed docs & assets get a fresh pass on full rebuild.
		_, _ = client.Query(ctx, "MATCH (a:Asset) WHERE COALESCE(a.doc_indexed, false) = true OR COALESCE(a.embed_failed, false) = true SET a.doc_indexed = false, a.embed_failed = false", nil)
	}

	var (
		afterLID        int64
		prevCacheDigest string
		prevSyncUnix    int64
	)
	if !fullRebuild {
		if qr, err := client.Query(ctx, "MATCH (m:SyncMeta {key: 'watermark'}) RETURN m.last_lid AS last_lid, m.cache_digest AS cache_digest, m.last_sync_unix AS last_sync_unix", nil); err == nil && len(qr.Rows) > 0 {
			afterLID = asInt64(qr.Rows[0]["last_lid"])
			prevCacheDigest = asString(qr.Rows[0]["cache_digest"])
			prevSyncUnix = asInt64(qr.Rows[0]["last_sync_unix"])
		}
	}

	if !isAuto {
		emit("scan", "扫描企微增量消息与媒体", 8, 0, 0, "从只读镜像读取增量消息、群成员与附件元数据")
	}
	curCacheDigest := ds.MediaCacheFingerprint()
	msgs, members, err := ds.ExportKGDelta(ctx, afterLID)
	if err != nil {
		return SyncProgress{}, false, fmt.Errorf("读取增量消息失败: %w", err)
	}
	if ctx.Err() != nil {
		return SyncProgress{}, false, ctx.Err()
	}

	newlyCachedCount := 0
	if !fullRebuild && afterLID > 0 && (curCacheDigest == "" || curCacheDigest != prevCacheDigest) {
		n, cerr := refreshNewlyCachedAssets(ctx, client, ds, afterLID)
		if cerr != nil {
			return SyncProgress{}, false, cerr
		}
		newlyCachedCount = n
	}

	// Zero-waste fast-path: skip probing/embedding/checkpointing when no new messages,
	// no newly cached local files/images, and no pending unembedded nodes exist.
	if !fullRebuild && len(msgs) == 0 && newlyCachedCount == 0 {
		hasPending, perr := hasPendingVectorOrDocWork(ctx, client, cfg)
		if perr == nil && !hasPending {
			if curCacheDigest != "" && curCacheDigest != prevCacheDigest {
				_, _ = client.Query(ctx, `
					MERGE (m:SyncMeta {key: 'watermark'})
					SET m.cache_digest = $cd
				`, map[string]any{"cd": curCacheDigest})
			}
			syncUnix := prevSyncUnix
			if syncUnix <= 0 {
				syncUnix = time.Now().Unix()
			}
			noOpProg := SyncProgress{
				Running:      false,
				Stage:        "done",
				StageLabel:   "图谱已是最新",
				Percent:      100,
				Detail:       "图谱已是最新，无新增消息或新缓存媒体",
				LastSyncUnix: syncUnix,
				LastSyncText: FormatUnixBeijing(syncUnix),
				LastSyncedID: afterLID,
			}
			if !isAuto && report != nil {
				report(noOpProg)
			}
			return noOpProg, true, nil
		}
	}

	if isAuto {
		emit("scan", "后台定时增量同步", 10, 0, 0, fmt.Sprintf("发现 %d 条新消息 / %d 个新缓存本地文件，开始增量更新", len(msgs), newlyCachedCount))
	}

	maxLID := afterLID
	for _, m := range msgs {
		if m.LID > maxLID {
			maxLID = m.LID
		}
	}

	episodes, assets, mentions, replies := buildEpisodesAndAssets(msgs)
	includeAllMembers := fullRebuild || afterLID == 0
	if err := upsertGraphDelta(ctx, client, msgs, members, episodes, assets, mentions, replies, includeAllMembers, emit); err != nil {
		return SyncProgress{}, false, err
	}

	embedErrNote := ""
	probe := embedder.Probe(ctx)
	if probe.Healthy {
		if note, err := embedPendingEpisodes(ctx, client, embedder, episodes, cfg, emit); err != nil {
			return SyncProgress{}, false, err
		} else if note != "" {
			embedErrNote = note
		}
		if err := embedPendingAssets(ctx, client, embedder, cfg, emit); err != nil {
			return SyncProgress{}, false, err
		}
		if cfg.IndexDocs {
			if err := indexPendingDocuments(ctx, client, embedder, cfg, docOpts, emit); err != nil {
				return SyncProgress{}, false, err
			}
		}
	} else {
		embedErrNote = "向量服务暂不可达，本次仅完成了结构图谱与全文索引同步"
		if probe.Error != "" {
			embedErrNote += " (" + probe.Error + ")"
		}
	}

	nowUnix := time.Now().Unix()
	emit("checkpoint", "持久化图谱快照", 96, 1, 1, "写入增量水位并执行 RelateDB Checkpoint")
	if _, err := client.Query(ctx, `
		MERGE (m:SyncMeta {key: 'watermark'})
		SET m.last_lid = $lid, m.last_sync_unix = $ts, m.cache_digest = $cd
	`, map[string]any{"lid": maxLID, "ts": nowUnix, "cd": curCacheDigest}); err != nil {
		return SyncProgress{}, false, err
	}
	_ = client.Checkpoint(ctx)

	detail := fmt.Sprintf("同步完成：新增 %d 条消息 → %d 对话段 / %d 媒体资产", len(msgs), len(episodes), len(assets))
	if newlyCachedCount > 0 {
		detail += fmt.Sprintf("；新发现 %d 个本地缓存图片/文件已纳入向量化", newlyCachedCount)
	}
	if embedErrNote != "" {
		detail += "；" + embedErrNote
	}
	finalProg := SyncProgress{
		Running:      false,
		Stage:        "done",
		StageLabel:   "图谱同步完成",
		Percent:      100,
		Done:         len(episodes) + len(assets) + newlyCachedCount,
		Total:        len(episodes) + len(assets) + newlyCachedCount,
		Detail:       detail,
		LastSyncUnix: nowUnix,
		LastSyncText: FormatUnixBeijing(nowUnix),
		LastSyncedID: maxLID,
	}
	if report != nil {
		report(finalProg)
	}
	return finalProg, false, nil
}

func allowedAssetModalities(cfg Config) []string {
	mods := []string{"file"}
	if cfg.IndexImages {
		mods = append(mods, "image")
	}
	if cfg.IndexAudio {
		mods = append(mods, "audio")
	}
	if cfg.IndexVideo {
		mods = append(mods, "video")
	}
	return mods
}

func hasPendingVectorOrDocWork(ctx context.Context, client *relateClient, cfg Config) (bool, error) {
	if qr, err := client.Query(ctx, `MATCH (e:Episode) WHERE e.embedding IS NULL AND COALESCE(e.snippet, '') <> '' RETURN e.ep_id AS id LIMIT 1`, nil); err != nil {
		return false, err
	} else if qr != nil && len(qr.Rows) > 0 {
		return true, nil
	}

	mods := allowedAssetModalities(cfg)
	if qr, err := client.Query(ctx, `
		MATCH (a:Asset)
		WHERE a.embedding IS NULL
		  AND COALESCE(a.embed_failed, false) = false
		  AND a.modality IN $mods
		  AND (a.modality = 'file'
		       OR (a.modality = 'audio' AND COALESCE(a.audio_wav_path, '') <> '')
		       OR (a.modality IN ['image', 'video'] AND COALESCE(a.local_path, '') <> ''))
		RETURN a.asset_id AS id LIMIT 1
	`, map[string]any{"mods": mods}); err != nil {
		return false, err
	} else if qr != nil && len(qr.Rows) > 0 {
		return true, nil
	}

	if cfg.IndexDocs {
		if qr, err := client.Query(ctx, `
			MATCH (a:Asset)
			WHERE a.modality = 'file'
			  AND COALESCE(a.local_path, '') <> ''
			  AND COALESCE(a.doc_indexed, false) = false
			RETURN a.asset_id AS id LIMIT 1
		`, nil); err != nil {
			return false, err
		} else if qr != nil && len(qr.Rows) > 0 {
			return true, nil
		}
	}
	return false, nil
}

// refreshNewlyCachedAssets discovers historical media/file messages (<= afterLID) whose local files
// have appeared in WeCom's cache after their original sync, backfills Asset paths in RelateDB,
// and clears embed_failed / doc_indexed flags so the subsequent embedding & doc passes pick them up.
func refreshNewlyCachedAssets(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	afterLID int64,
) (int, error) {
	qr, err := client.Query(ctx, `
		MATCH (a:Asset)
		WHERE (a.modality IN ['image', 'video', 'file'] AND COALESCE(a.local_path, '') <> '')
		   OR (a.modality = 'audio' AND COALESCE(a.audio_wav_path, '') <> '')
		RETURN a.msg_lid AS msg_lid
	`, nil)
	if err != nil {
		return 0, fmt.Errorf("查询已缓存媒体索引失败: %w", err)
	}
	knownCached := make(map[int64]struct{}, len(qr.Rows))
	for _, r := range qr.Rows {
		if lid, perr := strconv.ParseInt(asString(r["msg_lid"]), 10, 64); perr == nil && lid > 0 {
			knownCached[lid] = struct{}{}
		}
	}

	newlyCachedMsgs, err := ds.ExportCachedMediaAssets(ctx, afterLID, knownCached)
	if err != nil {
		return 0, fmt.Errorf("扫描新下载本地缓存媒体失败: %w", err)
	}
	if len(newlyCachedMsgs) == 0 {
		return 0, nil
	}

	loc := time.FixedZone("CST", 8*3600)
	persons := make(map[string]map[string]any)
	convs := make(map[string]map[string]any)
	assetRows := make([]map[string]any, 0, len(newlyCachedMsgs))

	for _, m := range newlyCachedMsgs {
		if m.ConvLID <= 0 || m.SendTime <= 0 {
			continue
		}
		mod := classifyAssetModality(m)
		if mod == "" {
			continue
		}
		localPath := m.MediaPath
		if mod == "video" && m.IsPosterOnly {
			localPath = ""
		}
		if (mod == "audio" && m.AudioWavPath == "") || (mod != "audio" && localPath == "") {
			continue
		}
		convIDStr := strconv.FormatInt(m.ConvLID, 10)
		convTitle := strings.TrimSpace(m.ConvTitle)
		if convTitle == "" {
			convTitle = "会话 " + convIDStr
		}
		if m.SenderUID > 0 {
			uid := strconv.FormatInt(m.SenderUID, 10)
			if _, ok := persons[uid]; !ok {
				persons[uid] = map[string]any{
					"uid":  uid,
					"name": strings.TrimSpace(m.SenderName),
					"dept": strings.TrimSpace(m.SenderDept),
				}
			}
		}
		if _, ok := convs[convIDStr]; !ok {
			convs[convIDStr] = map[string]any{
				"conv_id":  convIDStr,
				"title":    convTitle,
				"category": m.ConvCategory,
			}
		}
		a := buildAssetRecord(m, "", convIDStr, convTitle, mod, localPath, loc)
		assetRows = append(assetRows, map[string]any{
			"asset_id":       a.AssetID,
			"conv_id":        a.ConvID,
			"conv_title":     a.ConvTitle,
			"sender_uid":     a.SenderUID,
			"sender_name":    a.SenderName,
			"msg_lid":        a.MsgLID,
			"send_time":      a.SendTime,
			"ym":             a.YM,
			"modality":       a.Modality,
			"file_name":      a.FileName,
			"file_ext":       a.FileExt,
			"stem":           a.Stem,
			"md5":            a.MD5,
			"local_path":     a.LocalPath,
			"audio_wav_path": a.AudioWavPath,
			"size_bytes":     a.SizeBytes,
			"context_text":   truncateRunes(a.ContextText, 240),
			"lexical_text":   a.LexicalText,
		})
	}
	if len(assetRows) == 0 {
		return 0, nil
	}

	personRows := make([]map[string]any, 0, len(persons))
	for _, r := range persons {
		personRows = append(personRows, r)
	}
	if err := unwindBatches(ctx, client, personRows, `
		UNWIND $rows AS r
		MERGE (p:Person {uid: r.uid})
		SET p.name = CASE WHEN r.name <> '' THEN r.name WHEN coalesce(p.name, '') <> '' THEN p.name ELSE '成员 ' + r.uid END,
		    p.dept = CASE WHEN r.dept <> '' THEN r.dept ELSE coalesce(p.dept, '') END
	`); err != nil {
		return 0, err
	}

	convRows := make([]map[string]any, 0, len(convs))
	for _, r := range convs {
		convRows = append(convRows, r)
	}
	if err := unwindBatches(ctx, client, convRows, `
		UNWIND $rows AS r
		MERGE (c:Conversation {conv_id: r.conv_id})
		SET c.title = r.title, c.category = r.category
	`); err != nil {
		return 0, err
	}

	if err := unwindBatches(ctx, client, assetRows, `
		UNWIND $rows AS r
		MERGE (a:Asset {asset_id: r.asset_id})
		SET a.conv_id = r.conv_id,
		    a.conv_title = r.conv_title,
		    a.sender_uid = r.sender_uid,
		    a.sender_name = r.sender_name,
		    a.msg_lid = r.msg_lid,
		    a.send_time = r.send_time,
		    a.ym = r.ym,
		    a.modality = r.modality,
		    a.file_name = CASE WHEN r.file_name <> '' THEN r.file_name ELSE coalesce(a.file_name, '') END,
		    a.file_ext = CASE WHEN r.file_ext <> '' THEN r.file_ext ELSE coalesce(a.file_ext, '') END,
		    a.stem = CASE WHEN r.stem <> '' THEN r.stem ELSE coalesce(a.stem, '') END,
		    a.md5 = CASE WHEN r.md5 <> '' THEN r.md5 ELSE coalesce(a.md5, '') END,
		    a.local_path = CASE WHEN r.local_path <> '' THEN r.local_path ELSE coalesce(a.local_path, '') END,
		    a.audio_wav_path = CASE WHEN r.audio_wav_path <> '' THEN r.audio_wav_path ELSE coalesce(a.audio_wav_path, '') END,
		    a.size_bytes = CASE WHEN r.size_bytes > 0 THEN r.size_bytes ELSE coalesce(a.size_bytes, 0) END,
		    a.context_text = CASE WHEN coalesce(a.context_text, '') <> '' THEN a.context_text ELSE r.context_text END,
		    a.lexical_text = CASE WHEN coalesce(a.lexical_text, '') <> '' THEN a.lexical_text ELSE r.lexical_text END,
		    a.embed_failed = false,
		    a.doc_indexed = CASE WHEN r.modality = 'file' THEN false ELSE coalesce(a.doc_indexed, false) END
		WITH a, r
		OPTIONAL MATCH (p:Person {uid: r.sender_uid})
		FOREACH (_ IN CASE WHEN p IS NOT NULL THEN [1] ELSE [] END | MERGE (p)-[:SENT_ASSET]->(a))
	`); err != nil {
		return 0, err
	}

	return len(assetRows), nil
}

func upsertGraphDelta(
	ctx context.Context,
	client *relateClient,
	msgs []SourceMessage,
	members []SourceConvMember,
	episodes []builtEpisode,
	assets []builtAsset,
	mentions []edgeMention,
	replies []edgeReply,
	includeAllMembers bool,
	emit progressEmitter,
) error {
	persons := make(map[string]map[string]any)
	convs := make(map[string]map[string]any)
	touchedConvs := make(map[int64]bool)
	if !includeAllMembers {
		for _, m := range msgs {
			if m.ConvLID > 0 {
				touchedConvs[m.ConvLID] = true
			}
		}
	}
	memberEdges := make([]map[string]any, 0, len(members))

	addPerson := func(uid int64, name, dept string) {
		if uid <= 0 {
			return
		}
		k := strconv.FormatInt(uid, 10)
		if existing, ok := persons[k]; ok {
			if existing["name"] == "" && name != "" {
				existing["name"] = name
			}
			if existing["dept"] == "" && dept != "" {
				existing["dept"] = dept
			}
			return
		}
		persons[k] = map[string]any{"uid": k, "name": strings.TrimSpace(name), "dept": strings.TrimSpace(dept)}
	}

	for _, mem := range members {
		if mem.UID <= 0 || mem.ConvLID <= 0 {
			continue
		}
		if !includeAllMembers && !touchedConvs[mem.ConvLID] {
			continue
		}
		addPerson(mem.UID, mem.Name, mem.Dept)
		memberEdges = append(memberEdges, map[string]any{
			"uid":     strconv.FormatInt(mem.UID, 10),
			"conv_id": strconv.FormatInt(mem.ConvLID, 10),
		})
	}
	for _, m := range msgs {
		addPerson(m.SenderUID, m.SenderName, m.SenderDept)
		for _, targetUID := range m.MentionUIDs {
			addPerson(targetUID, "", "")
		}
		if m.ReplyToUID > 0 {
			addPerson(m.ReplyToUID, "", "")
		}
		if m.ConvLID > 0 {
			cid := strconv.FormatInt(m.ConvLID, 10)
			if _, ok := convs[cid]; !ok {
				title := strings.TrimSpace(m.ConvTitle)
				if title == "" {
					title = "会话 " + cid
				}
				convs[cid] = map[string]any{"conv_id": cid, "title": title, "category": m.ConvCategory}
			}
		}
	}

	emit("graph", "写入知识图谱节点与关系", 20, 0, len(episodes)+len(assets),
		fmt.Sprintf("人物 %d · 会话 %d · 对话段 %d · 媒体资产 %d", len(persons), len(convs), len(episodes), len(assets)))

	personRows := make([]map[string]any, 0, len(persons))
	for _, r := range persons {
		personRows = append(personRows, r)
	}
	if err := unwindBatches(ctx, client, personRows, `
		UNWIND $rows AS r
		MERGE (p:Person {uid: r.uid})
		SET p.name = CASE WHEN r.name <> '' THEN r.name WHEN coalesce(p.name, '') <> '' THEN p.name ELSE '成员 ' + r.uid END,
		    p.dept = CASE WHEN r.dept <> '' THEN r.dept ELSE coalesce(p.dept, '') END
	`); err != nil {
		return err
	}

	convRows := make([]map[string]any, 0, len(convs))
	for _, r := range convs {
		convRows = append(convRows, r)
	}
	if err := unwindBatches(ctx, client, convRows, `
		UNWIND $rows AS r
		MERGE (c:Conversation {conv_id: r.conv_id})
		SET c.title = r.title, c.category = r.category
	`); err != nil {
		return err
	}

	if err := unwindBatches(ctx, client, memberEdges, `
		UNWIND $rows AS r
		MATCH (p:Person {uid: r.uid}), (c:Conversation {conv_id: r.conv_id})
		MERGE (p)-[:MEMBER_OF]->(c)
	`); err != nil {
		return err
	}

	epRows := make([]map[string]any, 0, len(episodes))
	partRows := make([]map[string]any, 0, len(episodes)*2)
	for _, ep := range episodes {
		epRows = append(epRows, map[string]any{
			"ep_id":             ep.EpID,
			"conv_id":           ep.ConvID,
			"conv_title":        ep.ConvTitle,
			"modality":          ep.Modality,
			"ym":                ep.YM,
			"start_ts":          ep.StartTS,
			"end_ts":            ep.EndTS,
			"first_msg_lid":     ep.FirstMsgLID,
			"participant_count": ep.ParticipantCount,
			"msg_count":         ep.MsgCount,
			"snippet":           ep.Snippet,
			"embed_text":        ep.FullText,
			"fused_image_path":  ep.FusedImagePath,
			"lexical_text":      ep.LexicalText,
		})
		for uid, cnt := range ep.Participants {
			if uid <= 0 {
				continue
			}
			partRows = append(partRows, map[string]any{
				"uid":   strconv.FormatInt(uid, 10),
				"ep_id": ep.EpID,
				"count": cnt,
			})
		}
	}
	if err := unwindBatches(ctx, client, epRows, `
		UNWIND $rows AS r
		MERGE (e:Episode {ep_id: r.ep_id})
		SET e.conv_id = r.conv_id,
		    e.conv_title = r.conv_title,
		    e.modality = r.modality,
		    e.ym = r.ym,
		    e.start_ts = r.start_ts,
		    e.end_ts = r.end_ts,
		    e.first_msg_lid = r.first_msg_lid,
		    e.participant_count = r.participant_count,
		    e.msg_count = r.msg_count,
		    e.snippet = r.snippet,
		    e.embed_text = CASE WHEN e.embedding IS NULL THEN r.embed_text ELSE coalesce(e.embed_text, '') END,
		    e.fused_image_path = CASE WHEN r.fused_image_path <> '' THEN r.fused_image_path ELSE coalesce(e.fused_image_path, '') END,
		    e.lexical_text = r.lexical_text
		WITH e, r
		MATCH (c:Conversation {conv_id: r.conv_id})
		MERGE (e)-[:IN_CONVERSATION]->(c)
	`); err != nil {
		return err
	}
	if err := unwindBatches(ctx, client, partRows, `
		UNWIND $rows AS r
		MATCH (p:Person {uid: r.uid}), (e:Episode {ep_id: r.ep_id})
		MERGE (p)-[rel:PARTICIPATED_IN]->(e)
		SET rel.msg_count = r.count
	`); err != nil {
		return err
	}

	assetRows := make([]map[string]any, 0, len(assets))
	for _, a := range assets {
		assetRows = append(assetRows, map[string]any{
			"asset_id":       a.AssetID,
			"ep_id":          a.EpID,
			"conv_id":        a.ConvID,
			"conv_title":     a.ConvTitle,
			"sender_uid":     a.SenderUID,
			"sender_name":    a.SenderName,
			"msg_lid":        a.MsgLID,
			"send_time":      a.SendTime,
			"ym":             a.YM,
			"modality":       a.Modality,
			"file_name":      a.FileName,
			"file_ext":       a.FileExt,
			"stem":           a.Stem,
			"md5":            a.MD5,
			"local_path":     a.LocalPath,
			"audio_wav_path": a.AudioWavPath,
			"size_bytes":     a.SizeBytes,
			"context_text":   truncateRunes(a.ContextText, 240),
			"lexical_text":   a.LexicalText,
		})
	}
	if err := unwindBatches(ctx, client, assetRows, `
		UNWIND $rows AS r
		MERGE (a:Asset {asset_id: r.asset_id})
		SET a.conv_id = r.conv_id,
		    a.conv_title = r.conv_title,
		    a.sender_uid = r.sender_uid,
		    a.sender_name = r.sender_name,
		    a.msg_lid = r.msg_lid,
		    a.send_time = r.send_time,
		    a.ym = r.ym,
		    a.modality = r.modality,
		    a.file_name = r.file_name,
		    a.file_ext = r.file_ext,
		    a.stem = r.stem,
		    a.md5 = r.md5,
		    a.local_path = r.local_path,
		    a.audio_wav_path = r.audio_wav_path,
		    a.size_bytes = r.size_bytes,
		    a.context_text = r.context_text,
		    a.lexical_text = r.lexical_text
		WITH a, r
		OPTIONAL MATCH (e:Episode {ep_id: r.ep_id})
		FOREACH (_ IN CASE WHEN e IS NOT NULL THEN [1] ELSE [] END | MERGE (e)-[:SHARED_ASSET]->(a))
		WITH a, r
		OPTIONAL MATCH (p:Person {uid: r.sender_uid})
		FOREACH (_ IN CASE WHEN p IS NOT NULL THEN [1] ELSE [] END | MERGE (p)-[:SENT_ASSET]->(a))
	`); err != nil {
		return err
	}

	mentionRows := make([]map[string]any, 0, len(mentions))
	for _, m := range mentions {
		mentionRows = append(mentionRows, map[string]any{"src": m.SrcUID, "dst": m.DstUID, "ep_id": m.EpID, "ts": m.TS})
	}
	if err := unwindBatches(ctx, client, mentionRows, `
		UNWIND $rows AS r
		MATCH (a:Person {uid: r.src}), (b:Person {uid: r.dst})
		MERGE (a)-[rel:MENTIONED {ep_id: r.ep_id}]->(b)
		SET rel.ts = r.ts
	`); err != nil {
		return err
	}

	replyRows := make([]map[string]any, 0, len(replies))
	for _, rp := range replies {
		replyRows = append(replyRows, map[string]any{"src": rp.SrcUID, "dst": rp.DstUID, "ep_id": rp.EpID, "ts": rp.TS})
	}
	if err := unwindBatches(ctx, client, replyRows, `
		UNWIND $rows AS r
		MATCH (a:Person {uid: r.src}), (b:Person {uid: r.dst})
		MERGE (a)-[rel:REPLIED_TO {ep_id: r.ep_id}]->(b)
		SET rel.ts = r.ts
	`); err != nil {
		return err
	}
	return nil
}

func embedPendingEpisodes(
	ctx context.Context,
	client *relateClient,
	embedder *embedClient,
	episodes []builtEpisode,
	cfg Config,
	emit progressEmitter,
) (string, error) {
	epByID := make(map[string]builtEpisode, len(episodes))
	for _, ep := range episodes {
		epByID[ep.EpID] = ep
	}
	pendingEpRes, err := client.Query(ctx, `
		MATCH (e:Episode)
		WHERE e.embedding IS NULL AND e.snippet <> ''
		RETURN e.ep_id AS ep_id, e.snippet AS snippet, e.embed_text AS embed_text,
		       e.fused_image_path AS fused_image_path, e.conv_title AS conv_title, e.modality AS modality
		ORDER BY e.end_ts DESC
	`, nil)
	if err != nil {
		return "", fmt.Errorf("查询待编码对话段失败: %w", err)
	}
	if pendingEpRes == nil || len(pendingEpRes.Rows) == 0 {
		return "", nil
	}

	totalEp := len(pendingEpRes.Rows)
	emit("embed_episodes", "WeMM-Omni 编码对话段向量", 35, 0, totalEp,
		fmt.Sprintf("正在为 %d 个对话段生成 %d 维 FLOAT16 向量", totalEp, cfg.Dimensions))

	type textItem struct{ epID, text string }
	type mixedItem struct{ epID, imgPath, text string }
	var textItems []textItem
	var mixedItems []mixedItem

	for _, row := range pendingEpRes.Rows {
		epID := asString(row["ep_id"])
		fusedPath := asString(row["fused_image_path"])
		txt := asString(row["embed_text"])
		if built, ok := epByID[epID]; ok {
			if fusedPath == "" {
				fusedPath = built.FusedImagePath
			}
			if txt == "" {
				txt = built.FullText
			}
		}
		if txt == "" {
			txt = asString(row["snippet"])
		}
		if fusedPath != "" && cfg.IndexImages {
			mixedItems = append(mixedItems, mixedItem{epID: epID, imgPath: fusedPath, text: txt})
			continue
		}
		if title := asString(row["conv_title"]); title != "" {
			txt = "[" + title + "] " + txt
		}
		textItems = append(textItems, textItem{epID: epID, text: truncateRunes(txt, 1200)})
	}

	var (
		doneEp       atomic.Int64
		vecWriteRows = make([]map[string]any, 0, min(totalEp, embedFlushChunk))
		vecMu        sync.Mutex
		embedErrNote string
	)

	flushEpisodeVecs := func() error {
		vecMu.Lock()
		if len(vecWriteRows) == 0 {
			vecMu.Unlock()
			return nil
		}
		batchRows := vecWriteRows
		vecWriteRows = make([]map[string]any, 0, embedFlushChunk)
		vecMu.Unlock()
		// Use a short detached flush context so canceling a sync still persists already-computed vectors.
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer flushCancel()
		return unwindBatchesWithParams(flushCtx, client, batchRows, map[string]any{"dim": cfg.Dimensions}, `
			UNWIND $rows AS r
			MATCH (e:Episode {ep_id: r.ep_id})
			SET e.embedding = vector(r.emb, $dim),
			    e.embed_text = ''
		`)
	}

	for start := 0; start < len(textItems); start += embedTextBatch {
		if ctx.Err() != nil {
			_ = flushEpisodeVecs()
			return "", ctx.Err()
		}
		end := min(start+embedTextBatch, len(textItems))
		batch := textItems[start:end]
		texts := make([]string, len(batch))
		for i, b := range batch {
			texts[i] = b.text
		}
		vecs, eerr := embedder.EmbedTexts(ctx, texts)
		if eerr != nil {
			embedErrNote = "部分文本向量编码失败: " + eerr.Error()
			continue
		}
		vecMu.Lock()
		for i, b := range batch {
			vecWriteRows = append(vecWriteRows, map[string]any{"ep_id": b.epID, "emb": vecs[i]})
		}
		needFlush := len(vecWriteRows) >= embedFlushChunk
		vecMu.Unlock()
		if needFlush {
			if ferr := flushEpisodeVecs(); ferr != nil {
				return embedErrNote, ferr
			}
		}
		d := int(doneEp.Add(int64(len(batch))))
		pct := 35 + (d * 27 / max(1, totalEp))
		emit("embed_episodes", "WeMM-Omni 编码对话段向量", pct, d, totalEp, fmt.Sprintf("已完成 %d / %d 个对话段", d, totalEp))
	}
	if ferr := flushEpisodeVecs(); ferr != nil {
		return embedErrNote, ferr
	}

	if len(mixedItems) > 0 {
		for chunkStart := 0; chunkStart < len(mixedItems); chunkStart += embedFlushChunk {
			if ctx.Err() != nil {
				break
			}
			chunkEnd := min(chunkStart+embedFlushChunk, len(mixedItems))
			sem := make(chan struct{}, embedWorkers)
			var wg sync.WaitGroup
			for _, item := range mixedItems[chunkStart:chunkEnd] {
				if ctx.Err() != nil {
					break
				}
				sem <- struct{}{}
				wg.Add(1)
				go func(it mixedItem) {
					defer wg.Done()
					defer func() { <-sem }()
					vec, eerr := embedder.EmbedImageFile(ctx, it.imgPath, truncateRunes(it.text, 600))
					if eerr != nil && strings.TrimSpace(it.text) != "" {
						vec, eerr = embedder.EmbedText(ctx, truncateRunes(it.text, 1000))
					}
					if eerr == nil && len(vec) > 0 {
						vecMu.Lock()
						vecWriteRows = append(vecWriteRows, map[string]any{"ep_id": it.epID, "emb": vec})
						vecMu.Unlock()
					}
					d := int(doneEp.Add(1))
					pct := 35 + (d * 27 / max(1, totalEp))
					emit("embed_episodes", "WeMM-Omni 编码图文融合对话段", pct, d, totalEp, fmt.Sprintf("已完成 %d / %d 个对话段", d, totalEp))
				}(item)
			}
			wg.Wait()
			if ferr := flushEpisodeVecs(); ferr != nil {
				return embedErrNote, ferr
			}
		}
	}

	if ctx.Err() != nil {
		return embedErrNote, ctx.Err()
	}
	return embedErrNote, nil
}

func embedPendingAssets(
	ctx context.Context,
	client *relateClient,
	embedder *embedClient,
	cfg Config,
	emit progressEmitter,
) error {
	allowedMods := allowedAssetModalities(cfg)

	pendingAssetsRes, err := client.Query(ctx, `
		MATCH (a:Asset)
		WHERE a.embedding IS NULL
		  AND COALESCE(a.embed_failed, false) = false
		  AND a.modality IN $mods
		  AND (a.modality = 'file'
		       OR (a.modality = 'audio' AND COALESCE(a.audio_wav_path, '') <> '')
		       OR (a.modality IN ['image', 'video'] AND COALESCE(a.local_path, '') <> ''))
		RETURN a.asset_id AS asset_id, a.modality AS modality, a.local_path AS local_path,
		       a.audio_wav_path AS audio_wav_path, a.file_name AS file_name,
		       a.context_text AS context_text, a.conv_title AS conv_title
		ORDER BY a.send_time DESC
	`, map[string]any{"mods": allowedMods})
	if err != nil {
		return fmt.Errorf("查询待编码媒体资产失败: %w", err)
	}
	if pendingAssetsRes == nil || len(pendingAssetsRes.Rows) == 0 {
		return nil
	}

	totalAssets := len(pendingAssetsRes.Rows)
	emit("embed_assets", "WeMM-Omni 编码图片 / 语音 / 视频 / 文件", 62, 0, totalAssets,
		fmt.Sprintf("正在为 %d 个多模态媒体资产生成统一 %d 维向量", totalAssets, cfg.Dimensions))

	var doneAssets atomic.Int64

	// Process in periodic flush chunks so memory stays bounded and canceling mid-run
	// preserves every already-encoded chunk inside RelateDB.
	for chunkStart := 0; chunkStart < totalAssets; chunkStart += embedFlushChunk {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		chunkEnd := min(chunkStart+embedFlushChunk, totalAssets)
		chunkRows := pendingAssetsRes.Rows[chunkStart:chunkEnd]

		var (
			assetVecRows = make([]map[string]any, 0, len(chunkRows))
			failedIDs    = make([]map[string]any, 0, 8)
			aMu          sync.Mutex
			sem          = make(chan struct{}, embedWorkers)
			wg           sync.WaitGroup
		)

		for _, row := range chunkRows {
			if ctx.Err() != nil {
				break
			}
			assetID := asString(row["asset_id"])
			mod := asString(row["modality"])
			localPath := asString(row["local_path"])
			wavPath := asString(row["audio_wav_path"])
			fileName := asString(row["file_name"])
			ctxText := asString(row["context_text"])
			convTitle := asString(row["conv_title"])

			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()

				var (
					vec       []float64
					eerr      error
					permanent bool
				)
				switch mod {
				case "image":
					if localPath == "" {
						permanent = true
					} else {
						vec, eerr = embedder.EmbedImageFile(ctx, localPath, "")
					}
				case "audio":
					if wavPath == "" {
						permanent = true
					} else {
						vec, eerr = embedder.EmbedAudioWAV(ctx, wavPath)
					}
				case "video":
					if localPath == "" {
						permanent = true
					} else {
						vec, eerr = embedder.EmbedVideoMP4(ctx, localPath)
					}
				case "file":
					desc := strings.TrimSpace(fmt.Sprintf("[文件: %s] %s %s", fileName, convTitle, ctxText))
					if desc == "" {
						permanent = true
					} else {
						vec, eerr = embedder.EmbedText(ctx, truncateRunes(desc, 800))
					}
				}

				if eerr == nil && len(vec) > 0 {
					aMu.Lock()
					assetVecRows = append(assetVecRows, map[string]any{"asset_id": assetID, "emb": vec})
					aMu.Unlock()
				} else if ctx.Err() == nil && (permanent || isPermanentAssetEmbedErr(eerr)) {
					aMu.Lock()
					failedIDs = append(failedIDs, map[string]any{"asset_id": assetID})
					aMu.Unlock()
				}
				d := int(doneAssets.Add(1))
				pct := 62 + (d * 18 / max(1, totalAssets))
				label := mod
				switch mod {
				case "image":
					label = "图片"
				case "audio":
					label = "语音"
				case "video":
					label = "视频"
				case "file":
					label = "文件"
				}
				detail := fmt.Sprintf("已处理 %d / %d 个多模态资产（%s", d, totalAssets, label)
				if fileName != "" {
					detail += " · " + truncateRunes(fileName, 20)
				}
				detail += "）"
				emit("embed_assets", "WeMM-Omni 编码图片 / 语音 / 视频 / 文件", pct, d, totalAssets, detail)
			}()
		}
		wg.Wait()

		// Persist already-embedded vectors and permanent-failure flags with a detached timeout
		// so mid-sync cancellation never discards finished embedding work.
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if len(failedIDs) > 0 {
			_ = unwindBatches(flushCtx, client, failedIDs, `
				UNWIND $rows AS r
				MATCH (a:Asset {asset_id: r.asset_id})
				SET a.embed_failed = true
			`)
		}
		if len(assetVecRows) > 0 {
			if err := unwindBatchesWithParams(flushCtx, client, assetVecRows, map[string]any{"dim": cfg.Dimensions}, `
				UNWIND $rows AS r
				MATCH (a:Asset {asset_id: r.asset_id})
				SET a.embedding = vector(r.emb, $dim),
				    a.embed_failed = false
			`); err != nil {
				flushCancel()
				return err
			}
		}
		flushCancel()
	}
	return ctx.Err()
}

func isPermanentAssetEmbedErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return true
	}
	s := err.Error()
	return strings.Contains(s, "no such file") ||
		strings.Contains(s, "cannot find the file") ||
		strings.Contains(s, "超出") ||
		strings.Contains(s, "非有效") ||
		strings.Contains(s, "非标准") ||
		strings.Contains(s, "无效图片尺寸") ||
		strings.Contains(s, "图片解码失败") ||
		strings.Contains(s, "图片数据为空")
}

func indexPendingDocuments(
	ctx context.Context,
	client *relateClient,
	embedder *embedClient,
	cfg Config,
	docOpts docindex.Options,
	emit progressEmitter,
) error {
	pendingDocsRes, err := client.Query(ctx, `
		MATCH (a:Asset)
		WHERE a.modality = 'file' AND a.local_path <> '' AND COALESCE(a.doc_indexed, false) = false
		RETURN a.asset_id AS asset_id, a.conv_id AS conv_id, a.conv_title AS conv_title,
		       a.sender_uid AS sender_uid, a.sender_name AS sender_name,
		       a.msg_lid AS msg_lid, a.send_time AS send_time, a.ym AS ym,
		       a.file_name AS file_name, a.file_ext AS file_ext, a.local_path AS local_path
		ORDER BY a.send_time DESC
	`, nil)
	if err != nil {
		return fmt.Errorf("查询待解析文档失败: %w", err)
	}
	if pendingDocsRes == nil || len(pendingDocsRes.Rows) == 0 {
		return nil
	}

	totalDocs := len(pendingDocsRes.Rows)
	emit("embed_docs", "智能混合文档解析与向量索引 (anydoc + 视觉页)", 80, 0, totalDocs,
		fmt.Sprintf("正在按路线 1C 解析 %d 份本地文档", totalDocs))

	docOpts.MaxVisualPages = cfg.MaxDocVisualPages
	totalUnits := 0
	for idx, row := range pendingDocsRes.Rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		assetID := asString(row["asset_id"])
		convID := asString(row["conv_id"])
		convTitle := asString(row["conv_title"])
		senderUID := asString(row["sender_uid"])
		senderName := asString(row["sender_name"])
		msgLID := asString(row["msg_lid"])
		sendTime := asInt64(row["send_time"])
		ym := asString(row["ym"])
		fileName := asString(row["file_name"])
		fileExt := asString(row["file_ext"])
		localPath := asString(row["local_path"])

		startPct := 80 + (idx * 15 / max(1, totalDocs))
		if !docindex.IsSupportedDocument(fileName) && !docindex.IsSupportedDocument(localPath) {
			_, _ = client.Query(ctx, `MATCH (a:Asset {asset_id: $id}) SET a.doc_indexed = true, a.doc_route = 'skip'`, map[string]any{"id": assetID})
			donePct := 80 + ((idx + 1) * 15 / max(1, totalDocs))
			emit("embed_docs", "智能混合文档解析与向量索引 (anydoc + 视觉页)", donePct, idx+1, totalDocs,
				fmt.Sprintf("已处理 %d / %d 份文档（跳过非文档 %s · 累计 %d 切片）", idx+1, totalDocs, truncateRunes(fileName, 20), totalUnits))
			continue
		}

		emit("embed_docs", "智能混合文档解析与向量索引 (anydoc + 视觉页)", startPct, idx, totalDocs,
			fmt.Sprintf("正在解析第 %d / %d 份文档：%s（累计 %d 切片）", idx+1, totalDocs, truncateRunes(fileName, 24), totalUnits))

		callDocOpts := docOpts
		callDocOpts.FileName = fileName
		extracted, derr := docindex.Extract(ctx, localPath, callDocOpts)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if derr != nil || extracted == nil {
			_, _ = client.Query(ctx, `MATCH (a:Asset {asset_id: $id}) SET a.doc_indexed = true, a.doc_route = 'error'`, map[string]any{"id": assetID})
			donePct := 80 + ((idx + 1) * 15 / max(1, totalDocs))
			emit("embed_docs", "智能混合文档解析与向量索引 (anydoc + 视觉页)", donePct, idx+1, totalDocs,
				fmt.Sprintf("已处理 %d / %d 份文档（跳过无法解析 %s · 累计 %d 切片）", idx+1, totalDocs, truncateRunes(fileName, 20), totalUnits))
			continue
		}

		stemTitle := strings.TrimSuffix(fileName, filepath.Ext(fileName))
		unitRows := make([]map[string]any, 0, len(extracted.TextChunks)+len(extracted.VisualPages)+len(extracted.EmbeddedImages))
		hadEmbedFailure := false

		if len(extracted.TextChunks) > 0 {
			for start := 0; start < len(extracted.TextChunks); start += embedTextBatch {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				end := min(start+embedTextBatch, len(extracted.TextChunks))
				batch := extracted.TextChunks[start:end]
				texts := make([]string, len(batch))
				for i, ch := range batch {
					texts[i] = fmt.Sprintf("[文档: %s]\n%s", stemTitle, ch.Text)
				}
				vecs, eerr := embedder.EmbedTexts(ctx, texts)
				if eerr != nil {
					hadEmbedFailure = true
					continue
				}
				for i, ch := range batch {
					unitRows = append(unitRows, map[string]any{
						"unit_id":      fmt.Sprintf("%s_txt_%d", assetID, ch.Index),
						"asset_id":     assetID,
						"conv_id":      convID,
						"conv_title":   convTitle,
						"sender_uid":   senderUID,
						"sender_name":  senderName,
						"msg_lid":      msgLID,
						"send_time":    sendTime,
						"ym":           ym,
						"file_name":    fileName,
						"file_ext":     fileExt,
						"local_path":   localPath,
						"unit_kind":    "text",
						"page_num":     0,
						"chunk_idx":    ch.Index,
						"snippet":      ch.Snippet,
						"lexical_text": tokenizeLexical(fileName + " " + ch.Text),
						"emb":          vecs[i],
					})
				}
			}
		}

		for _, vp := range extracted.VisualPages {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			vec, eerr := embedder.EmbedImageBytes(ctx, vp.Data, "")
			if eerr != nil || len(vec) == 0 {
				hadEmbedFailure = true
				continue
			}
			snip := fmt.Sprintf("第 %d 页视觉扫描/图表内容 · %s", vp.PageNum, fileName)
			unitRows = append(unitRows, map[string]any{
				"unit_id":      fmt.Sprintf("%s_vpage_%d", assetID, vp.PageNum),
				"asset_id":     assetID,
				"conv_id":      convID,
				"conv_title":   convTitle,
				"sender_uid":   senderUID,
				"sender_name":  senderName,
				"msg_lid":      msgLID,
				"send_time":    sendTime,
				"ym":           ym,
				"file_name":    fileName,
				"file_ext":     fileExt,
				"local_path":   localPath,
				"unit_kind":    "visual_page",
				"page_num":     vp.PageNum,
				"chunk_idx":    vp.PageNum,
				"snippet":      snip,
				"lexical_text": tokenizeLexical(fileName + " " + convTitle),
				"emb":          vec,
			})
		}

		for eIdx, embImg := range extracted.EmbeddedImages {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			vec, eerr := embedder.EmbedImageBytes(ctx, embImg.Data, "")
			if eerr != nil || len(vec) == 0 {
				hadEmbedFailure = true
				continue
			}
			snip := fmt.Sprintf("文档内嵌图表 #%d · %s", eIdx+1, fileName)
			unitRows = append(unitRows, map[string]any{
				"unit_id":      fmt.Sprintf("%s_embimg_%d", assetID, eIdx),
				"asset_id":     assetID,
				"conv_id":      convID,
				"conv_title":   convTitle,
				"sender_uid":   senderUID,
				"sender_name":  senderName,
				"msg_lid":      msgLID,
				"send_time":    sendTime,
				"ym":           ym,
				"file_name":    fileName,
				"file_ext":     fileExt,
				"local_path":   localPath,
				"unit_kind":    "embedded_image",
				"page_num":     0,
				"chunk_idx":    eIdx,
				"snippet":      snip,
				"lexical_text": tokenizeLexical(fileName + " " + convTitle),
				"emb":          vec,
			})
		}

		if len(unitRows) > 0 {
			if werr := unwindBatchesWithParams(ctx, client, unitRows, map[string]any{"dim": cfg.Dimensions}, `
				UNWIND $rows AS r
				MERGE (u:DocUnit {unit_id: r.unit_id})
				SET u.asset_id = r.asset_id,
				    u.conv_id = r.conv_id,
				    u.conv_title = r.conv_title,
				    u.sender_uid = r.sender_uid,
				    u.sender_name = r.sender_name,
				    u.msg_lid = r.msg_lid,
				    u.send_time = r.send_time,
				    u.ym = r.ym,
				    u.file_name = r.file_name,
				    u.file_ext = r.file_ext,
				    u.local_path = r.local_path,
				    u.unit_kind = r.unit_kind,
				    u.page_num = r.page_num,
				    u.chunk_idx = r.chunk_idx,
				    u.snippet = r.snippet,
				    u.lexical_text = r.lexical_text,
				    u.embedding = vector(r.emb, $dim)
				WITH u, r
				MATCH (a:Asset {asset_id: r.asset_id})
				MERGE (a)-[:HAS_UNIT]->(u)
			`); werr != nil {
				return werr
			}
		}

		// Only mark doc_indexed = true when the write succeeded and no transient embedding failure left 0 units.
		if ctx.Err() == nil && !(hadEmbedFailure && len(unitRows) == 0) {
			_, _ = client.Query(ctx, `
				MATCH (a:Asset {asset_id: $id})
				SET a.doc_indexed = true, a.doc_route = $route, a.doc_units = $cnt
			`, map[string]any{"id": assetID, "route": extracted.Route, "cnt": len(unitRows)})
		}

		totalUnits += len(unitRows)
		pct := 80 + ((idx + 1) * 15 / max(1, totalDocs))
		emit("embed_docs", "智能混合文档解析与向量索引 (anydoc + 视觉页)", pct, idx+1, totalDocs,
			fmt.Sprintf("已完成 %d / %d 份文档（%s · %s · +%d 切片，累计 %d）", idx+1, totalDocs, truncateRunes(fileName, 22), extracted.Route, len(unitRows), totalUnits))
	}
	return nil
}

func buildEpisodesAndAssets(msgs []SourceMessage) ([]builtEpisode, []builtAsset, []edgeMention, []edgeReply) {
	if len(msgs) == 0 {
		return nil, nil, nil, nil
	}

	byConv := make(map[int64][]SourceMessage)
	for _, m := range msgs {
		if m.ConvLID <= 0 || m.SendTime <= 0 {
			continue
		}
		byConv[m.ConvLID] = append(byConv[m.ConvLID], m)
	}

	var (
		episodes []builtEpisode
		assets   []builtAsset
		mentions []edgeMention
		replies  []edgeReply
	)

	convIDs := make([]int64, 0, len(byConv))
	for cid := range byConv {
		convIDs = append(convIDs, cid)
	}
	sort.Slice(convIDs, func(i, j int) bool { return convIDs[i] < convIDs[j] })

	loc := time.FixedZone("CST", 8*3600)

	for _, convLID := range convIDs {
		list := byConv[convLID]
		sort.Slice(list, func(i, j int) bool {
			if list[i].SendTime != list[j].SendTime {
				return list[i].SendTime < list[j].SendTime
			}
			return list[i].LID < list[j].LID
		})

		var windows [][]SourceMessage
		var cur []SourceMessage
		for _, m := range list {
			if len(cur) > 0 && m.SendTime-cur[len(cur)-1].SendTime > episodeGapSeconds {
				windows = append(windows, cur)
				cur = nil
			}
			cur = append(cur, m)
		}
		if len(cur) > 0 {
			windows = append(windows, cur)
		}

		convIDStr := strconv.FormatInt(convLID, 10)

		for _, w := range windows {
			var (
				textParts     []string
				participants  = make(map[int64]int)
				winMentions   []edgeMention
				winReplies    []edgeReply
				hasMedia      bool
				fusedImg      string
				fusedImgTS    int64
				fusedImgUID   int64
				firstMsg      = w[0]
				lastMsg       = w[len(w)-1]
				convTitle     = strings.TrimSpace(firstMsg.ConvTitle)
			)
			if convTitle == "" {
				convTitle = "会话 " + convIDStr
			}

			epID := fmt.Sprintf("ep_%d_%d", convLID, firstMsg.LID)
			ym := time.Unix(firstMsg.SendTime, 0).In(loc).Format("2006-01")

			for _, m := range w {
				if m.SenderUID > 0 {
					participants[m.SenderUID]++
				}
				txt := strings.TrimSpace(m.Text)
				if txt != "" {
					prefix := ""
					if m.SenderName != "" {
						prefix = m.SenderName + ": "
					}
					textParts = append(textParts, prefix+txt)
				}

				for _, targetUID := range m.MentionUIDs {
					if m.SenderUID > 0 && targetUID > 0 && targetUID != m.SenderUID {
						winMentions = append(winMentions, edgeMention{
							SrcUID: strconv.FormatInt(m.SenderUID, 10),
							DstUID: strconv.FormatInt(targetUID, 10),
							EpID:   epID,
							TS:     m.SendTime,
						})
					}
				}
				if m.SenderUID > 0 && m.ReplyToUID > 0 && m.ReplyToUID != m.SenderUID {
					winReplies = append(winReplies, edgeReply{
						SrcUID: strconv.FormatInt(m.SenderUID, 10),
						DstUID: strconv.FormatInt(m.ReplyToUID, 10),
						EpID:   epID,
						TS:     m.SendTime,
					})
				}

				mod := classifyAssetModality(m)
				if mod != "" {
					hasMedia = true
					localPath := m.MediaPath
					if mod == "video" && m.IsPosterOnly {
						localPath = ""
					}
					if mod == "image" && fusedImg == "" && localPath != "" {
						fusedImg = localPath
						fusedImgTS = m.SendTime
						fusedImgUID = m.SenderUID
					}
					assets = append(assets, buildAssetRecord(m, epID, convIDStr, convTitle, mod, localPath, loc))
				}
			}

			fullText := strings.Join(textParts, "\n")
			plainBody := strings.TrimSpace(fullText)
			if !hasMedia {
				if plainBody == "" {
					continue
				}
				if len(w) <= 2 {
					combinedRaw := ""
					for _, m := range w {
						combinedRaw += strings.TrimSpace(m.Text)
					}
					if combinedRaw == "" || reNoiseMsg.MatchString(combinedRaw) {
						continue
					}
				}
			}
			mentions = append(mentions, winMentions...)
			replies = append(replies, winReplies...)

			epModality := "text"
			fusedPath := ""
			if fusedImg != "" {
				for _, m := range w {
					if m.SenderUID == fusedImgUID && strings.TrimSpace(m.Text) != "" && absInt64(m.SendTime-fusedImgTS) <= fusedGapSeconds {
						epModality = "mixed"
						fusedPath = fusedImg
						break
					}
				}
			}

			snippet := truncateRunes(strings.ReplaceAll(plainBody, "\n", " · "), 180)
			if snippet == "" && hasMedia {
				snippet = "[多模态媒体消息]"
			}

			episodes = append(episodes, builtEpisode{
				EpID:             epID,
				ConvID:           convIDStr,
				ConvTitle:        convTitle,
				Modality:         epModality,
				YM:               ym,
				StartTS:          firstMsg.SendTime,
				EndTS:            lastMsg.SendTime,
				FirstMsgLID:      strconv.FormatInt(firstMsg.LID, 10),
				ParticipantCount: len(participants),
				MsgCount:         len(w),
				Snippet:          snippet,
				FullText:         truncateRunes(fullText, 1600),
				LexicalText:      tokenizeLexical(convTitle + " " + truncateRunes(fullText, 1200)),
				FusedImagePath:   fusedPath,
				Participants:     participants,
			})
		}
	}

	return episodes, assets, mentions, replies
}

func buildAssetRecord(
	m SourceMessage,
	epID, convIDStr, convTitle, mod, localPath string,
	loc *time.Location,
) builtAsset {
	fname := strings.TrimSpace(m.MediaName)
	if fname == "" && localPath != "" {
		fname = filepath.Base(localPath)
	}
	ext := strings.ToLower(filepath.Ext(fname))
	stem := ""
	if mod == "file" {
		stem = normalizeFileStem(fname)
	}
	txt := strings.TrimSpace(m.Text)
	return builtAsset{
		AssetID:      fmt.Sprintf("asset_%d", m.LID),
		EpID:         epID,
		ConvID:       convIDStr,
		ConvTitle:    convTitle,
		SenderUID:    strconv.FormatInt(m.SenderUID, 10),
		SenderName:   m.SenderName,
		MsgLID:       strconv.FormatInt(m.LID, 10),
		SendTime:     m.SendTime,
		YM:           time.Unix(m.SendTime, 0).In(loc).Format("2006-01"),
		Modality:     mod,
		FileName:     fname,
		FileExt:      ext,
		Stem:         stem,
		MD5:          strings.ToLower(strings.TrimSpace(m.MediaMD5)),
		LocalPath:    localPath,
		AudioWavPath: m.AudioWavPath,
		SizeBytes:    m.MediaSize,
		ContextText:  txt,
		LexicalText:  tokenizeLexical(fname + " " + convTitle + " " + txt),
	}
}

func classifyAssetModality(m SourceMessage) string {
	switch m.Kind {
	case "图片":
		return "image"
	case "语音":
		return "audio"
	case "视频":
		return "video"
	case "文件", "云盘文件":
		if m.MediaName != "" || m.MediaPath != "" {
			ext := strings.ToLower(filepath.Ext(m.MediaName))
			if ext == ".mp4" || ext == ".mov" {
				return "video"
			}
			return "file"
		}
	}
	return ""
}

func normalizeFileStem(fileName string) string {
	base := strings.TrimSpace(strings.TrimSuffix(fileName, filepath.Ext(fileName)))
	base = reDateLead.ReplaceAllString(base, "")
	for i := 0; i < 3; i++ {
		next := strings.TrimSpace(reVersion.ReplaceAllString(base, ""))
		if next == base || len([]rune(next)) < 4 {
			break
		}
		base = next
	}
	if len([]rune(base)) < 4 {
		return ""
	}
	return strings.ToLower(base)
}

func absInt64(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

func unwindBatches(ctx context.Context, client *relateClient, rows []map[string]any, cypher string) error {
	return unwindBatchesWithParams(ctx, client, rows, nil, cypher)
}

func unwindBatchesWithParams(ctx context.Context, client *relateClient, rows []map[string]any, extra map[string]any, cypher string) error {
	if len(rows) == 0 {
		return nil
	}
	for start := 0; start < len(rows); start += unwindBatchSize {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		end := min(start+unwindBatchSize, len(rows))
		params := map[string]any{"rows": rows[start:end]}
		for k, v := range extra {
			params[k] = v
		}
		if _, err := client.Query(ctx, cypher, params); err != nil {
			return err
		}
	}
	return nil
}
