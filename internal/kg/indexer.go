package kg

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"wememo/internal/docindex"
)

const (
	episodeGapSeconds = 600 // 10 minutes
	fusedGapSeconds   = 120 // ±2 minutes same-sender image+text fusion window
	unwindBatchSize   = 250
	embedTextBatch    = 16
	embedFlushChunk   = 100 // flush encoded vectors to RelateDB every N items for low RAM & cancel-resumability
)

var (
	reNoiseMsg = regexp.MustCompile(`^(\[?(好的|收到|ok|OK|嗯|嗯嗯|好|行|可以|谢谢|感谢|明白|了解|知道了|辛苦了|点赞|鼓掌|表情|图片|语音|视频|撤回)\]?|[0-9+\-!！。，,.？?~～\s]{1,6})$`)
	reVersion  = regexp.MustCompile(`(?i)([\s_\-\.]*(v|ver|version|版本)?[\s_\-\.]*\d+(\.\d+)*|[\s_\-\.]*\(\d+\)|[\s_\-\.]*(修订|终版|最终版|定稿|修改版|草稿|draft|final))$`)
	reDateLead = regexp.MustCompile(`^(20\d{2}[-_.]?\d{2}[-_.]?\d{2}[\s_\-\.]*)`)

	reAtMention       = regexp.MustCompile(`@[^\s@，。！？、；：,.:;!?]{1,12}`)
	reWeComBracketTag = regexp.MustCompile(`\[(微笑|撇嘴|色|发呆|得意|流泪|害羞|闭嘴|睡|大哭|尴尬|发怒|调皮|呲牙|惊讶|难过|酷|冷汗|抓狂|吐|偷笑|愉快|白眼|傲慢|饥饿|困|惊恐|流汗|憨笑|悠闲|奋斗|咒骂|疑问|嘘|晕|疯了|衰|骷髅|敲打|再见|擦汗|抠鼻|鼓掌|糗大了|坏笑|左哼哼|右哼哼|哈欠|鄙视|委屈|快哭了|阴险|亲亲|吓|可怜|菜刀|西瓜|啤酒|篮球|乒乓|咖啡|饭|猪头|玫瑰|凋谢|嘴唇|爱心|心碎|蛋糕|闪电|炸弹|刀|足球|瓢虫|便便|月亮|太阳|礼物|拥抱|强|弱|握手|胜利|抱拳|勾引|拳头|差劲|爱你|NO|OK|ok|合十|笑哭|破涕为笑|捂脸|奸笑|机智|皱眉|耶|吃瓜|加油|汗|天啊|Emm|社会社会|旺柴|狗头|好的|收到|打脸|哇|翻白眼|666|让我看看|叹气|苦涩|裂开|庆祝|烟花|礼花|红包|發|福|表情|图片|语音|视频|撤回|动画表情)\]`)
	reChatterCore     = regexp.MustCompile(`^(收到|好的|好滴|好嘞|好哒|好|行|可以|没问题|妥|ok|okay|yes|roger|get|明白|了解|知道了|知道|清楚|已阅|已读|已看|已收|已处理|已办|已发|已转|已回|搞定|同上|附议|支持|同意|赞同|点赞|赞|牛逼|牛|厉害|给力|棒|666|111|11|1|谢谢|多谢|感谢|谢|thx|thanks|3q|辛苦了|辛苦|麻烦了|麻烦|不客气|客气|没事儿|没事|应该的|抱歉|不好意思|对不起|早上好|上午好|中午好|下午好|晚上好|早安|晚安|早|你好|您好|hi|hello|hey|周末愉快|节日快乐|新年快乐|春节快乐|中秋快乐|国庆快乐|端午安康|元旦快乐|生日快乐|恭喜发财|大吉大利|恭喜|欢迎新同学|欢迎加入|欢迎|在不在|在吗|在|有空吗|方便吗|忙吗|稍等一下|稍等|等一下|等下|马上看下|马上看|马上|看一下|看下|看看|请查收|查收|跟进一下|跟进下|跟进|我看看|我看下|发群里了|私发你了|发你了|发了|私聊|打个电话|来个语音|电话|嗯嗯|嗯|哦哦|噢噢|哈哈哈|哈哈|lol)$`)
	reChatterComposed = regexp.MustCompile(`^(?:收到|好的|好滴|好嘞|好哒|好|行|可以|没问题|妥|ok|okay|yes|roger|get|明白|了解|知道了|知道|清楚|已阅|已读|已看|已收|已处理|已办|已发|已转|已回|搞定|同上|附议|支持|同意|赞同|点赞|赞|牛逼|牛|厉害|给力|棒|666|111|11|1|谢谢|多谢|感谢|谢|thx|thanks|3q|辛苦了|辛苦|麻烦了|麻烦|不客气|客气|没事儿|没事|应该的|抱歉|不好意思|对不起|早上好|上午好|中午好|下午好|晚上好|早安|晚安|早|你好|您好|hi|hello|hey|周末愉快|节日快乐|新年快乐|春节快乐|中秋快乐|国庆快乐|端午安康|元旦快乐|生日快乐|恭喜发财|大吉大利|恭喜|欢迎新同学|欢迎加入|欢迎|在不在|在吗|在|有空吗|方便吗|忙吗|稍等一下|稍等|等一下|等下|马上看下|马上看|马上|看一下|看下|看看|请查收|查收|跟进一下|跟进下|跟进|我看看|我看下|发群里了|私发你了|发你了|发了|私聊|打个电话|来个语音|电话|嗯嗯|嗯|哦哦|噢噢|哈哈哈|哈哈|lol|老板|领导|各位|大家|同学们|同学|老师们|老师|兄弟们|兄弟|姐妹|亲|咱们|我先|我去|我来|我|你|您|[一-龥](?:总|哥|姐|博|工|老师|经理|主任))+$`)
	rePoliteOnly      = regexp.MustCompile(`^(?:老板|领导|各位|大家|同学们|同学|老师们|老师|兄弟们|兄弟|姐妹|亲|咱们|我先|我去|我来|我|你|您|[一-龥](?:总|哥|姐|博|工|老师|经理|主任))+$`)
)

type builtEpisode struct {
	EpID             string
	ConvID           string
	ConvTitle        string
	ConvCategory     string
	Modality         string // "text" | "mixed"
	YM               string
	StartTS          int64
	EndTS            int64
	FirstMsgLID      string
	ParticipantCount int
	MsgCount         int
	HasSelf          bool
	SelfMsgCount     int
	IsFavorited      bool
	HasForward       bool
	EmbedSkip        bool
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
	ConvCategory string
	SenderUID    string
	SenderName   string
	SenderL2Dept string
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
	IsFavorited  bool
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

const (
	etaWeightTextEp    = 1.0
	etaWeightFileAsset = 1.6
	etaWeightVision    = 6.5
	etaWeightDoc       = 12.0
	etaWindowDuration  = 15 * time.Second
)

type etaSample struct {
	at    time.Time
	units float64
}

// workloadETATracker estimates total remaining wall-clock time across ALL pending multimodal
// stages (text episodes, vision episodes, media/file assets, and documents) using modality-weighted
// work units and a 15-second sliding window of recent throughput (excluding model cold-boot).
type workloadETATracker struct {
	mu           sync.Mutex
	totalUnits   float64
	doneUnits    float64
	samples      []etaSample
	smoothedSec  float64
	lastSmoothAt time.Time
}

func (t *workloadETATracker) setPlan(nTextEp, nMixedEp, nFileAsset, nMediaAsset, nDocs int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.totalUnits = float64(nTextEp)*etaWeightTextEp +
		float64(nMixedEp)*etaWeightVision +
		float64(nFileAsset)*etaWeightFileAsset +
		float64(nMediaAsset)*etaWeightVision +
		float64(nDocs)*etaWeightDoc
	t.doneUnits = 0
	t.samples = t.samples[:0]
	t.smoothedSec = 0
	t.lastSmoothAt = time.Time{}
}

func (t *workloadETATracker) advance(now time.Time, deltaUnits float64) {
	if t == nil || deltaUnits <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	t.doneUnits += deltaUnits
	n := len(t.samples)
	if n == 0 {
		// Anchor baseline right after the first completed batch (excludes cold-boot latency).
		t.samples = append(t.samples, etaSample{at: now, units: t.doneUnits})
		return
	}
	if n >= 2 && now.Sub(t.samples[n-1].at) < 250*time.Millisecond {
		t.samples[n-1] = etaSample{at: now, units: t.doneUnits}
	} else {
		t.samples = append(t.samples, etaSample{at: now, units: t.doneUnits})
	}
	for len(t.samples) > 2 && now.Sub(t.samples[1].at) >= etaWindowDuration {
		t.samples = t.samples[1:]
	}
}

func (t *workloadETATracker) weightedPercent(minPct, maxPct, fallbackPct int) int {
	if t == nil {
		return fallbackPct
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.totalUnits <= 0 {
		return fallbackPct
	}
	frac := t.doneUnits / t.totalUnits
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}
	return minPct + int(math.Round(frac*float64(maxPct-minPct)))
}

func (t *workloadETATracker) etaText(now time.Time) string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.totalUnits <= 0 {
		return ""
	}
	remUnits := t.totalUnits - t.doneUnits
	if remUnits <= 0 {
		return ""
	}
	if len(t.samples) < 2 {
		return ""
	}
	anchor := t.samples[0]
	elapsed := now.Sub(anchor.at).Seconds()
	deltaUnits := t.doneUnits - anchor.units
	if elapsed < 2.0 || deltaUnits <= 0 {
		return ""
	}
	unitRate := deltaUnits / elapsed
	rawRem := remUnits / unitRate
	if t.smoothedSec <= 0 || t.lastSmoothAt.IsZero() {
		t.smoothedSec = rawRem
	} else {
		dt := now.Sub(t.lastSmoothAt).Seconds()
		alpha := 1.0 - math.Exp(-max(0.05, dt)/4.0)
		t.smoothedSec = (1.0-alpha)*t.smoothedSec + alpha*rawRem
	}
	t.lastSmoothAt = now
	return formatTotalETA(t.smoothedSec)
}

func formatTotalETA(remSec float64) string {
	if remSec < 8 {
		return "即将完成"
	}
	if remSec < 60 {
		rounded := int((remSec+4)/5) * 5
		if rounded >= 60 {
			return "预计约剩 1 分钟"
		}
		return fmt.Sprintf("预计约剩 %d 秒", rounded)
	}
	mins := int((remSec + 30) / 60)
	if mins < 1 {
		mins = 1
	}
	if mins < 60 {
		return fmt.Sprintf("预计约剩 %d 分钟", mins)
	}
	hrs := mins / 60
	remMins := mins % 60
	if remMins == 0 {
		return fmt.Sprintf("预计约剩 %d 小时", hrs)
	}
	return fmt.Sprintf("预计约剩 %d 小时 %d 分钟", hrs, remMins)
}

func planEmbeddingWorkload(ctx context.Context, client graphQueryer, embedder embedderPort, cfg Config) (nTextEp, nMixedEp, nFileAsset, nMediaAsset, nDocs int) {
	allowedMods := embedder.FilterAssetModalities(ctx, allowedAssetModalities(cfg))
	canIndexImages := cfg.IndexImages && slices.Contains(allowedMods, "image")
	qr, err := client.Query(ctx, `
		OPTIONAL MATCH (e:Episode)
		WHERE e.embedding IS NULL AND COALESCE(e.embed_skip, false) = false AND COALESCE(e.snippet, '') <> ''
		WITH sum(CASE WHEN $idx_img AND COALESCE(e.fused_image_path, '') <> '' THEN 1 ELSE 0 END) AS n_mixed,
		     sum(CASE WHEN NOT ($idx_img AND COALESCE(e.fused_image_path, '') <> '') THEN 1 ELSE 0 END) AS n_text
		OPTIONAL MATCH (a:Asset)
		WHERE a.embedding IS NULL
		  AND COALESCE(a.embed_failed, false) = false
		  AND a.modality IN $mods
		  AND (a.modality = 'file'
		       OR (a.modality = 'audio' AND COALESCE(a.audio_wav_path, '') <> '')
		       OR (a.modality IN ['image', 'video'] AND COALESCE(a.local_path, '') <> ''))
		WITH n_mixed, n_text,
		     sum(CASE WHEN a.modality = 'file' THEN 1 ELSE 0 END) AS n_file,
		     sum(CASE WHEN a.modality <> 'file' THEN 1 ELSE 0 END) AS n_media
		OPTIONAL MATCH (d:Asset)
		WHERE $idx_docs AND d.modality = 'file' AND COALESCE(d.local_path, '') <> '' AND COALESCE(d.doc_indexed, false) = false
		RETURN n_text, n_mixed, n_file, n_media, count(d) AS n_docs
	`, map[string]any{
		"idx_img":  canIndexImages,
		"idx_docs": cfg.IndexDocs,
		"mods":     allowedMods,
	})
	if err != nil || qr == nil || len(qr.Rows) == 0 {
		return 0, 0, 0, 0, 0
	}
	r := qr.Rows[0]
	return asInt(r["n_text"]), asInt(r["n_mixed"]), asInt(r["n_file"]), asInt(r["n_media"]), asInt(r["n_docs"])
}

func runIncrementalSync(
	ctx context.Context,
	client graphQueryer,
	embedder embedderPort,
	ds DataSource,
	cfg Config,
	docExtractor *docindex.Extractor,
	fullRebuild bool,
	isAuto bool,
	report func(SyncProgress),
) (SyncProgress, bool, error) {
	var eta workloadETATracker
	emit := func(stage, label string, pct, done, total int, detail string) {
		if report != nil {
			etaStr := ""
			if stage == "embed_episodes" || stage == "embed_assets" || stage == "embed_docs" {
				pct = eta.weightedPercent(35, 95, pct)
				etaStr = eta.etaText(time.Now())
			}
			report(SyncProgress{
				Running:    true,
				Stage:      stage,
				StageLabel: label,
				Percent:    pct,
				Done:       done,
				Total:      total,
				Detail:     detail,
				ETAText:    etaStr,
			})
		}
	}

	if !isAuto {
		emit("init", "准备索引环境", 2, 0, 0, "初始化本地索引结构")
	}
	smeta, err := ensureSchema(ctx, client, cfg)
	if err != nil {
		return SyncProgress{}, false, err
	}
	if !fullRebuild && smeta.Mismatch {
		return SyncProgress{}, false, fmt.Errorf("%w: %s", ErrIndexMismatch, smeta.MismatchReason)
	}
	var (
		afterLID        int64
		prevCacheDigest string
		prevSyncUnix    int64
	)
	if !fullRebuild {
		if wm, ok := readSyncWatermark(ctx, client); ok {
			afterLID = wm.LastLID
			prevCacheDigest = wm.CacheDigest
			prevSyncUnix = wm.LastSyncUnix
		}
	}

	var stopScanBeat func()
	if !isAuto {
		emit("scan", "扫描聊天记录与文件", 5, 0, 0, "正在读取历史消息、联系人与本地附件")
		scanStart := time.Now()
		beatCtx, beatCancel := context.WithCancel(ctx)
		beatDone := make(chan struct{})
		go func() {
			defer close(beatDone)
			tk := time.NewTicker(1 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-beatCtx.Done():
					return
				case now := <-tk.C:
					secs := int(now.Sub(scanStart).Seconds())
					pct := min(14, 5+secs/4)
					emit("scan", "扫描聊天记录与文件", pct, 0, 0, fmt.Sprintf("正在读取历史消息与本地附件（已用时 %d 秒）…", secs))
				}
			}
		}()
		stopScanBeat = func() {
			beatCancel()
			<-beatDone
		}
	}
	curCacheDigest := ds.MediaCacheFingerprint()
	msgs, members, err := ds.ExportKGDelta(ctx, afterLID)
	if stopScanBeat != nil {
		stopScanBeat()
	}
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
		hasPending, perr := hasPendingVectorOrDocWork(ctx, client, embedder, cfg)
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
				StageLabel:   "索引已是最新",
				Percent:      100,
				Detail:       "当前索引已是最新，无新增消息或文件",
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
		emit("scan", "后台定时同步", 10, 0, 0, fmt.Sprintf("发现 %d 条新消息 / %d 个新缓存本地文件，开始更新", len(msgs), newlyCachedCount))
	}

	maxLID := afterLID
	for _, m := range msgs {
		if m.LID > maxLID {
			maxLID = m.LID
		}
	}

	var (
		selfUID  int64
		episodes []builtEpisode
		assets   []builtAsset
	)
	if len(msgs) > 0 || afterLID == 0 || fullRebuild {
		if !isAuto && len(msgs) > 0 {
			emit("episodes", "整理对话段与附件", 16, 0, len(msgs), fmt.Sprintf("已读取 %d 条消息，正在按会话切分对话段…", len(msgs)))
		}
		meta, _ := ds.ExportKGMetadata(ctx)
		selfUID = meta.SelfUID
		if selfUID <= 0 {
			selfUID = ds.SelfUID()
		}
		if len(meta.FavoritedMsgLIDs) > 0 {
			for i := range msgs {
				if _, ok := meta.FavoritedMsgLIDs[msgs[i].LID]; ok {
					msgs[i].IsFavorited = true
				}
			}
		}

		var mentions []edgeMention
		var replies []edgeReply
		episodes, assets, mentions, replies = buildEpisodesAndAssets(msgs, selfUID)
		includeAllMembers := fullRebuild || afterLID == 0
		if err := upsertGraphDelta(ctx, client, msgs, members, episodes, assets, mentions, replies, includeAllMembers, emit); err != nil {
			return SyncProgress{}, false, err
		}
		if err := syncMetadata(ctx, client, meta); err != nil {
			return SyncProgress{}, false, err
		}
		// Persist graph watermark immediately after graph upsert so pausing during vector
		// embedding resumes instantaneously from pending embeddings without re-scanning SQLite.
		_, _ = client.Query(ctx, `
			MERGE (m:SyncMeta {key: 'watermark'})
			SET m.last_lid = $lid,
			    m.last_lid_str = $lid_str,
			    m.cache_digest = $cd,
			    m.self_uid = $suid
		`, map[string]any{
			"lid":     maxLID,
			"lid_str": strconv.FormatInt(maxLID, 10),
			"cd":      curCacheDigest,
			"suid":    strconv.FormatInt(selfUID, 10),
		})
	} else {
		selfUID = ds.SelfUID()
	}

	embedErrNote := ""
	probe := embedder.Probe(ctx)
	if probe.Healthy {
		nText, nMixed, nFile, nMedia, nDocs := planEmbeddingWorkload(ctx, client, embedder, cfg)
		eta.setPlan(nText, nMixed, nFile, nMedia, nDocs)
		if note, err := embedPendingEpisodes(ctx, client, embedder, episodes, cfg, &eta, emit); err != nil {
			return SyncProgress{}, false, err
		} else if note != "" {
			embedErrNote = note
		}
		if assetNote, err := embedPendingAssets(ctx, client, embedder, cfg, &eta, emit); err != nil {
			return SyncProgress{}, false, err
		} else if assetNote != "" {
			if embedErrNote != "" {
				embedErrNote += "；" + assetNote
			} else {
				embedErrNote = assetNote
			}
		}
		if cfg.IndexDocs {
			if err := indexPendingDocuments(ctx, client, embedder, cfg, docExtractor, &eta, emit); err != nil {
				return SyncProgress{}, false, err
			}
		}
	} else {
		embedErrNote = "智能模型暂未连接，本次仅完成了关键词索引同步"
		if probe.Error != "" {
			embedErrNote += " (" + probe.Error + ")"
		}
	}

	nowUnix := time.Now().Unix()
	emit("checkpoint", "保存索引", 96, 1, 1, "正在写入本地索引文件")
	if _, err := client.Query(ctx, `
		MERGE (m:SyncMeta {key: 'watermark'})
		SET m.last_lid = $lid,
		    m.last_lid_str = $lid_str,
		    m.last_sync_unix = $ts,
		    m.cache_digest = $cd,
		    m.self_uid = $suid,
		    m.user_paused = false
	`, map[string]any{
		"lid":     maxLID,
		"lid_str": strconv.FormatInt(maxLID, 10),
		"ts":      nowUnix,
		"cd":      curCacheDigest,
		"suid":    strconv.FormatInt(selfUID, 10),
	}); err != nil {
		return SyncProgress{}, false, err
	}
	_ = client.Checkpoint(ctx)

	detail := fmt.Sprintf("同步完成：新增 %d 条消息 → %d 个对话段 / %d 个文件与媒体", len(msgs), len(episodes), len(assets))
	if newlyCachedCount > 0 {
		detail += fmt.Sprintf("；新发现 %d 个本地图片或文件已纳入索引", newlyCachedCount)
	}
	if embedErrNote != "" {
		detail += "；" + embedErrNote
	}
	finalProg := SyncProgress{
		Running:      false,
		Stage:        "done",
		StageLabel:   "索引同步完成",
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

func hasPendingVectorOrDocWork(ctx context.Context, client graphQueryer, embedder embedderPort, cfg Config) (bool, error) {
	if qr, err := client.Query(ctx, `MATCH (e:Episode) WHERE e.embedding IS NULL AND COALESCE(e.embed_skip, false) = false AND COALESCE(e.snippet, '') <> '' RETURN e.ep_id AS id LIMIT 1`, nil); err != nil {
		return false, err
	} else if qr != nil && len(qr.Rows) > 0 {
		return true, nil
	}

	mods := allowedAssetModalities(cfg)
	if embedder != nil {
		mods = embedder.FilterAssetModalities(ctx, mods)
	}
	if len(mods) > 0 {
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
	client graphQueryer,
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
	client graphQueryer,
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

	addPerson := func(uid int64, name string, deptID int64, dept, l2Dept, job string) {
		if uid <= 0 {
			return
		}
		k := strconv.FormatInt(uid, 10)
		did := ""
		if deptID > 0 {
			did = strconv.FormatInt(deptID, 10)
		}
		if existing, ok := persons[k]; ok {
			if existing["name"] == "" && name != "" {
				existing["name"] = strings.TrimSpace(name)
			}
			if existing["dept"] == "" && dept != "" {
				existing["dept"] = strings.TrimSpace(dept)
			}
			if existing["dept_id"] == "" && did != "" {
				existing["dept_id"] = did
			}
			if existing["l2_dept"] == "" && l2Dept != "" {
				existing["l2_dept"] = strings.TrimSpace(l2Dept)
			}
			if existing["job"] == "" && job != "" {
				existing["job"] = strings.TrimSpace(job)
			}
			return
		}
		persons[k] = map[string]any{
			"uid":     k,
			"name":    strings.TrimSpace(name),
			"dept_id": did,
			"dept":    strings.TrimSpace(dept),
			"l2_dept": strings.TrimSpace(l2Dept),
			"job":     strings.TrimSpace(job),
		}
	}

	for _, mem := range members {
		if mem.UID <= 0 || mem.ConvLID <= 0 {
			continue
		}
		if !includeAllMembers && !touchedConvs[mem.ConvLID] {
			continue
		}
		addPerson(mem.UID, mem.Name, mem.DeptID, mem.Dept, mem.L2Dept, mem.Job)
		memberEdges = append(memberEdges, map[string]any{
			"uid":     strconv.FormatInt(mem.UID, 10),
			"conv_id": strconv.FormatInt(mem.ConvLID, 10),
		})
	}
	for _, m := range msgs {
		addPerson(m.SenderUID, m.SenderName, m.SenderDeptID, m.SenderDept, m.SenderL2Dept, m.SenderJob)
		for _, targetUID := range m.MentionUIDs {
			addPerson(targetUID, "", 0, "", "", "")
		}
		if m.ReplyToUID > 0 {
			addPerson(m.ReplyToUID, "", 0, "", "", "")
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

	emit("graph", "整理对话与关系", 20, 0, len(episodes)+len(assets),
		fmt.Sprintf("人物 %d · 会话 %d · 对话段 %d · 媒体资产 %d", len(persons), len(convs), len(episodes), len(assets)))

	personRows := make([]map[string]any, 0, len(persons))
	for _, r := range persons {
		personRows = append(personRows, r)
	}
	if err := unwindBatches(ctx, client, personRows, `
		UNWIND $rows AS r
		MERGE (p:Person {uid: r.uid})
		SET p.name = CASE WHEN r.name <> '' THEN r.name WHEN coalesce(p.name, '') <> '' THEN p.name ELSE '成员 ' + r.uid END,
		    p.dept_id = CASE WHEN r.dept_id <> '' THEN r.dept_id ELSE coalesce(p.dept_id, '') END,
		    p.dept = CASE WHEN r.dept <> '' THEN r.dept ELSE coalesce(p.dept, '') END,
		    p.l2_dept = CASE WHEN r.l2_dept <> '' THEN r.l2_dept ELSE coalesce(p.l2_dept, '') END,
		    p.job = CASE WHEN r.job <> '' THEN r.job ELSE coalesce(p.job, '') END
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
			"conv_category":     ep.ConvCategory,
			"modality":          ep.Modality,
			"ym":                ep.YM,
			"start_ts":          ep.StartTS,
			"end_ts":            ep.EndTS,
			"first_msg_lid":     ep.FirstMsgLID,
			"participant_count": ep.ParticipantCount,
			"msg_count":         ep.MsgCount,
			"has_self":          ep.HasSelf,
			"self_msg_count":    ep.SelfMsgCount,
			"is_favorited":      ep.IsFavorited,
			"has_forward":       ep.HasForward,
			"embed_skip":        ep.EmbedSkip,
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
		    e.conv_category = r.conv_category,
		    e.modality = r.modality,
		    e.ym = r.ym,
		    e.start_ts = r.start_ts,
		    e.end_ts = r.end_ts,
		    e.first_msg_lid = r.first_msg_lid,
		    e.participant_count = r.participant_count,
		    e.msg_count = r.msg_count,
		    e.has_self = r.has_self,
		    e.self_msg_count = r.self_msg_count,
		    e.is_favorited = r.is_favorited,
		    e.has_forward = r.has_forward,
		    e.embed_skip = CASE WHEN e.embedding IS NULL THEN r.embed_skip ELSE false END,
		    e.snippet = r.snippet,
		    e.embed_text = CASE WHEN e.embedding IS NULL AND NOT r.embed_skip THEN r.embed_text ELSE coalesce(e.embed_text, '') END,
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
			"conv_category":  a.ConvCategory,
			"sender_uid":     a.SenderUID,
			"sender_name":    a.SenderName,
			"sender_l2_dept": a.SenderL2Dept,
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
			"is_favorited":   a.IsFavorited,
			"context_text":   truncateRunes(a.ContextText, 240),
			"lexical_text":   a.LexicalText,
		})
	}
	if err := unwindBatches(ctx, client, assetRows, `
		UNWIND $rows AS r
		MERGE (a:Asset {asset_id: r.asset_id})
		SET a.conv_id = r.conv_id,
		    a.conv_title = r.conv_title,
		    a.conv_category = r.conv_category,
		    a.sender_uid = r.sender_uid,
		    a.sender_name = r.sender_name,
		    a.sender_l2_dept = r.sender_l2_dept,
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
		    a.is_favorited = r.is_favorited,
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

// syncMetadata upserts the organizational Department tree, enriched Person profiles (l2_dept, job),
// Conversation hygiene flags (is_bot, is_broadcast, self_msg_ratio), and favorited badges.
func syncMetadata(
	ctx context.Context,
	client graphQueryer,
	meta SourceMetadata,
) error {
	if len(meta.Departments) > 0 {
		deptRows := make([]map[string]any, 0, len(meta.Departments))
		parentRows := make([]map[string]any, 0, len(meta.Departments))
		for _, d := range meta.Departments {
			if d.DeptID <= 0 {
				continue
			}
			did := strconv.FormatInt(d.DeptID, 10)
			pid := ""
			if d.ParentID > 0 {
				pid = strconv.FormatInt(d.ParentID, 10)
				parentRows = append(parentRows, map[string]any{"child": did, "parent": pid})
			}
			deptRows = append(deptRows, map[string]any{
				"dept_id":   did,
				"parent_id": pid,
				"name":      d.Name,
				"level":     d.Level,
				"l2_name":   d.L2Name,
				"path":      d.Path,
			})
		}
		if err := unwindBatches(ctx, client, deptRows, `
			UNWIND $rows AS r
			MERGE (d:Department {dept_id: r.dept_id})
			SET d.parent_id = r.parent_id,
			    d.name = r.name,
			    d.level = r.level,
			    d.l2_name = r.l2_name,
			    d.path = r.path
		`); err != nil {
			return err
		}
		if err := unwindBatches(ctx, client, parentRows, `
			UNWIND $rows AS r
			MATCH (p:Department {dept_id: r.parent}), (c:Department {dept_id: r.child})
			MERGE (p)-[:PARENT_OF]->(c)
		`); err != nil {
			return err
		}
	}

	if len(meta.Persons) > 0 {
		pRows := make([]map[string]any, 0, len(meta.Persons))
		inDeptRows := make([]map[string]any, 0, len(meta.Persons))
		for _, p := range meta.Persons {
			if p.UID <= 0 {
				continue
			}
			uid := strconv.FormatInt(p.UID, 10)
			did := ""
			if p.DeptID > 0 {
				did = strconv.FormatInt(p.DeptID, 10)
				inDeptRows = append(inDeptRows, map[string]any{"uid": uid, "dept_id": did, "job": p.Job})
			}
			pRows = append(pRows, map[string]any{
				"uid":     uid,
				"name":    strings.TrimSpace(p.Name),
				"dept_id": did,
				"dept":    strings.TrimSpace(p.Dept),
				"l2_dept": strings.TrimSpace(p.L2Dept),
				"job":     strings.TrimSpace(p.Job),
			})
		}
		if err := unwindBatches(ctx, client, pRows, `
			UNWIND $rows AS r
			MATCH (p:Person {uid: r.uid})
			SET p.name = CASE WHEN r.name <> '' THEN r.name ELSE p.name END,
			    p.dept_id = CASE WHEN r.dept_id <> '' THEN r.dept_id ELSE coalesce(p.dept_id, '') END,
			    p.dept = CASE WHEN r.dept <> '' THEN r.dept ELSE coalesce(p.dept, '') END,
			    p.l2_dept = CASE WHEN r.l2_dept <> '' THEN r.l2_dept ELSE coalesce(p.l2_dept, '') END,
			    p.job = CASE WHEN r.job <> '' THEN r.job ELSE coalesce(p.job, '') END
		`); err != nil {
			return err
		}
		if err := unwindBatches(ctx, client, inDeptRows, `
			UNWIND $rows AS r
			MATCH (p:Person {uid: r.uid}), (d:Department {dept_id: r.dept_id})
			MERGE (p)-[rel:IN_DEPT]->(d)
			SET rel.job = r.job
		`); err != nil {
			return err
		}
	}

	if len(meta.Conversations) > 0 {
		cRows := make([]map[string]any, 0, len(meta.Conversations))
		for _, c := range meta.Conversations {
			if c.ConvLID <= 0 {
				continue
			}
			cRows = append(cRows, map[string]any{
				"conv_id":        strconv.FormatInt(c.ConvLID, 10),
				"title":          c.Title,
				"category":       c.Category,
				"is_bot":         c.IsBot,
				"is_broadcast":   c.IsBroadcast,
				"is_sticky":      c.IsSticky,
				"is_exited":      c.IsExited,
				"member_count":   c.MemberCount,
				"self_msg_ratio": c.SelfMsgRatio,
			})
		}
		if err := unwindBatches(ctx, client, cRows, `
			UNWIND $rows AS r
			MATCH (c:Conversation {conv_id: r.conv_id})
			SET c.title = CASE WHEN r.title <> '' THEN r.title ELSE c.title END,
			    c.category = CASE WHEN r.category <> '' THEN r.category ELSE c.category END,
			    c.is_bot = r.is_bot,
			    c.is_broadcast = r.is_broadcast,
			    c.is_sticky = r.is_sticky,
			    c.is_exited = r.is_exited,
			    c.member_count = r.member_count,
			    c.self_msg_ratio = r.self_msg_ratio
		`); err != nil {
			return err
		}
	}

	if len(meta.FavoritedMsgLIDs) > 0 {
		favRows := make([]map[string]any, 0, len(meta.FavoritedMsgLIDs))
		for lid := range meta.FavoritedMsgLIDs {
			favRows = append(favRows, map[string]any{"msg_lid": strconv.FormatInt(lid, 10)})
		}
		_ = unwindBatches(ctx, client, favRows, `
			UNWIND $rows AS r
			OPTIONAL MATCH (a:Asset {asset_id: 'asset_' + r.msg_lid})
			FOREACH (_ IN CASE WHEN a IS NOT NULL THEN [1] ELSE [] END | SET a.is_favorited = true)
		`)
		_ = unwindBatches(ctx, client, favRows, `
			UNWIND $rows AS r
			OPTIONAL MATCH (e:Episode) WHERE e.first_msg_lid = r.msg_lid
			FOREACH (_ IN CASE WHEN e IS NOT NULL THEN [1] ELSE [] END | SET e.is_favorited = true)
		`)
	}
	return nil
}

func embedPendingEpisodes(
	ctx context.Context,
	client graphQueryer,
	embedder embedderPort,
	episodes []builtEpisode,
	cfg Config,
	eta *workloadETATracker,
	emit progressEmitter,
) (string, error) {
	epByID := make(map[string]builtEpisode, len(episodes))
	for _, ep := range episodes {
		epByID[ep.EpID] = ep
	}
	pendingEpRes, err := client.Query(ctx, `
		MATCH (e:Episode)
		WHERE e.embedding IS NULL
		  AND COALESCE(e.embed_skip, false) = false
		  AND e.snippet <> ''
		RETURN e.ep_id AS ep_id, e.snippet AS snippet, e.embed_text AS embed_text,
		       e.fused_image_path AS fused_image_path, e.conv_title AS conv_title,
		       e.modality AS modality
		ORDER BY e.end_ts DESC
	`, nil)
	if err != nil {
		return "", fmt.Errorf("查询待编码对话段失败: %w", err)
	}
	if pendingEpRes == nil || len(pendingEpRes.Rows) == 0 {
		return "", nil
	}

	type mixedItem struct{ epID, imgPath, text string }
	var (
		textItems      []textBatchItem
		mixedItems     []mixedItem
		canEmbedImages = cfg.IndexImages && slices.Contains(embedder.FilterAssetModalities(ctx, []string{"image"}), "image")
	)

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
		if fusedPath != "" && canEmbedImages {
			mixedItems = append(mixedItems, mixedItem{epID: epID, imgPath: fusedPath, text: txt})
			continue
		}
		if title := asString(row["conv_title"]); title != "" {
			txt = "[" + title + "] " + txt
		}
		textItems = append(textItems, textBatchItem{ID: epID, Text: truncateRunes(txt, 1200)})
	}

	totalEp := len(textItems) + len(mixedItems)
	if totalEp == 0 {
		return "", nil
	}
	emit("embed_episodes", "建立对话搜索索引", 35, 0, totalEp,
		fmt.Sprintf("共 %d 个对话段待处理", totalEp))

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

	imgWorkers := embedder.MediaConcurrency()
	warnNote, batchErr := embedder.EmbedTextBatchStream(ctx, textItems, func(encoded []encodedTextItem, batchLen int) error {
		vecMu.Lock()
		for _, enc := range encoded {
			vecWriteRows = append(vecWriteRows, map[string]any{"ep_id": enc.ID, "emb": enc.Vec})
		}
		needFlush := len(vecWriteRows) >= embedFlushChunk
		vecMu.Unlock()
		if needFlush {
			if ferr := flushEpisodeVecs(); ferr != nil {
				return ferr
			}
		}
		eta.advance(time.Now(), float64(batchLen)*etaWeightTextEp)
		d := int(doneEp.Add(int64(batchLen)))
		pct := 35 + (d * 27 / max(1, totalEp))
		emit("embed_episodes", "建立对话搜索索引", pct, d, totalEp, fmt.Sprintf("已完成 %d / %d 个对话段", d, totalEp))
		return nil
	})
	embedErrNote = warnNote
	if batchErr != nil {
		_ = flushEpisodeVecs()
		return embedErrNote, batchErr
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
			sem := make(chan struct{}, imgWorkers)
			var (
				wg        sync.WaitGroup
				skipEpIDs []map[string]any
			)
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
					} else if ctx.Err() == nil && strings.TrimSpace(it.text) == "" && isPermanentAssetEmbedErr(eerr) {
						vecMu.Lock()
						skipEpIDs = append(skipEpIDs, map[string]any{"ep_id": it.epID})
						vecMu.Unlock()
					}
					eta.advance(time.Now(), etaWeightVision)
					d := int(doneEp.Add(1))
					pct := 35 + (d * 27 / max(1, totalEp))
					emit("embed_episodes", "建立图文对话索引", pct, d, totalEp, fmt.Sprintf("已完成 %d / %d 个对话段", d, totalEp))
				}(item)
			}
			wg.Wait()
			if len(skipEpIDs) > 0 {
				flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = unwindBatches(flushCtx, client, skipEpIDs, `
					UNWIND $rows AS r
					MATCH (e:Episode {ep_id: r.ep_id})
					SET e.embed_skip = true, e.embed_text = ''
				`)
				flushCancel()
			}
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
	client graphQueryer,
	embedder embedderPort,
	cfg Config,
	eta *workloadETATracker,
	emit progressEmitter,
) (string, error) {
	allowedMods := embedder.FilterAssetModalities(ctx, allowedAssetModalities(cfg))
	if len(allowedMods) == 0 {
		return "", nil
	}

	pendingAssetsRes, err := client.Query(ctx, `
		MATCH (a:Asset)
		WHERE a.embedding IS NULL
		  AND COALESCE(a.embed_failed, false) = false
		  AND a.modality IN $mods
		  AND (a.modality = 'file'
		       OR (a.modality = 'audio' AND COALESCE(a.audio_wav_path, '') <> '')
		       OR (a.modality = 'video' AND COALESCE(a.local_path, '') <> '')
		       OR (a.modality = 'image' AND COALESCE(a.local_path, '') <> ''))
		RETURN a.asset_id AS asset_id, a.modality AS modality, a.local_path AS local_path,
		       a.audio_wav_path AS audio_wav_path, a.file_name AS file_name,
		       a.context_text AS context_text, a.conv_title AS conv_title
		ORDER BY a.send_time DESC
	`, map[string]any{"mods": allowedMods})
	if err != nil {
		return "", fmt.Errorf("查询待索引媒体资产失败: %w", err)
	}
	if pendingAssetsRes == nil || len(pendingAssetsRes.Rows) == 0 {
		return "", nil
	}

	totalAssets := len(pendingAssetsRes.Rows)
	emit("embed_assets", "建立图片与媒体索引", 62, 0, totalAssets,
		fmt.Sprintf("正在为 %d 个图片与媒体建立智能索引", totalAssets))

	var (
		doneAssets         atomic.Int64
		totalTransientErrs int
		firstTransientErr  error
	)

	// Process in periodic flush chunks so memory stays bounded and canceling mid-run
	// preserves every already-encoded chunk inside RelateDB.
	for chunkStart := 0; chunkStart < totalAssets; chunkStart += embedFlushChunk {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		chunkEnd := min(chunkStart+embedFlushChunk, totalAssets)
		chunkRows := pendingAssetsRes.Rows[chunkStart:chunkEnd]

		var (
			assetVecRows       = make([]map[string]any, 0, len(chunkRows))
			failedIDs          = make([]map[string]any, 0, 8)
			chunkTransientErrs int
			chunkFirstErr      error
			modOK              = make(map[string]int, 4)
			modTransientErrs   = make(map[string]int, 4)
			modFirstErr        = make(map[string]error, 4)
			aMu                sync.Mutex
			wg                 sync.WaitGroup
		)
		sem := make(chan struct{}, embedder.MediaConcurrency())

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
						vec, eerr = embedder.EmbedAssetImage(ctx, localPath, convTitle+" "+ctxText)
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
					modOK[mod]++
					aMu.Unlock()
				} else if ctx.Err() == nil && (permanent || isPermanentAssetEmbedErr(eerr)) {
					aMu.Lock()
					failedIDs = append(failedIDs, map[string]any{"asset_id": assetID})
					aMu.Unlock()
				} else if ctx.Err() == nil && eerr != nil && !errors.Is(eerr, errModalityUnsupported) {
					aMu.Lock()
					chunkTransientErrs++
					modTransientErrs[mod]++
					if chunkFirstErr == nil {
						chunkFirstErr = eerr
					}
					if modFirstErr[mod] == nil {
						modFirstErr[mod] = eerr
					}
					aMu.Unlock()
				}
				if mod == "file" {
					eta.advance(time.Now(), etaWeightFileAsset)
				} else {
					eta.advance(time.Now(), etaWeightVision)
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
				emit("embed_assets", "建立图片与媒体索引", pct, d, totalAssets, detail)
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
				return "", err
			}
		}
		flushCancel()

		if chunkTransientErrs > 0 {
			totalTransientErrs += chunkTransientErrs
			if firstTransientErr == nil {
				firstTransientErr = chunkFirstErr
			}
			// Fail fast if every non-canceled asset in this chunk failed with a systemic/runtime error,
			// OR if an entire modality (e.g. vision on images) failed >= 8 times with 0 successes in a mixed chunk.
			if ctx.Err() == nil {
				if len(assetVecRows) == 0 && len(failedIDs) == 0 {
					return "", fmt.Errorf("图片与媒体索引建立失败: %w", chunkFirstErr)
				}
				for mod, errCnt := range modTransientErrs {
					if errCnt >= 8 && modOK[mod] == 0 {
						return "", fmt.Errorf("图片与媒体索引建立失败: %w", modFirstErr[mod])
					}
				}
			}
		}
	}
	var warnNote string
	if totalTransientErrs > 0 && firstTransientErr != nil {
		warnNote = fmt.Sprintf("有 %d 个图片或媒体暂未能建立索引（%v）", totalTransientErrs, truncateRunes(firstTransientErr.Error(), 80))
	}
	return warnNote, ctx.Err()
}

func isPermanentAssetEmbedErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return true
	}
	s := err.Error()
	low := strings.ToLower(s)
	return strings.Contains(s, "no such file") ||
		strings.Contains(s, "cannot find the file") ||
		strings.Contains(s, "超出") ||
		strings.Contains(s, "非有效") ||
		strings.Contains(s, "非标准") ||
		strings.Contains(s, "无效图片尺寸") ||
		strings.Contains(s, "图片解码失败") ||
		strings.Contains(s, "图片数据为空") ||
		strings.Contains(low, "embedding http 413") ||
		strings.Contains(low, "embedding http 415") ||
		strings.Contains(low, "failed to load image") ||
		strings.Contains(low, "invalid image") ||
		strings.Contains(low, "unsupported image") ||
		strings.Contains(low, "cannot decode image")
}

func indexPendingDocuments(
	ctx context.Context,
	client graphQueryer,
	embedder embedderPort,
	cfg Config,
	docExtractor *docindex.Extractor,
	eta *workloadETATracker,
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
	emit("embed_docs", "解析文档与 PDF 内容", 80, 0, totalDocs,
		fmt.Sprintf("正在按路线 1C 解析 %d 份本地文档", totalDocs))

	if docExtractor == nil {
		docExtractor = docindex.NewExtractor()
	}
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
			emit("embed_docs", "解析文档与 PDF 内容", donePct, idx+1, totalDocs,
				fmt.Sprintf("已处理 %d / %d 份文档（跳过非文档 %s · 累计 %d 切片）", idx+1, totalDocs, truncateRunes(fileName, 20), totalUnits))
			continue
		}

		emit("embed_docs", "解析文档与 PDF 内容", startPct, idx, totalDocs,
			fmt.Sprintf("正在解析第 %d / %d 份文档：%s（累计 %d 切片）", idx+1, totalDocs, truncateRunes(fileName, 24), totalUnits))

		extracted, derr := docExtractor.Extract(ctx, localPath, docindex.Options{
			FileName:       fileName,
			MaxVisualPages: cfg.MaxDocVisualPages,
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if derr != nil || extracted == nil {
			_, _ = client.Query(ctx, `MATCH (a:Asset {asset_id: $id}) SET a.doc_indexed = true, a.doc_route = 'error'`, map[string]any{"id": assetID})
			donePct := 80 + ((idx + 1) * 15 / max(1, totalDocs))
			emit("embed_docs", "解析文档与 PDF 内容", donePct, idx+1, totalDocs,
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
				if !errors.Is(eerr, errModalityUnsupported) && !isPermanentAssetEmbedErr(eerr) {
					hadEmbedFailure = true
				}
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
				if !errors.Is(eerr, errModalityUnsupported) && !isPermanentAssetEmbedErr(eerr) {
					hadEmbedFailure = true
				}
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

		eta.advance(time.Now(), etaWeightDoc)
		totalUnits += len(unitRows)
		pct := 80 + ((idx + 1) * 15 / max(1, totalDocs))
		emit("embed_docs", "解析文档与 PDF 内容", pct, idx+1, totalDocs,
			fmt.Sprintf("已完成 %d / %d 份文档（%s · %s · +%d 切片，累计 %d）", idx+1, totalDocs, truncateRunes(fileName, 22), extracted.Route, len(unitRows), totalUnits))
	}
	return nil
}

func buildEpisodesAndAssets(msgs []SourceMessage, selfUID int64) ([]builtEpisode, []builtAsset, []edgeMention, []edgeReply) {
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
				textParts    []string
				snippetParts []string
				rawTexts     []string
				mediaNames   []string
				participants = make(map[int64]int)
				winMentions  []edgeMention
				winReplies   []edgeReply
				hasMedia     bool
				hasFav       bool
				hasFwd       bool
				fusedImg     string
				fusedImgTS   int64
				fusedImgUID  int64
				firstMsg     = w[0]
				lastMsg      = w[len(w)-1]
				convTitle    = strings.TrimSpace(firstMsg.ConvTitle)
				convCat      = firstMsg.ConvCategory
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
				if m.IsFavorited {
					hasFav = true
				}
				if m.HasForward {
					hasFwd = true
				}
				txt := strings.TrimSpace(m.Text)
				if txt != "" {
					rawTexts = append(rawTexts, txt)
					prefix := ""
					if m.SenderName != "" {
						prefix = m.SenderName + ": "
					}
					textParts = append(textParts, prefix+txt)
					singleLine := strings.Join(strings.Fields(txt), " ")
					if singleLine != "" {
						snippetParts = append(snippetParts, prefix+singleLine)
					}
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
					if mn := strings.TrimSpace(m.MediaName); mn != "" {
						mediaNames = append(mediaNames, mn)
					}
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

			snippet := truncateRunes(strings.Join(snippetParts, "\n"), 220)
			if snippet == "" && hasMedia {
				snippet = "[多模态媒体消息]"
			}

			// Skip expensive AI vector calculation for pure-media shell episodes (whose assets are
			// already embedded separately) and low-semantic chatter/acknowledgement chains, while
			// preserving 100% of graph relationships, Glimmer analytics, and lexical keyword search.
			embedSkip := !hasFav && fusedPath == "" && (plainBody == "" || shouldSkipEpisodeEmbedding(rawTexts))
			embedText := ""
			if !embedSkip {
				embedText = truncateRunes(fullText, 1600)
			}
			lexicalInput := convTitle + " " + truncateRunes(fullText, 1200)
			if len(mediaNames) > 0 {
				lexicalInput += " " + strings.Join(mediaNames, " ")
			}

			selfMsgCnt := 0
			if selfUID > 0 {
				selfMsgCnt = participants[selfUID]
			}
			episodes = append(episodes, builtEpisode{
				EpID:             epID,
				ConvID:           convIDStr,
				ConvTitle:        convTitle,
				ConvCategory:     convCat,
				Modality:         epModality,
				YM:               ym,
				StartTS:          firstMsg.SendTime,
				EndTS:            lastMsg.SendTime,
				FirstMsgLID:      strconv.FormatInt(firstMsg.LID, 10),
				ParticipantCount: len(participants),
				MsgCount:         len(w),
				HasSelf:          selfMsgCnt > 0,
				SelfMsgCount:     selfMsgCnt,
				IsFavorited:      hasFav,
				HasForward:       hasFwd,
				EmbedSkip:        embedSkip,
				Snippet:          snippet,
				FullText:         embedText,
				LexicalText:      tokenizeLexical(lexicalInput),
				FusedImagePath:   fusedPath,
				Participants:     participants,
			})
		}
	}

	return episodes, assets, mentions, replies
}

// shouldSkipEpisodeEmbedding reports whether every message in a text-only episode window is
// pure low-semantic chatter (acknowledgements, greetings, emoji reactions, roll-call "+1", or
// context-free ping phrases) with zero topical nouns/verbs worth sending to vector embedding.
func shouldSkipEpisodeEmbedding(rawTexts []string) bool {
	if len(rawTexts) == 0 {
		return true
	}
	for _, msg := range rawTexts {
		if !isLowSemanticMessage(msg) {
			return false
		}
	}
	return true
}

func isLowSemanticMessage(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || reNoiseMsg.MatchString(s) {
		return true
	}
	s = reAtMention.ReplaceAllString(s, " ")
	s = reWeComBracketTag.ReplaceAllString(s, " ")

	var (
		runes       []rune
		letterCount int
		digitCount  int
	)
	for _, r := range s {
		switch {
		case unicode.IsLetter(r):
			letterCount++
			runes = append(runes, unicode.ToLower(r))
		case unicode.IsDigit(r):
			digitCount++
			runes = append(runes, r)
		}
	}
	if letterCount == 0 {
		return digitCount <= 6
	}
	if len(runes) > 16 {
		return false
	}
	cleaned := strings.TrimRight(string(runes), "哈呀啦呢哦噢吧哒哇嘞捏哟嘛呗昂滴")
	if cleaned == "" {
		return true
	}
	if len([]rune(cleaned)) > 14 {
		return false
	}
	if reChatterCore.MatchString(cleaned) {
		return true
	}
	return reChatterComposed.MatchString(cleaned) && !rePoliteOnly.MatchString(cleaned)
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
		ConvCategory: m.ConvCategory,
		SenderUID:    strconv.FormatInt(m.SenderUID, 10),
		SenderName:   m.SenderName,
		SenderL2Dept: m.SenderL2Dept,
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
		IsFavorited:  m.IsFavorited,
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

func unwindBatches(ctx context.Context, client graphQueryer, rows []map[string]any, cypher string) error {
	return unwindBatchesWithParams(ctx, client, rows, nil, cypher)
}

func unwindBatchesWithParams(ctx context.Context, client graphQueryer, rows []map[string]any, extra map[string]any, cypher string) error {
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
