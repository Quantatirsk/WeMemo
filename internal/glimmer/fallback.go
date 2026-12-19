package glimmer

import (
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"wememo/internal/graphalgo"
)

// --- 1. Shared 6-Axis Enterprise Work Archetype Specs & L1 Lexicon Fallback ---

var defaultArchetypeAxes = []AxisDef{
	{Key: "investigation", Label: "专项攻坚", Subtitle: "调研核查 · 数据比对 · 疑点分析"},
	{Key: "decision", Label: "方案评审", Subtitle: "架构设计 · 拍板定稿 · 审批立项"},
	{Key: "delivery", Label: "进度推进", Subtitle: "节点督办 · 里程碑验收 · 上线交付"},
	{Key: "liaison", Label: "跨部沟通", Subtitle: "外部对接 · 会议请示 · 汇报协调"},
	{Key: "knowledge", Label: "材料撰写", Subtitle: "报告方案 · 演讲稿 · 制度沉淀"},
	{Key: "urgent", Label: "紧急响应", Subtitle: "报错排查 · 权限故障 · 应急处置"},
}

var archetypeLexicon = [6][]string{
	// 0: investigation 专项攻坚
	{"调研", "核查", "核实", "比对", "数据", "底稿", "疑点", "线索", "抽查", "取证", "分析", "排查", "盘点", "穿透", "明细", "口径", "模型", "治理", "台账", "统计", "问题清单", "复核", "审计", "检查", "整改", "测算", "验证", "测试"},
	// 1: decision 方案评审
	{"方案", "评审", "架构", "设计", "立项", "审批", "定稿", "拍板", "建议", "决策", "选型", "评估", "讨论", "可行性", "规划", "需求", "招标", "采购", "预算", "合同", "意见", "原则", "思路", "框架", "路线", "试点"},
	// 2: delivery 进度推进
	{"进度", "推进", "节点", "里程碑", "上线", "交付", "部署", "完成", "验收", "排期", "计划", "截止", "跟进", "催一下", "双周", "周报", "清单", "督办", "落实", "闭环", "任务", "迭代", "发布", "迁移", "同步", "安排"},
	// 3: liaison 跨部沟通
	{"对接", "沟通", "协调", "会议", "开会", "请示", "汇报", "联系", "确认", "通知", "邀请", "参会", "会议室", "领导", "部门", "处室", "外部", "协同", "拉群", "转达", "反馈", "宣贯", "论坛", "交流", "拜访", "接待"},
	// 4: knowledge 材料撰写
	{"报告", "材料", "PPT", "ppt", "演讲", "口述稿", "初稿", "终稿", "修订", "撰写", "总结", "制度", "手册", "指南", "规范", "文档", "案例", "论文", "申报", "提纲", "纪要", "模板", "汇编", "培训", "课件", "分享", "稿子", "修改"},
	// 5: urgent 紧急响应
	{"报错", "异常", "故障", "权限", "登录", "验证码", "挂了", "紧急", "加急", "立刻", "马上", "尽快", "超时", "失败", "打不开", "bug", "BUG", "修复", "恢复", "应急", "卡住", "连不上", "无法", "急", "救火", "崩溃", "重启"},
}

func archetypeLabelForKey(key string) string {
	for _, ax := range defaultArchetypeAxes {
		if ax.Key == key {
			return ax.Label
		}
	}
	return ""
}

func scoreTextLexiconArchetypes(text string) [6]float64 {
	var out [6]float64
	if text == "" {
		return out
	}
	for ax := 0; ax < 6; ax++ {
		var s float64
		for _, kw := range archetypeLexicon[ax] {
			if strings.Contains(text, kw) {
				s += 1.0
				if s >= 3.0 {
					break
				}
			}
		}
		out[ax] = s
	}
	return out
}

func normalizeArchScores(arr *[6]float64) ([]float64, string) {
	vals := make([]float64, 6)
	if arr == nil {
		return vals, ""
	}
	maxV := 0.0
	domIdx := -1
	for i := 0; i < 6; i++ {
		if arr[i] > maxV {
			maxV = arr[i]
			domIdx = i
		}
	}
	if maxV <= 0 {
		return vals, ""
	}
	for i := 0; i < 6; i++ {
		vals[i] = round1(math.Min(100, (arr[i]/maxV)*92.0))
	}
	return vals, defaultArchetypeAxes[domIdx].Key
}

func shareArchScores(arr *[6]float64) ([]float64, string) {
	shares := make([]float64, 6)
	if arr == nil {
		return shares, ""
	}
	sum := 0.0
	bestIdx := 0
	bestV := -1.0
	for i := 0; i < 6; i++ {
		sum += arr[i]
		if arr[i] > bestV {
			bestV = arr[i]
			bestIdx = i
		}
	}
	if sum <= 0 {
		return shares, ""
	}
	for i := 0; i < 6; i++ {
		shares[i] = round3(arr[i] / sum)
	}
	return shares, defaultArchetypeAxes[bestIdx].Key
}

func describeArchetypeShift(years []ArchYear) string {
	if len(years) == 0 {
		return ""
	}
	if len(years) == 1 {
		dom := archetypeLabelForKey(years[0].Dominant)
		if dom == "" {
			return ""
		}
		return fmt.Sprintf("%s 年工作重心以「%s」为主导。", years[0].Year, dom)
	}
	first := years[0]
	last := years[len(years)-1]
	dFirst := archetypeLabelForKey(first.Dominant)
	dLast := archetypeLabelForKey(last.Dominant)
	maxDeltaIdx, maxDelta := 0, -999.0
	for i := 0; i < 6 && i < len(first.Values) && i < len(last.Values); i++ {
		d := last.Values[i] - first.Values[i]
		if d > maxDelta {
			maxDelta = d
			maxDeltaIdx = i
		}
	}
	if dFirst != "" && dLast != "" && dFirst != dLast {
		return fmt.Sprintf("工作重心从 %s 年的「%s」逐步转向 %s 年的「%s」（%s 增幅最大 %+.0f）。",
			first.Year, dFirst, last.Year, dLast, defaultArchetypeAxes[maxDeltaIdx].Label, maxDelta)
	}
	if dLast != "" {
		return fmt.Sprintf("%s—%s 年间始终以「%s」为核心底色，其中「%s」权重提升最为明显（%+.0f）。",
			first.Year, last.Year, dLast, defaultArchetypeAxes[maxDeltaIdx].Label, maxDelta)
	}
	return ""
}

// --- 2. Lexical Cleaning & Stem Normalization ---

var (
	reLexBracket   = regexp.MustCompile(`\[[^\[\]\n]{1,10}\]`)
	reLexMention   = regexp.MustCompile(`@[^\s@，。！？、；：,.:;!?]{1,12}`)
	reLexURL       = regexp.MustCompile(`https?://\S+|www\.\S+`)
	reLexGroupSuf  = regexp.MustCompile(`(沟通小群|沟通群|协调群|工作群|讨论群|交流群|推进群|微信群|专项群|项目群|工作组|小群)$`)
	reStemDate     = regexp.MustCompile(`(?:\b20\d{6}\b|\b20\d{2}[-_.]\d{1,2}(?:[-_.]\d{1,2})?\b|\b\d{4}年\d{1,2}月(?:\d{1,2}日)?|\b\d{6}\b)`)
	reStemVer      = regexp.MustCompile(`(?i)(?:[-_（(【\s]*(?:v\d+(?:\.\d+)?|ver\d+|初稿|二稿|三稿|终稿|定稿|修改版|修订版|修改|修订|完整版|汇报版|论坛版|建议稿|送审稿|讨论稿|正式版|最终版|改|标红|标记|在此基础修改|副本|\(\d+\)|（\d+）)[-_）)】\s]*)+$`)
	lexDelims      = map[rune]struct{}{
		'的': {}, '了': {}, '在': {}, '是': {}, '和': {}, '与': {}, '及': {}, '把': {}, '被': {}, '给': {},
		'让': {}, '请': {}, '也': {}, '都': {}, '就': {}, '还': {}, '已': {}, '或': {}, '但': {}, '而': {},
		'并': {}, '吗': {}, '呢': {}, '吧': {}, '啊': {}, '哦': {}, '嗯': {}, '呀': {}, '这': {}, '那': {},
		'个': {}, '些': {}, '很': {}, '太': {}, '我': {}, '你': {}, '他': {}, '她': {}, '它': {}, '您': {},
	}
	lexStops = map[string]struct{}{
		"好的": {}, "收到": {}, "谢谢": {}, "麻烦": {}, "一下": {}, "可以": {}, "这个": {}, "那个": {},
		"我们": {}, "大家": {}, "已经": {}, "现在": {}, "今天": {}, "明天": {}, "工作": {}, "群聊": {},
		"消息": {}, "图片": {}, "文件": {}, "语音": {}, "视频": {}, "没有": {}, "需要": {}, "确认": {},
		"哈哈": {}, "哈哈哈": {}, "是的": {}, "无意见": {}, "同意": {}, "知道了": {}, "辛苦了": {}, "请查收": {},
		"抱拳": {}, "捂脸": {}, "微笑": {}, "呲牙": {}, "看看": {}, "发一下": {}, "问题": {}, "情况": {},
		"时间": {}, "内容": {}, "相关": {}, "目前": {}, "一下吧": {}, "没问题": {}, "可以的": {},
	}
)

func cleanGroupSuffix(title string) string {
	t := strings.TrimSpace(title)
	t = reLexGroupSuf.ReplaceAllString(t, "")
	return strings.TrimSpace(strings.Trim(t, "-_—–·()（）[]【】 "))
}

func extractLexicalTerms(text string, knownNames map[string]struct{}) []string {
	if text == "" {
		return nil
	}
	clean := reLexBracket.ReplaceAllString(text, " ")
	clean = reLexMention.ReplaceAllString(clean, " ")
	clean = reLexURL.ReplaceAllString(clean, " ")
	runes := []rune(clean)
	n := len(runes)
	var out []string
	i := 0
	for i < n {
		if unicode.Is(unicode.Han, runes[i]) {
			start := i
			for i < n && unicode.Is(unicode.Han, runes[i]) {
				i++
			}
			subStart := start
			emit := func(seg []rune) {
				L := len(seg)
				if L < 2 {
					return
				}
				if L <= 6 {
					w := string(seg)
					if _, s := lexStops[w]; !s {
						if _, nm := knownNames[w]; !nm {
							out = append(out, w)
						}
					}
					return
				}
				// For longer CJK spans (>6 chars), match curated domain vocabulary instead of arbitrary mid-word slicing.
				full := string(seg)
				for w := range curatedBoostWords {
					if strings.Contains(full, w) {
						out = append(out, w)
					}
				}
			}
			for p := start; p < i; p++ {
				if _, d := lexDelims[runes[p]]; d {
					emit(runes[subStart:p])
					subStart = p + 1
				}
			}
			emit(runes[subStart:i])
			continue
		}
		if (runes[i] >= 'a' && runes[i] <= 'z') || (runes[i] >= 'A' && runes[i] <= 'Z') {
			start := i
			for i < n && ((runes[i] >= 'a' && runes[i] <= 'z') || (runes[i] >= 'A' && runes[i] <= 'Z') || (runes[i] >= '0' && runes[i] <= '9') || runes[i] == '_') {
				i++
			}
			w := strings.ToLower(string(runes[start:i]))
			if len(w) >= 3 && len(w) <= 16 && !asciiStopWords[w] {
				out = append(out, w)
			}
			continue
		}
		i++
	}
	return out
}

func normalizeFileStem(fileName string) string {
	ext := filepath.Ext(fileName)
	base := strings.TrimSuffix(strings.TrimSpace(fileName), ext)
	base = reStemDate.ReplaceAllString(base, "")
	for i := 0; i < 3; i++ {
		next := reStemVer.ReplaceAllString(base, "")
		if next == base {
			break
		}
		base = next
	}
	base = strings.Trim(base, " -_—–·.()（）[]【】")
	base = strings.ToLower(strings.TrimSpace(base))
	if len([]rune(base)) < 3 {
		return ""
	}
	return base
}

// --- 3. L1 Lexical Louvain Topic River ---

// BuildLexicalTopics constructs a multi-month TopicRiver in pure Go (no embeddings) by clustering
// (conversation, month) lexical TF-IDF seeds via cosine kNN + Louvain community detection.
func BuildLexicalTopics(store *BaseStore, scope string) TopicRiver {
	months := filterMonthsForScope(store.Months, scope)
	out := TopicRiver{
		Months: months,
		Topics: []Topic{},
		Note:   "基于会话标题与消息词法 TF-IDF + Louvain 社区聚类（开启知识图谱后可升级为跨模态语义卷宗）",
	}
	if store == nil || len(months) == 0 || len(store.ConvTopics) == 0 {
		return out
	}

	ymIdx := make(map[string]int, len(months))
	for i, ym := range months {
		ymIdx[ym] = i
	}
	var seeds []BaseConvTopicSeed
	for _, s := range store.ConvTopics {
		if _, ok := ymIdx[s.YM]; ok && len(s.Terms) > 0 {
			seeds = append(seeds, s)
		}
	}
	if len(seeds) == 0 {
		return out
	}
	// Cap to top 420 richest (conv, month) seeds so Louvain stays < 15ms.
	if len(seeds) > 420 {
		sort.Slice(seeds, func(i, j int) bool { return seeds[i].Count > seeds[j].Count })
		seeds = seeds[:420]
	}

	n := len(seeds)
	df := make(map[string]int, 512)
	for _, s := range seeds {
		seen := make(map[string]struct{}, len(s.Terms))
		for _, t := range s.Terms {
			if _, dup := seen[t]; !dup {
				seen[t] = struct{}{}
				df[t]++
			}
		}
	}
	vecs := make([]map[string]float64, n)
	for i, s := range seeds {
		v := make(map[string]float64, len(s.Terms))
		var normSq float64
		for _, t := range s.Terms {
			idf := math.Log(1.0 + float64(n)/float64(max(1, df[t])))
			v[t] += idf
		}
		for _, w := range v {
			normSq += w * w
		}
		if normSq > 0 {
			inv := 1.0 / math.Sqrt(normSq)
			for k := range v {
				v[k] *= inv
			}
		}
		vecs[i] = v
	}

	// Build sparse cosine kNN + same-group conversation boost (+0.18).
	adjMap := make([]map[int]float64, n)
	for i := range adjMap {
		adjMap[i] = make(map[int]float64, 16)
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			var dot float64
			for t, wa := range vecs[i] {
				if wb, ok := vecs[j][t]; ok {
					dot += wa * wb
				}
			}
			if seeds[i].Category == "group" && seeds[i].ConvLID == seeds[j].ConvLID {
				dot += 0.22
			}
			if dot >= 0.14 {
				adjMap[i][j] = dot
				adjMap[j][i] = dot
			}
		}
	}
	adj := make([][]graphalgo.Edge, n)
	for i, mp := range adjMap {
		edges := make([]graphalgo.Edge, 0, len(mp))
		for to, w := range mp {
			edges = append(edges, graphalgo.Edge{To: to, W: w})
		}
		sort.Slice(edges, func(a, b int) bool { return edges[a].W > edges[b].W })
		if len(edges) > 15 {
			edges = edges[:15]
		}
		adj[i] = edges
	}

	assign := graphalgo.Louvain(n, adj, 0.9)
	commMembers := make(map[int][]int)
	for i, c := range assign {
		commMembers[c] = append(commMembers[c], i)
	}
	type rawTopic struct {
		idxs   []int
		weight int
	}
	var rawList []rawTopic
	for _, idxs := range commMembers {
		w := 0
		for _, idx := range idxs {
			w += seeds[idx].Count
		}
		rawList = append(rawList, rawTopic{idxs: idxs, weight: w})
	}
	sort.Slice(rawList, func(i, j int) bool { return rawList[i].weight > rawList[j].weight })
	if len(rawList) > 9 {
		rawList = rawList[:9]
	}

	// Pre-index files by convLID for attaching docs to lexical topics.
	filesByConv := make(map[string][]BaseFileEvent)
	for _, f := range store.Files {
		if _, ok := ymIdx[f.YM]; ok {
			filesByConv[f.ConvLID] = append(filesByConv[f.ConvLID], f)
		}
	}

	totalWeight := 0.0
	for _, rt := range rawList {
		totalWeight += float64(rt.weight)
	}

	topics := make([]Topic, 0, len(rawList))
	longestMain := ""
	longestSpan := 0
	for cid, rt := range rawList {
		termTF := make(map[string]int)
		convFreq := make(map[string]int)
		convIDs := make(map[string]bool)
		drvFreq := make(map[string]int)
		monthly := make([]float64, len(months))
		sample, sampleConv, sampleMsg := "", "", ""
		sampleCnt := -1

		for _, idx := range rt.idxs {
			s := seeds[idx]
			mi := ymIdx[s.YM]
			monthly[mi] += float64(s.Count)
			convIDs[s.ConvLID] = true
			if s.Category == "group" && s.ConvTitle != "" {
				convFreq[s.ConvTitle] += s.Count
			}
			for _, t := range s.Terms {
				termTF[t] += max(1, s.Count/4)
			}
			for _, d := range s.Drivers {
				drvFreq[d] += s.Count
			}
			if s.Sample != "" && s.Count > sampleCnt {
				sampleCnt = s.Count
				sample = s.Sample
				sampleConv = s.ConvLID
				sampleMsg = s.SampleMsg
			}
		}

		// Score keywords by TF-IDF (require recurring terms df>=2 or curated workplace vocabulary to suppress one-off chat clauses)
		type kwScore struct {
			t string
			s float64
		}
		var kws []kwScore
		for t, tf := range termTF {
			if df[t] < 2 && !curatedBoostWords[t] && len(termTF) > 6 {
				continue
			}
			boost := 1.0
			if curatedBoostWords[t] {
				boost = 1.45
			}
			idf := math.Log(1.0 + float64(n)/float64(max(1, df[t])))
			kws = append(kws, kwScore{t: t, s: float64(tf) * (0.4 + idf) * boost})
		}
		sort.Slice(kws, func(i, j int) bool { return kws[i].s > kws[j].s })
		topKWs := make([]string, 0, 5)
		for _, k := range kws {
			dup := false
			for _, prev := range topKWs {
				if strings.Contains(prev, k.t) || strings.Contains(k.t, prev) {
					dup = true
					break
				}
			}
			if !dup {
				topKWs = append(topKWs, k.t)
				if len(topKWs) >= 5 {
					break
				}
			}
		}
		topConv := ""
		topConvList := topMapKeys(convFreq, 1)
		if len(topConvList) > 0 {
			topConv = topConvList[0]
		}
		label := ""
		if len(topKWs) >= 2 {
			label = topKWs[0] + " · " + topKWs[1]
		} else if len(topKWs) == 1 {
			label = topKWs[0]
		} else if topConv != "" {
			label = truncateRunes(cleanGroupSuffix(topConv), 12)
		} else {
			label = fmt.Sprintf("议题 #%d", cid+1)
		}

		firstYM, lastYM, peakYM, span, status := classifyTopicLifecycle(months, monthly)
		if span > longestSpan {
			longestSpan = span
			longestMain = label
		}

		// Attach up to 3 top resonance docs from conversations in this cluster
		var candDocs []BaseFileEvent
		for convID := range convIDs {
			candDocs = append(candDocs, filesByConv[convID]...)
		}
		sort.Slice(candDocs, func(i, j int) bool {
			if candDocs[i].Resonance != candDocs[j].Resonance {
				return candDocs[i].Resonance > candDocs[j].Resonance
			}
			return candDocs[i].TS > candDocs[j].TS
		})
		docs := make([]DocRef, 0, 3)
		seenStem := make(map[string]bool)
		for _, f := range candDocs {
			st := firstNonEmpty(f.Stem, strings.ToLower(f.FileName))
			if seenStem[st] {
				continue
			}
			seenStem[st] = true
			docs = append(docs, DocRef{
				Name:      f.FileName,
				ConvTitle: f.ConvTitle,
				ConvLID:   f.ConvLID,
				MsgLID:    f.MsgLID,
				Time:      time.Unix(f.TS, 0).In(BeijingTZ).Format("2006-01-02"),
				Sender:    f.SenderName,
			})
			if len(docs) >= 3 {
				break
			}
		}

		topics = append(topics, Topic{
			ID:            cid,
			Label:         label,
			Keywords:      topKWs,
			Monthly:       monthly,
			Total:         float64(rt.weight),
			Share:         round3(float64(rt.weight) / math.Max(1, totalWeight)),
			PeakYM:        peakYM,
			FirstYM:       firstYM,
			LastYM:        lastYM,
			SpanMonths:    span,
			Status:        status,
			TopConv:       topConv,
			Drivers:       topMapKeys(drvFreq, 4),
			Docs:          docs,
			Images:        []ImageRef{},
			Sample:        sample,
			SampleConvLID: sampleConv,
			SampleMsgLID:  sampleMsg,
		})
	}
	out.Topics = topics
	out.Mainline = longestMain
	return out
}

func classifyTopicLifecycle(months []string, monthly []float64) (firstYM, lastYM, peakYM string, span int, status string) {
	n := len(months)
	firstIdx, lastIdx, peakIdx := -1, -1, 0
	peakVal := -1.0
	activeCnt := 0
	for i := 0; i < n && i < len(monthly); i++ {
		if monthly[i] > 0 {
			activeCnt++
			if firstIdx < 0 {
				firstIdx = i
			}
			lastIdx = i
			if monthly[i] > peakVal {
				peakVal = monthly[i]
				peakIdx = i
			}
		}
	}
	if firstIdx < 0 {
		return "", "", "", 0, "阶段"
	}
	firstYM = months[firstIdx]
	lastYM = months[lastIdx]
	peakYM = months[peakIdx]
	span = lastIdx - firstIdx + 1

	// Detect revival: >= 3-month quiet gap between active bursts
	revived := false
	gap := 0
	seenActive := false
	for i := firstIdx; i <= lastIdx; i++ {
		if monthly[i] == 0 {
			if seenActive {
				gap++
			}
		} else {
			if gap >= 3 {
				revived = true
			}
			gap = 0
			seenActive = true
		}
	}
	recentCut := max(0, n-4)
	switch {
	case activeCnt >= max(4, n/2):
		status = "主线"
	case firstIdx >= recentCut:
		status = "新兴"
	case revived && lastIdx >= recentCut:
		status = "复燃"
	case lastIdx < recentCut:
		status = "休眠"
	default:
		status = "阶段"
	}
	return firstYM, lastYM, peakYM, span, status
}

// --- 4. L1 In-Memory Brandes Structural Brokers & Ego Constellation ---

func BuildBaseSNA(store *BaseStore, scope string, scopedPeople []PersonLife) (brokers []Broker, nodes []NetNode, edges []NetEdge) {
	brokers = []Broker{}
	nodes = []NetNode{}
	edges = []NetEdge{}
	if store == nil {
		return
	}

	// Build peer-peer undirected graph (excluding self) for Brandes betweenness + dept entropy.
	type pMeta struct {
		idx  int
		uid  string
		name string
		dept string
	}
	byUID := make(map[string]*pMeta)
	var pList []*pMeta
	ensure := func(uid, name, dept string) *pMeta {
		if m, ok := byUID[uid]; ok {
			return m
		}
		m := &pMeta{idx: len(pList), uid: uid, name: name, dept: dept}
		byUID[uid] = m
		pList = append(pList, m)
		return m
	}

	type pPair struct{ u, v int }
	pairW := make(map[pPair]float64)
	for _, pe := range store.PeerEdges {
		if scope != "all" && pe.Year != scope {
			continue
		}
		a := ensure(pe.UID1, pe.Name1, pe.Dept1)
		b := ensure(pe.UID2, pe.Name2, pe.Dept2)
		u, v := a.idx, b.idx
		if u > v {
			u, v = v, u
		}
		pairW[pPair{u, v}] += float64(pe.Weight)
	}

	if n := len(pList); n >= 3 {
		adj := make([][]graphalgo.Edge, n)
		extDeptW := make([]map[string]float64, n)
		for i := 0; i < n; i++ {
			extDeptW[i] = make(map[string]float64)
		}
		for pp, w := range pairW {
			adj[pp.u] = append(adj[pp.u], graphalgo.Edge{To: pp.v, W: w})
			adj[pp.v] = append(adj[pp.v], graphalgo.Edge{To: pp.u, W: w})
			if pList[pp.v].dept != "" && pList[pp.v].dept != pList[pp.u].dept {
				extDeptW[pp.u][pList[pp.v].dept] += w
			}
			if pList[pp.u].dept != "" && pList[pp.u].dept != pList[pp.v].dept {
				extDeptW[pp.v][pList[pp.u].dept] += w
			}
		}
		bc := graphalgo.BrandesBetweenness(n, adj)
		maxBC := 0.0001
		maxH := 0.0001
		ent := make([]float64, n)
		for i := 0; i < n; i++ {
			if bc[i] > maxBC {
				maxBC = bc[i]
			}
			var tot float64
			for _, w := range extDeptW[i] {
				tot += w
			}
			if tot > 0 {
				var h float64
				for _, w := range extDeptW[i] {
					p := w / tot
					if p > 0 {
						h -= p * math.Log2(p)
					}
				}
				ent[i] = h
				if h > maxH {
					maxH = h
				}
			}
		}
		for i, pm := range pList {
			if len(extDeptW[i]) < 2 {
				continue
			}
			comp := 0.55*(bc[i]/maxBC) + 0.45*(ent[i]/maxH)
			type dw struct {
				d string
				w float64
			}
			dl := make([]dw, 0, len(extDeptW[i]))
			for d, w := range extDeptW[i] {
				dl = append(dl, dw{d, w})
			}
			sort.Slice(dl, func(a, b int) bool { return dl[a].w > dl[b].w })
			bridged := make([]string, 0, min(4, len(dl)))
			for k := 0; k < len(dl) && k < 4; k++ {
				bridged = append(bridged, dl[k].d)
			}
			brokers = append(brokers, Broker{
				UID:     pm.uid,
				Name:    pm.name,
				Dept:    pm.dept,
				Score:   round1(comp * 100),
				Bridged: bridged,
			})
		}
		sort.Slice(brokers, func(i, j int) bool { return brokers[i].Score > brokers[j].Score })
		if len(brokers) > 8 {
			brokers = brokers[:8]
		}
	}

	// Build ego constellation nodes & edges (self + top 12 scoped colleagues)
	selfUID := firstNonEmpty(store.Self.UID, "self")
	selfName := firstNonEmpty(store.Self.Name, "我")
	nodes = append(nodes, NetNode{
		UID:    selfUID,
		Name:   selfName,
		Dept:   store.Self.L2Dept,
		Weight: 100,
		Role:   "self",
		IsSelf: true,
	})
	inNet := map[string]bool{selfUID: true}
	for i := 0; i < len(scopedPeople) && i < 12; i++ {
		p := scopedPeople[i]
		if inNet[p.UID] {
			continue
		}
		inNet[p.UID] = true
		nodes = append(nodes, NetNode{
			UID:    p.UID,
			Name:   p.Name,
			Dept:   firstNonEmpty(p.L2Dept, p.Dept),
			Weight: float64(p.ScopeTotal),
			Role:   p.Status,
		})
		edges = append(edges, NetEdge{Source: selfUID, Target: p.UID, Weight: float64(p.ScopeTotal)})
	}
	// Add inter-peer edges among selected constellation nodes
	for pp, w := range pairW {
		u1, u2 := pList[pp.u].uid, pList[pp.v].uid
		if inNet[u1] && inNet[u2] {
			edges = append(edges, NetEdge{Source: u1, Target: u2, Weight: w})
		}
	}
	return brokers, nodes, edges
}

// --- 5. L1 Base Assets (Stem Lineages, ±3d Resonance, MD5 Cascades) ---

func BuildBaseAssets(store *BaseStore, scope string) (lineages []Lineage, resonance []DocHeat, cascades []Cascade) {
	lineages = []Lineage{}
	resonance = []DocHeat{}
	cascades = []Cascade{}
	if store == nil || len(store.Files) == 0 {
		return
	}

	var files []BaseFileEvent
	for _, f := range store.Files {
		if scope != "all" && !strings.HasPrefix(f.YM, scope) {
			continue
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		return
	}

	// 1. Filename-stem lineages (catches v1->v2->终稿 and cross-format .docx->.pdf/.pptx)
	byStem := make(map[string][]BaseFileEvent)
	for _, f := range files {
		if f.Stem == "" {
			continue
		}
		byStem[f.Stem] = append(byStem[f.Stem], f)
	}
	for stem, grp := range byStem {
		if len(grp) < 2 {
			continue
		}
		sort.Slice(grp, func(i, j int) bool { return grp[i].TS < grp[j].TS })
		// Deduplicate identical (FileName, MD5) repeats
		var vers []LineageVersion
		exts := make(map[string]bool)
		seenKey := make(map[string]bool)
		var firstTS, lastTS int64
		for _, f := range grp {
			dk := strings.ToLower(f.FileName) + "|" + f.MD5
			if seenKey[dk] {
				continue
			}
			seenKey[dk] = true
			if firstTS == 0 {
				firstTS = f.TS
			}
			lastTS = f.TS
			if f.Ext != "" {
				exts[f.Ext] = true
			}
			vers = append(vers, LineageVersion{
				Name:      f.FileName,
				Time:      time.Unix(f.TS, 0).In(BeijingTZ).Format("2006-01-02"),
				Sender:    f.SenderName,
				ConvTitle: f.ConvTitle,
				ConvLID:   f.ConvLID,
				MsgLID:    f.MsgLID,
				TS:        f.TS,
			})
		}
		if len(vers) < 2 {
			continue
		}
		if len(vers) > 8 {
			vers = append(vers[:3], vers[len(vers)-5:]...)
		}
		lineages = append(lineages, Lineage{
			Title:       stem,
			Kind:        "stem",
			CrossFormat: len(exts) >= 2,
			SpanDays:    max(1, int((lastTS-firstTS)/86400)+1),
			Versions:    vers,
			FirstTS:     firstTS,
			LastTS:      lastTS,
		})
	}
	sort.Slice(lineages, func(i, j int) bool {
		if len(lineages[i].Versions) != len(lineages[j].Versions) {
			return len(lineages[i].Versions) > len(lineages[j].Versions)
		}
		return lineages[i].SpanDays > lineages[j].SpanDays
	})
	if len(lineages) > 10 {
		lineages = lineages[:10]
	}

	// 2. Document Resonance approximation (±3d non-file discussion count in same conversation)
	bestByStem := make(map[string]BaseFileEvent)
	convsByStem := make(map[string]map[string]bool)
	for _, f := range files {
		if f.Resonance < 3 || f.FileName == "" {
			continue
		}
		key := firstNonEmpty(f.Stem, strings.ToLower(f.FileName))
		if convsByStem[key] == nil {
			convsByStem[key] = make(map[string]bool)
		}
		convsByStem[key][f.ConvLID] = true
		if prev, ok := bestByStem[key]; !ok || f.Resonance > prev.Resonance {
			bestByStem[key] = f
		}
	}
	for key, f := range bestByStem {
		convs := len(convsByStem[key])
		tier := "local"
		if f.Resonance >= 12 || convs >= 2 {
			tier = "high"
		}
		resonance = append(resonance, DocHeat{
			Name:      f.FileName,
			Sender:    f.SenderName,
			ConvTitle: f.ConvTitle,
			ConvLID:   f.ConvLID,
			MsgLID:    f.MsgLID,
			Time:      time.Unix(f.TS, 0).In(BeijingTZ).Format("2006-01-02"),
			Score:     round2(math.Min(1.0, float64(f.Resonance)/30.0)),
			Replies:   f.Resonance,
			Convs:     convs,
			Tier:      tier,
			TS:        f.TS,
		})
	}
	sort.Slice(resonance, func(i, j int) bool {
		if resonance[i].Replies != resonance[j].Replies {
			return resonance[i].Replies > resonance[j].Replies
		}
		return resonance[i].Convs > resonance[j].Convs
	})
	if len(resonance) > 10 {
		resonance = resonance[:10]
	}

	// 3. MD5 Multi-sender cascades vs single-sender broadcasts
	byMD5 := make(map[string][]BaseFileEvent)
	for _, f := range files {
		if f.MD5 == "" {
			continue
		}
		byMD5[f.MD5] = append(byMD5[f.MD5], f)
	}
	for _, grp := range byMD5 {
		convSet := make(map[string]bool)
		senderSet := make(map[string]bool)
		for _, f := range grp {
			convSet[f.ConvLID] = true
			if f.SenderUID != "" {
				senderSet[f.SenderUID] = true
			}
		}
		if len(convSet) < 2 {
			continue
		}
		sort.Slice(grp, func(i, j int) bool { return grp[i].TS < grp[j].TS })
		origName := grp[0].FileName
		hops := make([]CascadeHop, 0, min(8, len(grp)))
		for idx, f := range grp {
			if idx >= 8 {
				break
			}
			hops = append(hops, CascadeHop{
				Sender:    firstNonEmpty(f.SenderName, "同事"),
				Dept:      f.SenderDept,
				IsSelf:    f.IsSelf,
				ConvTitle: f.ConvTitle,
				ConvLID:   f.ConvLID,
				MsgLID:    f.MsgLID,
				Time:      time.Unix(f.TS, 0).In(BeijingTZ).Format("2006-01-02 15:04"),
				Renamed:   idx > 0 && !strings.EqualFold(f.FileName, origName),
			})
		}
		kind := "broadcast"
		if len(senderSet) >= 2 {
			kind = "cascade"
		}
		firstTS, lastTS := grp[0].TS, grp[len(grp)-1].TS
		cascades = append(cascades, Cascade{
			Name:    origName,
			Kind:    kind,
			Convs:   len(convSet),
			Senders: len(senderSet),
			Span:    formatSpanSeconds(lastTS - firstTS),
			Hops:    hops,
			FirstTS: firstTS,
			LastTS:  lastTS,
		})
	}
	sort.Slice(cascades, func(i, j int) bool {
		if (cascades[i].Kind == "cascade") != (cascades[j].Kind == "cascade") {
			return cascades[i].Kind == "cascade"
		}
		if cascades[i].Senders != cascades[j].Senders {
			return cascades[i].Senders > cascades[j].Senders
		}
		return cascades[i].Convs > cascades[j].Convs
	})
	if len(cascades) > 10 {
		cascades = cascades[:10]
	}
	return lineages, resonance, cascades
}

func formatSpanSeconds(sec int64) string {
	if sec < 60 {
		return fmt.Sprintf("%d秒", max(int64(1), sec))
	}
	if sec < 3600 {
		return fmt.Sprintf("%d分钟", sec/60)
	}
	if sec < 86400 {
		return fmt.Sprintf("%d小时", sec/3600)
	}
	return fmt.Sprintf("%d天", sec/86400)
}

func filterMonthsForScope(months []string, scope string) []string {
	if scope == "" || scope == "all" {
		return append([]string(nil), months...)
	}
	var out []string
	for _, ym := range months {
		if strings.HasPrefix(ym, scope) {
			out = append(out, ym)
		}
	}
	return out
}
