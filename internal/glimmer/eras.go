package glimmer

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"wememo/internal/textseg"
)

// DetectEras segments the continuous monthly timeline into 1..5 distinct career eras using
// penalized change-point scoring over:
//   - message volume shift (log-ratio)
//   - active collaborator Jaccard turnover
//   - topic distribution shift (semantic or lexical)
//   - optional month-to-month semantic centroid drift (when KG is available)
//
// Each era spans at least minEraMonths (3 months for multi-year histories).
func DetectEras(
	store *BaseStore,
	topics TopicRiver,
	arch Archetypes,
	semDriftByYM map[string]float64,
) []Era {
	if store == nil || len(store.Months) == 0 {
		return []Era{}
	}
	n := len(store.Months)
	if n < 6 {
		return []Era{buildEraSlice(store, topics, arch, 0, 0, n-1, 0)}
	}

	// Build monthly feature signals for boundary scoring.
	// 1. Monthly active partner sets (top contributors per month).
	monthPartners := make([]map[string]float64, n)
	for i := 0; i < n; i++ {
		monthPartners[i] = make(map[string]float64, 12)
	}
	for _, p := range store.People {
		for i := 0; i < len(p.Monthly) && i < n; i++ {
			if p.Monthly[i] > 0 {
				monthPartners[i][p.UID] = float64(p.Monthly[i])
			}
		}
	}

	// 2. Monthly topic vectors aligned to store.Months.
	ymToIdx := make(map[string]int, n)
	for i, ym := range store.Months {
		ymToIdx[ym] = i
	}
	kTopics := len(topics.Topics)
	monthTopicVec := make([][]float64, n)
	for i := 0; i < n; i++ {
		monthTopicVec[i] = make([]float64, max(1, kTopics))
	}
	for ti, tp := range topics.Topics {
		for mi, ym := range topics.Months {
			if idx, ok := ymToIdx[ym]; ok && mi < len(tp.Monthly) {
				monthTopicVec[idx][ti] = tp.Monthly[mi]
			}
		}
	}

	// Compute sliding-window (w=3 months left vs w=3 months right) change score at each boundary b in [minLen..n-minLen].
	minLen := 3
	if n >= 24 {
		minLen = 4
	}
	if n >= 48 {
		minLen = 6
	}
	win := 3
	if n < 12 {
		win = 2
	}

	boundaryScore := make([]float64, n)
	boundaryDrift := make([]float64, n)
	for b := minLen; b <= n-minLen; b++ {
		lo := max(0, b-win)
		hi := min(n, b+win)

		// Partner weighted Jaccard distance
		leftP := make(map[string]float64)
		rightP := make(map[string]float64)
		var leftVol, rightVol float64
		for i := lo; i < b; i++ {
			leftVol += float64(store.MonthTotals[i])
			for u, w := range monthPartners[i] {
				leftP[u] += w
			}
		}
		for i := b; i < hi; i++ {
			rightVol += float64(store.MonthTotals[i])
			for u, w := range monthPartners[i] {
				rightP[u] += w
			}
		}
		partnerDist := weightedMapCosineDist(leftP, rightP)

		// Topic distribution cosine distance
		topicDist := 0.0
		if kTopics > 1 {
			lVec := make([]float64, kTopics)
			rVec := make([]float64, kTopics)
			for i := lo; i < b; i++ {
				for ti := 0; ti < kTopics; ti++ {
					lVec[ti] += monthTopicVec[i][ti]
				}
			}
			for i := b; i < hi; i++ {
				for ti := 0; ti < kTopics; ti++ {
					rVec[ti] += monthTopicVec[i][ti]
				}
			}
			topicDist = sliceCosineDist(lVec, rVec)
		}

		// Volume regime shift
		volShift := 0.0
		if leftVol > 0 && rightVol > 0 {
			lMean := leftVol / float64(b-lo)
			rMean := rightVol / float64(hi-b)
			volShift = math.Min(1.0, math.Abs(math.Log((rMean+10)/(lMean+10)))/1.2)
		}

		// Optional semantic centroid drift from KG (0..100 -> 0..1)
		semShift := 0.0
		if len(semDriftByYM) > 0 {
			semShift = math.Min(1.0, semDriftByYM[store.Months[b]]/55.0)
		}

		var score float64
		if len(semDriftByYM) > 0 {
			score = 0.35*topicDist + 0.30*partnerDist + 0.25*semShift + 0.10*volShift
		} else {
			score = 0.45*topicDist + 0.40*partnerDist + 0.15*volShift
		}
		boundaryScore[b] = score
		// Human-readable drift percentage (0..100)
		driftPct := score * 100.0
		if len(semDriftByYM) > 0 && semDriftByYM[store.Months[b]] > 0 {
			driftPct = 0.5*semDriftByYM[store.Months[b]] + 0.5*score*100.0
		}
		boundaryDrift[b] = round1(math.Min(95, math.Max(8, driftPct)))
	}

	// Determine target number of eras K based on span length (2..5 eras).
	maxK := 2
	switch {
	case n >= 48:
		maxK = 4
	case n >= 28:
		maxK = 4
	case n >= 16:
		maxK = 3
	case n >= 9:
		maxK = 2
	default:
		maxK = 1
	}

	// Greedy non-maximum suppression over local peaks respecting minLen separation.
	var cuts []int
	for len(cuts) < maxK-1 {
		bestB := -1
		bestVal := 0.18 // minimum change threshold to split an era
		for b := minLen; b <= n-minLen; b++ {
			if boundaryScore[b] <= bestVal {
				continue
			}
			tooClose := false
			for _, prev := range cuts {
				if absInt(b-prev) < minLen {
					tooClose = true
					break
				}
			}
			if tooClose {
				continue
			}
			bestVal = boundaryScore[b]
			bestB = b
		}
		if bestB < 0 {
			break
		}
		cuts = append(cuts, bestB)
	}
	sort.Ints(cuts)

	bounds := make([][2]int, 0, len(cuts)+1)
	start := 0
	for _, c := range cuts {
		bounds = append(bounds, [2]int{start, c - 1})
		start = c
	}
	bounds = append(bounds, [2]int{start, n - 1})

	eras := make([]Era, 0, len(bounds))
	for i, seg := range bounds {
		drift := 0.0
		if i > 0 {
			drift = boundaryDrift[seg[0]]
		}
		eras = append(eras, buildEraSlice(store, topics, arch, i, seg[0], seg[1], drift))
	}
	return eras
}

func buildEraSlice(store *BaseStore, topics TopicRiver, arch Archetypes, idx, startIdx, endIdx int, drift float64) Era {
	startYM := store.Months[startIdx]
	endYM := store.Months[endIdx]

	eraMsgs := 0
	totMsgs := 0
	for i, v := range store.MonthTotals {
		totMsgs += v
		if i >= startIdx && i <= endIdx {
			eraMsgs += v
		}
	}

	// Top topics in this era
	ymSet := make(map[string]bool, endIdx-startIdx+1)
	for i := startIdx; i <= endIdx; i++ {
		ymSet[store.Months[i]] = true
	}
	type scoredStr struct {
		name string
		val  float64
	}
	var tpScores []scoredStr
	for _, tp := range topics.Topics {
		var sum float64
		for mi, ym := range topics.Months {
			if ymSet[ym] && mi < len(tp.Monthly) {
				sum += tp.Monthly[mi]
			}
		}
		if sum > 0 {
			tpScores = append(tpScores, scoredStr{name: tp.Label, val: sum})
		}
	}
	sort.Slice(tpScores, func(i, j int) bool { return tpScores[i].val > tpScores[j].val })
	eraTopics := make([]string, 0, 3)
	for i := 0; i < len(tpScores) && i < 3; i++ {
		eraTopics = append(eraTopics, tpScores[i].name)
	}

	// Top partners in this era
	var pScores []scoredStr
	for _, p := range store.People {
		sum := 0
		for i := startIdx; i <= endIdx && i < len(p.Monthly); i++ {
			sum += p.Monthly[i]
		}
		if sum > 0 {
			pScores = append(pScores, scoredStr{name: p.Name, val: float64(sum)})
		}
	}
	sort.Slice(pScores, func(i, j int) bool { return pScores[i].val > pScores[j].val })
	eraPartners := make([]string, 0, 3)
	for i := 0; i < len(pScores) && i < 3; i++ {
		eraPartners = append(eraPartners, pScores[i].name)
	}

	// Top groups in this era
	var gScores []scoredStr
	for _, g := range store.Groups {
		sum := 0
		for i := startIdx; i <= endIdx && i < len(g.Monthly); i++ {
			sum += g.Monthly[i]
		}
		if sum > 0 {
			gScores = append(gScores, scoredStr{name: g.Name, val: float64(sum)})
		}
	}
	sort.Slice(gScores, func(i, j int) bool { return gScores[i].val > gScores[j].val })
	eraGroups := make([]string, 0, 2)
	for i := 0; i < len(gScores) && i < 2; i++ {
		eraGroups = append(eraGroups, gScores[i].name)
	}

	// Representative docs in this era (prefer highest resonance)
	var eraFiles []BaseFileEvent
	for _, f := range store.Files {
		if ymSet[f.YM] && f.FileName != "" && !strings.HasPrefix(strings.ToLower(f.FileName), "image") {
			eraFiles = append(eraFiles, f)
		}
	}
	sort.Slice(eraFiles, func(i, j int) bool {
		if eraFiles[i].Resonance != eraFiles[j].Resonance {
			return eraFiles[i].Resonance > eraFiles[j].Resonance
		}
		return eraFiles[i].TS > eraFiles[j].TS
	})
	eraDocs := make([]string, 0, 2)
	seenStem := make(map[string]bool)
	for _, f := range eraFiles {
		st := firstNonEmpty(f.Stem, strings.ToLower(f.FileName))
		if seenStem[st] {
			continue
		}
		seenStem[st] = true
		eraDocs = append(eraDocs, f.FileName)
		if len(eraDocs) >= 2 {
			break
		}
	}

	// Dominant archetype in this era
	archFreq := make(map[string]int)
	for _, am := range arch.Monthly {
		if ymSet[am.YM] && am.Dominant != "" {
			archFreq[am.Dominant]++
		}
	}
	domArchKey := ""
	domArchCnt := 0
	for k, c := range archFreq {
		if c > domArchCnt {
			domArchCnt = c
			domArchKey = k
		}
	}
	domArchLabel := archetypeLabelForKey(domArchKey)

	// Synthesize concise editorial era label & subtitle
	label := ""
	if len(eraTopics) > 0 {
		parts := strings.Split(eraTopics[0], " · ")
		label = truncateRunes(strings.TrimSpace(parts[0]), 8)
	}
	if label == "" && len(eraGroups) > 0 {
		label = truncateRunes(textseg.CleanGroupTitle(eraGroups[0]), 8)
	}
	if label == "" {
		label = fmt.Sprintf("第 %d 阶段", idx+1)
	}
	subtitleParts := make([]string, 0, 2)
	if domArchLabel != "" {
		subtitleParts = append(subtitleParts, domArchLabel)
	}
	if len(eraTopics) >= 2 {
		parts := strings.Split(eraTopics[1], " · ")
		subtitleParts = append(subtitleParts, truncateRunes(strings.TrimSpace(parts[0]), 8))
	} else if len(eraGroups) > 0 {
		subtitleParts = append(subtitleParts, truncateRunes(textseg.CleanGroupTitle(eraGroups[0]), 10))
	}
	subtitle := strings.Join(subtitleParts, " · ")

	return Era{
		Index:     idx + 1,
		Label:     label,
		Subtitle:  subtitle,
		StartYM:   startYM,
		EndYM:     endYM,
		StartIdx:  startIdx,
		EndIdx:    endIdx,
		Months:    endIdx - startIdx + 1,
		Messages:  eraMsgs,
		Share:     round3(float64(eraMsgs) / float64(max(1, totMsgs))),
		Topics:    eraTopics,
		Partners:  eraPartners,
		Groups:    eraGroups,
		Docs:      eraDocs,
		Archetype: domArchLabel,
		Drift:     drift,
	}
}

func weightedMapCosineDist(a, b map[string]float64) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0.5
	}
	var dot, na, nb float64
	for k, va := range a {
		na += va * va
		if vb, ok := b[k]; ok {
			dot += va * vb
		}
	}
	for _, vb := range b {
		nb += vb * vb
	}
	if na == 0 || nb == 0 {
		return 0.5
	}
	cos := dot / (math.Sqrt(na) * math.Sqrt(nb))
	return math.Max(0, math.Min(1, 1.0-cos))
}

func sliceCosineDist(a, b []float64) float64 {
	var dot, na, nb float64
	for i := 0; i < len(a) && i < len(b); i++ {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0.5
	}
	cos := dot / (math.Sqrt(na) * math.Sqrt(nb))
	return math.Max(0, math.Min(1, 1.0-cos))
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
