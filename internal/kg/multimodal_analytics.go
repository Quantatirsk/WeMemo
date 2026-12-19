package kg

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
)

const (
	archetypeExcessFloor     = 0.12
	archetypeAssignMinCos    = 0.14
	visualAbstainDoubleMin   = 0.16
	visualAbstainMarginMin   = 0.05
	visualAbstainRawMin      = 0.35
	maxVisualTaxonomyImages  = 2400
	docLineageCosMin         = 0.95
	docLineageMaxDays        = 120
	docResonanceCenteredMin  = 0.45
	docResonanceRawMin       = 0.68
	docResonanceWindowSec    = 14 * 86400
	docResonanceEchoGuardSec = 1800 // ±30 min same-conv file-share echo guard
)

type archetypeAnchorSpec struct {
	Key      string
	Label    string
	Subtitle string
	Prompt   string
}

// Six general enterprise knowledge-worker archetype anchors validated in Track A:
// +54% assigned coverage, lower anchor overlap (0.493), higher margin (0.0926).
var enterpriseArchetypes = []archetypeAnchorSpec{
	{
		Key:      "investigation",
		Label:    "专项攻坚",
		Subtitle: "调研核查 · 数据比对 · 疑点分析",
		Prompt:   "专项调研 线索核查 数据比对 疑点分析 深入排查 抽样验证 现场检查 问题发现",
	},
	{
		Key:      "decision",
		Label:    "方案评审",
		Subtitle: "架构设计 · 拍板定稿 · 审批立项",
		Prompt:   "方案评审 最终确定 拍板结论 架构设计 审批立项 技术选型 专家评审 决策意见",
	},
	{
		Key:      "delivery",
		Label:    "进度推进",
		Subtitle: "节点督办 · 里程碑验收 · 上线交付",
		Prompt:   "进度同步 节点督办 里程碑验收 上线发布 排期计划 按时完成 提测部署 交付清单",
	},
	{
		Key:      "liaison",
		Label:    "跨部沟通",
		Subtitle: "外部对接 · 会议请示 · 汇报协调",
		Prompt:   "跨部门协调 外部对接 会议报名 领导请示 汇报材料 邀请函 沟通衔接 配合支持",
	},
	{
		Key:      "knowledge",
		Label:    "材料撰写",
		Subtitle: "报告方案 · 演讲稿 · 制度沉淀",
		Prompt:   "报告撰写 演讲稿 案例申报 方案修改 终稿复核 制度修订 操作手册 经验总结沉淀",
	},
	{
		Key:      "urgent",
		Label:    "紧急响应",
		Subtitle: "报错排查 · 权限故障 · 应急处置",
		Prompt:   "紧急报错 异常故障 权限问题 无法访问 宕机排查 紧急修复 临时处置 系统崩溃",
	},
}

type visualCategorySpec struct {
	Key      string
	Label    string
	Subtitle string
	Prompt   string
}

// Seven descriptive visual prompts calibrated in Track B (28/28 = 100% Top-4 precision with double-centering + abstention gate).
var visualTaxonomySpecs = []visualCategorySpec{
	{
		Key:      "ui_error",
		Label:    "软件界面 / 报错",
		Subtitle: "系统弹窗 · 终端日志 · Web 界面",
		Prompt:   "电脑软件操作界面截图、网页管理系统页面、代码终端命令行或系统报错异常提示弹窗",
	},
	{
		Key:      "table_chart",
		Label:    "报表 / 数据看板",
		Subtitle: "Excel 表格 · 统计图表 · BI 驾驶舱",
		Prompt:   "Excel数据表格、统计柱状图折线图、BI数据大屏可视化驾驶舱或财务审计指标报表截图",
	},
	{
		Key:      "diagram_ppt",
		Label:    "架构 / 流程 / PPT",
		Subtitle: "技术架构图 · 业务泳道图 · 演示幻灯片",
		Prompt:   "系统技术架构图、业务流程图、泳道图、思维导图或PPT演示文稿幻灯片页面",
	},
	{
		Key:      "doc_scan",
		Label:    "公文 / 合同 / 扫描",
		Subtitle: "红头文件 · 签章表单 · 纸质拍摄",
		Prompt:   "红头公文、盖红色公章的纸质文件拍照、签字审批表、合同扫描件或OA办文单",
	},
	{
		Key:      "meeting_scene",
		Label:    "会议 / 现场实拍",
		Subtitle: "会场大屏 · 合影 · 办公实景",
		Prompt:   "线下会议室现场照片、演讲会场大屏幕、团队合影或实地调研办公环境实景照片",
	},
	{
		Key:      "chat_notice",
		Label:    "聊天 / 通知长图",
		Subtitle: "对话记录 · 群公告 · 通知截图",
		Prompt:   "企业微信或微信聊天对话记录长截图、群公告通知截图或手机消息界面截图",
	},
	{
		Key:      "meme_life",
		Label:    "表情包 / 日常杂图",
		Subtitle: "趣味斗图 · 卡通表情 · 生活随拍",
		Prompt:   "搞笑表情包、卡通动漫斗图、微信趣味贴纸或日常生活风景美食照片",
	},
}

// scoreEnterpriseArchetypes computes 6-axis excess-mass work archetype scores + 12-month longitudinal evolution.
// Uses X_c @ P^T (mean-centered episodes dotted with un-centered unit anchor vectors P) + excess-mass
// `mean(max(0, cos - 0.12))` so real workload ratios are preserved without artificial flat 76..100 compression.
func scoreEnterpriseArchetypes(
	eps []episodeRecord,
	months []string,
	anchors map[string][]float64,
) ([]ArchetypeScore, []ArchetypeYearPoint, []ArchetypeMonthPoint) {
	n := len(eps)
	m := len(enterpriseArchetypes)
	if n == 0 || len(anchors) == 0 {
		return []ArchetypeScore{}, []ArchetypeYearPoint{}, []ArchetypeMonthPoint{}
	}

	type scoredEp struct {
		idx   int
		score float64
	}
	perArch := make([][]scoredEp, m)
	excessSum := make([]float64, m)
	domCounts := make([]int, m)
	monthDom := make(map[string][]int, len(months))
	monthAssigned := make(map[string]int, len(months))
	yearExcess := make(map[string][]float64, 8)
	yearCounts := make(map[string]int, 8)
	for _, ym := range months {
		monthDom[ym] = make([]int, m)
		if len(ym) >= 4 {
			yr := ym[:4]
			if _, ok := yearExcess[yr]; !ok {
				yearExcess[yr] = make([]float64, m)
			}
		}
	}

	totalAssigned := 0
	for i := range eps {
		yr := ""
		if len(eps[i].YM) >= 4 {
			yr = eps[i].YM[:4]
			yearCounts[yr]++
			if _, ok := yearExcess[yr]; !ok {
				yearExcess[yr] = make([]float64, m)
			}
		}
		bestA := -1
		bestCos := -2.0
		for aIdx, spec := range enterpriseArchetypes {
			pVec := anchors[spec.Key]
			if len(pVec) == 0 || len(eps[i].Centered) != len(pVec) {
				continue
			}
			s := dotProduct(eps[i].Centered, pVec)
			perArch[aIdx] = append(perArch[aIdx], scoredEp{idx: i, score: s})
			if s > archetypeExcessFloor {
				ex := s - archetypeExcessFloor
				excessSum[aIdx] += ex
				if yr != "" {
					yearExcess[yr][aIdx] += ex
				}
			}
			if s > bestCos {
				bestCos = s
				bestA = aIdx
			}
		}
		if bestA >= 0 && bestCos >= archetypeAssignMinCos {
			domCounts[bestA]++
			totalAssigned++
			if ym := eps[i].YM; ym != "" {
				if arr, ok := monthDom[ym]; ok {
					arr[bestA]++
					monthAssigned[ym]++
				}
			}
		}
	}

	excessMean := make([]float64, m)
	maxExcess := 0.0001
	for aIdx := 0; aIdx < m; aIdx++ {
		excessMean[aIdx] = excessSum[aIdx] / float64(n)
		if excessMean[aIdx] > maxExcess {
			maxExcess = excessMean[aIdx]
		}
	}
	// Reference ceiling prevents scaling pure noise up to 100 when every axis is tiny.
	refCeil := math.Max(maxExcess, 0.008)

	out := make([]ArchetypeScore, 0, m)
	for aIdx, spec := range enterpriseArchetypes {
		list := perArch[aIdx]
		sort.Slice(list, func(i, j int) bool { return list[i].score > list[j].score })
		topEps := make([]ArchetypeEpisode, 0, 3)
		for i := 0; i < len(list) && i < 3; i++ {
			se := list[i]
			e := eps[se.idx]
			topEps = append(topEps, ArchetypeEpisode{
				EpID:      e.EpID,
				ConvLID:   e.ConvID,
				ConvTitle: e.ConvTitle,
				MsgLID:    e.MsgLID,
				TimeText:  FormatUnixBeijing(e.EndTS),
				Snippet:   e.Snippet,
				Score:     math.Round(se.score*1000) / 1000,
			})
		}
		score := math.Round((excessMean[aIdx]/refCeil)*1000) / 10.0
		if score > 100 {
			score = 100
		}
		domShare := 0.0
		if totalAssigned > 0 {
			domShare = math.Round(float64(domCounts[aIdx])*1000.0/float64(totalAssigned)) / 1000.0
		}
		out = append(out, ArchetypeScore{
			Key:         spec.Key,
			Label:       spec.Label,
			Subtitle:    spec.Subtitle,
			Score:       score,
			ExcessMass:  math.Round(excessMean[aIdx]*100000) / 100000,
			HitCount:    domCounts[aIdx],
			DomShare:    domShare,
			TopEpisodes: topEps,
		})
	}

	monthlyOut := make([]ArchetypeMonthPoint, 0, len(months))
	for _, ym := range months {
		tot := monthAssigned[ym]
		shares := make(map[string]float64, m)
		bestKey := ""
		bestCnt := 0
		arr := monthDom[ym]
		for aIdx, spec := range enterpriseArchetypes {
			c := 0
			if aIdx < len(arr) {
				c = arr[aIdx]
			}
			if c > bestCnt {
				bestCnt = c
				bestKey = spec.Key
			}
			if tot > 0 {
				shares[spec.Key] = math.Round(float64(c)*1000.0/float64(tot)) / 1000.0
			} else {
				shares[spec.Key] = 0
			}
		}
		monthlyOut = append(monthlyOut, ArchetypeMonthPoint{
			YM:          ym,
			Total:       tot,
			DominantKey: bestKey,
			Shares:      shares,
		})
	}
	// Build per-year excess-mass archetype scores (ascending years) for multi-year radar overlays.
	yrs := make([]string, 0, len(yearCounts))
	for yr, cnt := range yearCounts {
		if cnt > 0 {
			yrs = append(yrs, yr)
		}
	}
	sort.Strings(yrs)
	yearlyOut := make([]ArchetypeYearPoint, 0, len(yrs))
	for _, yr := range yrs {
		cnt := yearCounts[yr]
		arr := yearExcess[yr]
		yMax := 0.008
		for aIdx := 0; aIdx < m; aIdx++ {
			if em := arr[aIdx] / float64(cnt); em > yMax {
				yMax = em
			}
		}
		scores := make(map[string]float64, m)
		bestKey := ""
		bestVal := -1.0
		for aIdx, spec := range enterpriseArchetypes {
			em := arr[aIdx] / float64(cnt)
			sc := math.Min(100, math.Round((em/yMax)*1000)/10.0)
			scores[spec.Key] = sc
			if sc > bestVal {
				bestVal = sc
				bestKey = spec.Key
			}
		}
		yearlyOut = append(yearlyOut, ArchetypeYearPoint{
			Year:        yr,
			Total:       cnt,
			DominantKey: bestKey,
			Scores:      scores,
		})
	}

	return out, yearlyOut, monthlyOut
}

// computeVisualTaxonomy performs zero-OCR image classification using Track B's empirically calibrated
// Double-Centering (`X_c @ P_desc_c^T`) + Abstention Gate (`s_dbl >= 0.16 && margin >= 0.05 && s_raw >= 0.35`).
func computeVisualTaxonomy(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	egoConvs map[string]struct{},
	year, scope string,
	resolveVisualAnchors func(context.Context) (map[string][]float64, error),
) (available bool, note string, totalImages, classifiedImages int, buckets []VisualCategoryBucket) {
	buckets = []VisualCategoryBucket{}
	if client == nil {
		return false, "图谱未就绪", 0, 0, buckets
	}
	if resolveVisualAnchors == nil {
		return false, "向量服务未配置", 0, 0, buckets
	}
	rawAnchors, err := resolveVisualAnchors(ctx)
	if err != nil || len(rawAnchors) < len(visualTaxonomySpecs) {
		return false, "向量服务离线，图片零 OCR 分类暂未计算", 0, 0, buckets
	}

	// Fetch image metadata first (fast), then paginate vectors safely.
	params := map[string]any{"lim": maxVisualTaxonomyImages}
	where := "WHERE a.modality = 'image' AND a.embedding IS NOT NULL"
	if year != "" {
		where += " AND a.ym STARTS WITH $year"
		params["year"] = year
	}
	metaQR, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (a:Asset)
		%s
		OPTIONAL MATCH (c:Conversation {conv_id: a.conv_id})
		WHERE NOT COALESCE(c.is_bot, false)
		RETURN a.asset_id AS id, a.file_name AS file_name, COALESCE(a.md5, '') AS md5,
		       a.conv_id AS conv_id, COALESCE(c.title, a.conv_title, '') AS conv_title,
		       a.msg_lid AS msg_lid, a.sender_name AS sender_name,
		       a.send_time AS ts, a.local_path AS local_path
		ORDER BY a.send_time DESC
		LIMIT $lim
	`, where), params)
	if err != nil || metaQR == nil || len(metaQR.Rows) == 0 {
		return true, "", 0, 0, buckets
	}

	type imgRec struct {
		id, fileName, md5, convID, convTitle, msgLID, senderName, localPath string
		ts                                                                   int64
		vec                                                                  []float64
	}
	byID := make(map[string]*imgRec, len(metaQR.Rows))
	ids := make([]string, 0, len(metaQR.Rows))
	for _, r := range metaQR.Rows {
		cid := asString(r["conv_id"])
		if scope == "ego" && len(egoConvs) > 0 {
			if _, ok := egoConvs[cid]; !ok {
				continue
			}
		}
		id := asString(r["id"])
		byID[id] = &imgRec{
			id:         id,
			fileName:   asString(r["file_name"]),
			md5:        asString(r["md5"]),
			convID:     cid,
			convTitle:  asString(r["conv_title"]),
			msgLID:     asString(r["msg_lid"]),
			senderName: asString(r["sender_name"]),
			localPath:  asString(r["local_path"]),
			ts:         asInt64(r["ts"]),
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return true, "", 0, 0, buckets
	}

	imgs := make([]*imgRec, 0, len(ids))
	dim := 0
	for start := 0; start < len(ids); start += vectorFetchPageSize {
		if ctx.Err() != nil {
			break
		}
		end := min(start+vectorFetchPageSize, len(ids))
		vqr, verr := client.Query(ctx, `
			UNWIND $ids AS id
			MATCH (a:Asset {asset_id: id})
			WHERE a.embedding IS NOT NULL
			RETURN a.asset_id AS id, a.embedding AS emb
		`, map[string]any{"ids": ids[start:end]})
		if verr != nil || vqr == nil {
			continue
		}
		for _, r := range vqr.Rows {
			v := asFloat64Slice(r["emb"])
			if len(v) == 0 {
				continue
			}
			if dim == 0 {
				dim = len(v)
			}
			if len(v) != dim {
				continue
			}
			if rec, ok := byID[asString(r["id"])]; ok {
				rec.vec = normalizeVec(v, 0)
				imgs = append(imgs, rec)
			}
		}
	}
	totalImages = len(imgs)
	if totalImages == 0 || dim == 0 {
		return true, "", 0, 0, buckets
	}

	// Build raw prompt matrix P and prompt-mean-centered matrix P_c (double centering).
	k := len(visualTaxonomySpecs)
	pRaw := make([][]float64, k)
	pMean := make([]float64, dim)
	for i, spec := range visualTaxonomySpecs {
		v := normalizeVec(rawAnchors[spec.Key], 0)
		if len(v) != dim {
			return false, "视觉锚点维度与图片索引不一致", totalImages, 0, buckets
		}
		pRaw[i] = v
		for d := 0; d < dim; d++ {
			pMean[d] += v[d] / float64(k)
		}
	}
	pCentered := make([][]float64, k)
	for i := 0; i < k; i++ {
		c := make([]float64, dim)
		for d := 0; d < dim; d++ {
			c[d] = pRaw[i][d] - pMean[d]
		}
		pCentered[i] = normalizeVec(c, 0)
	}

	// Mean-center image corpus X -> X_c.
	imgMean := make([]float64, dim)
	invN := 1.0 / float64(totalImages)
	for _, im := range imgs {
		for d := 0; d < dim; d++ {
			imgMean[d] += im.vec[d] * invN
		}
	}

	type scoredImg struct {
		rec   *imgRec
		score float64
	}
	catHits := make([][]scoredImg, k)
	var otherHits []scoredImg
	xBuf := make([]float64, dim)

	for _, im := range imgs {
		for d := 0; d < dim; d++ {
			xBuf[d] = im.vec[d] - imgMean[d]
		}
		xc := normalizeVec(xBuf, 0)

		bestIdx, secondIdx := 0, -1
		bestDbl, secondDbl := -2.0, -2.0
		for ci := 0; ci < k; ci++ {
			s := dotProduct(xc, pCentered[ci])
			if s > bestDbl {
				secondDbl = bestDbl
				secondIdx = bestIdx
				bestDbl = s
				bestIdx = ci
			} else if s > secondDbl {
				secondDbl = s
				secondIdx = ci
			}
		}
		_ = secondIdx
		margin := bestDbl - secondDbl
		rawBest := dotProduct(im.vec, pRaw[bestIdx])

		// Track B calibrated abstention gate: prevents ambiguous crops from collapsing into meme_life.
		if totalImages >= 10 && (bestDbl < visualAbstainDoubleMin || margin < visualAbstainMarginMin || rawBest < visualAbstainRawMin) {
			otherHits = append(otherHits, scoredImg{rec: im, score: rawBest})
			continue
		}
		classifiedImages++
		catHits[bestIdx] = append(catHits[bestIdx], scoredImg{rec: im, score: bestDbl})
	}

	makeSamples := func(list []scoredImg, lim int) []VisualSample {
		sort.Slice(list, func(i, j int) bool {
			if list[i].score != list[j].score {
				return list[i].score > list[j].score
			}
			return list[i].rec.ts > list[j].rec.ts
		})
		seen := make(map[string]struct{}, lim)
		out := make([]VisualSample, 0, min(lim, len(list)))
		for _, item := range list {
			key := item.rec.md5
			if key == "" {
				key = item.rec.id
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			mediaURL := ""
			if ds != nil && item.rec.localPath != "" {
				mediaURL = ds.ResolveMediaURL(item.rec.localPath)
			}
			out = append(out, VisualSample{
				AssetID:    item.rec.id,
				FileName:   item.rec.fileName,
				ConvTitle:  item.rec.convTitle,
				ConvLID:    item.rec.convID,
				MsgLID:     item.rec.msgLID,
				SenderName: item.rec.senderName,
				TimeText:   FormatUnixBeijing(item.rec.ts),
				MediaURL:   mediaURL,
				LocalPath:  item.rec.localPath,
				Score:      math.Round(item.score*1000) / 1000,
			})
			if len(out) >= lim {
				break
			}
		}
		return out
	}

	totF := float64(totalImages)
	buckets = make([]VisualCategoryBucket, 0, k+1)
	for ci, spec := range visualTaxonomySpecs {
		cnt := len(catHits[ci])
		if cnt == 0 {
			continue
		}
		buckets = append(buckets, VisualCategoryBucket{
			Key:      spec.Key,
			Label:    spec.Label,
			Subtitle: spec.Subtitle,
			Count:    cnt,
			Share:    math.Round(float64(cnt)*1000.0/totF) / 1000.0,
			Samples:  makeSamples(catHits[ci], 8),
		})
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].Count > buckets[j].Count })
	if len(otherHits) > 0 {
		buckets = append(buckets, VisualCategoryBucket{
			Key:      "other",
			Label:    "其他 / 待归类",
			Subtitle: "低置信度碎图 · 局部裁切",
			Count:    len(otherHits),
			Share:    math.Round(float64(len(otherHits))*1000.0/totF) / 1000.0,
			Samples:  makeSamples(otherHits, 6),
		})
	}
	return true, "", totalImages, classifiedImages, buckets
}

type docCentroidRecord struct {
	AssetID    string
	MD5        string
	Stem       string
	FileName   string
	FileExt    string
	ConvID     string
	ConvTitle  string
	MsgLID     string
	SenderName string
	LocalPath  string
	SendTime   int64
	UnitCount  int
	Vec        []float64 // L2-normalized centroid of DocUnits
	Centered   []float64 // Mean-centered Doc centroid
}

// computeDocLineageAndResonance runs BOTH:
//  1. Semantic Document Version Lineage using DocUnit centroids ONLY (`cos >= 0.95 && |dt| <= 120d`)
//     fused with exact filename-stem lineages (never using File-Asset filename vectors, which had 0% precision!).
//  2. Document Resonance / Impact Analysis (`D_c @ E_c^T >= 0.45 && raw >= 0.68`, ±14d, echo-filtered,
//     and deduplicated by lineage cluster so sibling versions don't hog Top-K).
func computeDocLineageAndResonance(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	eps []episodeRecord,
	egoConvs map[string]struct{},
	year, scope string,
) ([]SemanticLineage, ResonanceSummary, []DocResonanceItem) {
	if client == nil {
		return []SemanticLineage{}, ResonanceSummary{}, []DocResonanceItem{}
	}

	// 1. Fetch distinct indexed file Assets (lightweight metadata) + paginated DocUnit embeddings.
	params := map[string]any{}
	where := "WHERE a.modality = 'file' AND COALESCE(a.doc_indexed, false) = true AND COALESCE(a.doc_units, 0) > 0"
	if year != "" {
		where += " AND a.ym STARTS WITH $year"
		params["year"] = year
	}
	assetQR, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (a:Asset)
		%s
		RETURN a.asset_id AS id, COALESCE(a.md5, '') AS md5, COALESCE(a.stem, '') AS stem,
		       a.file_name AS file_name, a.file_ext AS file_ext,
		       a.conv_id AS conv_id, a.conv_title AS conv_title, a.msg_lid AS msg_lid,
		       a.sender_name AS sender_name, a.local_path AS local_path,
		       a.send_time AS ts
		ORDER BY a.send_time DESC
		LIMIT 1500
	`, where), params)
	if err != nil || assetQR == nil {
		return []SemanticLineage{}, ResonanceSummary{}, []DocResonanceItem{}
	}

	byAsset := make(map[string]*docCentroidRecord, len(assetQR.Rows))
	assetIDs := make([]string, 0, len(assetQR.Rows))
	for _, r := range assetQR.Rows {
		cid := asString(r["conv_id"])
		if scope == "ego" && len(egoConvs) > 0 {
			if _, ok := egoConvs[cid]; !ok {
				continue
			}
		}
		aid := asString(r["id"])
		fname := asString(r["file_name"])
		stem := strings.TrimSpace(asString(r["stem"]))
		if stem == "" {
			stem = normalizeFileStem(fname)
		}
		byAsset[aid] = &docCentroidRecord{
			AssetID:    aid,
			MD5:        strings.ToLower(strings.TrimSpace(asString(r["md5"]))),
			Stem:       stem,
			FileName:   fname,
			FileExt:    asString(r["file_ext"]),
			ConvID:     cid,
			ConvTitle:  asString(r["conv_title"]),
			MsgLID:     asString(r["msg_lid"]),
			SenderName: asString(r["sender_name"]),
			LocalPath:  asString(r["local_path"]),
			SendTime:   asInt64(r["ts"]),
		}
		assetIDs = append(assetIDs, aid)
	}

	// Accumulate DocUnit vectors per asset in small asset batches (each batch <= 150 assets -> <= ~1,200 DocUnits).
	sums := make(map[string][]float64, len(assetIDs))
	dim := 0
	for start := 0; start < len(assetIDs); start += 120 {
		if ctx.Err() != nil {
			break
		}
		end := min(start+120, len(assetIDs))
		uqr, uerr := client.Query(ctx, `
			UNWIND $aids AS aid
			MATCH (u:DocUnit {asset_id: aid})
			WHERE u.embedding IS NOT NULL
			RETURN u.asset_id AS aid, u.embedding AS emb
		`, map[string]any{"aids": assetIDs[start:end]})
		if uerr != nil || uqr == nil {
			continue
		}
		for _, r := range uqr.Rows {
			aid := asString(r["aid"])
			vec := asFloat64Slice(r["emb"])
			if len(vec) == 0 {
				continue
			}
			if dim == 0 {
				dim = len(vec)
			}
			if len(vec) != dim {
				continue
			}
			rec := byAsset[aid]
			if rec == nil {
				continue
			}
			nv := normalizeVec(vec, 0)
			s, ok := sums[aid]
			if !ok {
				s = make([]float64, dim)
				sums[aid] = s
			}
			for d := 0; d < dim; d++ {
				s[d] += nv[d]
			}
			rec.UnitCount++
		}
	}

	// Deduplicate identical MD5s keeping the earliest/most-canonical occurrence for lineage & resonance.
	docsAll := make([]*docCentroidRecord, 0, len(sums))
	for aid, s := range sums {
		rec := byAsset[aid]
		if rec == nil || rec.UnitCount == 0 {
			continue
		}
		rec.Vec = normalizeVec(s, 0)
		docsAll = append(docsAll, rec)
	}
	sort.Slice(docsAll, func(i, j int) bool {
		if docsAll[i].SendTime != docsAll[j].SendTime {
			return docsAll[i].SendTime < docsAll[j].SendTime
		}
		return docsAll[i].AssetID < docsAll[j].AssetID
	})
	docs := make([]*docCentroidRecord, 0, len(docsAll))
	seenMD5 := make(map[string]struct{}, len(docsAll))
	for _, d := range docsAll {
		if d.MD5 != "" {
			if _, dup := seenMD5[d.MD5]; dup {
				continue
			}
			seenMD5[d.MD5] = struct{}{}
		}
		docs = append(docs, d)
	}

	// 2. Semantic + Stem Document Version Lineage via Union-Find on DocUnit centroids.
	nDocs := len(docs)
	parent := make([]int, nDocs)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}

	type edgeInfo struct {
		sim      float64
		semantic bool
		stem     bool
	}
	maxSimToPrev := make([]float64, nDocs)
	hasSemanticEdge := make(map[int]bool)
	hasStemEdge := make(map[int]bool)

	const maxLineageSpanSec = int64(docLineageMaxDays) * 86400
	for i := 0; i < nDocs; i++ {
		for j := i + 1; j < nDocs; j++ {
			di, dj := docs[i], docs[j]
			if strings.EqualFold(di.FileName, dj.FileName) {
				// Exact same filename at different time with different MD5 = revised version!
				if absInt64(dj.SendTime-di.SendTime) <= maxLineageSpanSec {
					sim := dotProduct(di.Vec, dj.Vec)
					if sim >= 0.85 {
						union(i, j)
						hasStemEdge[i], hasStemEdge[j] = true, true
						if sim > maxSimToPrev[j] {
							maxSimToPrev[j] = sim
						}
					}
				}
				continue
			}
			sameStem := di.Stem != "" && dj.Stem != "" && di.Stem == dj.Stem
			dt := absInt64(dj.SendTime - di.SendTime)
			sim := dotProduct(di.Vec, dj.Vec)
			isSem := sim >= docLineageCosMin && dt <= maxLineageSpanSec
			if isSem || sameStem {
				union(i, j)
				if isSem {
					hasSemanticEdge[i], hasSemanticEdge[j] = true, true
				}
				if sameStem {
					hasStemEdge[i], hasStemEdge[j] = true, true
				}
				if sim > maxSimToPrev[j] {
					maxSimToPrev[j] = sim
				}
			}
		}
	}

	compMap := make(map[int][]int)
	for i := 0; i < nDocs; i++ {
		r := find(i)
		compMap[r] = append(compMap[r], i)
	}

	// Build SemanticLineage list (clusters with >= 2 distinct versions) + map asset -> lineage root ID for Resonance dedup.
	assetLineageKey := make(map[string]string, nDocs)
	lineageSize := make(map[string]int, nDocs)
	lineages := make([]SemanticLineage, 0, 24)

	for root, idxs := range compMap {
		lKey := fmt.Sprintf("lin_%d", root)
		for _, idx := range idxs {
			assetLineageKey[docs[idx].AssetID] = lKey
		}
		lineageSize[lKey] = len(idxs)
		if len(idxs) < 2 {
			continue
		}
		sort.Slice(idxs, func(a, b int) bool { return docs[idxs[a]].SendTime < docs[idxs[b]].SendTime })

		files := make([]SemanticLineageFile, 0, len(idxs))
		convSet := make(map[string]struct{})
		extSet := make(map[string]struct{})
		var simSum float64
		var simCnt int
		anySem, anyStem := false, false
		for pos, idx := range idxs {
			d := docs[idx]
			convSet[d.ConvID] = struct{}{}
			if d.FileExt != "" {
				extSet[d.FileExt] = struct{}{}
			}
			if hasSemanticEdge[idx] {
				anySem = true
			}
			if hasStemEdge[idx] {
				anyStem = true
			}
			simVal := 0.0
			if pos > 0 {
				simVal = dotProduct(docs[idxs[pos-1]].Vec, d.Vec)
				simSum += simVal
				simCnt++
			}
			files = append(files, SemanticLineageFile{
				AssetID:    d.AssetID,
				FileName:   d.FileName,
				FileExt:    d.FileExt,
				ConvTitle:  d.ConvTitle,
				ConvLID:    d.ConvID,
				MsgLID:     d.MsgLID,
				SenderName: d.SenderName,
				TimeText:   FormatUnixBeijing(d.SendTime),
				Similarity: math.Round(simVal*1000) / 1000,
			})
		}
		matchKind := "semantic"
		if anySem && anyStem {
			matchKind = "hybrid"
		} else if !anySem && anyStem {
			matchKind = "stem"
		}
		latest := docs[idxs[len(idxs)-1]]
		first := docs[idxs[0]]
		title := latest.Stem
		if title == "" {
			title = strings.TrimSuffix(latest.FileName, latest.FileExt)
		}
		avgSim := 0.0
		if simCnt > 0 {
			avgSim = math.Round((simSum/float64(simCnt))*1000) / 1000
		}
		if len(files) > 10 {
			files = files[len(files)-10:]
		}
		lineages = append(lineages, SemanticLineage{
			ID:             lKey,
			Title:          title,
			MatchKind:      matchKind,
			HasCrossFormat: len(extSet) >= 2,
			VersionCount:   len(idxs),
			ConvCount:      len(convSet),
			AvgSimilarity:  avgSim,
			FirstTime:      FormatUnixBeijing(first.SendTime),
			LastTime:       FormatUnixBeijing(latest.SendTime),
			LatestMsgID:    latest.MsgLID,
			LatestConvID:   latest.ConvID,
			Files:          files,
		})
	}

	// Supplement with filename-stem lineages for unindexed file assets (e.g., before anydoc ran or small tests).
	lineages = mergeFallbackStemLineages(ctx, client, egoConvs, year, scope, lineages)

	sort.Slice(lineages, func(i, j int) bool {
		if lineages[i].HasCrossFormat != lineages[j].HasCrossFormat {
			return lineages[i].HasCrossFormat
		}
		if lineages[i].VersionCount != lineages[j].VersionCount {
			return lineages[i].VersionCount > lineages[j].VersionCount
		}
		return lineages[i].LastTime > lineages[j].LastTime
	})
	if len(lineages) > 16 {
		lineages = lineages[:16]
	}

	// 3. Document Resonance / Impact Analysis (`D_c @ E_c^T >= 0.45 && raw >= 0.68`, ±14d, echo-filtered).
	summary := ResonanceSummary{TotalDocs: nDocs}
	if nDocs == 0 || len(eps) == 0 || dim == 0 {
		return lineages, summary, []DocResonanceItem{}
	}

	// Mean-center Doc centroids `D_c`.
	docMean := make([]float64, dim)
	invD := 1.0 / float64(nDocs)
	for _, d := range docs {
		for k := 0; k < dim; k++ {
			docMean[k] += d.Vec[k] * invD
		}
	}
	for _, d := range docs {
		c := make([]float64, dim)
		for k := 0; k < dim; k++ {
			c[k] = d.Vec[k] - docMean[k]
		}
		d.Centered = normalizeVec(c, 0)
	}

	// Collapse docs by lineage key so sibling versions share one representative item in Top-K.
	bestByLineage := make(map[string]DocResonanceItem, nDocs)
	seenLineageCounted := make(map[string]string, nDocs)

	for _, d := range docs {
		if len(d.Centered) != dim {
			continue
		}
		baseNoExt := strings.ToLower(strings.TrimSuffix(d.FileName, d.FileExt))
		type epMatch struct {
			ep    episodeRecord
			score float64
		}
		var matches []epMatch
		convSet := make(map[string]struct{})
		maxScore := 0.0

		for i := range eps {
			e := eps[i]
			if len(e.Centered) != dim {
				continue
			}
			// Time window ±14d around document share timestamp.
			if d.SendTime > 0 && e.EndTS > 0 && absInt64(e.EndTS-d.SendTime) > docResonanceWindowSec {
				continue
			}
			// Echo Filter 1: require multi-message genuine discussion (`msg_count >= 2`).
			if e.MsgCount < 2 {
				continue
			}
			// Echo Filter 2: exclude same-conv ±30 min file-share echo.
			if e.ConvID == d.ConvID && absInt64(e.EndTS-d.SendTime) <= docResonanceEchoGuardSec {
				continue
			}
			// Echo Filter 3: exclude filename-only echo episodes.
			if baseNoExt != "" && len([]rune(baseNoExt)) >= 6 && strings.Contains(strings.ToLower(e.Snippet), baseNoExt) && e.MsgCount <= 3 {
				continue
			}

			rawSim := dotProduct(d.Vec, e.Vec)
			if rawSim < docResonanceRawMin {
				continue
			}
			cenSim := dotProduct(d.Centered, e.Centered)
			if cenSim < docResonanceCenteredMin {
				continue
			}
			matches = append(matches, epMatch{ep: e, score: cenSim})
			convSet[e.ConvID] = struct{}{}
			if cenSim > maxScore {
				maxScore = cenSim
			}
		}

		tier := "silent"
		if len(matches) >= 3 && len(convSet) >= 2 {
			tier = "high"
		} else if len(matches) >= 1 {
			tier = "local"
		}

		sort.Slice(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
		topEps := make([]ResonanceEpisode, 0, min(3, len(matches)))
		for i := 0; i < len(matches) && i < 3; i++ {
			em := matches[i]
			topEps = append(topEps, ResonanceEpisode{
				EpID:      em.ep.EpID,
				ConvTitle: em.ep.ConvTitle,
				ConvLID:   em.ep.ConvID,
				MsgLID:    em.ep.MsgLID,
				TimeText:  FormatUnixBeijing(em.ep.EndTS),
				Snippet:   em.ep.Snippet,
				Score:     math.Round(em.score*1000) / 1000,
			})
		}

		mediaURL := ""
		if ds != nil && d.LocalPath != "" {
			mediaURL = ds.ResolveMediaURL(d.LocalPath)
		}
		lKey := assetLineageKey[d.AssetID]
		if lKey == "" {
			lKey = d.AssetID
		}
		item := DocResonanceItem{
			AssetID:      d.AssetID,
			FileName:     d.FileName,
			FileExt:      d.FileExt,
			ConvTitle:    d.ConvTitle,
			ConvLID:      d.ConvID,
			MsgLID:       d.MsgLID,
			SenderName:   d.SenderName,
			TimeText:     FormatUnixBeijing(d.SendTime),
			LocalPath:    d.LocalPath,
			MediaURL:     mediaURL,
			Tier:         tier,
			EpisodeCount: len(matches),
			ConvCount:    len(convSet),
			MaxScore:     math.Round(maxScore*1000) / 1000,
			VersionCount: max(1, lineageSize[lKey]),
			TopEpisodes:  topEps,
		}
		if prev, exists := bestByLineage[lKey]; !exists ||
			item.EpisodeCount > prev.EpisodeCount ||
			(item.EpisodeCount == prev.EpisodeCount && item.MaxScore > prev.MaxScore) {
			bestByLineage[lKey] = item
			seenLineageCounted[lKey] = tier
		}
	}

	summary = ResonanceSummary{TotalDocs: len(bestByLineage)}
	resonanceList := make([]DocResonanceItem, 0, len(bestByLineage))
	for _, it := range bestByLineage {
		switch it.Tier {
		case "high":
			summary.HighCount++
		case "local":
			summary.LocalCount++
		default:
			summary.SilentCount++
		}
		if it.EpisodeCount > 0 {
			resonanceList = append(resonanceList, it)
		}
	}
	sort.Slice(resonanceList, func(i, j int) bool {
		if resonanceList[i].Tier != resonanceList[j].Tier {
			return resonanceList[i].Tier == "high"
		}
		if resonanceList[i].ConvCount != resonanceList[j].ConvCount {
			return resonanceList[i].ConvCount > resonanceList[j].ConvCount
		}
		if resonanceList[i].EpisodeCount != resonanceList[j].EpisodeCount {
			return resonanceList[i].EpisodeCount > resonanceList[j].EpisodeCount
		}
		return resonanceList[i].MaxScore > resonanceList[j].MaxScore
	})
	if len(resonanceList) > 16 {
		resonanceList = resonanceList[:16]
	}

	return lineages, summary, resonanceList
}

func mergeFallbackStemLineages(
	ctx context.Context,
	client *relateClient,
	egoConvs map[string]struct{},
	year, scope string,
	existing []SemanticLineage,
) []SemanticLineage {
	existingTitles := make(map[string]struct{}, len(existing))
	for _, l := range existing {
		existingTitles[strings.ToLower(l.Title)] = struct{}{}
	}
	params := map[string]any{}
	where := "WHERE a.modality = 'file' AND COALESCE(a.stem, '') <> ''"
	if year != "" {
		where += " AND a.ym STARTS WITH $year"
		params["year"] = year
	}
	qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (a:Asset)
		%s
		WITH a.stem AS stem, a ORDER BY a.send_time ASC
		WITH stem,
		     collect(a) AS items,
		     collect(DISTINCT a.file_name) AS fnames,
		     collect(DISTINCT a.conv_id) AS convs,
		     collect(DISTINCT a.file_ext) AS exts
		WHERE size(fnames) >= 2
		RETURN stem, size(fnames) AS ver_cnt, size(convs) AS conv_cnt, size(exts) AS ext_cnt,
		       items[0].send_time AS first_ts,
		       items[size(items)-1].send_time AS last_ts,
		       items[size(items)-1].msg_lid AS latest_msg,
		       items[size(items)-1].conv_id AS latest_conv,
		       [x IN items | {id: x.asset_id, name: x.file_name, ext: x.file_ext, cid: x.conv_id, ctitle: x.conv_title, mlid: x.msg_lid, sname: x.sender_name, ts: x.send_time}] AS file_rows
		ORDER BY ver_cnt DESC, last_ts DESC
		LIMIT 15
	`, where), params)
	if err != nil || qr == nil {
		return existing
	}

	for _, r := range qr.Rows {
		stem := strings.TrimSpace(asString(r["stem"]))
		if stem == "" {
			continue
		}
		if _, dup := existingTitles[strings.ToLower(stem)]; dup {
			continue
		}
		rawFiles, _ := r["file_rows"].([]any)
		seenFName := make(map[string]struct{})
		files := make([]SemanticLineageFile, 0, len(rawFiles))
		inEgo := scope != "ego" || len(egoConvs) == 0
		for _, item := range rawFiles {
			mp, ok := item.(map[string]any)
			if !ok {
				continue
			}
			cid := asString(mp["cid"])
			if !inEgo {
				if _, ok := egoConvs[cid]; ok {
					inEgo = true
				}
			}
			fn := asString(mp["name"])
			if _, dup := seenFName[fn]; dup {
				continue
			}
			seenFName[fn] = struct{}{}
			files = append(files, SemanticLineageFile{
				AssetID:    asString(mp["id"]),
				FileName:   fn,
				FileExt:    asString(mp["ext"]),
				ConvTitle:  asString(mp["ctitle"]),
				ConvLID:    cid,
				MsgLID:     asString(mp["mlid"]),
				SenderName: asString(mp["sname"]),
				TimeText:   FormatUnixBeijing(asInt64(mp["ts"])),
			})
		}
		if !inEgo || len(files) < 2 {
			continue
		}
		if len(files) > 8 {
			files = files[len(files)-8:]
		}
		existing = append(existing, SemanticLineage{
			ID:             "stem_" + stem,
			Title:          stem,
			MatchKind:      "stem",
			HasCrossFormat: asInt(r["ext_cnt"]) >= 2,
			VersionCount:   len(files),
			ConvCount:      asInt(r["conv_cnt"]),
			FirstTime:      FormatUnixBeijing(asInt64(r["first_ts"])),
			LastTime:       FormatUnixBeijing(asInt64(r["last_ts"])),
			LatestMsgID:    asString(r["latest_msg"]),
			LatestConvID:   asString(r["latest_conv"]),
			Files:          files,
		})
	}
	return existing
}
