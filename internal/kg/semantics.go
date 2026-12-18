package kg

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	maxSemanticEpisodes     = 1500
	maxNearDupImages        = 300
	nearDupCosineThreshold  = 0.90 // Track 2E calibrated threshold for WeMM-Embedding-Omni-3B
	archetypeHitCosMin      = 0.14
)

type archetypeAnchorSpec struct {
	Key      string
	Label    string
	Subtitle string
	Prompt   string
}

// Five operational archetype anchors validated in Track 2D (3.91x lift, emergency fault 9.07x on WeMM-Omni-3B).
var operationalArchetypes = []archetypeAnchorSpec{
	{
		Key:      "incident",
		Label:    "应急排障",
		Subtitle: "故障报警 · 异常排查 · 紧急修复",
		Prompt:   "紧急故障 报错异常 线上报警 宕机排查 紧急修复 问题定位 系统崩溃 无法访问",
	},
	{
		Key:      "decision",
		Label:    "方案决策",
		Subtitle: "架构评审 · 拍板结论 · 审批定稿",
		Prompt:   "方案评审 最终确定 拍板结论 架构设计 审批通过 决定采用 技术选型 评审意见",
	},
	{
		Key:      "delivery",
		Label:    "项目交付",
		Subtitle: "进度推进 · 里程碑验收 · 上线发布",
		Prompt:   "进度同步 里程碑交付 上线发布 版本验收 排期计划 按时完成 提测部署 交付清单",
	},
	{
		Key:      "collaboration",
		Label:    "跨组协同",
		Subtitle: "资源对接 · 会议对齐 · 跨部门沟通",
		Prompt:   "跨部门协作 对接沟通 资源协调 麻烦支持 同步给团队 会议纪要 拉会讨论 配合推进",
	},
	{
		Key:      "knowledge",
		Label:    "沉淀复盘",
		Subtitle: "文档输出 · 经验总结 · 方法论沉淀",
		Prompt:   "总结复盘 技术方案 操作手册 经验沉淀 报告整理 架构文档 知识库 培训分享",
	},
}

type embeddedEpisodeRow struct {
	EpID      string
	YM        string
	ConvID    string
	ConvTitle string
	MsgLID    string
	EndTS     int64
	Snippet   string
	Vec       []float64
	Centered  []float64
}

// computeSemanticInsights builds Topic Evolution River, Monthly Drift, 5-Axis Operational Archetype Radar,
// and Cross-MD5 Visual Near-Duplicates from RelateDB's stored FLOAT16 vectors.
func computeSemanticInsights(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	year string,
	resolveAnchors func(context.Context) (map[string][]float64, error),
) (SemanticInsightsResp, error) {
	t0 := time.Now()
	year = strings.TrimSpace(year)
	resp := SemanticInsightsResp{
		Year:           year,
		Months:         []string{},
		Topics:         []TopicCluster{},
		Drifts:         []MonthlyDrift{},
		Archetypes:     []ArchetypeScore{},
		NearDuplicates: []NearDuplicatePair{},
	}
	if client == nil {
		resp.ElapsedMs = time.Since(t0).Milliseconds()
		return resp, nil
	}

	params := map[string]any{"lim": maxSemanticEpisodes}
	where := "WHERE e.embedding IS NOT NULL"
	if year != "" {
		where += " AND e.ym STARTS WITH $year"
		params["year"] = year
	}

	qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (e:Episode)
		%s
		RETURN e.ep_id AS ep_id, e.ym AS ym, e.conv_id AS conv_id,
		       e.conv_title AS conv_title, e.first_msg_lid AS msg_lid,
		       e.end_ts AS end_ts, e.snippet AS snippet, e.embedding AS emb
		ORDER BY e.end_ts DESC
		LIMIT $lim
	`, where), params)
	if err != nil {
		return resp, err
	}

	eps := make([]embeddedEpisodeRow, 0, len(qr.Rows))
	dim := 0
	for _, r := range qr.Rows {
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
		eps = append(eps, embeddedEpisodeRow{
			EpID:      asString(r["ep_id"]),
			YM:        asString(r["ym"]),
			ConvID:    asString(r["conv_id"]),
			ConvTitle: asString(r["conv_title"]),
			MsgLID:    asString(r["msg_lid"]),
			EndTS:     asInt64(r["end_ts"]),
			Snippet:   asString(r["snippet"]),
			Vec:       normalizeVec(vec, 0),
		})
	}

	// Deterministic order by ep_id so K-Means++ clustering is reproducible across calls.
	sort.Slice(eps, func(i, j int) bool { return eps[i].EpID < eps[j].EpID })

	resp.EpisodeCount = len(eps)
	if len(eps) > 0 && dim > 0 {
		resp.Ready = true
		centerCorpus(eps, dim)

		months, topics, drifts := computeTopicEvolution(eps, dim)
		resp.Months = months
		resp.Topics = topics
		resp.Drifts = drifts

		if resolveAnchors != nil {
			anchors, aerr := resolveAnchors(ctx)
			if aerr == nil && len(anchors) > 0 {
				resp.ArchetypesAvailable = true
				resp.Archetypes = scoreArchetypes(eps, anchors)
			} else if aerr != nil {
				resp.ArchetypesNote = "向量服务离线，原型雷达暂未计算（主题演化河已离线就绪）"
			}
		}
	}

	resp.NearDuplicates = computeVisualNearDuplicates(ctx, client, ds, year)
	resp.ElapsedMs = time.Since(t0).Milliseconds()
	return resp, nil
}

// centerCorpus computes corpus mean vector and stores L2-normalized mean-centered vectors X_c on each episode.
func centerCorpus(eps []embeddedEpisodeRow, dim int) {
	mean := make([]float64, dim)
	invN := 1.0 / float64(len(eps))
	for i := range eps {
		for d := 0; d < dim; d++ {
			mean[d] += eps[i].Vec[d] * invN
		}
	}
	for i := range eps {
		c := make([]float64, dim)
		for d := 0; d < dim; d++ {
			c[d] = eps[i].Vec[d] - mean[d]
		}
		eps[i].Centered = normalizeVec(c, 0)
	}
}

func computeTopicEvolution(eps []embeddedEpisodeRow, dim int) ([]string, []TopicCluster, []MonthlyDrift) {
	monthSet := make(map[string]struct{})
	monthSum := make(map[string][]float64)
	monthCnt := make(map[string]int)

	for _, e := range eps {
		ym := e.YM
		if ym == "" {
			continue
		}
		monthSet[ym] = struct{}{}
		sum, ok := monthSum[ym]
		if !ok {
			sum = make([]float64, dim)
			monthSum[ym] = sum
		}
		for d := 0; d < dim; d++ {
			sum[d] += e.Centered[d]
		}
		monthCnt[ym]++
	}

	months := make([]string, 0, len(monthSet))
	for ym := range monthSet {
		months = append(months, ym)
	}
	sort.Strings(months)

	// Consecutive-month semantic drift via cosine distance between monthly centroids.
	drifts := make([]MonthlyDrift, 0, max(0, len(months)-1))
	for i := 1; i < len(months); i++ {
		prevC := normalizeVec(monthSum[months[i-1]], 0)
		currC := normalizeVec(monthSum[months[i]], 0)
		cos := dotProduct(prevC, currC)
		drift := (1.0 - cos) * 100.0
		if drift < 0 {
			drift = 0
		}
		if drift > 100 {
			drift = 100
		}
		drifts = append(drifts, MonthlyDrift{
			FromYM:   months[i-1],
			ToYM:     months[i],
			DriftPct: math.Round(drift*10) / 10,
		})
	}

	// Choose clean cluster count K in [2..6] (or 1 when corpus has < 4 episodes).
	k := 1
	if len(eps) >= 4 {
		k = int(math.Round(math.Sqrt(float64(len(eps)) / 3.0)))
		if k < 2 {
			k = 2
		}
		if k > 6 {
			k = 6
		}
		if k > len(eps) {
			k = len(eps)
		}
	}

	assign, centroids := kMeansPlusPlusDeterministic(eps, dim, k, 20)

	// Collect members per cluster.
	members := make([][]int, k)
	for i, c := range assign {
		members[c] = append(members[c], i)
	}

	// Build global document frequency for clean keyword extraction.
	globalTermFreq := make(map[string]int)
	epTerms := make([][]string, len(eps))
	for i, e := range eps {
		terms := extractReadableTerms(e.ConvTitle + " " + e.Snippet)
		epTerms[i] = terms
		seen := make(map[string]struct{}, len(terms))
		for _, t := range terms {
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				globalTermFreq[t]++
			}
		}
	}

	totalN := float64(len(eps))
	clusters := make([]TopicCluster, 0, k)
	for cid := 0; cid < k; cid++ {
		idxs := members[cid]
		if len(idxs) == 0 {
			continue
		}

		// Pick closest episode to centroid as representative sample & dominant conversation.
		bestIdx := idxs[0]
		bestSim := -2.0
		convFreq := make(map[string]int)
		localTermFreq := make(map[string]int)
		mCounts := make(map[string]int)

		for _, idx := range idxs {
			e := eps[idx]
			if e.ConvTitle != "" {
				convFreq[e.ConvTitle]++
			}
			if e.YM != "" {
				mCounts[e.YM]++
			}
			for _, t := range epTerms[idx] {
				localTermFreq[t]++
			}
			sim := dotProduct(e.Centered, centroids[cid])
			if sim > bestSim {
				bestSim = sim
				bestIdx = idx
			}
		}

		topConv := ""
		topConvN := 0
		for ct, n := range convFreq {
			if n > topConvN || (n == topConvN && ct < topConv) {
				topConvN = n
				topConv = ct
			}
		}

		// Score distinctive terms by local TF * IDF.
		type scoredTerm struct {
			term  string
			score float64
		}
		scored := make([]scoredTerm, 0, len(localTermFreq))
		for term, tf := range localTermFreq {
			df := globalTermFreq[term]
			idf := math.Log(1.0 + totalN/float64(max(1, df)))
			scored = append(scored, scoredTerm{term: term, score: float64(tf) * (0.4 + idf)})
		}
		sort.Slice(scored, func(i, j int) bool {
			if scored[i].score != scored[j].score {
				return scored[i].score > scored[j].score
			}
			return scored[i].term < scored[j].term
		})
		keywords := make([]string, 0, 5)
		for i := 0; i < len(scored) && len(keywords) < 5; i++ {
			keywords = append(keywords, scored[i].term)
		}

		label := buildClusterLabel(keywords, topConv, cid)

		monthly := make([]TopicMonthPoint, 0, len(months))
		for _, ym := range months {
			c := mCounts[ym]
			tot := monthCnt[ym]
			sh := 0.0
			if tot > 0 {
				sh = math.Round(float64(c)*1000.0/float64(tot)) / 1000.0
			}
			monthly = append(monthly, TopicMonthPoint{YM: ym, Count: c, Share: sh})
		}

		rep := eps[bestIdx]
		clusters = append(clusters, TopicCluster{
			ID:            cid,
			Label:         label,
			Keywords:      keywords,
			Count:         len(idxs),
			Share:         math.Round(float64(len(idxs))*1000.0/totalN) / 1000.0,
			TopConvTitle:  topConv,
			SampleSnippet: rep.Snippet,
			SampleConvID:  rep.ConvID,
			SampleMsgID:   rep.MsgLID,
			Monthly:       monthly,
		})
	}

	sort.Slice(clusters, func(i, j int) bool {
		if clusters[i].Count != clusters[j].Count {
			return clusters[i].Count > clusters[j].Count
		}
		return clusters[i].ID < clusters[j].ID
	})
	for i := range clusters {
		clusters[i].ID = i
	}
	return months, clusters, drifts
}

// kMeansPlusPlusDeterministic performs deterministic farthest-first K-Means++ initialization + cosine Lloyd iterations.
func kMeansPlusPlusDeterministic(eps []embeddedEpisodeRow, dim, k, maxIter int) ([]int, [][]float64) {
	n := len(eps)
	centroids := make([][]float64, 0, k)
	centroids = append(centroids, append([]float64(nil), eps[0].Centered...))

	for len(centroids) < k {
		bestIdx := 0
		bestDist := -1.0
		for i := 0; i < n; i++ {
			minDist := 2.0
			for _, c := range centroids {
				d := 1.0 - dotProduct(eps[i].Centered, c)
				if d < minDist {
					minDist = d
				}
			}
			if minDist > bestDist {
				bestDist = minDist
				bestIdx = i
			}
		}
		centroids = append(centroids, append([]float64(nil), eps[bestIdx].Centered...))
	}

	assign := make([]int, n)
	for iter := 0; iter < maxIter; iter++ {
		changed := false
		for i := 0; i < n; i++ {
			bestC := 0
			bestSim := -2.0
			for c := 0; c < k; c++ {
				sim := dotProduct(eps[i].Centered, centroids[c])
				if sim > bestSim {
					bestSim = sim
					bestC = c
				}
			}
			if assign[i] != bestC {
				assign[i] = bestC
				changed = true
			}
		}
		if !changed && iter > 0 {
			break
		}
		sums := make([][]float64, k)
		counts := make([]int, k)
		for c := 0; c < k; c++ {
			sums[c] = make([]float64, dim)
		}
		for i := 0; i < n; i++ {
			c := assign[i]
			counts[c]++
			for d := 0; d < dim; d++ {
				sums[c][d] += eps[i].Centered[d]
			}
		}
		for c := 0; c < k; c++ {
			if counts[c] > 0 {
				centroids[c] = normalizeVec(sums[c], 0)
			}
		}
	}
	return assign, centroids
}

// scoreArchetypes computes X_c @ P^T (corpus-mean-centered episodes dotted with UN-CENTERED normalized anchor vectors P,
// strictly preserving Track 2D's 3.91x lift & 9.07x emergency-fault separation on WeMM-Embedding-Omni-3B).
func scoreArchetypes(eps []embeddedEpisodeRow, anchors map[string][]float64) []ArchetypeScore {
	n := len(eps)
	out := make([]ArchetypeScore, 0, len(operationalArchetypes))
	rawStrengths := make([]float64, len(operationalArchetypes))

	type scoredEp struct {
		idx   int
		score float64
	}
	perArch := make([][]scoredEp, len(operationalArchetypes))
	hitCounts := make([]int, len(operationalArchetypes))

	for aIdx, spec := range operationalArchetypes {
		pVec := anchors[spec.Key]
		if len(pVec) == 0 {
			continue
		}
		list := make([]scoredEp, 0, n)
		var posSum float64
		for i := range eps {
			if len(eps[i].Centered) != len(pVec) {
				continue
			}
			s := dotProduct(eps[i].Centered, pVec)
			list = append(list, scoredEp{idx: i, score: s})
			if s >= archetypeHitCosMin {
				hitCounts[aIdx]++
			}
			if s > 0 {
				posSum += s
			}
		}
		sort.Slice(list, func(i, j int) bool { return list[i].score > list[j].score })
		perArch[aIdx] = list
		if len(list) > 0 {
			// Combine positive corpus mass + top-decile intensity for crisp radar differentiation.
			topK := min(len(list), max(3, len(list)/10))
			var topAvg float64
			for i := 0; i < topK; i++ {
				topAvg += max(0.0, list[i].score)
			}
			topAvg /= float64(topK)
			rawStrengths[aIdx] = (posSum/float64(len(list)))*0.5 + topAvg*0.5
		}
	}

	maxStrength := 0.001
	for _, s := range rawStrengths {
		if s > maxStrength {
			maxStrength = s
		}
	}

	for aIdx, spec := range operationalArchetypes {
		topEps := make([]ArchetypeEpisode, 0, 3)
		for i := 0; i < len(perArch[aIdx]) && i < 3; i++ {
			se := perArch[aIdx][i]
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
		normScore := math.Round((rawStrengths[aIdx]/maxStrength)*1000) / 10.0
		if normScore > 100 {
			normScore = 100
		}
		share := 0.0
		if n > 0 {
			share = math.Round(float64(hitCounts[aIdx])*1000.0/float64(n)) / 1000.0
		}
		out = append(out, ArchetypeScore{
			Key:         spec.Key,
			Label:       spec.Label,
			Subtitle:    spec.Subtitle,
			Score:       normScore,
			HitCount:    hitCounts[aIdx],
			Share:       share,
			TopEpisodes: topEps,
		})
	}
	return out
}

func computeVisualNearDuplicates(ctx context.Context, client *relateClient, ds DataSource, year string) []NearDuplicatePair {
	params := map[string]any{"lim": maxNearDupImages}
	where := "WHERE a.modality = 'image' AND a.embedding IS NOT NULL"
	if year != "" {
		where += " AND a.ym STARTS WITH $year"
		params["year"] = year
	}
	qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (a:Asset)
		%s
		RETURN a.asset_id AS id, a.md5 AS md5, a.file_name AS file_name,
		       a.conv_id AS conv_id, a.conv_title AS conv_title,
		       a.msg_lid AS msg_lid, a.send_time AS ts,
		       a.local_path AS local_path, a.embedding AS emb
		ORDER BY a.send_time DESC
		LIMIT $lim
	`, where), params)
	if err != nil || qr == nil || len(qr.Rows) < 2 {
		return []NearDuplicatePair{}
	}

	type imgRow struct {
		id, md5, fileName, convID, convTitle, msgLID, localPath string
		ts                                                      int64
		vec                                                     []float64
	}
	imgs := make([]imgRow, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		v := asFloat64Slice(r["emb"])
		if len(v) == 0 {
			continue
		}
		imgs = append(imgs, imgRow{
			id:        asString(r["id"]),
			md5:       strings.ToLower(strings.TrimSpace(asString(r["md5"]))),
			fileName:  asString(r["file_name"]),
			convID:    asString(r["conv_id"]),
			convTitle: asString(r["conv_title"]),
			msgLID:    asString(r["msg_lid"]),
			localPath: asString(r["local_path"]),
			ts:        asInt64(r["ts"]),
			vec:       normalizeVec(v, 0),
		})
	}

	type scoredPair struct {
		pair  NearDuplicatePair
		path1 string
		path2 string
	}
	var candidates []scoredPair
	for i := 0; i < len(imgs); i++ {
		for j := i + 1; j < len(imgs); j++ {
			a, b := imgs[i], imgs[j]
			if len(a.vec) != len(b.vec) {
				continue
			}
			// Cross-MD5 near-duplicate detection (same MD5 is already tracked in AssetPropagation).
			if a.md5 != "" && b.md5 != "" && a.md5 == b.md5 {
				continue
			}
			sim := dotProduct(a.vec, b.vec)
			if sim >= nearDupCosineThreshold {
				candidates = append(candidates, scoredPair{
					pair: NearDuplicatePair{
						AssetID1:   a.id,
						AssetID2:   b.id,
						Similarity: math.Round(sim*1000) / 1000,
						FileName1:  a.fileName,
						FileName2:  b.fileName,
						ConvTitle1: a.convTitle,
						ConvTitle2: b.convTitle,
						ConvLID1:   a.convID,
						ConvLID2:   b.convID,
						MsgLID1:    a.msgLID,
						MsgLID2:    b.msgLID,
						TimeText1:  FormatUnixBeijing(a.ts),
						TimeText2:  FormatUnixBeijing(b.ts),
					},
					path1: a.localPath,
					path2: b.localPath,
				})
			}
		}
	}

	sort.Slice(candidates, func(i, j int) bool { return candidates[i].pair.Similarity > candidates[j].pair.Similarity })
	if len(candidates) > 12 {
		candidates = candidates[:12]
	}
	pairs := make([]NearDuplicatePair, 0, len(candidates))
	for _, c := range candidates {
		if ds != nil {
			if c.path1 != "" {
				c.pair.MediaURL1 = ds.ResolveMediaURL(c.path1)
			}
			if c.path2 != "" {
				c.pair.MediaURL2 = ds.ResolveMediaURL(c.path2)
			}
		}
		pairs = append(pairs, c.pair)
	}
	return pairs
}

var topicStopTerms = map[string]struct{}{
	"好的": {}, "收到": {}, "谢谢": {}, "麻烦": {}, "一下": {}, "可以": {}, "这个": {}, "那个": {},
	"我们": {}, "大家": {}, "已经": {}, "现在": {}, "今天": {}, "明天": {}, "工作": {}, "群聊": {},
	"消息": {}, "图片": {}, "文件": {}, "语音": {}, "视频": {}, "没有": {}, "需要": {}, "确认": {},
	"一下吧": {}, "好的呢": {}, "明白了": {}, "辛苦了": {}, "多模态": {}, "媒体": {},
}

func extractReadableTerms(text string) []string {
	runes := []rune(text)
	n := len(runes)
	var out []string
	i := 0
	for i < n {
		if unicode.Is(unicode.Han, runes[i]) {
			start := i
			for i < n && unicode.Is(unicode.Han, runes[i]) {
				i++
			}
			seg := runes[start:i]
			if len(seg) >= 2 && len(seg) <= 6 {
				w := string(seg)
				if _, stop := topicStopTerms[w]; !stop {
					out = append(out, w)
				}
			} else if len(seg) > 6 {
				// Emit non-overlapping 2-4 char windows for long CJK phrases
				for p := 0; p+3 <= len(seg) && p < 12; p += 2 {
					w := string(seg[p : p+3])
					if _, stop := topicStopTerms[w]; !stop {
						out = append(out, w)
					}
				}
			}
			continue
		}
		if isASCIIWordStart(runes[i]) {
			start := i
			for i < n && isASCIIWordCont(runes[i]) {
				i++
			}
			w := strings.Trim(strings.ToLower(string(runes[start:i])), "._-/")
			if len(w) >= 3 && len(w) <= 18 && w != "http" && w != "https" && w != "com" {
				out = append(out, w)
			}
			continue
		}
		i++
	}
	return out
}

func buildClusterLabel(keywords []string, topConv string, idx int) string {
	if len(keywords) >= 2 {
		return keywords[0] + " · " + keywords[1]
	}
	if len(keywords) == 1 {
		return keywords[0]
	}
	if topConv != "" {
		return truncateRunes(topConv, 14)
	}
	return fmt.Sprintf("语义主题 #%d", idx+1)
}

func dotProduct(a, b []float64) float64 {
	n := min(len(a), len(b))
	var sum float64
	for i := 0; i < n; i++ {
		sum += a[i] * b[i]
	}
	return sum
}

func asFloat64Slice(v any) []float64 {
	switch x := v.(type) {
	case []any:
		out := make([]float64, 0, len(x))
		for _, item := range x {
			out = append(out, asFloat64(item))
		}
		return out
	case map[string]any:
		if vals, ok := x["values"]; ok {
			return asFloat64Slice(vals)
		}
		if vals, ok := x["_value"]; ok {
			return asFloat64Slice(vals)
		}
	}
	return nil
}
