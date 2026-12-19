package glimmer

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// KGEnrichment carries optional semantic/graph signals from internal/kg into AssembleArchive,
// decoupling internal/glimmer from RelateDB types.
type KGEnrichment struct {
	Capability       Capability
	Topics           []Topic
	TopicMonths      []string
	MonthDrift       map[string]float64 // "YYYY-MM" -> 0..100 semantic centroid drift from previous month
	ArchetypesReady  bool
	ArchetypesNote   string
	ArchetypeYears   []ArchYear
	ArchetypeMonthly []ArchMonth
	ArchetypeEx      []ArchExample
	VisualReady      bool
	VisualNote       string
	VisualTotal      int
	VisualClassified int
	VisualBuckets    []VisualBucket
	Lineages         []Lineage
	Resonance        []DocHeat
	Cascades         []Cascade
	Brokers          []Broker
	NetNodes         []NetNode
	NetEdges         []NetEdge
	DeptMatrix       []DeptRow
	CollabDirection  map[string]string // uid -> direction label
	CollabTrend      map[string]string // uid -> trend
}

// AssembleArchive materializes a complete 10-chapter Archive for scope ("all" or "YYYY")
// from BaseStore and optional KGEnrichment, applying per-chapter L3/L2/L1 graceful fallback.
func AssembleArchive(store *BaseStore, scope string, kg *KGEnrichment, now time.Time) Archive {
	if store == nil || len(store.Years) == 0 {
		return Archive{
			Version: ArchiveVersion,
			HasData: false,
			Scope:   "all",
			Capability: Capability{
				Level:   SourceBase,
				KGState: "disabled",
				Note:    "尚未检测到本地聊天数据",
			},
		}
	}
	if now.IsZero() {
		now = time.Now().In(BeijingTZ)
	} else {
		now = now.In(BeijingTZ)
	}

	scope = normalizeArchiveScope(scope, store.Years)
	isAll := scope == "all"

	capInfo := Capability{
		Level:   SourceBase,
		KGState: "disabled",
		Note:    "未启用知识图谱，当前由本地 SQLite 基础引擎生成（含词法议题与词典原型近似）",
	}
	if kg != nil && kg.Capability.Level != "" {
		capInfo = kg.Capability
	}
	kgActive := kg != nil && (capInfo.Level == SourceSemantic || capInfo.Level == SourceGraph)
	kgLevel := SourceGraph
	if capInfo.Level == SourceSemantic {
		kgLevel = SourceSemantic
	}

	sources := ChapterSources{
		Eras:       SourceBase,
		Rhythm:     SourceBase,
		Relations:  SourceBase,
		Org:        SourceBase,
		Topics:     SourceBase,
		Archetypes: SourceApprox,
		Assets:     SourceBase,
		Lexicon:    SourceBase,
		Moments:    SourceBase,
	}

	// Scope month window on the continuous full-history Timeline.
	scopeStart, scopeEnd := 0, max(0, len(store.Months)-1)
	if !isAll {
		firstM, lastM := -1, -1
		for i, ym := range store.Months {
			if strings.HasPrefix(ym, scope) {
				if firstM < 0 {
					firstM = i
				}
				lastM = i
			}
		}
		if firstM >= 0 {
			scopeStart, scopeEnd = firstM, lastM
		}
	}

	// --- Chapter 02: Rhythm + Scoped Counters ---
	scopedDays := make(map[string]int, len(store.DayCalendar))
	for d, c := range store.DayCalendar {
		if isAll || strings.HasPrefix(d, scope) {
			scopedDays[d] = c
		}
	}
	streak := ComputeStreak(scopedDays)

	var (
		firstDay, lastDay string
		msgs, sent, recv  int
		chats, chars      int
		files, imgs       int
		voice, videos     int
		links, stickers   int
		nightCnt, wkndCnt int
		hours             = make([]int, 24)
		weekdays          = make([]int, 7)
		hourWeek          = make([][]int, 7)
		latestNight       ClockMoment
		earliestMorning   ClockMoment
		fileExtMap        = make(map[string]int)
	)
	for i := range hourWeek {
		hourWeek[i] = make([]int, 24)
	}
	if isAll {
		for _, ys := range store.YearSlices {
			if firstDay == "" || (ys.First != "" && ys.First < firstDay) {
				firstDay = ys.First
			}
			if ys.Last > lastDay {
				lastDay = ys.Last
			}
			msgs += ys.Messages
			sent += ys.Sent
			recv += ys.Received
			chars += ys.Chars
			files += ys.Files
			imgs += ys.Images
			voice += ys.Voice
			videos += ys.Videos
			links += ys.Links
			stickers += ys.Stickers
			nightCnt += ys.NightCount
			wkndCnt += ys.WeekendCount
			for h := 0; h < 24 && h < len(ys.Hours); h++ {
				hours[h] += ys.Hours[h]
			}
			for w := 0; w < 7 && w < len(ys.Weekdays); w++ {
				weekdays[w] += ys.Weekdays[w]
				for h := 0; h < 24 && w < len(ys.HourWeek) && h < len(ys.HourWeek[w]); h++ {
					hourWeek[w][h] += ys.HourWeek[w][h]
				}
			}
			for _, ft := range ys.FileTypes {
				fileExtMap[ft.Word] += ft.Count
			}
		}
		chats = store.TotalChats
		latestNight = pickLatestNight(store.LatestList)
		earliestMorning = store.EarliestAll
	} else if ys := store.YearSlices[scope]; ys != nil {
		firstDay, lastDay = ys.First, ys.Last
		msgs, sent, recv, chats, chars = ys.Messages, ys.Sent, ys.Received, ys.Chats, ys.Chars
		files, imgs, voice, videos, links, stickers = ys.Files, ys.Images, ys.Voice, ys.Videos, ys.Links, ys.Stickers
		nightCnt, wkndCnt = ys.NightCount, ys.WeekendCount
		copy(hours, ys.Hours)
		copy(weekdays, ys.Weekdays)
		for w := 0; w < 7 && w < len(ys.HourWeek); w++ {
			copy(hourWeek[w], ys.HourWeek[w])
		}
		latestNight = ys.LatestNight
		earliestMorning = ys.EarliestMorning
		for _, ft := range ys.FileTypes {
			fileExtMap[ft.Word] = ft.Count
		}
	}

	peakHr, peakHrVal := 0, -1
	for h, c := range hours {
		if c > peakHrVal {
			peakHrVal = c
			peakHr = h
		}
	}
	spanDays := 1
	if t1, err1 := time.Parse("2006-01-02", firstDay); err1 == nil {
		if t2, err2 := time.Parse("2006-01-02", lastDay); err2 == nil && !t2.Before(t1) {
			spanDays = int(t2.Sub(t1)/(24*time.Hour)) + 1
		}
	}

	rhythm := Rhythm{
		DayCalendar:     scopedDays,
		Hours:           hours,
		Weekdays:        weekdays,
		HourWeek:        hourWeek,
		Chrono:          store.Chrono,
		PeakHour:        peakHr,
		NightShare:      round1(float64(nightCnt) * 100.0 / float64(max(1, msgs))),
		WeekendShare:    round1(float64(wkndCnt) * 100.0 / float64(max(1, msgs))),
		LatestNight:     latestNight,
		EarliestMorning: earliestMorning,
		Streak:          streak,
	}

	// --- Chapter 03: Relations ---
	scopedPeople := make([]PersonLife, 0, len(store.People))
	activeTies, newTies, dormantTies := 0, 0, 0
	longestName, longestDays := "", 0
	var dmSentAll, dmRecvAll int

	for _, p := range store.People {
		cp := p
		if !isAll {
			sTot := 0
			for i := scopeStart; i <= scopeEnd && i < len(p.Monthly); i++ {
				sTot += p.Monthly[i]
			}
			if sTot == 0 {
				continue
			}
			cp.ScopeTotal = sTot
		} else {
			cp.ScopeTotal = p.Total
		}
		if kgActive && kg != nil {
			if d, ok := kg.CollabDirection[cp.UID]; ok && d != "" {
				cp.Direction = d
			}
			if tr, ok := kg.CollabTrend[cp.UID]; ok && tr != "" {
				cp.Trend = tr
			}
		}
		switch cp.Status {
		case "active":
			activeTies++
		case "new":
			newTies++
			activeTies++
		case "dormant":
			dormantTies++
		}
		if cp.SpanDays > longestDays {
			longestDays = cp.SpanDays
			longestName = cp.Name
		}
		dmSentAll += cp.DMSent
		dmRecvAll += cp.DMRecv
		scopedPeople = append(scopedPeople, cp)
	}
	sort.Slice(scopedPeople, func(i, j int) bool {
		if scopedPeople[i].ScopeTotal != scopedPeople[j].ScopeTotal {
			return scopedPeople[i].ScopeTotal > scopedPeople[j].ScopeTotal
		}
		return scopedPeople[i].Total > scopedPeople[j].Total
	})
	totalScopedPeople := len(scopedPeople)
	if len(scopedPeople) > 40 {
		scopedPeople = scopedPeople[:40]
	}

	baseBrokers, baseNodes, baseEdges := BuildBaseSNA(store, scope, scopedPeople)
	brokers, netNodes, netEdges := baseBrokers, baseNodes, baseEdges
	netSrc := SourceBase
	if kgActive && kg != nil && (len(kg.Brokers) > 0 || len(kg.NetNodes) > 0) {
		if len(kg.Brokers) > 0 {
			brokers = kg.Brokers
		}
		if len(kg.NetNodes) > 0 {
			netNodes = kg.NetNodes
			netEdges = kg.NetEdges
		}
		netSrc = kgLevel
		sources.Relations = kgLevel
	}
	overallRecip := 0.5
	if dmSentAll+dmRecvAll > 0 {
		overallRecip = round2(float64(dmSentAll) / float64(dmSentAll+dmRecvAll))
	}
	relations := Relations{
		People:        scopedPeople,
		YearFlow:      store.YearFlow,
		Brokers:       brokers,
		Nodes:         netNodes,
		Edges:         netEdges,
		LongestName:   longestName,
		LongestDays:   longestDays,
		ActiveTies:    activeTies,
		NewTies:       newTies,
		DormantTies:   dormantTies,
		Reciprocity:   overallRecip,
		NetworkSource: netSrc,
	}

	// --- Chapter 04: Org Atlas ---
	scopedGroups := make([]GroupLife, 0, len(store.Groups))
	roleCount := make(map[string]int)
	for _, g := range store.Groups {
		cg := g
		if !isAll {
			sTot := 0
			for i := scopeStart; i <= scopeEnd && i < len(g.Monthly); i++ {
				sTot += g.Monthly[i]
			}
			if sTot == 0 {
				continue
			}
			cg.ScopeTotal = sTot
		} else {
			cg.ScopeTotal = g.Total
		}
		roleCount[cg.Role]++
		scopedGroups = append(scopedGroups, cg)
	}
	sort.Slice(scopedGroups, func(i, j int) bool {
		if scopedGroups[i].ScopeTotal != scopedGroups[j].ScopeTotal {
			return scopedGroups[i].ScopeTotal > scopedGroups[j].ScopeTotal
		}
		return scopedGroups[i].Sent > scopedGroups[j].Sent
	})
	totalScopedGroups := len(scopedGroups)
	if len(scopedGroups) > 24 {
		scopedGroups = scopedGroups[:24]
	}
	deptMatrix := store.DeptAll
	if !isAll {
		deptMatrix = store.DeptByYear[scope]
	}
	if kgActive && kg != nil && len(kg.DeptMatrix) > 0 {
		deptMatrix = kg.DeptMatrix
		sources.Org = kgLevel
	}
	orgAtlas := OrgAtlas{
		Depts:     store.DeptDepts,
		YearShare: store.DeptYears,
		Matrix:    deptMatrix,
		Groups:    scopedGroups,
		GroupFlow: store.GroupFlow,
		RoleMix:   topWordCounts(roleCount, 4),
	}

	// --- Chapter 05: Topic River ---
	topics := BuildLexicalTopics(store, scope)
	if kgActive && kg != nil && len(kg.Topics) > 0 {
		tm := kg.TopicMonths
		if len(tm) == 0 {
			tm = filterMonthsForScope(store.Months, scope)
		}
		mainline, maxSpan := "", 0
		kgTopics := make([]Topic, len(kg.Topics))
		for i, t := range kg.Topics {
			cp := t
			if cp.Status == "" {
				cp.FirstYM, cp.LastYM, cp.PeakYM, cp.SpanMonths, cp.Status = classifyTopicLifecycle(tm, cp.Monthly)
			}
			if cp.SpanMonths > maxSpan {
				maxSpan = cp.SpanMonths
				mainline = cp.Label
			}
			kgTopics[i] = cp
		}
		topics = TopicRiver{
			Months:   tm,
			Topics:   kgTopics,
			Mainline: mainline,
		}
		sources.Topics = kgLevel
	}

	// --- Chapter 06: Archetypes ---
	archYears := store.ArchByYear
	archMonthly := store.ArchMonthly
	archExamples := store.ArchExamples
	if !isAll {
		var fy []ArchYear
		for _, ay := range archYears {
			if ay.Year == scope {
				fy = append(fy, ay)
			}
		}
		archYears = fy
		var fm []ArchMonth
		for _, am := range archMonthly {
			if strings.HasPrefix(am.YM, scope) {
				fm = append(fm, am)
			}
		}
		archMonthly = fm
	}
	archNote := "当前未接入向量模型，使用 6 维工作词典近似计算（开启知识图谱后可升级为语义原型）"
	if kgActive && kg != nil && kg.ArchetypesReady && len(kg.ArchetypeYears) > 0 {
		archYears = kg.ArchetypeYears
		if len(kg.ArchetypeMonthly) > 0 {
			archMonthly = kg.ArchetypeMonthly
		}
		if len(kg.ArchetypeEx) > 0 {
			archExamples = kg.ArchetypeEx
		}
		archNote = kg.ArchetypesNote
		sources.Archetypes = kgLevel
	} else if kgActive && kg != nil && kg.ArchetypesNote != "" {
		archNote = kg.ArchetypesNote + "；已自动回退为词典近似"
	}
	archetypes := Archetypes{
		Axes:     defaultArchetypeAxes,
		Years:    archYears,
		Monthly:  archMonthly,
		Shift:    describeArchetypeShift(archYears),
		Examples: archExamples,
		Note:     archNote,
	}

	// --- Chapter 01: Career Eras (always computed over full history so single-year view shows position in rings!) ---
	allTopicsForEras := topics
	if !isAll {
		allTopicsForEras = BuildLexicalTopics(store, "all")
	}
	var semDrift map[string]float64
	if kgActive && kg != nil && len(kg.MonthDrift) > 0 {
		semDrift = kg.MonthDrift
		sources.Eras = kgLevel
	} else if sources.Topics != SourceBase {
		sources.Eras = sources.Topics
	}
	eras := DetectEras(store, allTopicsForEras, archetypes, semDrift)

	// --- Chapter 07: Knowledge Assets ---
	lineages, resonance, cascades := BuildBaseAssets(store, scope)
	visual := []VisualBucket{}
	visualNote := "未启用知识图谱，图片仅统计数量与趋势；开启知识图谱后可启用零 OCR 七类视觉资产分类"
	visTotal, visClassified := imgs, 0
	if kgActive && kg != nil {
		if len(kg.Lineages) > 0 {
			lineages = kg.Lineages
			sources.Assets = kgLevel
		}
		if len(kg.Resonance) > 0 {
			resonance = kg.Resonance
			sources.Assets = kgLevel
		}
		if len(kg.Cascades) > 0 {
			cascades = kg.Cascades
			sources.Assets = kgLevel
		}
		if kg.VisualReady && len(kg.VisualBuckets) > 0 {
			visual = kg.VisualBuckets
			visTotal = kg.VisualTotal
			visClassified = kg.VisualClassified
			visualNote = kg.VisualNote
			sources.Assets = kgLevel
		} else if kg.VisualNote != "" {
			visualNote = kg.VisualNote
		}
	}
	assets := Assets{
		Yearly:     store.AssetYears,
		Lineages:   lineages,
		Resonance:  resonance,
		Cascades:   cascades,
		Visual:     visual,
		VisualNote: visualNote,
		FileTypes:  topWordCounts(fileExtMap, 8),
		Classified: visClassified,
		Images:     visTotal,
	}

	// --- Chapter 08: Lexicon ---
	lex := buildScopedLexicon(store, scope)

	// --- Chapter 09: Moments ---
	moments := buildScopedMoments(store, scope, scopedDays, eras, scopedPeople, now)

	// --- Chapter 01 Overview + Chapter 10 Signature ---
	overviewPeople := totalScopedPeople
	overviewGroups := totalScopedGroups
	if isAll {
		if store.TotalPeople > overviewPeople {
			overviewPeople = store.TotalPeople
		}
		if store.TotalGroups > overviewGroups {
			overviewGroups = store.TotalGroups
		}
	} else if ys := store.YearSlices[scope]; ys != nil {
		if ys.People > overviewPeople {
			overviewPeople = ys.People
		}
		if ys.Groups > overviewGroups {
			overviewGroups = ys.Groups
		}
	}
	headline, narrative := buildOverviewCopy(scope, spanDays, len(eras), msgs, files, eras, topics, relations, archetypes)
	overview := Overview{
		First:      firstDay,
		Last:       lastDay,
		SpanDays:   spanDays,
		ActiveDays: len(scopedDays),
		Messages:   msgs,
		Sent:       sent,
		Received:   recv,
		Chats:      chats,
		People:     overviewPeople,
		Groups:     overviewGroups,
		Files:      files,
		Images:     imgs,
		Voice:      voice,
		Videos:     videos,
		Links:      links,
		Stickers:   stickers,
		Chars:      chars,
		Streak:     streak,
		Headline:   headline,
		Narrative:  narrative,
	}

	sig := buildSignature(store, scope, overview, rhythm, relations, eras, archetypes)

	return Archive{
		Version:     ArchiveVersion,
		HasData:     true,
		Scope:       scope,
		Years:       store.Years,
		GeneratedAt: now.Format("2006-01-02 15:04"),
		Semantic:    kgActive,
		Capability:  capInfo,
		Sources:     sources,
		Self:        store.Self,
		Overview:    overview,
		Timeline: Timeline{
			Months: store.Months,
			Totals: store.MonthTotals,
			Sent:   store.MonthSent,
		},
		ScopeStart: scopeStart,
		ScopeEnd:   scopeEnd,
		Eras:       eras,
		Rhythm:     rhythm,
		Relations:  relations,
		Org:        orgAtlas,
		Topics:     topics,
		Archetypes: archetypes,
		Assets:     assets,
		Lexicon:    lex,
		Moments:    moments,
		Signature:  sig,
	}
}

func normalizeArchiveScope(scope string, years []string) string {
	s := strings.TrimSpace(strings.ToLower(scope))
	if s == "" || s == "all" {
		return "all"
	}
	for _, y := range years {
		if y == s {
			return y
		}
	}
	return "all"
}

func pickLatestNight(list []ClockMoment) ClockMoment {
	best := ClockMoment{}
	bestScore := -1
	for _, m := range list {
		if len(m.Time) < 5 {
			continue
		}
		var hh, mm int
		fmt.Sscanf(m.Time, "%d:%d", &hh, &mm)
		sec := hh*60 + mm
		if hh < 5 {
			sec += 24 * 60
		}
		if sec > bestScore {
			bestScore = sec
			best = m
		}
	}
	return best
}

func buildScopedLexicon(store *BaseStore, scope string) Lexicon {
	cur := store.LexAll
	if scope != "all" {
		for _, ly := range store.LexYears {
			if ly.Year == scope {
				cur = ly
				break
			}
		}
	}
	rising, fading, steady := []WordCount{}, []WordCount{}, []WordCount{}
	if len(store.LexYears) >= 2 {
		split := len(store.LexYears) / 2
		early := make(map[string]float64)
		late := make(map[string]float64)
		earlyTexts, lateTexts := 0, 0
		for i, ly := range store.LexYears {
			if i < split {
				earlyTexts += max(1, ly.Texts)
				for _, w := range ly.Words {
					early[w.Word] += float64(w.Count)
				}
			} else {
				lateTexts += max(1, ly.Texts)
				for _, w := range ly.Words {
					late[w.Word] += float64(w.Count)
				}
			}
		}
		allW := make(map[string]struct{}, len(early)+len(late))
		for w := range early {
			allW[w] = struct{}{}
		}
		for w := range late {
			allW[w] = struct{}{}
		}
		type shiftItem struct {
			word  string
			count int
			ratio float64
		}
		var rList, fList, sList []shiftItem
		for w := range allW {
			er := (early[w] + 0.5) / float64(earlyTexts)
			lr := (late[w] + 0.5) / float64(lateTexts)
			tot := int(early[w] + late[w])
			if tot < 4 {
				continue
			}
			ratio := lr / er
			switch {
			case ratio >= 1.8 && late[w] >= 3:
				rList = append(rList, shiftItem{word: w, count: int(late[w]), ratio: ratio})
			case ratio <= 0.55 && early[w] >= 3:
				fList = append(fList, shiftItem{word: w, count: int(early[w]), ratio: 1.0 / ratio})
			case early[w] >= 2 && late[w] >= 2:
				sList = append(sList, shiftItem{word: w, count: tot, ratio: float64(tot)})
			}
		}
		sort.Slice(rList, func(i, j int) bool { return rList[i].ratio*math.Log1p(float64(rList[i].count)) > rList[j].ratio*math.Log1p(float64(rList[j].count)) })
		sort.Slice(fList, func(i, j int) bool { return fList[i].ratio*math.Log1p(float64(fList[i].count)) > fList[j].ratio*math.Log1p(float64(fList[j].count)) })
		sort.Slice(sList, func(i, j int) bool { return sList[i].count > sList[j].count })
		for i := 0; i < len(rList) && i < 8; i++ {
			rising = append(rising, WordCount{Word: rList[i].word, Count: rList[i].count})
		}
		for i := 0; i < len(fList) && i < 8; i++ {
			fading = append(fading, WordCount{Word: fList[i].word, Count: fList[i].count})
		}
		for i := 0; i < len(sList) && i < 8; i++ {
			steady = append(steady, WordCount{Word: sList[i].word, Count: sList[i].count})
		}
	}
	return Lexicon{
		Years:  store.LexYears,
		Cloud:  cur.Words,
		Quick:  cur.Quick,
		Faces:  cur.Faces,
		Rising: rising,
		Fading: fading,
		Steady: steady,
	}
}

func buildScopedMoments(store *BaseStore, scope string, scopedDays map[string]int, eras []Era, people []PersonLife, now time.Time) Moments {
	type dc struct {
		date  string
		count int
	}
	var days []dc
	vals := make([]int, 0, len(scopedDays))
	for d, c := range scopedDays {
		if c > 0 {
			days = append(days, dc{d, c})
			vals = append(vals, c)
		}
	}
	med := float64(max(1, medianInt(vals)))
	sort.Slice(days, func(i, j int) bool {
		if days[i].count != days[j].count {
			return days[i].count > days[j].count
		}
		return days[i].date > days[j].date
	})

	peakDays := make([]DayMoment, 0, 8)
	bursts := make([]DayMoment, 0, 6)
	for i, d := range days {
		ratio := round1(float64(d.count) / med)
		dm := DayMoment{
			Date:    d.date,
			Count:   d.count,
			Chats:   store.DayChats[d.date],
			TopConv: store.DayTopConv[d.date],
			Snippet: store.DaySnippet[d.date],
			Ratio:   ratio,
		}
		if i < 6 {
			peakDays = append(peakDays, dm)
		}
		if ratio >= 2.2 && len(bursts) < 6 {
			bursts = append(bursts, dm)
		}
	}

	// OnThisDay across all years matching today's MM-DD (or ±1 day if exact match empty)
	mmdd := now.Format("-01-02")
	var onThisDay []OnThisDay
	for d, c := range store.DayCalendar {
		if len(d) == 10 && strings.HasSuffix(d, mmdd) && c > 0 {
			onThisDay = append(onThisDay, OnThisDay{
				Year:    d[:4],
				Date:    d,
				Count:   c,
				TopConv: store.DayTopConv[d],
				Snippet: store.DaySnippet[d],
			})
		}
	}
	sort.Slice(onThisDay, func(i, j int) bool { return onThisDay[i].Date > onThisDay[j].Date })

	// Synthesize chronological Milestones
	var milestones []Milestone
	if store.FirstMsg.Date != "" && (scope == "all" || strings.HasPrefix(store.FirstMsg.Date, scope)) {
		milestones = append(milestones, Milestone{
			Date:  store.FirstMsg.Date,
			Title: "档案第一页",
			Desc:  firstNonEmpty(store.FirstMsg.Snippet, fmt.Sprintf("在「%s」留下的第一条记录", store.FirstMsg.TopConv)),
			Kind:  "起点",
		})
	}
	if len(peakDays) > 0 {
		p := peakDays[0]
		milestones = append(milestones, Milestone{
			Date:  p.Date,
			Title: fmt.Sprintf("消息峰值日 · %d 条", p.Count),
			Desc:  fmt.Sprintf("当日活跃于 %d 个会话，核心聚焦在「%s」", p.Chats, firstNonEmpty(p.TopConv, "多个工作群")),
			Kind:  "峰值日",
		})
	}
	if ln := pickLatestNight(store.LatestList); ln.Date != "" && (scope == "all" || strings.HasPrefix(ln.Date, scope)) {
		milestones = append(milestones, Milestone{
			Date:  ln.Date,
			Title: fmt.Sprintf("最晚一夜 · %s", ln.Time),
			Desc:  fmt.Sprintf("仍在「%s」发出一条%s", firstNonEmpty(ln.ConvTitle, "工作会话"), firstNonEmpty(ln.Kind, "消息")),
			Kind:  "深夜",
		})
	}
	for _, e := range eras {
		if e.Index > 1 && (scope == "all" || strings.HasPrefix(e.StartYM, scope)) {
			milestones = append(milestones, Milestone{
				Date:  e.StartYM + "-01",
				Title: fmt.Sprintf("进入「%s」时期", e.Label),
				Desc:  fmt.Sprintf("语义与协作重心转向（漂移 %.0f%%），核心伙伴：%s", e.Drift, strings.Join(e.Partners, "、")),
				Kind:  "转折点",
			})
		}
	}
	if len(people) > 0 && people[0].FirstDate != "" && (scope == "all" || strings.HasPrefix(people[0].FirstDate, scope)) {
		p0 := people[0]
		desc := fmt.Sprintf("此后同行 %d 天，共互动 %d 次", p0.SpanDays, p0.Total)
		if p0.FirstSnippet != "" {
			desc = fmt.Sprintf("「%s」——%s", p0.FirstSnippet, desc)
		}
		milestones = append(milestones, Milestone{
			Date:  p0.FirstDate,
			Title: fmt.Sprintf("与 %s 的初次对话", p0.Name),
			Desc:  desc,
			Kind:  "初识",
		})
	}
	sort.Slice(milestones, func(i, j int) bool { return milestones[i].Date > milestones[j].Date })

	latest := store.LatestList
	if scope != "all" {
		var f []ClockMoment
		for _, m := range latest {
			if strings.HasPrefix(m.Date, scope) {
				f = append(f, m)
			}
		}
		latest = f
	}
	return Moments{
		PeakDays:     peakDays,
		Bursts:       bursts,
		OnThisDay:    onThisDay,
		LatestNights: latest,
		Milestones:   milestones,
		FirstMessage: store.FirstMsg,
	}
}

func buildOverviewCopy(scope string, spanDays, eraCnt, msgs, files int, eras []Era, topics TopicRiver, rel Relations, arch Archetypes) (headline, narrative string) {
	if scope == "all" {
		yrs := spanDays / 365
		remM := (spanDays % 365) / 30
		spanText := fmt.Sprintf("%d 天", spanDays)
		if yrs >= 1 {
			if remM > 0 {
				spanText = fmt.Sprintf("%d 年 %d 个月", yrs, remM)
			} else {
				spanText = fmt.Sprintf("%d 年", yrs)
			}
		}
		eraWord := fmt.Sprintf("%d 圈", max(1, eraCnt))
		headline = fmt.Sprintf("%s，长成了%s年轮。", spanText, eraWord)

		var parts []string
		if len(eras) > 0 {
			last := eras[len(eras)-1]
			parts = append(parts, fmt.Sprintf("这段跨越 %d 天的档案共记录 %d 条消息与 %d 份文件，被自动切分为 %d 个工作时期。", spanDays, msgs, files, len(eras)))
			parts = append(parts, fmt.Sprintf("最近一期「%s」（%s 至今）贡献了 %.0f%% 的历史消息。", last.Label, last.StartYM, last.Share*100))
		}
		if topics.Mainline != "" {
			parts = append(parts, fmt.Sprintf("延续最久的主线是「%s」。", topics.Mainline))
		}
		if rel.LongestName != "" {
			parts = append(parts, fmt.Sprintf("同行最久的伙伴是 %s（%d 天）。", rel.LongestName, rel.LongestDays))
		}
		return headline, strings.Join(parts, "")
	}

	headline = fmt.Sprintf("%s 年，写下了 %d 条工作回响。", scope, msgs)
	var parts []string
	parts = append(parts, fmt.Sprintf("这一年你与 %d 位同事交汇，流转 %d 份文件。", len(rel.People), files))
	if len(topics.Topics) > 0 {
		parts = append(parts, fmt.Sprintf("核心议题聚焦在「%s」。", topics.Topics[0].Label))
	}
	if len(arch.Years) > 0 {
		if dom := archetypeLabelForKey(arch.Years[0].Dominant); dom != "" {
			parts = append(parts, fmt.Sprintf("年度工作底色偏向「%s」。", dom))
		}
	}
	return headline, strings.Join(parts, "")
}

func buildSignature(store *BaseStore, scope string, ov Overview, rh Rhythm, rel Relations, eras []Era, arch Archetypes) Signature {
	owner := firstNonEmpty(store.Self.Name, "企微拾光")
	if store.Self.L2Dept != "" {
		owner = owner + " · " + store.Self.L2Dept
	}
	sub := fmt.Sprintf("%s — %s · 共 %d 天", ov.First, ov.Last, ov.SpanDays)
	if scope != "all" {
		sub = fmt.Sprintf("%s 年度档案 · 活跃 %d 天", scope, ov.ActiveDays)
	}
	domArch := ""
	if len(arch.Years) > 0 {
		domArch = archetypeLabelForKey(arch.Years[len(arch.Years)-1].Dominant)
	}
	eraLabels := make([]string, 0, len(eras))
	for _, e := range eras {
		eraLabels = append(eraLabels, e.Label)
	}
	stats := []SignatureStat{
		{Label: "消息", Value: formatCommaInt(ov.Messages)},
		{Label: "同事", Value: formatCommaInt(ov.People)},
		{Label: "文件", Value: formatCommaInt(ov.Files)},
		{Label: "最长连续", Value: fmt.Sprintf("%d 天", ov.Streak.Days)},
		{Label: "最晚一夜", Value: firstNonEmpty(rh.LatestNight.Time, "--:--")},
		{Label: "主导原型", Value: firstNonEmpty(domArch, "均衡协作")},
	}
	var lines []string
	if len(eraLabels) > 0 {
		lines = append(lines, fmt.Sprintf("%d 个时期：%s。", len(eraLabels), strings.Join(eraLabels, " → ")))
	}
	if rel.LongestName != "" {
		lines = append(lines, fmt.Sprintf("最久的同行者：%s（%d 天）。", rel.LongestName, rel.LongestDays))
	}
	return Signature{
		Title:     owner,
		Subtitle:  sub,
		Stats:     stats,
		Eras:      eraLabels,
		Companion: rel.LongestName,
		Archetype: domArch,
		Lines:     lines,
	}
}

func formatCommaInt(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}
