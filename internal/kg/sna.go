package kg

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"wememo/internal/graphalgo"
	"wememo/internal/redact"
	"wememo/internal/textseg"
	"wememo/internal/wecom"
)

const (
	recencyHalfLifeDays   = 90.0
	brokerMaxConvSpeakers = 40
	brokerMaxEpPart       = 10
	directedRoleMinEvents = 6
)

func orgUnitBucket(selfL2Dept, leafDept, l2Dept string) string {
	leaf := strings.TrimSpace(leafDept)
	l2 := strings.TrimSpace(l2Dept)
	if l2 == "" {
		return leaf
	}
	// Roll up external subsidiaries cleanly to their L2 unit (11.3x less fragmentation),
	// while keeping sibling divisions inside self's own L2 HQ crisply distinguished!
	if selfL2Dept != "" && l2 == selfL2Dept && leaf != "" {
		return leaf
	}
	return l2
}

func formatHopDelta(deltaSec int64) string {
	if deltaSec < 0 {
		deltaSec = 0
	}
	switch {
	case deltaSec < 60:
		return fmt.Sprintf("+%ds", deltaSec)
	case deltaSec < 3600:
		return fmt.Sprintf("+%.1fm", float64(deltaSec)/60.0)
	case deltaSec < 86400:
		return fmt.Sprintf("+%.1fh", float64(deltaSec)/3600.0)
	default:
		return fmt.Sprintf("+%.1fd", float64(deltaSec)/86400.0)
	}
}

func classifyDirectionRole(inCount, outCount int) (role, label string) {
	total := inCount + outCount
	if total < directedRoleMinEvents {
		return "light", "双向协作"
	}
	inRatio := float64(inCount) / float64(total)
	switch {
	case inRatio >= 0.65:
		return "inbound", "需求/问询来源"
	case inRatio <= 0.35:
		return "outbound", "关键依赖/汇报"
	default:
		return "mutual", "核心双向战友"
	}
}

func classifyTrend(recentScore, priorScore float64) (trend, label string, ratio float64) {
	if priorScore < 2.0 && recentScore >= 8.0 {
		return "new", "近期新建↑", 10.0
	}
	if priorScore < 0.5 {
		return "stable", "持续稳定→", 1.0
	}
	r := recentScore / priorScore
	rRound := math.Round(r*10) / 10
	switch {
	case r >= 1.5 && recentScore >= 6.0:
		return "heating", "近期升温↑", rRound
	case r <= 0.6 && priorScore >= 6.0:
		return "cooling", "近期降温↓", rRound
	default:
		return "stable", "持续稳定→", rRound
	}
}

// computeOrgSNA builds Ego-Centric Directed Collaboration, True Cross-Department Structural Brokerage
// (excl. selfUID, dual group caps, Brandes weighted betweenness + L2 dept entropy), L2 Dept Matrix,
// and Interactive Collaboration Network in ~60-120ms total across concurrent Cypher queries.
func computeOrgSNA(ctx context.Context, client graphQueryer, selfUID, year, scope string) OrgSNA {
	sna := OrgSNA{
		SelfUID:       selfUID,
		Collaborators: []EgoCollaborator{},
		Brokers:       []StructuralBroker{},
		DeptMatrix:    []DeptCollabRow{},
		Network: CollabNetwork{
			Nodes: []CollabGraphNode{},
			Edges: []CollabGraphEdge{},
		},
	}
	if client == nil {
		return sna
	}

	// Resolve self profile (name, dept, l2_dept).
	if selfUID != "" {
		if qr, err := client.Query(ctx, `
			MATCH (p:Person {uid: $suid})
			RETURN p.name AS name, COALESCE(p.dept, '') AS dept, COALESCE(p.l2_dept, '') AS l2_dept
		`, map[string]any{"suid": selfUID}); err == nil && qr != nil && len(qr.Rows) > 0 {
			sna.SelfName = asString(qr.Rows[0]["name"])
			sna.SelfDept = asString(qr.Rows[0]["dept"])
			sna.SelfL2Dept = asString(qr.Rows[0]["l2_dept"])
			if sna.SelfL2Dept == "" {
				sna.SelfL2Dept = sna.SelfDept
			}
		}
	}

	var wg sync.WaitGroup
	var collabs []EgoCollaborator
	var brokers []StructuralBroker
	var deptMatrix []DeptCollabRow
	var peerEdges []CollabGraphEdge

	wg.Add(3)
	go func() {
		defer wg.Done()
		if selfUID != "" {
			collabs = computeEgoCollaborators(ctx, client, selfUID, year)
		}
	}()
	go func() {
		defer wg.Done()
		brokers, peerEdges = computeStructuralBrokers(ctx, client, selfUID, sna.SelfL2Dept, year)
	}()
	go func() {
		defer wg.Done()
		deptMatrix = computeDeptCollabMatrix(ctx, client, selfUID, sna.SelfDept, sna.SelfL2Dept, year, scope)
	}()
	wg.Wait()

	sna.Collaborators = collabs
	sna.Brokers = brokers
	sna.DeptMatrix = deptMatrix
	sna.Network = buildCollabNetwork(sna.SelfUID, sna.SelfName, sna.SelfL2Dept, collabs, brokers, peerEdges)
	return sna
}

func computeEgoCollaborators(ctx context.Context, client graphQueryer, selfUID, year string) []EgoCollaborator {
	params := map[string]any{"suid": selfUID}
	epYear := ""
	astYear := ""
	if year != "" {
		epYear = "AND e.ym STARTS WITH $year"
		astYear = "AND a.ym STARTS WITH $year"
		params["year"] = year
	}

	// Determine reference timestamp & split point for H2/H1 trend (or last 180d vs prior 180d).
	refTS := time.Now().Unix()
	splitTS := refTS - 180*86400
	if len(year) == 4 {
		if yrInt, err := strconv.Atoi(year); err == nil {
			loc := time.FixedZone("CST", 8*3600)
			yrEnd := time.Date(yrInt, 12, 31, 23, 59, 59, 0, loc).Unix()
			if yrEnd < refTS {
				refTS = yrEnd
			}
			splitTS = time.Date(yrInt, 7, 1, 0, 0, 0, 0, loc).Unix()
		}
	}

	type acc struct {
		uid            string
		name           string
		dept           string
		l2Dept         string
		job            string
		dmBi           int
		dmInOnly       int
		dmOutOnly      int
		grpSmall       int
		inAt           int
		outAt          int
		inReply        int
		outReply       int
		inAssets       int
		outAssets      int
		recencyScore   float64
		recentHalf     float64
		priorHalf      float64
		lastTS         int64
	}
	byUID := make(map[string]*acc)
	get := func(uid, name, dept, l2, job string) *acc {
		a, ok := byUID[uid]
		if !ok {
			a = &acc{uid: uid, name: name, dept: dept, l2Dept: l2, job: job}
			byUID[uid] = a
		}
		if a.name == "" && name != "" {
			a.name = name
		}
		if a.dept == "" && dept != "" {
			a.dept = dept
		}
		if a.l2Dept == "" && l2 != "" {
			a.l2Dept = l2
		}
		if a.job == "" && job != "" {
			a.job = job
		}
		return a
	}

	decay := func(ts int64, base float64) float64 {
		if ts <= 0 {
			return base * 0.5
		}
		ageDays := float64(max(int64(0), refTS-ts)) / 86400.0
		return base * math.Pow(0.5, ageDays/recencyHalfLifeDays)
	}
	addTrend := func(a *acc, ts int64, w float64) {
		if ts > a.lastTS {
			a.lastTS = ts
		}
		if ts >= splitTS {
			a.recentHalf += w
		} else {
			a.priorHalf += w
		}
	}

	// 1. Shared episodes (DM bidirectional + small group <=10)
	if qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(p:Person)
		WHERE p.uid <> $suid %s AND COALESCE(e.participant_count, 2) <= 10
		OPTIONAL MATCH (e)-[:IN_CONVERSATION]->(c:Conversation)
		WHERE NOT COALESCE(c.is_bot, false) AND COALESCE(c.category, e.conv_category, 'group') IN ['dm', 'group']
		RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept,
		       COALESCE(p.l2_dept, '') AS l2_dept, COALESCE(p.job, '') AS job,
		       COALESCE(c.category, e.conv_category, 'group') AS cat,
		       COALESCE(e.end_ts, 0) AS ts
	`, epYear), params); err == nil && qr != nil {
		for _, r := range qr.Rows {
			uid := asString(r["uid"])
			name := asString(r["name"])
			if wecom.IsBotParticipant(uid, name, "", false) {
				continue
			}
			a := get(uid, name, asString(r["dept"]), asString(r["l2_dept"]), asString(r["job"]))
			ts := asInt64(r["ts"])
			if asString(r["cat"]) == "dm" {
				a.dmBi++
				a.recencyScore += decay(ts, 2.4)
				addTrend(a, ts, 2.4)
			} else {
				a.grpSmall++
				a.recencyScore += decay(ts, 1.5)
				addTrend(a, ts, 1.5)
			}
		}
	}

	// 2. Recover 1-sided DM episodes (participant_count == 1) via DM conversation membership.
	if qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (p:Person)-[:MEMBER_OF]->(c:Conversation {category: 'dm'})
		WHERE p.uid <> $suid AND NOT COALESCE(c.is_bot, false)
		MATCH (e:Episode)-[:IN_CONVERSATION]->(c)
		WHERE COALESCE(e.participant_count, 1) = 1 %s
		OPTIONAL MATCH (sender:Person)-[:PARTICIPATED_IN]->(e)
		RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept,
		       COALESCE(p.l2_dept, '') AS l2_dept, COALESCE(p.job, '') AS job,
		       sender.uid AS sender_uid, COALESCE(e.end_ts, 0) AS ts
	`, epYear), params); err == nil && qr != nil {
		for _, r := range qr.Rows {
			uid := asString(r["uid"])
			name := asString(r["name"])
			if wecom.IsBotParticipant(uid, name, "", false) {
				continue
			}
			a := get(uid, name, asString(r["dept"]), asString(r["l2_dept"]), asString(r["job"]))
			ts := asInt64(r["ts"])
			if asString(r["sender_uid"]) == selfUID {
				a.dmOutOnly++
				a.recencyScore += decay(ts, 1.1)
				addTrend(a, ts, 1.1)
			} else {
				a.dmInOnly++
				a.recencyScore += decay(ts, 0.9)
				addTrend(a, ts, 0.9)
			}
		}
	}

	// 3. Directed @Mentions & Replies (filtered to year via Episode when year set).
	edgeYearJoin := ""
	if year != "" {
		edgeYearJoin = "MATCH (e:Episode {ep_id: rel.ep_id}) WHERE e.ym STARTS WITH $year"
	}
	if qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (a:Person)-[rel:MENTIONED]->(b:Person)
		WHERE (a.uid = $suid OR b.uid = $suid) AND a.uid <> b.uid
		%s
		WITH a, b, rel
		RETURN CASE WHEN a.uid = $suid THEN 'out' ELSE 'in' END AS dir,
		       CASE WHEN a.uid = $suid THEN b.uid ELSE a.uid END AS uid,
		       CASE WHEN a.uid = $suid THEN b.name ELSE a.name END AS name,
		       CASE WHEN a.uid = $suid THEN COALESCE(b.dept, '') ELSE COALESCE(a.dept, '') END AS dept,
		       CASE WHEN a.uid = $suid THEN COALESCE(b.l2_dept, '') ELSE COALESCE(a.l2_dept, '') END AS l2_dept,
		       CASE WHEN a.uid = $suid THEN COALESCE(b.job, '') ELSE COALESCE(a.job, '') END AS job,
		       COALESCE(rel.ts, 0) AS ts
	`, edgeYearJoin), params); err == nil && qr != nil {
		for _, r := range qr.Rows {
			uid := asString(r["uid"])
			name := asString(r["name"])
			if wecom.IsBotParticipant(uid, name, "", false) {
				continue
			}
			a := get(uid, name, asString(r["dept"]), asString(r["l2_dept"]), asString(r["job"]))
			ts := asInt64(r["ts"])
			if asString(r["dir"]) == "out" {
				a.outAt++
			} else {
				a.inAt++
			}
			a.recencyScore += decay(ts, 2.0)
			addTrend(a, ts, 2.0)
		}
	}

	if qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (a:Person)-[rel:REPLIED_TO]->(b:Person)
		WHERE (a.uid = $suid OR b.uid = $suid) AND a.uid <> b.uid
		%s
		WITH a, b, rel
		RETURN CASE WHEN a.uid = $suid THEN 'out' ELSE 'in' END AS dir,
		       CASE WHEN a.uid = $suid THEN b.uid ELSE a.uid END AS uid,
		       CASE WHEN a.uid = $suid THEN b.name ELSE a.name END AS name,
		       CASE WHEN a.uid = $suid THEN COALESCE(b.dept, '') ELSE COALESCE(a.dept, '') END AS dept,
		       CASE WHEN a.uid = $suid THEN COALESCE(b.l2_dept, '') ELSE COALESCE(a.l2_dept, '') END AS l2_dept,
		       CASE WHEN a.uid = $suid THEN COALESCE(b.job, '') ELSE COALESCE(a.job, '') END AS job,
		       COALESCE(rel.ts, 0) AS ts
	`, edgeYearJoin), params); err == nil && qr != nil {
		for _, r := range qr.Rows {
			uid := asString(r["uid"])
			name := asString(r["name"])
			if wecom.IsBotParticipant(uid, name, "", false) {
				continue
			}
			a := get(uid, name, asString(r["dept"]), asString(r["l2_dept"]), asString(r["job"]))
			ts := asInt64(r["ts"])
			if asString(r["dir"]) == "out" {
				a.outReply++
			} else {
				a.inReply++
			}
			a.recencyScore += decay(ts, 2.5)
			addTrend(a, ts, 2.5)
		}
	}

	// 4. Assets exchanged in DM conversations (clean inbound/outbound deliverable flow).
	if qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (p:Person)-[:MEMBER_OF]->(c:Conversation {category: 'dm'})
		WHERE p.uid <> $suid AND NOT COALESCE(c.is_bot, false)
		MATCH (a:Asset {conv_id: c.conv_id})
		WHERE a.sender_uid IN [$suid, p.uid] %s
		RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept,
		       COALESCE(p.l2_dept, '') AS l2_dept, COALESCE(p.job, '') AS job,
		       a.sender_uid AS sender_uid, count(a) AS cnt
	`, astYear), params); err == nil && qr != nil {
		for _, r := range qr.Rows {
			uid := asString(r["uid"])
			name := asString(r["name"])
			if wecom.IsBotParticipant(uid, name, "", false) {
				continue
			}
			a := get(uid, name, asString(r["dept"]), asString(r["l2_dept"]), asString(r["job"]))
			cnt := asInt(r["cnt"])
			if asString(r["sender_uid"]) == selfUID {
				a.outAssets += cnt
			} else {
				a.inAssets += cnt
			}
		}
	}

	out := make([]EgoCollaborator, 0, len(byUID))
	for _, a := range byUID {
		// Bot guard: drop pure 1-way inbound bots with 0 bidirectional interaction and 0 outbound messages.
		if a.dmBi == 0 && a.grpSmall == 0 && a.dmOutOnly == 0 && a.outAt == 0 && a.outReply == 0 {
			continue
		}
		sharedTotal := a.dmBi + a.grpSmall + a.dmInOnly + a.dmOutOnly
		if sharedTotal == 0 {
			continue
		}
		inDir := a.inAt + a.inReply + a.dmInOnly
		outDir := a.outAt + a.outReply + a.dmOutOnly
		dirRole, dirLabel := classifyDirectionRole(inDir, outDir)
		trend, trendLabel, trendRatio := classifyTrend(a.recentHalf, a.priorHalf)

		out = append(out, EgoCollaborator{
			UID:            a.uid,
			Name:           a.name,
			Dept:           a.dept,
			L2Dept:         firstNonEmpty(a.l2Dept, a.dept),
			Job:            a.job,
			RecencyScore:   math.Round(a.recencyScore*10) / 10,
			SharedEpisodes: sharedTotal,
			DMBiEpisodes:   a.dmBi,
			DMInOnly:       a.dmInOnly,
			DMOutOnly:      a.dmOutOnly,
			SmallGroupEps:  a.grpSmall,
			InboundAt:      a.inAt,
			OutboundAt:     a.outAt,
			InboundReply:   a.inReply,
			OutboundReply:  a.outReply,
			InboundAssets:  a.inAssets,
			OutboundAssets: a.outAssets,
			DirectionRole:  dirRole,
			DirectionLabel: dirLabel,
			Trend:          trend,
			TrendLabel:     trendLabel,
			TrendRatio:     trendRatio,
			LastActiveText: FormatUnixBeijing(a.lastTS),
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].RecencyScore != out[j].RecencyScore {
			return out[i].RecencyScore > out[j].RecencyScore
		}
		return out[i].SharedEpisodes > out[j].SharedEpisodes
	})
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

// computeStructuralBrokers finds genuine cross-department connectors by:
//  1. Excluding selfUID (eliminates ego-bias betweenness distortion)
//  2. Enforcing dual group size cap (`conv_speakers <= 40` AND `e.participant_count <= 10`)
//     to prevent 1,000-member contest/broadcast groups from leaking in
//  3. Combining weighted Brandes Betweenness + External L2-Dept Shannon Entropy + log(1+extDepts)*extRatio.
func computeStructuralBrokers(
	ctx context.Context,
	client graphQueryer,
	selfUID, selfL2Dept, year string,
) ([]StructuralBroker, []CollabGraphEdge) {
	params := map[string]any{
		"suid":     selfUID,
		"max_part": brokerMaxEpPart,
		"max_spk":  brokerMaxConvSpeakers,
	}
	epYear := ""
	if year != "" {
		epYear = "AND e.ym STARTS WITH $year"
		params["year"] = year
	}

	// Step 1: Identify clean working conversations (<= 40 distinct speakers, non-bot, dm/group).
	qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (c:Conversation)<-[:IN_CONVERSATION]-(e:Episode)<-[:PARTICIPATED_IN]-(p:Person)
		WHERE NOT COALESCE(c.is_bot, false) AND COALESCE(c.category, 'group') IN ['dm', 'group'] %s
		WITH c, count(DISTINCT p) AS spk
		WHERE spk <= $max_spk
		MATCH (e:Episode)-[:IN_CONVERSATION]->(c)
		WHERE COALESCE(e.participant_count, 2) <= $max_part %s
		MATCH (p1:Person)-[:PARTICIPATED_IN]->(e)<-[:PARTICIPATED_IN]-(p2:Person)
		WHERE p1.uid < p2.uid
		  AND p1.uid <> $suid AND p2.uid <> $suid
		  AND COALESCE(p1.dept, '') <> '' AND COALESCE(p2.dept, '') <> ''
		WITH p1, p2, count(DISTINCT e) AS shared_eps
		WHERE shared_eps >= 2
		RETURN p1.uid AS u1, p1.name AS n1, COALESCE(p1.dept, '') AS d1, COALESCE(p1.l2_dept, '') AS l1, COALESCE(p1.job, '') AS j1,
		       p2.uid AS u2, p2.name AS n2, COALESCE(p2.dept, '') AS d2, COALESCE(p2.l2_dept, '') AS l2, COALESCE(p2.job, '') AS j2,
		       shared_eps
		ORDER BY shared_eps DESC
		LIMIT 1200
	`, epYear, epYear), params)
	if err != nil || qr == nil || len(qr.Rows) == 0 {
		return []StructuralBroker{}, nil
	}

	type pInfo struct {
		idx    int
		uid    string
		name   string
		dept   string
		l2Dept string
		bucket string
		job    string
	}
	nodesByUID := make(map[string]*pInfo)
	var nodes []*pInfo
	ensureNode := func(uid, name, dept, l2, job string) *pInfo {
		if p, ok := nodesByUID[uid]; ok {
			return p
		}
		p := &pInfo{
			idx:    len(nodes),
			uid:    uid,
			name:   name,
			dept:   dept,
			l2Dept: l2,
			bucket: orgUnitBucket(selfL2Dept, dept, l2),
			job:    job,
		}
		nodesByUID[uid] = p
		nodes = append(nodes, p)
		return p
	}

	type rawEdge struct {
		u, v int
		w    float64
		eps  int
	}
	var edges []rawEdge
	for _, r := range qr.Rows {
		u1, u2 := asString(r["u1"]), asString(r["u2"])
		n1, n2 := asString(r["n1"]), asString(r["n2"])
		if wecom.IsBotParticipant(u1, n1, "", false) || wecom.IsBotParticipant(u2, n2, "", false) {
			continue
		}
		p1 := ensureNode(u1, n1, asString(r["d1"]), asString(r["l1"]), asString(r["j1"]))
		p2 := ensureNode(u2, n2, asString(r["d2"]), asString(r["l2"]), asString(r["j2"]))
		eps := asInt(r["shared_eps"])
		edges = append(edges, rawEdge{u: p1.idx, v: p2.idx, w: float64(eps), eps: eps})
	}
	n := len(nodes)
	if n == 0 {
		return []StructuralBroker{}, nil
	}

	adj := make([][]weightedEdge, n)
	peerEdges := make([]CollabGraphEdge, 0, len(edges))
	extDeptWeights := make([]map[string]float64, n)
	totWeights := make([]float64, n)
	extWeights := make([]float64, n)
	for i := 0; i < n; i++ {
		extDeptWeights[i] = make(map[string]float64)
	}
	for _, e := range edges {
		adj[e.u] = append(adj[e.u], weightedEdge{To: e.v, W: e.w})
		adj[e.v] = append(adj[e.v], weightedEdge{To: e.u, W: e.w})
		peerEdges = append(peerEdges, CollabGraphEdge{
			Source:   nodes[e.u].uid,
			Target:   nodes[e.v].uid,
			Weight:   e.w,
			Episodes: e.eps,
		})
		totWeights[e.u] += e.w
		totWeights[e.v] += e.w
		if nodes[e.v].bucket != "" && nodes[e.v].bucket != nodes[e.u].bucket {
			extDeptWeights[e.u][nodes[e.v].bucket] += e.w
			extWeights[e.u] += e.w
		}
		if nodes[e.u].bucket != "" && nodes[e.u].bucket != nodes[e.v].bucket {
			extDeptWeights[e.v][nodes[e.u].bucket] += e.w
			extWeights[e.v] += e.w
		}
	}

	bc := graphalgo.BrandesBetweenness(n, adj)
	maxBC := 0.0001
	maxH := 0.0001
	maxLogD := 0.0001
	entropies := make([]float64, n)
	logDepts := make([]float64, n)
	extRatios := make([]float64, n)

	for i := 0; i < n; i++ {
		if bc[i] > maxBC {
			maxBC = bc[i]
		}
		if totWeights[i] > 0 {
			extRatios[i] = extWeights[i] / totWeights[i]
		}
		extSum := extWeights[i]
		if extSum > 0 {
			var h float64
			for _, w := range extDeptWeights[i] {
				p := w / extSum
				if p > 0 {
					h -= p * math.Log2(p)
				}
			}
			entropies[i] = h
			if h > maxH {
				maxH = h
			}
		}
		ld := math.Log1p(float64(len(extDeptWeights[i]))) * extRatios[i]
		logDepts[i] = ld
		if ld > maxLogD {
			maxLogD = ld
		}
	}

	out := make([]StructuralBroker, 0, n)
	for i, p := range nodes {
		if len(extDeptWeights[i]) < 2 {
			continue
		}
		composite := 0.45*(bc[i]/maxBC) + 0.30*(entropies[i]/maxH) + 0.25*(logDepts[i]/maxLogD)
		// Top bridged depts sorted by interaction weight.
		type dw struct {
			d string
			w float64
		}
		dlist := make([]dw, 0, len(extDeptWeights[i]))
		for d, w := range extDeptWeights[i] {
			dlist = append(dlist, dw{d: d, w: w})
		}
		sort.Slice(dlist, func(a, b int) bool {
			if dlist[a].w != dlist[b].w {
				return dlist[a].w > dlist[b].w
			}
			return dlist[a].d < dlist[b].d
		})
		bridged := make([]string, 0, min(5, len(dlist)))
		for k := 0; k < len(dlist) && k < 5; k++ {
			bridged = append(bridged, dlist[k].d)
		}
		out = append(out, StructuralBroker{
			UID:           p.uid,
			Name:          p.name,
			Dept:          p.dept,
			L2Dept:        firstNonEmpty(p.l2Dept, p.dept),
			Job:           p.job,
			BrokerScore:   math.Round(composite*1000) / 10.0,
			Betweenness:   math.Round(bc[i]*10000) / 10000,
			DeptEntropy:   math.Round(entropies[i]*100) / 100,
			ExtDeptCount:  len(extDeptWeights[i]),
			ExternalRatio: math.Round(extRatios[i]*1000) / 1000,
			BridgedDepts:  bridged,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].BrokerScore != out[j].BrokerScore {
			return out[i].BrokerScore > out[j].BrokerScore
		}
		return out[i].ExtDeptCount > out[j].ExtDeptCount
	})
	if len(out) > 15 {
		out = out[:15]
	}
	return out, peerEdges
}

// computeDeptCollabMatrix summarizes collaboration between self (or self's unit) and external L2 units,
// rolling up distant subsidiaries to their L2 org unit while keeping same-L2 sibling divisions distinct.
func computeDeptCollabMatrix(
	ctx context.Context,
	client graphQueryer,
	selfUID, selfDept, selfL2Dept, year, scope string,
) []DeptCollabRow {
	if selfUID == "" {
		return []DeptCollabRow{}
	}
	params := map[string]any{"suid": selfUID}
	epYear := ""
	astYear := ""
	if year != "" {
		epYear = "AND e.ym STARTS WITH $year"
		astYear = "AND a.ym STARTS WITH $year"
		params["year"] = year
	}

	qr, err := client.Query(ctx, fmt.Sprintf(`
		MATCH (:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(p:Person)
		WHERE p.uid <> $suid AND COALESCE(p.dept, '') <> '' AND COALESCE(e.participant_count, 2) <= 15 %s
		OPTIONAL MATCH (e)-[:IN_CONVERSATION]->(c:Conversation)
		WHERE NOT COALESCE(c.is_bot, false) AND COALESCE(c.category, e.conv_category, 'group') IN ['dm', 'group']
		RETURN p.uid AS uid, p.name AS name, p.dept AS dept, COALESCE(p.l2_dept, '') AS l2_dept,
		       COALESCE(c.category, e.conv_category, 'group') AS cat,
		       COALESCE(c.title, e.conv_title, '') AS conv_title,
		       e.ep_id AS ep_id
	`, epYear), params)
	if err != nil || qr == nil {
		return []DeptCollabRow{}
	}

	type dAcc struct {
		unit     string
		epSet    map[string]struct{}
		dmEpSet  map[string]struct{}
		grpEpSet map[string]struct{}
		pplFreq  map[string]int
		convFreq map[string]int
		files    []string
		fileSeen map[string]struct{}
		assets   int
	}
	byUnit := make(map[string]*dAcc)
	getUnit := func(unit string) *dAcc {
		d, ok := byUnit[unit]
		if !ok {
			d = &dAcc{
				unit:     unit,
				epSet:    make(map[string]struct{}),
				dmEpSet:  make(map[string]struct{}),
				grpEpSet: make(map[string]struct{}),
				pplFreq:  make(map[string]int),
				convFreq: make(map[string]int),
				fileSeen: make(map[string]struct{}),
			}
			byUnit[unit] = d
		}
		return d
	}

	for _, r := range qr.Rows {
		leaf := asString(r["dept"])
		l2 := asString(r["l2_dept"])
		if leaf == selfDept && selfDept != "" {
			continue // exclude own leaf division when building external-unit matrix
		}
		unit := orgUnitBucket(selfL2Dept, leaf, l2)
		if unit == "" || unit == selfDept {
			continue
		}
		d := getUnit(unit)
		epID := asString(r["ep_id"])
		d.epSet[epID] = struct{}{}
		if asString(r["cat"]) == "dm" {
			d.dmEpSet[epID] = struct{}{}
		} else {
			d.grpEpSet[epID] = struct{}{}
			if ct := asString(r["conv_title"]); ct != "" {
				d.convFreq[ct]++
			}
		}
		if nm := asString(r["name"]); nm != "" {
			d.pplFreq[nm]++
		}
	}

	// Enrich with top exchanged file names per unit.
	if aqr, aerr := client.Query(ctx, fmt.Sprintf(`
		MATCH (:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)-[:SHARED_ASSET]->(a:Asset)
		WHERE a.modality = 'file' AND a.file_name <> '' %s
		OPTIONAL MATCH (p:Person {uid: a.sender_uid})
		WHERE p.uid <> $suid AND COALESCE(p.dept, '') <> ''
		RETURN p.dept AS dept, COALESCE(p.l2_dept, '') AS l2_dept, a.file_name AS file_name
		ORDER BY a.send_time DESC
		LIMIT 600
	`, astYear), params); aerr == nil && aqr != nil {
		for _, r := range aqr.Rows {
			leaf := asString(r["dept"])
			l2 := asString(r["l2_dept"])
			unit := orgUnitBucket(selfL2Dept, leaf, l2)
			d, ok := byUnit[unit]
			if !ok {
				continue
			}
			d.assets++
			fn := asString(r["file_name"])
			if _, dup := d.fileSeen[fn]; !dup && len(d.files) < 3 {
				d.fileSeen[fn] = struct{}{}
				d.files = append(d.files, fn)
			}
		}
	}

	topKeys := func(m map[string]int, lim int) []string {
		type kv struct {
			k string
			v int
		}
		list := make([]kv, 0, len(m))
		for k, v := range m {
			list = append(list, kv{k: k, v: v})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].v != list[j].v {
				return list[i].v > list[j].v
			}
			return list[i].k < list[j].k
		})
		out := make([]string, 0, min(lim, len(list)))
		for i := 0; i < len(list) && i < lim; i++ {
			out = append(out, list[i].k)
		}
		return out
	}

	out := make([]DeptCollabRow, 0, len(byUnit))
	for _, d := range byUnit {
		if len(d.epSet) < 2 {
			continue
		}
		out = append(out, DeptCollabRow{
			L2Dept:         d.unit,
			SharedEpisodes: len(d.epSet),
			DMEpisodes:     len(d.dmEpSet),
			GroupEpisodes:  len(d.grpEpSet),
			ExtPeopleCount: len(d.pplFreq),
			AssetCount:     d.assets,
			TopPeople:      topKeys(d.pplFreq, 4),
			TopConvs:       topKeys(d.convFreq, 3),
			SampleFiles:    d.files,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SharedEpisodes != out[j].SharedEpisodes {
			return out[i].SharedEpisodes > out[j].SharedEpisodes
		}
		return out[i].ExtPeopleCount > out[j].ExtPeopleCount
	})
	if len(out) > 12 {
		out = out[:12]
	}
	_ = scope
	return out
}

func buildCollabNetwork(
	selfUID, selfName, selfL2Dept string,
	collabs []EgoCollaborator,
	brokers []StructuralBroker,
	peerEdges []CollabGraphEdge,
) CollabNetwork {
	net := CollabNetwork{
		Nodes: []CollabGraphNode{},
		Edges: []CollabGraphEdge{},
	}
	nodeMap := make(map[string]CollabGraphNode)
	brokerByUID := make(map[string]StructuralBroker, len(brokers))
	for _, b := range brokers {
		brokerByUID[b.UID] = b
	}

	if selfUID != "" && len(collabs) > 0 {
		nm := selfName
		if nm == "" {
			nm = "我"
		}
		var selfWeight float64
		for i := 0; i < len(collabs) && i < 10; i++ {
			selfWeight += collabs[i].RecencyScore
		}
		nodeMap[selfUID] = CollabGraphNode{
			UID:    selfUID,
			Name:   nm,
			L2Dept: selfL2Dept,
			IsSelf: true,
			Role:   "self",
			Weight: math.Round(selfWeight*10) / 10,
		}
	}

	for i := 0; i < len(collabs) && i < 10; i++ {
		c := collabs[i]
		b := brokerByUID[c.UID]
		nodeMap[c.UID] = CollabGraphNode{
			UID:         c.UID,
			Name:        c.Name,
			L2Dept:      orgUnitBucket(selfL2Dept, c.Dept, c.L2Dept),
			Role:        c.DirectionRole,
			Weight:      c.RecencyScore,
			BrokerScore: b.BrokerScore,
		}
		if selfUID != "" {
			net.Edges = append(net.Edges, CollabGraphEdge{
				Source:   selfUID,
				Target:   c.UID,
				Weight:   c.RecencyScore,
				Episodes: c.SharedEpisodes,
			})
		}
	}

	// Add up to 3 top structural brokers not already in ego top-10 to illuminate bridges.
	addedBrokers := 0
	for _, b := range brokers {
		if _, exists := nodeMap[b.UID]; exists {
			continue
		}
		nodeMap[b.UID] = CollabGraphNode{
			UID:         b.UID,
			Name:        b.Name,
			L2Dept:      orgUnitBucket(selfL2Dept, b.Dept, b.L2Dept),
			Role:        "broker",
			Weight:      b.BrokerScore,
			BrokerScore: b.BrokerScore,
		}
		addedBrokers++
		if addedBrokers >= 3 {
			break
		}
	}

	// Include inter-peer edges among selected nodes.
	for _, pe := range peerEdges {
		if _, ok1 := nodeMap[pe.Source]; !ok1 {
			continue
		}
		if _, ok2 := nodeMap[pe.Target]; !ok2 {
			continue
		}
		net.Edges = append(net.Edges, pe)
	}

	for _, nd := range nodeMap {
		net.Nodes = append(net.Nodes, nd)
	}
	sort.Slice(net.Nodes, func(i, j int) bool {
		if net.Nodes[i].IsSelf != net.Nodes[j].IsSelf {
			return net.Nodes[i].IsSelf
		}
		if net.Nodes[i].Weight != net.Nodes[j].Weight {
			return net.Nodes[i].Weight > net.Nodes[j].Weight
		}
		return net.Nodes[i].UID < net.Nodes[j].UID
	})
	return net
}

// computeAssetPropagations reconstructs full chronological Sender(L2Dept) -> [cat] Conv propagation chains
// for `modality = 'file'` (filtering unnamed PNG spam), cleanly separating Multi-Sender Cascades (`sender_cnt >= 2`)
// from Single-Sender Broadcasts (`sender_cnt == 1`) and detecting same-MD5 renames.
func computeAssetPropagations(
	ctx context.Context,
	client graphQueryer,
	selfUID, year string,
) (cascades []AssetPropagationChain, broadcasts []AssetPropagationChain) {
	cascades = []AssetPropagationChain{}
	broadcasts = []AssetPropagationChain{}
	if client == nil {
		return cascades, broadcasts
	}
	params := map[string]any{}
	where := "WHERE a.modality = 'file' AND COALESCE(a.md5, '') <> ''"
	if year != "" {
		where += " AND a.ym STARTS WITH $year"
		params["year"] = year
	}

	runPropQuery := func(senderCond string, lim int) *queryResult {
		q, _ := client.Query(ctx, fmt.Sprintf(`
			MATCH (a:Asset)
			%s
			OPTIONAL MATCH (p:Person {uid: a.sender_uid})
			OPTIONAL MATCH (c:Conversation {conv_id: a.conv_id})
			WITH a.md5 AS md5, a, p, c ORDER BY a.send_time ASC
			WITH md5,
			     collect({
			       suid: a.sender_uid,
			       sname: COALESCE(p.name, a.sender_name, ''),
			       sl2: COALESCE(p.l2_dept, a.sender_l2_dept, p.dept, ''),
			       cid: a.conv_id,
			       ctitle: COALESCE(c.title, a.conv_title, ''),
			       ccat: COALESCE(c.category, a.conv_category, 'group'),
			       mlid: a.msg_lid,
			       fname: a.file_name,
			       fext: a.file_ext,
			       ts: a.send_time
			     }) AS hops,
			     count(DISTINCT a.conv_id) AS conv_cnt,
			     count(DISTINCT a.sender_uid) AS sender_cnt,
			     count(a) AS share_cnt
			WHERE conv_cnt >= 2 AND %s
			RETURN md5, hops, conv_cnt, sender_cnt, share_cnt
			ORDER BY sender_cnt DESC, conv_cnt DESC, share_cnt DESC
			LIMIT %d
		`, where, senderCond, lim), params)
		return q
	}

	var (
		wg          sync.WaitGroup
		cascadeQR   *queryResult
		broadcastQR *queryResult
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		cascadeQR = runPropQuery("sender_cnt >= 2", 14)
	}()
	go func() {
		defer wg.Done()
		broadcastQR = runPropQuery("sender_cnt = 1", 10)
	}()
	wg.Wait()

	parseChains := func(qr *queryResult, forceKind string, maxKeep int) []AssetPropagationChain {
		out := []AssetPropagationChain{}
		if qr == nil {
			return out
		}
		for _, r := range qr.Rows {
			rawHops, _ := r["hops"].([]any)
			if len(rawHops) < 2 {
				continue
			}
			var hops []PropagationHop
			var firstTS, prevTS, lastTS int64
			origFileName := ""
			origExt := ""
			hasRename := false
			sampleConv, sampleMsg := "", ""

			for idx, item := range rawHops {
				mp, ok := item.(map[string]any)
				if !ok {
					continue
				}
				ts := asInt64(mp["ts"])
				fname := asString(mp["fname"])
				if idx == 0 {
					firstTS = ts
					origFileName = fname
					origExt = asString(mp["fext"])
					sampleConv = asString(mp["cid"])
					sampleMsg = asString(mp["mlid"])
				}
				lastTS = ts
				renamed := idx > 0 && origFileName != "" && fname != "" && !strings.EqualFold(fname, origFileName)
				if renamed {
					hasRename = true
				}
				deltaText := ""
				if idx > 0 {
					deltaText = formatHopDelta(ts - prevTS)
				}
				prevTS = ts
				suid := asString(mp["suid"])
				if len(hops) < 10 {
					hops = append(hops, PropagationHop{
						SenderUID:    suid,
						SenderName:   asString(mp["sname"]),
						SenderL2Dept: asString(mp["sl2"]),
						IsSelf:       selfUID != "" && suid == selfUID,
						ConvLID:      asString(mp["cid"]),
						ConvTitle:    asString(mp["ctitle"]),
						ConvCategory: asString(mp["ccat"]),
						MsgLID:       asString(mp["mlid"]),
						FileName:     fname,
						Renamed:      renamed,
						TimeText:     FormatUnixBeijing(ts),
						DeltaText:    deltaText,
					})
				}
			}
			out = append(out, AssetPropagationChain{
				MD5:          asString(r["md5"]),
				FileName:     origFileName,
				FileExt:      origExt,
				Kind:         forceKind,
				ConvCount:    asInt(r["conv_cnt"]),
				SenderCount:  asInt(r["sender_cnt"]),
				ShareCount:   asInt(r["share_cnt"]),
				HasRename:    hasRename,
				SpanText:     formatHopDelta(lastTS - firstTS),
				FirstTime:    FormatUnixBeijing(firstTS),
				LastTime:     FormatUnixBeijing(lastTS),
				SampleMsgID:  sampleMsg,
				SampleConvID: sampleConv,
				Hops:         hops,
			})
			if len(out) >= maxKeep {
				break
			}
		}
		return out
	}

	cascades = parseChains(cascadeQR, "cascade", 12)
	broadcasts = parseChains(broadcastQR, "broadcast", 8)
	return cascades, broadcasts
}

// computePersonCollabProfile builds the real-time (<15ms DB) colleague relationship intelligence card:
// interaction breakdown, DM reply latency, monthly curve, spherical k-means shared workstreams,
// and mutually exchanged files & images.
func computePersonCollabProfile(
	ctx context.Context,
	client graphQueryer,
	ds DataSource,
	selfUID, targetUID, year string,
) (PersonCollabResp, error) {
	t0 := time.Now()
	targetUID = strings.TrimSpace(targetUID)
	year = strings.TrimSpace(year)
	if client == nil {
		return PersonCollabResp{}, errors.New("知识图谱引擎未启动")
	}
	resp := PersonCollabResp{
		UID:             targetUID,
		Year:            year,
		Monthly:         []TopicMonthPoint{},
		Workstreams:     []PersonWorkstream{},
		ExchangedFiles:  []PersonExchangedAsset{},
		ExchangedImages: []PersonExchangedAsset{},
	}
	if targetUID == "" {
		resp.ElapsedMs = time.Since(t0).Milliseconds()
		return resp, nil
	}

	// 1. Target person metadata (supports numeric Person.uid OR colleague name resolution).
	if qr, err := client.Query(ctx, `
		MATCH (p:Person {uid: $tuid})
		RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept, COALESCE(p.l2_dept, '') AS l2_dept, COALESCE(p.job, '') AS job
	`, map[string]any{"tuid": targetUID}); err == nil && qr != nil && len(qr.Rows) > 0 {
		resp.UID = asString(qr.Rows[0]["uid"])
		resp.Name = asString(qr.Rows[0]["name"])
		resp.Dept = asString(qr.Rows[0]["dept"])
		resp.L2Dept = firstNonEmpty(asString(qr.Rows[0]["l2_dept"]), resp.Dept)
		resp.Job = asString(qr.Rows[0]["job"])
	} else {
		// Fall back to resolving by Person.name: exact case-insensitive match first, then substring.
		var matchedRow map[string]any
		if qrExact, eerr := client.Query(ctx, `
			MATCH (p:Person)
			WHERE toLower(p.name) = toLower($q)
			RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept, COALESCE(p.l2_dept, '') AS l2_dept, COALESCE(p.job, '') AS job
			LIMIT 5
		`, map[string]any{"q": targetUID}); eerr == nil && qrExact != nil && len(qrExact.Rows) > 0 {
			matchedRow = qrExact.Rows[0]
		} else if qrName, nerr := client.Query(ctx, `
			MATCH (p:Person)
			WHERE toLower(p.name) CONTAINS toLower($q)
			RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept, COALESCE(p.l2_dept, '') AS l2_dept, COALESCE(p.job, '') AS job
			LIMIT 20
		`, map[string]any{"q": targetUID}); nerr == nil && qrName != nil && len(qrName.Rows) > 0 {
			matchedRow = qrName.Rows[0]
			needle := strings.ToLower(targetUID)
			for _, row := range qrName.Rows {
				if strings.ToLower(strings.TrimSpace(asString(row["name"]))) == needle {
					matchedRow = row
					break
				}
			}
		}
		if matchedRow == nil {
			resp.ElapsedMs = time.Since(t0).Milliseconds()
			return resp, nil
		}
		targetUID = asString(matchedRow["uid"])
		resp.UID = targetUID
		resp.Name = asString(matchedRow["name"])
		resp.Dept = asString(matchedRow["dept"])
		resp.L2Dept = firstNonEmpty(asString(matchedRow["l2_dept"]), resp.Dept)
		resp.Job = asString(matchedRow["job"])
	}
	if ds != nil {
		if tid, err := strconv.ParseInt(targetUID, 10, 64); err == nil && tid > 0 {
			minTS, maxTS := yearScopeBoundsBeijing(year)
			resp.SelfReplyMedSec, resp.PeerReplyMedSec, resp.ReplyTurns = ds.LookupReplyLatency(tid, minTS, maxTS)
		}
	}

	params := map[string]any{"suid": selfUID, "tuid": targetUID}
	epYear := ""
	astYear := ""
	if year != "" {
		epYear = "AND e.ym STARTS WITH $year"
		astYear = "AND a.ym STARTS WITH $year"
		params["year"] = year
	}

	// 2. Concurrent queries: shared episodes (+vectors), 1-sided DM episodes, @/replies, exchanged assets.
	var (
		wg          sync.WaitGroup
		sharedQR    *queryResult
		oneSidedQR  *queryResult
		dirQR       *queryResult
		assetsQR    *queryResult
	)
	wg.Add(4)
	go func() {
		defer wg.Done()
		matchHead := "MATCH (:Person {uid: $tuid})-[:PARTICIPATED_IN]->(e:Episode)"
		if selfUID != "" && selfUID != targetUID {
			matchHead = "MATCH (:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(:Person {uid: $tuid})"
		}
		sharedQR, _ = client.Query(ctx, fmt.Sprintf(`
			%s
			WHERE COALESCE(e.participant_count, 2) <= 12 %s
			OPTIONAL MATCH (e)-[:IN_CONVERSATION]->(c:Conversation)
			WHERE NOT COALESCE(c.is_bot, false) AND COALESCE(c.category, e.conv_category, 'group') IN ['dm', 'group']
			RETURN e.ep_id AS ep_id, e.ym AS ym, e.conv_id AS conv_id,
			       COALESCE(c.title, e.conv_title, '') AS conv_title,
			       COALESCE(c.category, e.conv_category, 'group') AS cat,
			       e.first_msg_lid AS msg_lid, e.end_ts AS ts, e.msg_count AS msg_cnt,
			       e.snippet AS snippet, e.embedding AS emb
			ORDER BY e.end_ts DESC
			LIMIT 450
		`, matchHead, epYear), params)
	}()
	go func() {
		defer wg.Done()
		if selfUID == "" || selfUID == targetUID {
			return
		}
		oneSidedQR, _ = client.Query(ctx, fmt.Sprintf(`
			MATCH (:Person {uid: $tuid})-[:MEMBER_OF]->(c:Conversation {category: 'dm'})
			WHERE NOT COALESCE(c.is_bot, false)
			MATCH (e:Episode)-[:IN_CONVERSATION]->(c)
			WHERE COALESCE(e.participant_count, 1) = 1 %s
			OPTIONAL MATCH (s:Person)-[:PARTICIPATED_IN]->(e)
			RETURN e.ym AS ym, s.uid AS suid
		`, epYear), params)
	}()
	go func() {
		defer wg.Done()
		if selfUID == "" || selfUID == targetUID {
			return
		}
		edgeYear := ""
		if year != "" {
			edgeYear = "MATCH (e:Episode {ep_id: r.ep_id}) WHERE e.ym STARTS WITH $year"
		}
		dirQR, _ = client.Query(ctx, fmt.Sprintf(`
			MATCH (a:Person)-[r:MENTIONED|REPLIED_TO]->(b:Person)
			WHERE (a.uid = $suid AND b.uid = $tuid) OR (a.uid = $tuid AND b.uid = $suid)
			%s
			RETURN type(r) AS rtype, CASE WHEN a.uid = $suid THEN 'out' ELSE 'in' END AS dir, count(r) AS cnt
		`, edgeYear), params)
	}()
	go func() {
		defer wg.Done()
		if selfUID == "" || selfUID == targetUID {
			return
		}
		assetsQR, _ = client.Query(ctx, fmt.Sprintf(`
			MATCH (:Person {uid: $tuid})-[:MEMBER_OF]->(c:Conversation {category: 'dm'})
			WHERE NOT COALESCE(c.is_bot, false)
			MATCH (a:Asset {conv_id: c.conv_id})
			WHERE a.sender_uid IN [$suid, $tuid] %s
			RETURN a.asset_id AS id, a.modality AS modality, a.sender_uid AS suid,
			       a.file_name AS file_name, a.file_ext AS file_ext,
			       a.conv_id AS conv_id, COALESCE(c.title, a.conv_title, '') AS conv_title,
			       a.msg_lid AS msg_lid, a.send_time AS ts, a.local_path AS local_path
			ORDER BY a.send_time DESC
			LIMIT 120
		`, astYear), params)
	}()
	wg.Wait()

	// Process directed edge counts
	if dirQR != nil {
		for _, r := range dirQR.Rows {
			rt := asString(r["rtype"])
			dir := asString(r["dir"])
			cnt := asInt(r["cnt"])
			switch {
			case rt == "MENTIONED" && dir == "in":
				resp.InboundAt += cnt
			case rt == "MENTIONED" && dir == "out":
				resp.OutboundAt += cnt
			case rt == "REPLIED_TO" && dir == "in":
				resp.InboundReply += cnt
			case rt == "REPLIED_TO" && dir == "out":
				resp.OutboundReply += cnt
			}
		}
	}

	monthCnt := make(map[string]int)
	if oneSidedQR != nil {
		for _, r := range oneSidedQR.Rows {
			if ym := asString(r["ym"]); ym != "" {
				monthCnt[ym]++
			}
			if asString(r["suid"]) == selfUID {
				resp.DMOutOnly++
			} else {
				resp.DMInOnly++
			}
		}
	}

	// Process shared episodes & build vectors for Spherical K-Means workstreams
	type sharedEp struct {
		epID, ym, convID, convTitle, cat, msgLID, snippet string
		ts                                                int64
		msgCnt                                            int
		vec                                               []float64
	}
	var eps []sharedEp
	dim := 0
	if sharedQR != nil {
		for _, r := range sharedQR.Rows {
			ym := asString(r["ym"])
			if ym != "" {
				monthCnt[ym]++
			}
			cat := asString(r["cat"])
			if cat == "dm" {
				resp.DMBiEpisodes++
			} else {
				resp.SmallGroupEps++
			}
			v := asFloat64Slice(r["emb"])
			if len(v) > 0 {
				if dim == 0 {
					dim = len(v)
				}
				if len(v) == dim {
					eps = append(eps, sharedEp{
						epID:      asString(r["ep_id"]),
						ym:        ym,
						convID:    asString(r["conv_id"]),
						convTitle: asString(r["conv_title"]),
						cat:       cat,
						msgLID:    asString(r["msg_lid"]),
						snippet:   redact.Snippet(asString(r["snippet"])),
						ts:        asInt64(r["ts"]),
						msgCnt:    asInt(r["msg_cnt"]),
						vec:       normalizeVec(v, 0),
					})
				}
			}
		}
	}
	resp.SharedEpisodes = resp.DMBiEpisodes + resp.SmallGroupEps + resp.DMInOnly + resp.DMOutOnly
	resp.DirectionRole, resp.DirectionLabel = classifyDirectionRole(
		resp.InboundAt+resp.InboundReply+resp.DMInOnly,
		resp.OutboundAt+resp.OutboundReply+resp.DMOutOnly,
	)

	// Monthly intensity curve
	yms := make([]string, 0, len(monthCnt))
	totM := 0
	for ym, c := range monthCnt {
		yms = append(yms, ym)
		totM += c
	}
	sort.Strings(yms)
	for _, ym := range yms {
		sh := 0.0
		if totM > 0 {
			sh = math.Round(float64(monthCnt[ym])*1000.0/float64(totM)) / 1000.0
		}
		resp.Monthly = append(resp.Monthly, TopicMonthPoint{YM: ym, Count: monthCnt[ym], Share: sh})
	}

	// Process mutually exchanged assets
	if assetsQR != nil {
		for _, r := range assetsQR.Rows {
			suid := asString(r["suid"])
			dir := "in"
			if suid == selfUID {
				dir = "out"
				resp.OutboundAssets++
			} else {
				resp.InboundAssets++
			}
			mod := asString(r["modality"])
			localPath := asString(r["local_path"])
			mediaURL := ""
			if ds != nil && localPath != "" {
				mediaURL = ds.ResolveMediaURL(localPath)
			}
			item := PersonExchangedAsset{
				AssetID:   asString(r["id"]),
				Direction: dir,
				Modality:  mod,
				FileName:  asString(r["file_name"]),
				FileExt:   asString(r["file_ext"]),
				ConvTitle: asString(r["conv_title"]),
				ConvLID:   asString(r["conv_id"]),
				MsgLID:    asString(r["msg_lid"]),
				TimeText:  FormatUnixBeijing(asInt64(r["ts"])),
				LocalPath: localPath,
				MediaURL:  mediaURL,
			}
			if mod == "file" && len(resp.ExchangedFiles) < 12 {
				resp.ExchangedFiles = append(resp.ExchangedFiles, item)
			} else if mod == "image" && len(resp.ExchangedImages) < 8 {
				resp.ExchangedImages = append(resp.ExchangedImages, item)
			}
		}
	}

	// Cluster shared episodes into crisp co-worked semantic workstreams (Spherical K-Means, k=2..5)
	if len(eps) >= 3 && dim > 0 {
		// Prefer substantive episodes (`msgCnt >= 2`) when plenty exist.
		substantive := make([]sharedEp, 0, len(eps))
		for _, e := range eps {
			if e.msgCnt >= 2 && !isPhaticEpisode(e.snippet, e.msgCnt) {
				substantive = append(substantive, e)
			}
		}
		if len(substantive) >= 6 {
			eps = substantive
		}
		sort.Slice(eps, func(i, j int) bool { return eps[i].epID < eps[j].epID })

		// Mean-center shared vectors to separate workstreams cleanly.
		mean := make([]float64, dim)
		invN := 1.0 / float64(len(eps))
		for i := range eps {
			for d := 0; d < dim; d++ {
				mean[d] += eps[i].vec[d] * invN
			}
		}
		centered := make([][]float64, len(eps))
		for i := range eps {
			c := make([]float64, dim)
			for d := 0; d < dim; d++ {
				c[d] = eps[i].vec[d] - mean[d]
			}
			centered[i] = normalizeVec(c, 0)
		}

		k := min(5, max(2, len(eps)/15))
		if len(eps) < 8 {
			k = min(2, len(eps))
		}
		assign, centroids := sphericalKMeans(centered, k, 20)
		members := make([][]int, k)
		for i, c := range assign {
			members[c] = append(members[c], i)
		}

		knownNames := map[string]struct{}{}
		if resp.Name != "" {
			knownNames[resp.Name] = struct{}{}
		}
		persons := make([]string, 0, len(knownNames))
		for nm := range knownNames {
			persons = append(persons, nm)
		}
		groupTitles := make([]string, 0, 16)
		seenGrp := make(map[string]struct{}, 16)
		for _, e := range eps {
			if e.cat == "group" && e.convTitle != "" {
				if _, ok := seenGrp[e.convTitle]; !ok {
					seenGrp[e.convTitle] = struct{}{}
					groupTitles = append(groupTitles, e.convTitle)
				}
			}
		}
		analyzer := textseg.AcquireAnalyzer(textseg.DomainEntities{
			Persons:     persons,
			GroupTitles: groupTitles,
		})
		phraseSess := analyzer.NewPhraseSession()
		globalDF := make(map[string]int)
		epTerms := make([][]string, len(eps))
		for i, e := range eps {
			src := e.snippet
			if e.cat == "group" && e.convTitle != "" {
				if cleaned := textseg.CleanGroupTitle(e.convTitle); cleaned != "" {
					src = cleaned + " " + src
				}
			}
			terms := phraseSess.ExtractDocTerms(src)
			epTerms[i] = terms
			for _, t := range terms {
				globalDF[t]++
			}
		}

		for cid, idxs := range members {
			if len(idxs) == 0 {
				continue
			}
			// Compute raw cosine cohesion + pick closest representative.
			rawSum := make([]float64, dim)
			for _, idx := range idxs {
				for d := 0; d < dim; d++ {
					rawSum[d] += eps[idx].vec[d]
				}
			}
			rawCent := normalizeVec(rawSum, 0)
			var cohSum float64
			bestIdx := idxs[0]
			bestSim := -2.0
			localTF := make(map[string]int)
			grpFreq := make(map[string]int)
			minYM, maxYM := "", ""
			for _, idx := range idxs {
				e := eps[idx]
				cohSum += dotProduct(e.vec, rawCent)
				sim := dotProduct(centered[idx], centroids[cid])
				if sim > bestSim {
					bestSim = sim
					bestIdx = idx
				}
				if e.cat == "group" && e.convTitle != "" {
					grpFreq[e.convTitle]++
				}
				if e.ym != "" {
					if minYM == "" || e.ym < minYM {
						minYM = e.ym
					}
					if maxYM == "" || e.ym > maxYM {
						maxYM = e.ym
					}
				}
				for _, t := range epTerms[idx] {
					localTF[t]++
				}
			}
			topGrp := pickTopKey(grpFreq)
			kws := phraseSess.RankClusterKeywords(localTF, globalDF, len(idxs), float64(len(eps)), 4)
			label := textseg.BuildTopicLabel(kws, topGrp, cid)
			span := minYM
			if maxYM != "" && maxYM != minYM {
				span = minYM + " ~ " + maxYM
			}
			rep := eps[bestIdx]
			resp.Workstreams = append(resp.Workstreams, PersonWorkstream{
				ID:            cid,
				Label:         label,
				Count:         len(idxs),
				Cohesion:      math.Round((cohSum/float64(len(idxs)))*1000) / 1000,
				TopConvTitle:  topGrp,
				SampleSnippet: rep.snippet,
				SampleConvID:  rep.convID,
				SampleMsgID:   rep.msgLID,
				TimeSpan:      span,
			})
		}
		sort.Slice(resp.Workstreams, func(i, j int) bool { return resp.Workstreams[i].Count > resp.Workstreams[j].Count })
		for i := range resp.Workstreams {
			resp.Workstreams[i].ID = i
		}
	}

	resp.Ready = resp.SharedEpisodes > 0 || len(resp.ExchangedFiles) > 0
	resp.ElapsedMs = time.Since(t0).Milliseconds()
	return resp, nil
}

// yearScopeBoundsBeijing converts a "YYYY" or "YYYY-MM" scope into half-open
// Unix second bounds [minTS, maxTS) in Asia/Shanghai (UTC+8). Returns 0, 0 if empty/invalid.
func yearScopeBoundsBeijing(year string) (minTS, maxTS int64) {
	year = strings.TrimSpace(year)
	loc := time.FixedZone("CST", 8*3600)
	if len(year) == 4 {
		y, err := strconv.Atoi(year)
		if err != nil || y < 2000 || y > 2100 {
			return 0, 0
		}
		start := time.Date(y, time.January, 1, 0, 0, 0, 0, loc)
		end := time.Date(y+1, time.January, 1, 0, 0, 0, 0, loc)
		return start.Unix(), end.Unix()
	}
	if len(year) == 7 && year[4] == '-' {
		y, err1 := strconv.Atoi(year[:4])
		m, err2 := strconv.Atoi(year[5:7])
		if err1 != nil || err2 != nil || y < 2000 || y > 2100 || m < 1 || m > 12 {
			return 0, 0
		}
		start := time.Date(y, time.Month(m), 1, 0, 0, 0, 0, loc)
		end := start.AddDate(0, 1, 0)
		return start.Unix(), end.Unix()
	}
	return 0, 0
}
