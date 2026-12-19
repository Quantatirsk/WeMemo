package kg

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxAnalyzedEpisodes  = 3000
	vectorFetchPageSize  = 1200
	dmDebiasMinEpisodes  = 25
	dmDebiasAlpha        = 0.65
	knnTopK              = 15
	knnMinCosine         = 0.18
	groupEdgeBoost       = 0.15
	louvainResolution    = 0.85
	dossierCosineCutoff  = 0.22
	dossierConvBoost     = 0.05
	dossierWindowBoost   = 0.06
	dossierWindowSeconds = 600
)

type episodeRecord struct {
	EpID         string
	YM           string
	ConvID       string
	ConvTitle    string
	ConvCategory string
	Modality     string
	MsgLID       string
	StartTS      int64
	EndTS        int64
	MsgCount     int
	IsNight      bool
	Snippet      string
	Vec          []float64 // L2-normalized raw vector
	Centered     []float64 // L2-normalized global mean-centered vector (for Archetypes, Drift, Dossier)
	ClustVec     []float64 // L2-normalized modality-centered + DM-debiased vector (for Louvain clustering)
}

type loadedEpisodeCorpus struct {
	Episodes           []episodeRecord
	Dim                int
	TotalMatched       int
	NoiseFilteredCount int
	AvailableYears     []string
	EgoConvs           map[string]struct{}
	KnownNames         map[string]struct{}
}

func isPhaticEpisode(snippet string, msgCount int) bool {
	s := strings.TrimSpace(snippet)
	if s == "" {
		return true
	}
	if strings.HasPrefix(s, "[多模态媒体消息]") {
		return false
	}
	// Strip leading "SenderName: " prefixes to measure actual content length.
	parts := strings.Split(s, " · ")
	var bodyLen int
	for _, p := range parts {
		if idx := strings.Index(p, ": "); idx > 0 && idx < 24 {
			p = p[idx+2:]
		}
		p = strings.TrimSpace(p)
		if reNoiseMsg.MatchString(p) {
			continue
		}
		bodyLen += len([]rune(p))
	}
	return msgCount <= 2 && bodyLen < 8
}

func isNightTimestamp(ts int64) bool {
	if ts <= 0 {
		return false
	}
	loc := time.FixedZone("CST", 8*3600)
	h := time.Unix(ts, 0).In(loc).Hour()
	return h >= 22 || h < 5
}

// loadCleanEpisodes fetches clean episodes for (year, scope) with monthly stratified sampling
// (never dropping early months when total > 3,000) and paged vector retrieval (never exceeding HTTP cap).
func loadCleanEpisodes(ctx context.Context, client *relateClient, selfUID, year, scope string) (*loadedEpisodeCorpus, error) {
	year = strings.TrimSpace(year)
	scope = normalizeScope(scope, selfUID)
	out := &loadedEpisodeCorpus{
		EgoConvs:   make(map[string]struct{}),
		KnownNames: make(map[string]struct{}),
	}
	if client == nil {
		return out, nil
	}

	// 1. Discover available years & known person names + ego conversations concurrently.
	var wgMeta sync.WaitGroup
	wgMeta.Add(3)
	go func() {
		defer wgMeta.Done()
		if qr, err := client.Query(ctx, `
			MATCH (e:Episode)
			WHERE e.embedding IS NOT NULL AND COALESCE(e.ym, '') <> ''
			RETURN DISTINCT substring(e.ym, 0, 4) AS yr
			ORDER BY yr DESC
		`, nil); err == nil && qr != nil {
			for _, r := range qr.Rows {
				if yr := strings.TrimSpace(asString(r["yr"])); len(yr) == 4 {
					out.AvailableYears = append(out.AvailableYears, yr)
				}
			}
		}
	}()
	go func() {
		defer wgMeta.Done()
		if qr, err := client.Query(ctx, `MATCH (p:Person) WHERE COALESCE(p.name, '') <> '' RETURN p.name AS name LIMIT 5000`, nil); err == nil && qr != nil {
			for _, r := range qr.Rows {
				if nm := strings.TrimSpace(asString(r["name"])); len([]rune(nm)) >= 2 && len([]rune(nm)) <= 5 {
					out.KnownNames[nm] = struct{}{}
				}
			}
		}
	}()
	go func() {
		defer wgMeta.Done()
		if selfUID == "" {
			return
		}
		if qr, err := client.Query(ctx, `
			MATCH (:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)
			RETURN DISTINCT e.conv_id AS cid
		`, map[string]any{"suid": selfUID}); err == nil && qr != nil {
			for _, r := range qr.Rows {
				if cid := asString(r["cid"]); cid != "" {
					out.EgoConvs[cid] = struct{}{}
				}
			}
		}
	}()
	wgMeta.Wait()

	// 2. Fetch lightweight metadata for all embedded episodes in scope/year (typically <15ms).
	params := map[string]any{}
	matchHead := "MATCH (e:Episode)"
	if scope == "ego" && selfUID != "" {
		matchHead = "MATCH (:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)"
		params["suid"] = selfUID
	}
	whereParts := []string{"e.embedding IS NOT NULL"}
	if year != "" {
		whereParts = append(whereParts, "e.ym STARTS WITH $year")
		params["year"] = year
	}

	metaCypher := fmt.Sprintf(`
		%s
		WHERE %s
		OPTIONAL MATCH (e)-[:IN_CONVERSATION]->(c:Conversation)
		RETURN e.ep_id AS ep_id, e.ym AS ym, e.conv_id AS conv_id,
		       COALESCE(c.title, e.conv_title, '') AS conv_title,
		       COALESCE(c.category, e.conv_category, 'group') AS conv_cat,
		       COALESCE(c.is_bot, false) AS is_bot,
		       COALESCE(c.is_broadcast, false) AS is_broadcast,
		       COALESCE(e.modality, 'text') AS modality,
		       e.first_msg_lid AS msg_lid,
		       COALESCE(e.start_ts, e.end_ts, 0) AS start_ts,
		       COALESCE(e.end_ts, 0) AS end_ts,
		       COALESCE(e.msg_count, 1) AS msg_count,
		       COALESCE(e.snippet, '') AS snippet
		ORDER BY e.end_ts DESC
	`, matchHead, strings.Join(whereParts, " AND "))

	metaQR, err := client.Query(ctx, metaCypher, params)
	if err != nil {
		return out, err
	}
	out.TotalMatched = len(metaQR.Rows)

	cleanMeta := make([]episodeRecord, 0, len(metaQR.Rows))
	for _, r := range metaQR.Rows {
		cat := strings.ToLower(strings.TrimSpace(asString(r["conv_cat"])))
		convTitle := asString(r["conv_title"])
		isBot := asBool(r["is_bot"]) || cat == "app" || cat == "system" || cat == "filehelper" || cat == "wedoc" || isBotConvTitleLocal(convTitle)
		if isBot {
			out.NoiseFilteredCount++
			continue
		}
		if scope == "all" && asBool(r["is_broadcast"]) {
			out.NoiseFilteredCount++
			continue
		}
		snip := redactSnippet(asString(r["snippet"]))
		msgCnt := asInt(r["msg_count"])
		if isPhaticEpisode(snip, msgCnt) {
			out.NoiseFilteredCount++
			continue
		}
		endTS := asInt64(r["end_ts"])
		cleanMeta = append(cleanMeta, episodeRecord{
			EpID:         asString(r["ep_id"]),
			YM:           asString(r["ym"]),
			ConvID:       asString(r["conv_id"]),
			ConvTitle:    convTitle,
			ConvCategory: cat,
			Modality:     asString(r["modality"]),
			MsgLID:       asString(r["msg_lid"]),
			StartTS:      asInt64(r["start_ts"]),
			EndTS:        endTS,
			MsgCount:     msgCnt,
			IsNight:      isNightTimestamp(endTS),
			Snippet:      snip,
		})
	}
	if len(cleanMeta) == 0 {
		return out, nil
	}

	// 3. Monthly stratified sampling when len(cleanMeta) > maxAnalyzedEpisodes.
	selected := stratifyEpisodesByMonth(cleanMeta, maxAnalyzedEpisodes)
	byID := make(map[string]episodeRecord, len(selected))
	epIDs := make([]string, len(selected))
	for i, ep := range selected {
		byID[ep.EpID] = ep
		epIDs[i] = ep.EpID
	}

	// 4. Paged vector fetch (<= 1,200 rows per HTTP request -> ~11 MB max, safe below 32 MiB).
	eps := make([]episodeRecord, 0, len(selected))
	dim := 0
	for start := 0; start < len(epIDs); start += vectorFetchPageSize {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		end := min(start+vectorFetchPageSize, len(epIDs))
		vqr, verr := client.Query(ctx, `
			UNWIND $ids AS id
			MATCH (e:Episode {ep_id: id})
			WHERE e.embedding IS NOT NULL
			RETURN e.ep_id AS ep_id, e.embedding AS emb
		`, map[string]any{"ids": epIDs[start:end]})
		if verr != nil {
			return out, verr
		}
		for _, r := range vqr.Rows {
			id := asString(r["ep_id"])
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
			ep, ok := byID[id]
			if !ok {
				continue
			}
			ep.Vec = normalizeVec(vec, 0)
			eps = append(eps, ep)
		}
	}

	// Deterministic order by ep_id for reproducible Louvain & clustering.
	sort.Slice(eps, func(i, j int) bool { return eps[i].EpID < eps[j].EpID })
	out.Episodes = eps
	out.Dim = dim
	return out, nil
}

func isBotConvTitleLocal(title string) bool {
	lower := strings.ToLower(strings.TrimSpace(title))
	if lower == "" {
		return false
	}
	for _, kw := range []string{"提醒", "小助手", "通知", "移动oa", "新版oa", "健康上报", "企业邮箱", "待办", "智能客服", "微盘", "文件传输助手", "微信团队"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func normalizeScope(scope, selfUID string) string {
	s := strings.ToLower(strings.TrimSpace(scope))
	if s == "all" {
		return "all"
	}
	if selfUID == "" {
		return "all"
	}
	return "ego"
}

// stratifyEpisodesByMonth evenly distributes quota across all active months so no month is truncated.
func stratifyEpisodesByMonth(eps []episodeRecord, capN int) []episodeRecord {
	if len(eps) <= capN || capN <= 0 {
		return eps
	}
	byYM := make(map[string][]episodeRecord)
	for _, ep := range eps {
		ym := ep.YM
		if ym == "" {
			ym = "0000-00"
		}
		byYM[ym] = append(byYM[ym], ep)
	}
	yms := make([]string, 0, len(byYM))
	for ym := range byYM {
		yms = append(yms, ym)
		// Prefer richer multi-message episodes first within each month, tie-break by recency.
		sort.Slice(byYM[ym], func(i, j int) bool {
			if byYM[ym][i].MsgCount != byYM[ym][j].MsgCount {
				return byYM[ym][i].MsgCount > byYM[ym][j].MsgCount
			}
			return byYM[ym][i].EndTS > byYM[ym][j].EndTS
		})
	}
	sort.Strings(yms)

	// Water-filling quota allocation across months.
	taken := make(map[string]int, len(yms))
	remaining := capN
	for remaining > 0 {
		avail := 0
		for _, ym := range yms {
			if taken[ym] < len(byYM[ym]) {
				avail++
			}
		}
		if avail == 0 {
			break
		}
		share := max(1, remaining/avail)
		progress := false
		for _, ym := range yms {
			if remaining <= 0 {
				break
			}
			left := len(byYM[ym]) - taken[ym]
			if left <= 0 {
				continue
			}
			add := min(left, min(share, remaining))
			taken[ym] += add
			remaining -= add
			progress = true
		}
		if !progress {
			break
		}
	}

	out := make([]episodeRecord, 0, capN)
	for _, ym := range yms {
		out = append(out, byYM[ym][:taken[ym]]...)
	}
	return out
}

// preprocessEpisodeVectors computes:
//  1. `Centered` = global mean-centered unit vectors (for Archetypes, Monthly Drift, Cross-Modal Dossier)
//  2. `ClustVec` = modality-stratified mean-centered (`text` vs `mixed` separately, fixing 99.1% hijack)
//                  + high-volume DM partner debiasing (`α=0.65` for DMs with >=25 eps, fixing person collapse).
func preprocessEpisodeVectors(eps []episodeRecord, dim int) {
	n := len(eps)
	if n == 0 || dim <= 0 {
		return
	}
	// 1. Global centering
	globalMean := make([]float64, dim)
	invN := 1.0 / float64(n)
	for i := range eps {
		for d := 0; d < dim; d++ {
			globalMean[d] += eps[i].Vec[d] * invN
		}
	}
	for i := range eps {
		c := make([]float64, dim)
		for d := 0; d < dim; d++ {
			c[d] = eps[i].Vec[d] - globalMean[d]
		}
		eps[i].Centered = normalizeVec(c, 0)
	}

	// 2. Modality-stratified centering (`text` vs `mixed`)
	modSum := make(map[string][]float64, 2)
	modCnt := make(map[string]int, 2)
	for i := range eps {
		m := eps[i].Modality
		if m != "mixed" {
			m = "text"
		}
		s, ok := modSum[m]
		if !ok {
			s = make([]float64, dim)
			modSum[m] = s
		}
		for d := 0; d < dim; d++ {
			s[d] += eps[i].Vec[d]
		}
		modCnt[m]++
	}
	modMean := make(map[string][]float64, len(modSum))
	for m, s := range modSum {
		mean := make([]float64, dim)
		inv := 1.0 / float64(max(1, modCnt[m]))
		for d := 0; d < dim; d++ {
			mean[d] = s[d] * inv
		}
		modMean[m] = mean
	}
	for i := range eps {
		m := eps[i].Modality
		if m != "mixed" {
			m = "text"
		}
		if modCnt[m] >= 5 {
			mean := modMean[m]
			c := make([]float64, dim)
			for d := 0; d < dim; d++ {
				c[d] = eps[i].Vec[d] - mean[d]
			}
			eps[i].ClustVec = normalizeVec(c, 0)
		} else {
			eps[i].ClustVec = append([]float64(nil), eps[i].Centered...)
		}
	}

	// 3. High-volume DM debiasing (alpha = 0.65 for DMs with >= 25 episodes)
	dmIdxs := make(map[string][]int)
	for i := range eps {
		if eps[i].ConvCategory == "dm" && eps[i].ConvID != "" {
			dmIdxs[eps[i].ConvID] = append(dmIdxs[eps[i].ConvID], i)
		}
	}
	for _, idxs := range dmIdxs {
		if len(idxs) < dmDebiasMinEpisodes {
			continue
		}
		dmMean := make([]float64, dim)
		inv := 1.0 / float64(len(idxs))
		for _, idx := range idxs {
			for d := 0; d < dim; d++ {
				dmMean[d] += eps[idx].ClustVec[d] * inv
			}
		}
		for _, idx := range idxs {
			c := make([]float64, dim)
			for d := 0; d < dim; d++ {
				c[d] = eps[idx].ClustVec[d] - dmDebiasAlpha*dmMean[d]
			}
			eps[idx].ClustVec = normalizeVec(c, 0)
		}
	}
}

type discoveredCluster struct {
	MemberIdxs       []int
	CenteredCentroid []float64
	ActiveConvs      map[string]struct{}
	ConvTimes        map[string][]int64
}

// discoverTopicEvolution computes monthly semantic drift + modality-centered, DM-debiased,
// group-boosted Louvain topic clusters (falling back to Spherical K-Means for small corpora).
func discoverTopicEvolution(
	eps []episodeRecord,
	dim int,
	knownNames map[string]struct{},
) ([]string, []TopicDossier, []discoveredCluster, []MonthlyDrift) {
	n := len(eps)
	if n == 0 || dim <= 0 {
		return []string{}, []TopicDossier{}, nil, []MonthlyDrift{}
	}

	// 1. Monthly centroids & consecutive semantic drift
	monthSum := make(map[string][]float64)
	monthCnt := make(map[string]int)
	for _, e := range eps {
		if e.YM == "" {
			continue
		}
		s, ok := monthSum[e.YM]
		if !ok {
			s = make([]float64, dim)
			monthSum[e.YM] = s
		}
		for d := 0; d < dim; d++ {
			s[d] += e.Centered[d]
		}
		monthCnt[e.YM]++
	}
	months := make([]string, 0, len(monthCnt))
	for ym := range monthCnt {
		months = append(months, ym)
	}
	sort.Strings(months)

	drifts := make([]MonthlyDrift, 0, max(0, len(months)-1))
	for i := 1; i < len(months); i++ {
		prevC := normalizeVec(monthSum[months[i-1]], 0)
		currC := normalizeVec(monthSum[months[i]], 0)
		drift := (1.0 - dotProduct(prevC, currC)) * 100.0
		drift = math.Max(0, math.Min(100, drift))
		drifts = append(drifts, MonthlyDrift{
			FromYM:   months[i-1],
			ToYM:     months[i],
			DriftPct: math.Round(drift*10) / 10,
		})
	}

	// 2. Community clustering
	var assign []int
	if n < 24 {
		k := 1
		if n >= 4 {
			k = min(6, max(2, int(math.Round(math.Sqrt(float64(n)/3.0)))))
		}
		vecs := make([][]float64, n)
		for i := range eps {
			vecs[i] = eps[i].ClustVec
		}
		assign, _ = sphericalKMeans(vecs, k, 20)
	} else {
		adj := buildGroupBoostedKNNGraph(eps, knnTopK, knnMinCosine, groupEdgeBoost)
		assign = louvainCluster(n, adj, louvainResolution)
	}

	// Group members by raw community ID.
	commMap := make(map[int][]int)
	for i, c := range assign {
		commMap[c] = append(commMap[c], i)
	}
	type rawComm struct {
		idxs     []int
		centroid []float64
	}
	rawComms := make([]rawComm, 0, len(commMap))
	for _, idxs := range commMap {
		sum := make([]float64, dim)
		for _, idx := range idxs {
			for d := 0; d < dim; d++ {
				sum[d] += eps[idx].ClustVec[d]
			}
		}
		rawComms = append(rawComms, rawComm{idxs: idxs, centroid: normalizeVec(sum, 0)})
	}
	sort.Slice(rawComms, func(i, j int) bool {
		if len(rawComms[i].idxs) != len(rawComms[j].idxs) {
			return len(rawComms[i].idxs) > len(rawComms[j].idxs)
		}
		return rawComms[i].idxs[0] < rawComms[j].idxs[0]
	})

	// Consolidate tiny tail communities (< max(3, n/60)) or beyond top 9 into nearest major cluster.
	const maxClusters = 9
	minClusterSize := max(3, n/60)
	keepCount := 0
	for i, rc := range rawComms {
		if i < maxClusters && (len(rc.idxs) >= minClusterSize || i < 2) {
			keepCount = i + 1
		}
	}
	if keepCount == 0 {
		keepCount = min(1, len(rawComms))
	}
	major := rawComms[:keepCount]
	for i := keepCount; i < len(rawComms); i++ {
		for _, idx := range rawComms[i].idxs {
			bestM := 0
			bestSim := -2.0
			for m := range major {
				sim := dotProduct(eps[idx].ClustVec, major[m].centroid)
				if sim > bestSim {
					bestSim = sim
					bestM = m
				}
			}
			major[bestM].idxs = append(major[bestM].idxs, idx)
		}
	}

	// 3. Clean TF-IDF phrase extraction across clusters (stripping names, URLs, tokens, DM titles).
	globalDF := make(map[string]int)
	epTerms := make([][]string, n)
	for i, e := range eps {
		// Only include non-DM group conversation titles as lexical cues so DM partner names don't hijack labels.
		srcText := e.Snippet
		if e.ConvCategory == "group" && e.ConvTitle != "" {
			if cleaned := cleanGroupTitleForLabel(e.ConvTitle); cleaned != "" {
				srcText = cleaned + " " + srcText
			}
		}
		terms := extractCleanTerms(srcText, knownNames)
		epTerms[i] = terms
		seen := make(map[string]struct{}, len(terms))
		for _, t := range terms {
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				globalDF[t]++
			}
		}
	}

	totalN := float64(n)
	dossiers := make([]TopicDossier, 0, len(major))
	metaList := make([]discoveredCluster, 0, len(major))

	for cid, mc := range major {
		idxs := mc.idxs
		if len(idxs) == 0 {
			continue
		}
		centSum := make([]float64, dim)
		for _, idx := range idxs {
			for d := 0; d < dim; d++ {
				centSum[d] += eps[idx].Centered[d]
			}
		}
		centeredCentroid := normalizeVec(centSum, 0)

		bestIdx := idxs[0]
		bestSim := -2.0
		convFreq := make(map[string]int)
		groupFreq := make(map[string]int)
		localTF := make(map[string]int)
		mCounts := make(map[string]int)
		activeConvs := make(map[string]struct{})
		convTimes := make(map[string][]int64)
		msgSum := 0
		nightSum := 0

		for _, idx := range idxs {
			e := eps[idx]
			msgSum += e.MsgCount
			if e.IsNight {
				nightSum++
			}
			if e.ConvID != "" {
				activeConvs[e.ConvID] = struct{}{}
				convTimes[e.ConvID] = append(convTimes[e.ConvID], e.EndTS)
			}
			if e.ConvTitle != "" {
				convFreq[e.ConvTitle]++
				if e.ConvCategory == "group" {
					groupFreq[e.ConvTitle]++
				}
			}
			if e.YM != "" {
				mCounts[e.YM]++
			}
			for _, t := range epTerms[idx] {
				localTF[t]++
			}
			sim := dotProduct(e.Centered, centeredCentroid)
			if sim > bestSim {
				bestSim = sim
				bestIdx = idx
			}
		}

		// Prefer dominant group name over DM name for TopConvTitle.
		topConv := pickTopKey(groupFreq)
		if topConv == "" {
			topConv = pickTopKey(convFreq)
		}

		keywords := rankClusterKeywords(localTF, globalDF, totalN, 5)
		label := buildTopicLabel(keywords, topConv, cid)

		monthly := make([]TopicMonthPoint, 0, len(months))
		peakMonth := ""
		peakCnt := 0
		for _, ym := range months {
			c := mCounts[ym]
			if c > peakCnt {
				peakCnt = c
				peakMonth = ym
			}
			sh := 0.0
			if tot := monthCnt[ym]; tot > 0 {
				sh = math.Round(float64(c)*1000.0/float64(tot)) / 1000.0
			}
			monthly = append(monthly, TopicMonthPoint{YM: ym, Count: c, Share: sh})
		}

		rep := eps[bestIdx]
		dossiers = append(dossiers, TopicDossier{
			ID:            cid,
			Label:         label,
			Keywords:      keywords,
			Count:         len(idxs),
			Share:         math.Round(float64(len(idxs))*1000.0/totalN) / 1000.0,
			MsgCount:      msgSum,
			NightCount:    nightSum,
			ConvCount:     len(activeConvs),
			TopConvTitle:  topConv,
			PeakMonth:     peakMonth,
			SampleSnippet: rep.Snippet,
			SampleConvID:  rep.ConvID,
			SampleMsgID:   rep.MsgLID,
			Monthly:       monthly,
			Drivers:       []TopicDriver{},
			TopDocs:       []DossierDoc{},
			TopImages:     []DossierImage{},
			TopMedia:      []DossierMedia{},
		})
		metaList = append(metaList, discoveredCluster{
			MemberIdxs:       idxs,
			CenteredCentroid: centeredCentroid,
			ActiveConvs:      activeConvs,
			ConvTimes:        convTimes,
		})
	}

	// Re-sort by episode count descending and align metaList in lockstep.
	order := make([]int, len(dossiers))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		if dossiers[order[i]].Count != dossiers[order[j]].Count {
			return dossiers[order[i]].Count > dossiers[order[j]].Count
		}
		return dossiers[order[i]].ID < dossiers[order[j]].ID
	})
	sortedDossiers := make([]TopicDossier, len(dossiers))
	sortedMeta := make([]discoveredCluster, len(metaList))
	for i, oi := range order {
		sortedDossiers[i] = dossiers[oi]
		sortedDossiers[i].ID = i
		sortedMeta[i] = metaList[oi]
	}

	return months, sortedDossiers, sortedMeta, drifts
}

// buildGroupBoostedKNNGraph constructs a symmetric kNN cosine similarity graph with small-group
// co-conversation boost (+0.15 ONLY for group convs, strictly NO DM boost).
func buildGroupBoostedKNNGraph(eps []episodeRecord, k int, minCos, grpBoost float64) [][]weightedEdge {
	n := len(eps)
	type nbr struct {
		idx int
		w   float64
	}
	adjMap := make([]map[int]float64, n)
	for i := 0; i < n; i++ {
		adjMap[i] = make(map[int]float64, k*2)
	}

	// Parallelize kNN neighbor search across CPU workers (O(N^2 * D) for N<=3000 is ~40ms across cores).
	workers := 4
	if n < 200 {
		workers = 1
	}
	topPerNode := make([][]nbr, n)
	var wg sync.WaitGroup
	chunk := (n + workers - 1) / workers
	for w := 0; w < workers; w++ {
		lo := w * chunk
		hi := min(n, lo+chunk)
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func(start, end int) {
			defer wg.Done()
			buf := make([]nbr, 0, k+1)
			for i := start; i < end; i++ {
				vi := eps[i].ClustVec
				isGrpI := eps[i].ConvCategory == "group"
				cidI := eps[i].ConvID
				buf = buf[:0]
				minW := -1.0
				minPos := -1
				for j := 0; j < n; j++ {
					if i == j {
						continue
					}
					sim := dotProduct(vi, eps[j].ClustVec)
					if sim < minCos {
						continue
					}
					if isGrpI && cidI != "" && eps[j].ConvID == cidI {
						sim += grpBoost
					}
					if len(buf) < k {
						buf = append(buf, nbr{idx: j, w: sim})
						if len(buf) == k {
							minW, minPos = buf[0].w, 0
							for p := 1; p < k; p++ {
								if buf[p].w < minW {
									minW, minPos = buf[p].w, p
								}
							}
						}
					} else if sim > minW {
						buf[minPos] = nbr{idx: j, w: sim}
						minW, minPos = buf[0].w, 0
						for p := 1; p < k; p++ {
							if buf[p].w < minW {
								minW, minPos = buf[p].w, p
							}
						}
					}
				}
				cp := make([]nbr, len(buf))
				copy(cp, buf)
				topPerNode[i] = cp
			}
		}(lo, hi)
	}
	wg.Wait()

	// Symmetrize into undirected weighted graph.
	for i := 0; i < n; i++ {
		for _, nb := range topPerNode[i] {
			if nb.w > adjMap[i][nb.idx] {
				adjMap[i][nb.idx] = nb.w
			}
			if nb.w > adjMap[nb.idx][i] {
				adjMap[nb.idx][i] = nb.w
			}
		}
	}
	adj := make([][]weightedEdge, n)
	for i := 0; i < n; i++ {
		edges := make([]weightedEdge, 0, len(adjMap[i]))
		for to, w := range adjMap[i] {
			edges = append(edges, weightedEdge{To: to, W: w})
		}
		sort.Slice(edges, func(a, b int) bool { return edges[a].To < edges[b].To })
		adj[i] = edges
	}
	return adj
}

// attachDossierAssets enriches discovered TopicDossiers with driving colleagues and cross-modal
// DocUnits + Images + Audio/Video using Track A's calibrated recipe:
//   - Centered centroid vector
//   - Ego-conv hard gate when scope == "ego"
//   - Calibrated cosine boost (+0.05 topic conv, +0.06 ±10m episode window)
//   - Confidence cutoff (finalCos >= 0.22)
//   - Normalized stem / MD5 dedup
func attachDossierAssets(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	eps []episodeRecord,
	dossiers []TopicDossier,
	metas []discoveredCluster,
	egoConvs map[string]struct{},
	selfUID, year, scope string,
) {
	if client == nil || len(dossiers) == 0 {
		return
	}

	// 1. Batch-fetch episode participants so every topic shows its key driving colleagues.
	epToTopic := make(map[string]int, len(eps))
	allEpIDs := make([]string, 0, len(eps))
	for ti, m := range metas {
		for _, idx := range m.MemberIdxs {
			epID := eps[idx].EpID
			epToTopic[epID] = ti
			allEpIDs = append(allEpIDs, epID)
		}
	}
	type drvKey struct {
		uid    string
		name   string
		dept   string
		l2Dept string
	}
	topicDrivers := make([]map[string]*TopicDriver, len(dossiers))
	for i := range topicDrivers {
		topicDrivers[i] = make(map[string]*TopicDriver)
	}
	for start := 0; start < len(allEpIDs); start += 600 {
		end := min(start+600, len(allEpIDs))
		qr, err := client.Query(ctx, `
			UNWIND $ids AS eid
			MATCH (p:Person)-[:PARTICIPATED_IN]->(e:Episode {ep_id: eid})
			RETURN eid, p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept, COALESCE(p.l2_dept, '') AS l2_dept
		`, map[string]any{"ids": allEpIDs[start:end]})
		if err != nil || qr == nil {
			continue
		}
		for _, r := range qr.Rows {
			uid := asString(r["uid"])
			if uid == "" || uid == selfUID || isBotExpertRow(uid, asString(r["name"]), "", false) {
				continue
			}
			ti, ok := epToTopic[asString(r["eid"])]
			if !ok {
				continue
			}
			dm := topicDrivers[ti]
			d, exists := dm[uid]
			if !exists {
				dept := asString(r["dept"])
				d = &TopicDriver{
					UID:    uid,
					Name:   asString(r["name"]),
					Dept:   dept,
					L2Dept: firstNonEmpty(asString(r["l2_dept"]), dept),
				}
				dm[uid] = d
			}
			d.EpisodeCount++
		}
	}
	for ti := range dossiers {
		list := make([]TopicDriver, 0, len(topicDrivers[ti]))
		for _, d := range topicDrivers[ti] {
			list = append(list, *d)
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].EpisodeCount != list[j].EpisodeCount {
				return list[i].EpisodeCount > list[j].EpisodeCount
			}
			return list[i].UID < list[j].UID
		})
		if len(list) > 5 {
			list = list[:5]
		}
		dossiers[ti].Drivers = list
	}

	// 2. Concurrent cross-modal attachment per topic cluster via RelateDB HNSW indexes.
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for ti := range dossiers {
		if len(metas[ti].CenteredCentroid) == 0 {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int) {
			defer wg.Done()
			defer func() { <-sem }()
			cent := metas[idx].CenteredCentroid
			activeConvs := metas[idx].ActiveConvs
			convTimes := metas[idx].ConvTimes

			docs := attachTopicDocs(ctx, client, ds, cent, activeConvs, convTimes, egoConvs, year, scope, 4)
			imgs := attachTopicImages(ctx, client, ds, cent, activeConvs, convTimes, egoConvs, year, scope, 4)
			media := attachTopicAudioVideo(ctx, client, ds, cent, activeConvs, egoConvs, year, scope, 3)

			dossiers[idx].TopDocs = docs
			dossiers[idx].TopImages = imgs
			dossiers[idx].TopMedia = media
			refineDossierLabelFromAssets(&dossiers[idx])
		}(ti)
	}
	wg.Wait()
}

func inTimeWindow(ts int64, list []int64, win int64) bool {
	if ts <= 0 || len(list) == 0 {
		return false
	}
	for _, t := range list {
		if absInt64(ts-t) <= win {
			return true
		}
	}
	return false
}

func attachTopicDocs(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	centroid []float64,
	activeConvs map[string]struct{},
	convTimes map[string][]int64,
	egoConvs map[string]struct{},
	year, scope string,
	limit int,
) []DossierDoc {
	params := map[string]any{"qv": centroid}
	where := ""
	if year != "" {
		where = "WHERE u.ym STARTS WITH $year"
		params["year"] = year
	}
	qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (u:DocUnit)
		%s
		SEARCH u IN (VECTOR INDEX doc_vec_idx FOR $qv LIMIT 40) SCORE AS score
		OPTIONAL MATCH (a:Asset {asset_id: u.asset_id})
		RETURN u.asset_id AS asset_id, u.file_name AS file_name, u.file_ext AS file_ext,
		       COALESCE(a.stem, '') AS stem, u.unit_kind AS unit_kind, u.page_num AS page_num,
		       u.conv_id AS conv_id, u.conv_title AS conv_title, u.msg_lid AS msg_lid,
		       u.sender_name AS sender_name, u.send_time AS ts, u.local_path AS local_path,
		       u.snippet AS snippet, score
		ORDER BY score DESC
		LIMIT 40
	`, where), params)
	if err != nil || qr == nil {
		return []DossierDoc{}
	}

	type cand struct {
		doc   DossierDoc
		stem  string
		score float64
	}
	cands := make([]cand, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		cid := asString(r["conv_id"])
		if scope == "ego" && len(egoConvs) > 0 {
			if _, ok := egoConvs[cid]; !ok {
				continue
			}
		}
		rawCos := relateSimToCos(asFloat64(r["score"]))
		ts := asInt64(r["ts"])
		boosted := rawCos
		if _, inTopic := activeConvs[cid]; inTopic {
			boosted += dossierConvBoost
			if inTimeWindow(ts, convTimes[cid], dossierWindowSeconds) {
				boosted += dossierWindowBoost
			}
		}
		if boosted < dossierCosineCutoff {
			continue
		}
		fname := asString(r["file_name"])
		stem := strings.TrimSpace(asString(r["stem"]))
		if stem == "" {
			stem = normalizeFileStem(fname)
		}
		if stem == "" {
			stem = strings.ToLower(fname)
		}
		localPath := asString(r["local_path"])
		mediaURL := ""
		if ds != nil && localPath != "" {
			mediaURL = ds.ResolveMediaURL(localPath)
		}
		cands = append(cands, cand{
			stem:  stem,
			score: boosted,
			doc: DossierDoc{
				AssetID:    asString(r["asset_id"]),
				FileName:   fname,
				FileExt:    asString(r["file_ext"]),
				UnitKind:   asString(r["unit_kind"]),
				PageNum:    asInt(r["page_num"]),
				ConvTitle:  asString(r["conv_title"]),
				ConvLID:    cid,
				MsgLID:     asString(r["msg_lid"]),
				SenderName: asString(r["sender_name"]),
				TimeText:   FormatUnixBeijing(ts),
				Snippet:    truncateRunes(redactSnippet(asString(r["snippet"])), 120),
				LocalPath:  localPath,
				MediaURL:   mediaURL,
				Score:      math.Round(boosted*1000) / 1000,
			},
		})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].score > cands[j].score })

	seen := make(map[string]struct{}, limit)
	out := make([]DossierDoc, 0, limit)
	for _, c := range cands {
		if _, dup := seen[c.stem]; dup {
			continue
		}
		seen[c.stem] = struct{}{}
		out = append(out, c.doc)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func attachTopicImages(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	centroid []float64,
	activeConvs map[string]struct{},
	convTimes map[string][]int64,
	egoConvs map[string]struct{},
	year, scope string,
	limit int,
) []DossierImage {
	params := map[string]any{"qv": centroid}
	where := ""
	if year != "" {
		where = "WHERE a.ym STARTS WITH $year"
		params["year"] = year
	}
	qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (a:Asset)
		%s
		SEARCH a IN (VECTOR INDEX asset_vec_idx FOR $qv WHERE a.modality = 'image' LIMIT 40) SCORE AS score
		RETURN a.asset_id AS asset_id, a.file_name AS file_name, COALESCE(a.md5, '') AS md5,
		       a.conv_id AS conv_id, a.conv_title AS conv_title, a.msg_lid AS msg_lid,
		       a.sender_name AS sender_name, a.send_time AS ts,
		       a.local_path AS local_path, COALESCE(a.context_text, '') AS ctx, score
		ORDER BY score DESC
		LIMIT 40
	`, where), params)
	if err != nil || qr == nil {
		return []DossierImage{}
	}

	type cand struct {
		img   DossierImage
		dedup string
		score float64
	}
	cands := make([]cand, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		cid := asString(r["conv_id"])
		if scope == "ego" && len(egoConvs) > 0 {
			if _, ok := egoConvs[cid]; !ok {
				continue
			}
		}
		rawCos := relateSimToCos(asFloat64(r["score"]))
		ts := asInt64(r["ts"])
		boosted := rawCos
		if _, inTopic := activeConvs[cid]; inTopic {
			boosted += dossierConvBoost
			if inTimeWindow(ts, convTimes[cid], dossierWindowSeconds) {
				boosted += dossierWindowBoost
			}
		}
		if boosted < dossierCosineCutoff {
			continue
		}
		localPath := asString(r["local_path"])
		mediaURL := ""
		if ds != nil && localPath != "" {
			mediaURL = ds.ResolveMediaURL(localPath)
		}
		dedup := strings.TrimSpace(asString(r["md5"]))
		if dedup == "" {
			dedup = asString(r["asset_id"])
		}
		cands = append(cands, cand{
			dedup: dedup,
			score: boosted,
			img: DossierImage{
				AssetID:    asString(r["asset_id"]),
				FileName:   asString(r["file_name"]),
				ConvTitle:  asString(r["conv_title"]),
				ConvLID:    cid,
				MsgLID:     asString(r["msg_lid"]),
				SenderName: asString(r["sender_name"]),
				TimeText:   FormatUnixBeijing(ts),
				Context:    truncateRunes(redactSnippet(asString(r["ctx"])), 80),
				LocalPath:  localPath,
				MediaURL:   mediaURL,
				Score:      math.Round(boosted*1000) / 1000,
			},
		})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].score > cands[j].score })

	seen := make(map[string]struct{}, limit)
	out := make([]DossierImage, 0, limit)
	for _, c := range cands {
		if _, dup := seen[c.dedup]; dup {
			continue
		}
		seen[c.dedup] = struct{}{}
		out = append(out, c.img)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func attachTopicAudioVideo(
	ctx context.Context,
	client *relateClient,
	ds DataSource,
	centroid []float64,
	activeConvs map[string]struct{},
	egoConvs map[string]struct{},
	year, scope string,
	limit int,
) []DossierMedia {
	out := make([]DossierMedia, 0, limit)
	for _, mod := range []string{"audio", "video"} {
		params := map[string]any{"qv": centroid, "mod": mod}
		where := ""
		if year != "" {
			where = "WHERE a.ym STARTS WITH $year"
			params["year"] = year
		}
		qr, err := client.Query(ctx, fmt.Sprintf(`
			MATCH (a:Asset)
			%s
			SEARCH a IN (VECTOR INDEX asset_vec_idx FOR $qv WHERE a.modality = $mod LIMIT 10) SCORE AS score
			RETURN a.asset_id AS asset_id, a.file_name AS file_name,
			       a.conv_id AS conv_id, a.conv_title AS conv_title, a.msg_lid AS msg_lid,
			       a.sender_name AS sender_name, a.send_time AS ts,
			       a.local_path AS local_path, a.audio_wav_path AS wav_path, score
			ORDER BY score DESC
			LIMIT 10
		`, where), params)
		if err != nil || qr == nil {
			continue
		}
		for _, r := range qr.Rows {
			cid := asString(r["conv_id"])
			if scope == "ego" && len(egoConvs) > 0 {
				if _, ok := egoConvs[cid]; !ok {
					continue
				}
			}
			rawCos := relateSimToCos(asFloat64(r["score"]))
			if _, inTopic := activeConvs[cid]; inTopic {
				rawCos += dossierConvBoost
			}
			if rawCos < dossierCosineCutoff {
				continue
			}
			mediaURL := ""
			if ds != nil {
				if mod == "audio" {
					mediaURL = ds.ResolveMediaURL(asString(r["wav_path"]))
				} else {
					mediaURL = ds.ResolveMediaURL(asString(r["local_path"]))
				}
			}
			out = append(out, DossierMedia{
				AssetID:    asString(r["asset_id"]),
				Modality:   mod,
				FileName:   asString(r["file_name"]),
				ConvTitle:  asString(r["conv_title"]),
				ConvLID:    cid,
				MsgLID:     asString(r["msg_lid"]),
				SenderName: asString(r["sender_name"]),
				TimeText:   FormatUnixBeijing(asInt64(r["ts"])),
				MediaURL:   mediaURL,
				Score:      math.Round(rawCos*1000) / 1000,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// queryTopicDossier builds an on-demand (<120ms) cross-modal timeline, attached docs/images/media,
// and 3-modality experts for any user-typed project or topic query.
func queryTopicDossier(
	ctx context.Context,
	client *relateClient,
	embedder *embedClient,
	ds DataSource,
	selfUID string,
	req TopicDossierReq,
) (TopicDossierResp, error) {
	t0 := time.Now()
	q := strings.TrimSpace(req.Query)
	year := strings.TrimSpace(req.Year)
	scope := normalizeScope(req.Scope, selfUID)
	if client == nil {
		return TopicDossierResp{}, errors.New("知识图谱引擎未启动")
	}
	resp := TopicDossierResp{
		Query:    q,
		Year:     year,
		Scope:    scope,
		Monthly:  []TopicMonthPoint{},
		Timeline: []DossierTimelineItem{},
		Docs:     []DossierDoc{},
		Images:   []DossierImage{},
		Media:    []DossierMedia{},
		Experts:  []TopicExpert{},
	}
	if q == "" {
		resp.ElapsedMs = time.Since(t0).Milliseconds()
		return resp, nil
	}
	limit := req.Limit
	if limit <= 0 || limit > 40 {
		limit = 18
	}

	var qVec []float64
	if embedder != nil {
		if v, err := embedder.EmbedText(ctx, q); err == nil && len(v) > 0 {
			qVec = v
		} else {
			resp.FallbackNote = "向量服务离线，已自动降级为全文检索构建卷宗"
		}
	}
	ftQuery := buildFulltextQuery(q)

	var (
		wg      sync.WaitGroup
		epQR    *queryResult
		docQR   *queryResult
		imgQR   *queryResult
		avRes   []DossierMedia
		expResp ExpertResp
	)

	// 1. Episodes timeline (inline ego pre-filter + generous recall pool for year-filtered WRRF)
	wg.Add(1)
	go func() {
		defer wg.Done()
		runEpSearch := func(useInlineSelf bool, pool int) *queryResult {
			cypher, params := buildTopicDossierEpisodeCypher(scope, selfUID, year, useInlineSelf, qVec, ftQuery, limit, pool)
			if cypher == "" {
				return nil
			}
			qr, _ := client.Query(ctx, cypher, params)
			return qr
		}

		pool := max(120, limit*8)
		if scope == "ego" && selfUID != "" {
			epQR = runEpSearch(true, pool)
			// Graceful fallback if e.has_self has not been backfilled yet on an un-migrated store.
			if epQR == nil || len(epQR.Rows) == 0 {
				epQR = runEpSearch(false, max(220, pool))
			}
		} else {
			epQR = runEpSearch(false, pool)
		}
	}()

	// 2. Docs (DocUnits)
	wg.Add(1)
	go func() {
		defer wg.Done()
		params := map[string]any{"lim": 24}
		where := ""
		docPool := 48
		if year != "" {
			where = "WHERE u.ym STARTS WITH $year"
			params["year"] = year
			docPool = 96
		}
		sc, _, _ := buildSearchClause("u", "doc_vec_idx", "doc_ft_idx", 0.70, 0.30, qVec, ftQuery, "", docPool, params)
		if sc == "" {
			return
		}
		docQR, _ = client.Query(ctx, fmt.Sprintf(`
			MATCH (u:DocUnit)
			%s
			%s
			OPTIONAL MATCH (a:Asset {asset_id: u.asset_id})
			RETURN u.asset_id AS asset_id, u.file_name AS file_name, u.file_ext AS file_ext,
			       COALESCE(a.stem, '') AS stem, u.unit_kind AS unit_kind, u.page_num AS page_num,
			       u.conv_id AS conv_id, u.conv_title AS conv_title, u.msg_lid AS msg_lid,
			       u.sender_name AS sender_name, u.send_time AS ts, u.local_path AS local_path,
			       u.snippet AS snippet, score
			ORDER BY score DESC
			LIMIT $lim
		`, where, sc), params)
	}()

	// 3. Images
	wg.Add(1)
	go func() {
		defer wg.Done()
		if len(qVec) == 0 {
			return
		}
		params := map[string]any{"qv": qVec}
		where := ""
		if year != "" {
			where = "WHERE a.ym STARTS WITH $year"
			params["year"] = year
		}
		imgQR, _ = client.Query(ctx, fmt.Sprintf(`
			MATCH (a:Asset)
			%s
			SEARCH a IN (VECTOR INDEX asset_vec_idx FOR $qv WHERE a.modality = 'image' LIMIT 36) SCORE AS score
			RETURN a.asset_id AS asset_id, a.file_name AS file_name, COALESCE(a.md5, '') AS md5,
			       a.conv_id AS conv_id, a.conv_title AS conv_title, a.msg_lid AS msg_lid,
			       a.sender_name AS sender_name, a.send_time AS ts, a.local_path AS local_path,
			       COALESCE(a.context_text, '') AS ctx, score
			ORDER BY score DESC
			LIMIT 24
		`, where), params)
	}()

	// 4. Audio/Video + 3-modality experts (reusing precomputed qVec to save an extra embedding RTT)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if len(qVec) > 0 {
			avRes = attachTopicAudioVideo(ctx, client, ds, qVec, nil, nil, year, "all", 4)
		}
	}()
	go func() {
		defer wg.Done()
		expResp, _ = findTopicExpertsWithVec(ctx, client, embedder, qVec, selfUID, q, year, 8)
	}()

	wg.Wait()

	// Assemble timeline & monthly histogram.
	if epQR != nil {
		mCnt := make(map[string]int)
		items := make([]DossierTimelineItem, 0, len(epQR.Rows))
		for _, r := range epQR.Rows {
			ym := asString(r["ym"])
			if ym != "" {
				mCnt[ym]++
			}
			ts := asInt64(r["ts"])
			s := asFloat64(r["score"])
			if len(qVec) > 0 && ftQuery != "" {
				s = normalizeWRRFScore(s)
			}
			items = append(items, DossierTimelineItem{
				EpID:      asString(r["ep_id"]),
				YM:        ym,
				ConvLID:   asString(r["conv_id"]),
				ConvTitle: asString(r["conv_title"]),
				MsgLID:    asString(r["msg_lid"]),
				TimeText:  FormatUnixBeijing(ts),
				Snippet:   redactSnippet(asString(r["snippet"])),
				Score:     math.Round(s*1000) / 1000,
			})
		}
		if len(items) > limit {
			items = items[:limit]
		}
		// Sort timeline chronologically newest-first for instant review.
		sort.Slice(items, func(i, j int) bool { return items[i].TimeText > items[j].TimeText })
		resp.Timeline = items
		resp.EpisodeCount = len(items)

		yms := make([]string, 0, len(mCnt))
		for ym := range mCnt {
			yms = append(yms, ym)
		}
		sort.Strings(yms)
		tot := float64(max(1, len(epQR.Rows)))
		for _, ym := range yms {
			resp.Monthly = append(resp.Monthly, TopicMonthPoint{
				YM:    ym,
				Count: mCnt[ym],
				Share: math.Round(float64(mCnt[ym])*1000.0/tot) / 1000.0,
			})
		}
	}

	if docQR != nil {
		seen := make(map[string]struct{})
		for _, r := range docQR.Rows {
			fname := asString(r["file_name"])
			stem := strings.TrimSpace(asString(r["stem"]))
			if stem == "" {
				stem = strings.ToLower(fname)
			}
			if _, dup := seen[stem]; dup {
				continue
			}
			seen[stem] = struct{}{}
			localPath := asString(r["local_path"])
			mediaURL := ""
			if ds != nil && localPath != "" {
				mediaURL = ds.ResolveMediaURL(localPath)
			}
			s := asFloat64(r["score"])
			if len(qVec) > 0 && ftQuery != "" {
				s = normalizeWRRFScore(s)
			}
			resp.Docs = append(resp.Docs, DossierDoc{
				AssetID:    asString(r["asset_id"]),
				FileName:   fname,
				FileExt:    asString(r["file_ext"]),
				UnitKind:   asString(r["unit_kind"]),
				PageNum:    asInt(r["page_num"]),
				ConvTitle:  asString(r["conv_title"]),
				ConvLID:    asString(r["conv_id"]),
				MsgLID:     asString(r["msg_lid"]),
				SenderName: asString(r["sender_name"]),
				TimeText:   FormatUnixBeijing(asInt64(r["ts"])),
				Snippet:    truncateRunes(redactSnippet(asString(r["snippet"])), 140),
				LocalPath:  localPath,
				MediaURL:   mediaURL,
				Score:      math.Round(s*1000) / 1000,
			})
			if len(resp.Docs) >= 8 {
				break
			}
		}
	}

	if imgQR != nil {
		seen := make(map[string]struct{})
		for _, r := range imgQR.Rows {
			dedup := strings.TrimSpace(asString(r["md5"]))
			if dedup == "" {
				dedup = asString(r["asset_id"])
			}
			if _, dup := seen[dedup]; dup {
				continue
			}
			seen[dedup] = struct{}{}
			localPath := asString(r["local_path"])
			mediaURL := ""
			if ds != nil && localPath != "" {
				mediaURL = ds.ResolveMediaURL(localPath)
			}
			resp.Images = append(resp.Images, DossierImage{
				AssetID:    asString(r["asset_id"]),
				FileName:   asString(r["file_name"]),
				ConvTitle:  asString(r["conv_title"]),
				ConvLID:    asString(r["conv_id"]),
				MsgLID:     asString(r["msg_lid"]),
				SenderName: asString(r["sender_name"]),
				TimeText:   FormatUnixBeijing(asInt64(r["ts"])),
				Context:    truncateRunes(redactSnippet(asString(r["ctx"])), 80),
				LocalPath:  localPath,
				MediaURL:   mediaURL,
				Score:      math.Round(asFloat64(r["score"])*1000) / 1000,
			})
			if len(resp.Images) >= 8 {
				break
			}
		}
	}

	resp.Media = avRes
	resp.Experts = expResp.Experts
	resp.ElapsedMs = time.Since(t0).Milliseconds()
	return resp, nil
}

// --- Clean Phrase Labeler (strips emojis, person names, honorifics, URLs/UUIDs/tokens & chopped fragments) ---

var (
	reBracketTag    = regexp.MustCompile(`\[[^\[\]\n]{1,10}\]`)
	reAtMention     = regexp.MustCompile(`@[^\s@，。！？、；：,.:;!?]{1,12}`)
	reURLNoise      = regexp.MustCompile(`https?://\S+|www\.\S+|[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}`)
	reSpeakerPrefix = regexp.MustCompile(`(^| · )[^·:：\n]{1,12}[:：]\s*`)
	reHexUUIDNoise  = regexp.MustCompile(`\b[0-9a-fA-F]{8,}\b`)
	reHonorific     = regexp.MustCompile(`^[一-龥](处|总|主任|老师|哥|姐|工|经理)$`)
	reGroupSuffix   = regexp.MustCompile(`(沟通小群|沟通群|协调群|工作群|讨论群|交流群|推进群|微信群|微信小群|专项群|项目群|工作组|小群)$`)
)

// Pure Chinese grammatical particles / pronouns that delimit phrases without splitting common compound nouns
// (deliberately excludes morphemes like 会/能/可/对/为/经/从/到 that appear inside nouns like 会议室/能力/对接).
var cjkPhraseDelimiters = map[rune]struct{}{
	'的': {}, '了': {}, '在': {}, '是': {}, '和': {}, '与': {}, '及': {}, '把': {}, '被': {}, '给': {},
	'让': {}, '请': {}, '也': {}, '都': {}, '就': {}, '还': {}, '已': {}, '或': {}, '但': {}, '而': {},
	'并': {}, '吗': {}, '呢': {}, '吧': {}, '啊': {}, '哦': {}, '嗯': {}, '呀': {}, '这': {}, '那': {},
	'个': {}, '些': {}, '很': {}, '太': {}, '我': {}, '你': {}, '他': {}, '她': {}, '它': {}, '您': {},
}

var cleanStopTerms = map[string]struct{}{
	// Conversational fillers & acknowledgements
	"好的": {}, "收到": {}, "谢谢": {}, "麻烦": {}, "一下": {}, "可以": {}, "这个": {}, "那个": {},
	"我们": {}, "大家": {}, "已经": {}, "现在": {}, "今天": {}, "明天": {}, "工作": {}, "群聊": {},
	"消息": {}, "图片": {}, "文件": {}, "语音": {}, "视频": {}, "没有": {}, "需要": {}, "确认": {},
	"一下吧": {}, "好的呢": {}, "明白了": {}, "辛苦了": {}, "多模态": {}, "媒体": {}, "哈哈": {}, "哈哈哈": {},
	"这边": {}, "那边": {}, "什么": {}, "怎么": {}, "一个": {}, "看看": {}, "发一下": {}, "发给我": {},
	"我看看": {}, "好的我": {}, "请查收": {}, "已发送": {}, "有问题": {}, "没问题": {}, "可以的": {},
	"是的": {}, "无意见": {}, "同意": {}, "确认了": {}, "知道了": {}, "好滴": {}, "好嘞": {}, "收到谢谢": {},
	"谢谢您": {}, "辛苦": {}, "感谢": {}, "好的好的": {}, "没啥": {}, "不行": {}, "行吧": {}, "看看吧": {},
	"明天见": {}, "稍等": {}, "马上": {}, "一会儿": {}, "一会": {}, "刚才": {}, "之前": {}, "之后": {},
	"时间": {}, "地方": {}, "东西": {}, "事情": {}, "情况": {}, "问题": {}, "主要": {}, "存在": {},
	// WeCom emoji names & system artifacts
	"抱拳": {}, "捂脸": {}, "玫瑰": {}, "偷笑": {}, "呲牙": {}, "微笑": {}, "握手": {}, "鼓掌": {},
	"点赞": {}, "大哭": {}, "流泪": {}, "撇嘴": {}, "加油": {}, "强": {}, "合十": {}, "破涕为笑": {},
	"小鱼号": {}, "沟通小群": {}, "协调群": {}, "工作群": {}, "讨论群": {}, "交流群": {}, "推进群": {},
	"聊天记录": {}, "撤回消息": {}, "首次登录": {}, "验证码": {},
	// File extensions & HTML/web artifacts
	"vodfiles": {}, "clipbord": {}, "clipboard": {}, "http": {}, "https": {}, "com": {},
	"png": {}, "jpg": {}, "jpeg": {}, "gif": {}, "bmp": {}, "svg": {}, "mp4": {}, "mp3": {}, "wav": {},
	"zip": {}, "rar": {}, "tar": {}, "gz": {}, "7z": {}, "ppt": {}, "pptx": {}, "doc": {}, "docx": {},
	"xls": {}, "xlsx": {}, "csv": {}, "pdf": {}, "txt": {}, "md": {}, "yml": {}, "yaml": {}, "json": {},
	"html": {}, "htm": {}, "xml": {}, "div": {}, "span": {}, "class": {}, "style": {}, "null": {}, "true": {}, "false": {},
}

func cleanGroupTitleForLabel(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return ""
	}
	t = reGroupSuffix.ReplaceAllString(t, "")
	t = strings.Trim(t, "-_—–·()（）[]【】 ")
	return strings.TrimSpace(t)
}

func extractCleanTerms(text string, knownNames map[string]struct{}) []string {
	if text == "" {
		return nil
	}
	clean := reBracketTag.ReplaceAllString(text, " ")
	clean = reAtMention.ReplaceAllString(clean, " ")
	clean = reURLNoise.ReplaceAllString(clean, " ")
	clean = reSpeakerPrefix.ReplaceAllString(clean, " ")
	clean = reHexUUIDNoise.ReplaceAllString(clean, " ")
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
			// Split continuous CJK run on grammatical function particles so phrases keep natural boundaries.
			subStart := start
			emitSeg := func(seg []rune) {
				L := len(seg)
				if L < 2 {
					return
				}
				if L <= 7 {
					w := string(seg)
					if !isStopOrPerson(w, knownNames) {
						out = append(out, w)
					}
					return
				}
				// For longer compound noun spans (>7 chars), emit complete prefix/suffix plus overlapping 3-5 char windows
				// so maximal-phrase consolidation picks real compound terms without blind offset chopping.
				capL := min(L, 14)
				for win := 5; win >= 3; win-- {
					if win > capL {
						continue
					}
					for p := 0; p+win <= capL; p++ {
						w := string(seg[p : p+win])
						if !isStopOrPerson(w, knownNames) {
							out = append(out, w)
						}
					}
				}
			}
			for p := start; p < i; p++ {
				if _, isDelim := cjkPhraseDelimiters[runes[p]]; isDelim {
					emitSeg(runes[subStart:p])
					subStart = p + 1
				}
			}
			emitSeg(runes[subStart:i])
			continue
		}
		if isASCIIWordStart(runes[i]) {
			start := i
			for i < n && isASCIIWordCont(runes[i]) {
				i++
			}
			w := strings.Trim(strings.ToLower(string(runes[start:i])), "._-/")
			if len(w) >= 3 && len(w) <= 18 && !isStopOrPerson(w, knownNames) && !isMostlyDigits(w) {
				out = append(out, w)
			}
			continue
		}
		i++
	}
	return out
}

func isStopOrPerson(w string, knownNames map[string]struct{}) bool {
	if _, stop := cleanStopTerms[w]; stop {
		return true
	}
	if _, isName := knownNames[w]; isName {
		return true
	}
	if reHonorific.MatchString(w) {
		return true
	}
	return false
}

func isMostlyDigits(s string) bool {
	digits := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits++
		}
	}
	return digits*2 >= len(s)
}

func pickTopKey(freq map[string]int) string {
	best := ""
	bestN := 0
	for k, n := range freq {
		if n > bestN || (n == bestN && k < best) {
			bestN = n
			best = k
		}
	}
	return best
}

func rankClusterKeywords(localTF, globalDF map[string]int, totalN float64, limit int) []string {
	// Maximal-phrase consolidation: suppress truncated fragments (e.g. "数智化审", "验证码登")
	// when a longer phrase containing them accounts for >= 55% of their occurrences.
	suppressed := make(map[string]bool)
	terms := make([]string, 0, len(localTF))
	for t, tf := range localTF {
		if tf >= 2 || len(localTF) <= 8 {
			terms = append(terms, t)
		}
	}
	sort.Slice(terms, func(i, j int) bool {
		ri, rj := len([]rune(terms[i])), len([]rune(terms[j]))
		if ri != rj {
			return ri > rj
		}
		return localTF[terms[i]] > localTF[terms[j]]
	})
	for i, longer := range terms {
		rl := len([]rune(longer))
		if rl < 3 {
			continue
		}
		tfLong := localTF[longer]
		for j := i + 1; j < len(terms); j++ {
			shorter := terms[j]
			if suppressed[shorter] || len([]rune(shorter)) >= rl {
				continue
			}
			if strings.Contains(longer, shorter) && float64(tfLong) >= 0.55*float64(localTF[shorter]) {
				suppressed[shorter] = true
			}
		}
	}

	type scored struct {
		term  string
		score float64
	}
	list := make([]scored, 0, len(terms))
	for _, term := range terms {
		if suppressed[term] {
			continue
		}
		tf := localTF[term]
		df := globalDF[term]
		idf := math.Log(1.0 + totalN/float64(max(1, df)))
		// Reward crisp 3-6 rune complete phrases over 2-rune fragments.
		lenBonus := 1.0
		rlen := len([]rune(term))
		if rlen >= 4 && rlen <= 6 {
			lenBonus = 1.28
		} else if rlen == 3 {
			lenBonus = 1.12
		}
		list = append(list, scored{term: term, score: float64(tf) * (0.35 + idf) * lenBonus})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return list[i].term < list[j].term
	})
	out := make([]string, 0, limit)
	for _, item := range list {
		dup := false
		for _, prev := range out {
			if strings.Contains(prev, item.term) || strings.Contains(item.term, prev) || hasSharedCJKRun(prev, item.term, 3) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		out = append(out, item.term)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// hasSharedCJKRun detects shifted sliding-window duplicates (e.g. "数智化审计" vs "智化审计平").
func hasSharedCJKRun(a, b string, minRun int) bool {
	ra, rb := []rune(a), []rune(b)
	if len(ra) < minRun || len(rb) < minRun {
		return false
	}
	for i := 0; i+minRun <= len(ra); i++ {
		sub := string(ra[i : i+minRun])
		if strings.Contains(b, sub) {
			return true
		}
	}
	return false
}

func buildTopicLabel(keywords []string, topConv string, idx int) string {
	cleanConv := cleanGroupTitleForLabel(topConv)
	if len(keywords) >= 2 {
		return keywords[0] + " · " + keywords[1]
	}
	if len(keywords) == 1 {
		if cleanConv != "" && !strings.Contains(cleanConv, keywords[0]) {
			return truncateRunes(cleanConv, 10) + " · " + keywords[0]
		}
		return keywords[0]
	}
	if cleanConv != "" {
		return truncateRunes(cleanConv, 14)
	}
	return fmt.Sprintf("语义议题 #%d", idx+1)
}

// refineDossierLabelFromAssets upgrades vague/short topic labels using high-confidence attached
// document titles when lexical signals from snippets alone were sparse.
func refineDossierLabelFromAssets(d *TopicDossier) {
	if d == nil {
		return
	}
	if len(d.Keywords) >= 2 && len([]rune(d.Keywords[0])) >= 3 && len([]rune(d.Keywords[1])) >= 3 {
		return
	}
	var docTerms []string
	seen := make(map[string]struct{})
	for _, kw := range d.Keywords {
		seen[kw] = struct{}{}
	}
	for i, doc := range d.TopDocs {
		if i >= 2 || doc.Score < 0.45 {
			break
		}
		stem := strings.TrimSuffix(doc.FileName, "."+doc.FileExt)
		for _, t := range extractCleanTerms(stem, nil) {
			if len([]rune(t)) < 3 || len([]rune(t)) > 7 {
				continue
			}
			if _, ok := seen[t]; ok {
				continue
			}
			seen[t] = struct{}{}
			docTerms = append(docTerms, t)
			if len(docTerms) >= 2 {
				break
			}
		}
	}
	if len(docTerms) == 0 {
		return
	}
	merged := append(append([]string(nil), d.Keywords...), docTerms...)
	if len(merged) > 5 {
		merged = merged[:5]
	}
	d.Keywords = merged
	d.Label = buildTopicLabel(d.Keywords, d.TopConvTitle, d.ID)
}

func buildTopicDossierEpisodeCypher(
	scope, selfUID, year string,
	useInlineSelf bool,
	qVec []float64,
	ftQuery string,
	limit, pool int,
) (string, map[string]any) {
	params := map[string]any{"lim": limit * 2}
	matchHead := "MATCH (e:Episode)"
	vecWhere := ""
	var outerConds []string
	if scope == "ego" && selfUID != "" {
		if useInlineSelf {
			vecWhere = "WHERE e.has_self = true"
			if ftQuery != "" {
				outerConds = append(outerConds, "e.has_self = true")
			}
		} else {
			matchHead = "MATCH (:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)"
			params["suid"] = selfUID
		}
	}
	if year != "" {
		if len(year) == 7 && vecWhere == "" {
			vecWhere = "WHERE e.ym = $ym"
			params["ym"] = year
			if ftQuery != "" {
				outerConds = append(outerConds, "e.ym = $ym")
			}
		} else {
			outerConds = append(outerConds, "e.ym STARTS WITH $year")
			params["year"] = year
		}
	}
	where := ""
	if len(outerConds) > 0 {
		where = "WHERE " + strings.Join(outerConds, " AND ")
	}
	sc, _, _ := buildSearchClause("e", "ep_vec_idx", "ep_ft_idx", 0.65, 0.35, qVec, ftQuery, vecWhere, pool, params)
	if sc == "" {
		return "", nil
	}
	cypher := fmt.Sprintf(`
				%s
				%s
				%s
				OPTIONAL MATCH (e)-[:IN_CONVERSATION]->(c:Conversation)
				WHERE NOT COALESCE(c.is_bot, false) AND COALESCE(c.category, 'group') IN ['dm', 'group']
				RETURN e.ep_id AS ep_id, e.ym AS ym, e.conv_id AS conv_id,
				       COALESCE(c.title, e.conv_title, '') AS conv_title,
				       e.first_msg_lid AS msg_lid, e.end_ts AS ts, e.snippet AS snippet, score
				ORDER BY score DESC
				LIMIT $lim
			`, matchHead, where, sc)
	return cypher, params
}
