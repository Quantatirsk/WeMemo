package session

import (
	"context"
	"strings"
	"time"

	"wememo/internal/glimmer"
	"wememo/internal/kg"
)

func (c *Controller) cancelGlimmerEnrich() {
	if c == nil {
		return
	}
	c.glimmerMu.Lock()
	cancel := c.glimmerCancel
	c.glimmerCancel = nil
	c.glimmerMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *Controller) startGlimmerEnrich() (context.Context, context.CancelFunc) {
	c.glimmerMu.Lock()
	prev := c.glimmerCancel
	bgCtx, bgCancel := context.WithTimeout(context.Background(), 45*time.Second)
	c.glimmerCancel = bgCancel
	c.glimmerMu.Unlock()
	if prev != nil {
		prev()
	}
	return bgCtx, bgCancel
}

func normalizeGlimmerScope(scope string) (normScope, kgYear string) {
	normScope = strings.ToLower(strings.TrimSpace(scope))
	if normScope == "" {
		normScope = "all"
	}
	if normScope != "all" {
		kgYear = normScope
	}
	return normScope, kgYear
}

// GetGlimmerArchive builds the unified 拾光 v5 Archive for scope ("all" or "YYYY").
// Fast path: returns full L3/L2 immediately when KG intelligence is cached or finishes within ~2.4s;
// otherwise returns the instant L1 BaseStore archive immediately and pushes the semantically enriched
// archive asynchronously via OnGlimmerEnriched once ready.
func (c *Controller) GetGlimmerArchive(ctx context.Context, scope string, forceRefresh bool) glimmer.Archive {
	if c == nil || c.eng == nil {
		return glimmer.Archive{Version: glimmer.ArchiveVersion, HasData: false, Scope: "all"}
	}
	base, err := c.eng.GetGlimmerBase(forceRefresh)
	if err != nil || base == nil {
		return glimmer.Archive{
			Version: glimmer.ArchiveVersion,
			HasData: false,
			Scope:   "all",
			Capability: glimmer.Capability{
				Level:   glimmer.SourceBase,
				KGState: "disabled",
				Note:    "尚未检测到本地聊天数据库",
			},
		}
	}

	normScope, kgYear := normalizeGlimmerScope(scope)

	kgMgr := c.KG()
	if kgMgr == nil {
		return glimmer.AssembleArchive(base, normScope, nil, time.Now())
	}

	if forceRefresh {
		kgMgr.InvalidateProbeCache()
	}
	kgState, embOnline := kgMgr.ProbeEmbeddingFast(ctx)
	if kgState != "ready" {
		enrich := &glimmer.KGEnrichment{
			Capability: glimmer.Capability{
				Level:           glimmer.SourceBase,
				KGState:         kgState,
				EmbeddingOnline: false,
				Note:            "知识图谱尚未启用或正在初始化，当前使用本地 SQLite 引擎（含词法议题与词典原型近似）",
			},
		}
		return glimmer.AssembleArchive(base, normScope, enrich, time.Now())
	}

	// Cancel any superseded background enrichment before launching the new scope job.
	bgCtx, bgCancel := c.startGlimmerEnrich()
	type kgResult struct {
		resp kg.IntelligenceResp
		err  error
	}
	ch := make(chan kgResult, 1)
	go func() {
		r, kerr := kgMgr.Intelligence(bgCtx, kgYear, "ego", forceRefresh)
		ch <- kgResult{resp: r, err: kerr}
	}()

	waitBudget := 2400 * time.Millisecond
	if forceRefresh {
		waitBudget = 30 * time.Second
	}

	select {
	case res := <-ch:
		bgCancel()
		if res.err != nil || !res.resp.Ready {
			return glimmer.AssembleArchive(base, normScope, &glimmer.KGEnrichment{
				Capability: glimmer.Capability{
					Level:           glimmer.SourceBase,
					KGState:         kgState,
					EmbeddingOnline: embOnline,
					Note:            "知识图谱暂无可用向量数据，请先执行一次增量同步；当前使用基础统计引擎",
				},
			}, time.Now())
		}
		return glimmer.AssembleArchive(base, normScope, adaptKGIntelligence(res.resp, kgState, embOnline), time.Now())

	case <-time.After(waitBudget):
		// Fast-return base archive now; push semantic archive once KG finishes unless superseded.
		cb := c.onGlimmerEnriched
		go func() {
			defer bgCancel()
			res := <-ch
			if cb == nil || bgCtx.Err() != nil || res.err != nil || !res.resp.Ready {
				return
			}
			enriched := glimmer.AssembleArchive(base, normScope, adaptKGIntelligence(res.resp, kgState, embOnline), time.Now())
			cb(enriched)
		}()
		return glimmer.AssembleArchive(base, normScope, &glimmer.KGEnrichment{
			Capability: glimmer.Capability{
				Level:           glimmer.SourceBase,
				KGState:         kgState,
				EmbeddingOnline: embOnline,
				Note:            "语义与图谱引擎正在后台计算，完成后将自动无感补全",
			},
		}, time.Now())

	case <-ctx.Done():
		bgCancel()
		return glimmer.AssembleArchive(base, normScope, nil, time.Now())
	}
}

func adaptKGIntelligence(intel kg.IntelligenceResp, kgState string, embOnline bool) *glimmer.KGEnrichment {
	level := glimmer.SourceGraph
	note := "向量服务离线，正在使用 RelateDB 已存向量与本地锚点缓存进行图谱分析（实时自由检索降级为全文）"
	if embOnline {
		level = glimmer.SourceSemantic
		note = "RelateDB 图谱与多模态向量服务全部在线"
	}

	out := &glimmer.KGEnrichment{
		Capability: glimmer.Capability{
			Level:           level,
			KGState:         kgState,
			EmbeddingOnline: embOnline,
			KGEpisodes:      intel.TotalEpisodes,
			Note:            note,
		},
		TopicMonths:     intel.Months,
		MonthDrift:      make(map[string]float64, len(intel.Drifts)),
		CollabDirection: make(map[string]string, len(intel.SNA.Collaborators)),
		CollabTrend:     make(map[string]string, len(intel.SNA.Collaborators)),
	}

	for _, d := range intel.Drifts {
		if d.ToYM != "" {
			out.MonthDrift[d.ToYM] = d.DriftPct
		}
	}

	// Topics + cross-modal docs/images
	out.Topics = make([]glimmer.Topic, 0, len(intel.Topics))
	for _, t := range intel.Topics {
		monthly := make([]float64, len(intel.Months))
		mMap := make(map[string]int, len(t.Monthly))
		for _, mp := range t.Monthly {
			mMap[mp.YM] = mp.Count
		}
		for i, ym := range intel.Months {
			monthly[i] = float64(mMap[ym])
		}
		drivers := make([]string, 0, len(t.Drivers))
		for _, dr := range t.Drivers {
			if dr.Name != "" {
				drivers = append(drivers, dr.Name)
			}
		}
		docs := make([]glimmer.DocRef, 0, len(t.TopDocs))
		for _, d := range t.TopDocs {
			docs = append(docs, glimmer.DocRef{
				Name:      d.FileName,
				ConvTitle: d.ConvTitle,
				ConvLID:   d.ConvLID,
				MsgLID:    d.MsgLID,
				Time:      d.TimeText,
				Sender:    d.SenderName,
				Score:     d.Score,
				LocalPath: d.LocalPath,
			})
		}
		imgs := make([]glimmer.ImageRef, 0, len(t.TopImages))
		for _, im := range t.TopImages {
			imgs = append(imgs, glimmer.ImageRef{
				MediaURL:  im.MediaURL,
				ConvTitle: im.ConvTitle,
				ConvLID:   im.ConvLID,
				MsgLID:    im.MsgLID,
				Time:      im.TimeText,
				Sender:    im.SenderName,
			})
		}
		out.Topics = append(out.Topics, glimmer.Topic{
			ID:            t.ID,
			Label:         t.Label,
			Keywords:      t.Keywords,
			Monthly:       monthly,
			Total:         float64(t.Count),
			Share:         t.Share,
			PeakYM:        t.PeakMonth,
			TopConv:       t.TopConvTitle,
			Drivers:       drivers,
			Docs:          docs,
			Images:        imgs,
			Sample:        t.SampleSnippet,
			SampleConvLID: t.SampleConvID,
			SampleMsgLID:  t.SampleMsgID,
		})
	}

	// Archetypes (multi-year + monthly + examples)
	axisKeys := []string{"investigation", "decision", "delivery", "liaison", "knowledge", "urgent"}
	out.ArchetypesReady = intel.ArchetypesAvailable && len(intel.Archetypes) == 6
	out.ArchetypesNote = intel.ArchetypesNote
	if out.ArchetypesReady {
		if len(intel.ArchetypeYearly) > 0 {
			for _, yp := range intel.ArchetypeYearly {
				vals := make([]float64, 6)
				for i, k := range axisKeys {
					vals[i] = yp.Scores[k]
				}
				out.ArchetypeYears = append(out.ArchetypeYears, glimmer.ArchYear{
					Year:     yp.Year,
					Values:   vals,
					Dominant: yp.DominantKey,
					Samples:  yp.Total,
				})
			}
		} else {
			vals := make([]float64, 6)
			domKey := ""
			domScore := -1.0
			scByKey := make(map[string]float64, 6)
			for _, a := range intel.Archetypes {
				scByKey[a.Key] = a.Score
				if a.Score > domScore {
					domScore = a.Score
					domKey = a.Key
				}
			}
			for i, k := range axisKeys {
				vals[i] = scByKey[k]
			}
			yrLabel := intel.Year
			if yrLabel == "" {
				yrLabel = "all"
			}
			out.ArchetypeYears = []glimmer.ArchYear{{
				Year:     yrLabel,
				Values:   vals,
				Dominant: domKey,
				Samples:  intel.AnalyzedEpisodes,
			}}
		}
		for _, mp := range intel.ArchetypeMonthly {
			shares := make([]float64, 6)
			for i, k := range axisKeys {
				shares[i] = mp.Shares[k]
			}
			out.ArchetypeMonthly = append(out.ArchetypeMonthly, glimmer.ArchMonth{
				YM:       mp.YM,
				Dominant: mp.DominantKey,
				Shares:   shares,
			})
		}
		for _, a := range intel.Archetypes {
			if len(a.TopEpisodes) > 0 {
				ep := a.TopEpisodes[0]
				out.ArchetypeEx = append(out.ArchetypeEx, glimmer.ArchExample{
					Axis:      a.Key,
					Snippet:   ep.Snippet,
					ConvTitle: ep.ConvTitle,
					ConvLID:   ep.ConvLID,
					MsgLID:    ep.MsgLID,
					Time:      ep.TimeText,
				})
			}
		}
	}

	// Visual taxonomy
	out.VisualReady = intel.Assets.VisualAvailable && len(intel.Assets.VisualTaxonomy) > 0
	out.VisualNote = intel.Assets.VisualNote
	out.VisualTotal = intel.Assets.TotalImages
	out.VisualClassified = intel.Assets.ClassifiedImages
	for _, vb := range intel.Assets.VisualTaxonomy {
		samples := make([]glimmer.ImageRef, 0, len(vb.Samples))
		for _, sm := range vb.Samples {
			samples = append(samples, glimmer.ImageRef{
				MediaURL:  sm.MediaURL,
				ConvTitle: sm.ConvTitle,
				ConvLID:   sm.ConvLID,
				MsgLID:    sm.MsgLID,
				Time:      sm.TimeText,
				Sender:    sm.SenderName,
			})
		}
		out.VisualBuckets = append(out.VisualBuckets, glimmer.VisualBucket{
			Key:     vb.Key,
			Label:   vb.Label,
			Count:   vb.Count,
			Share:   vb.Share,
			Samples: samples,
		})
	}

	// Semantic Lineages
	for _, sl := range intel.Assets.SemanticLineages {
		vers := make([]glimmer.LineageVersion, 0, len(sl.Files))
		for _, f := range sl.Files {
			vers = append(vers, glimmer.LineageVersion{
				Name:      f.FileName,
				Time:      f.TimeText,
				Sender:    f.SenderName,
				ConvTitle: f.ConvTitle,
				ConvLID:   f.ConvLID,
				MsgLID:    f.MsgLID,
			})
		}
		out.Lineages = append(out.Lineages, glimmer.Lineage{
			Title:       sl.Title,
			Kind:        sl.MatchKind,
			CrossFormat: sl.HasCrossFormat,
			Versions:    vers,
		})
	}

	// Document Resonance
	for _, dr := range intel.Assets.DocResonances {
		out.Resonance = append(out.Resonance, glimmer.DocHeat{
			Name:      dr.FileName,
			Sender:    dr.SenderName,
			ConvTitle: dr.ConvTitle,
			ConvLID:   dr.ConvLID,
			MsgLID:    dr.MsgLID,
			Time:      dr.TimeText,
			Score:     dr.MaxScore,
			Replies:   dr.EpisodeCount,
			Convs:     dr.ConvCount,
			Tier:      dr.Tier,
		})
	}

	// Cascades + Broadcasts
	for _, list := range [][]kg.AssetPropagationChain{intel.Assets.Cascades, intel.Assets.Broadcasts} {
		for _, ch := range list {
			hops := make([]glimmer.CascadeHop, 0, len(ch.Hops))
			for _, h := range ch.Hops {
				hops = append(hops, glimmer.CascadeHop{
					Sender:    h.SenderName,
					Dept:      h.SenderL2Dept,
					IsSelf:    h.IsSelf,
					ConvTitle: h.ConvTitle,
					ConvLID:   h.ConvLID,
					MsgLID:    h.MsgLID,
					Time:      h.TimeText,
					Renamed:   h.Renamed,
				})
			}
			out.Cascades = append(out.Cascades, glimmer.Cascade{
				Name:    ch.FileName,
				Kind:    ch.Kind,
				Convs:   ch.ConvCount,
				Senders: ch.SenderCount,
				Span:    ch.SpanText,
				Hops:    hops,
			})
		}
	}

	// SNA: Collaborators enrichment, Brokers, Network, DeptMatrix
	for _, c := range intel.SNA.Collaborators {
		out.CollabDirection[c.UID] = c.DirectionLabel
		out.CollabTrend[c.UID] = c.Trend
	}
	for _, b := range intel.SNA.Brokers {
		dept := b.L2Dept
		if dept == "" {
			dept = b.Dept
		}
		out.Brokers = append(out.Brokers, glimmer.Broker{
			UID:     b.UID,
			Name:    b.Name,
			Dept:    dept,
			Score:   b.BrokerScore,
			Bridged: b.BridgedDepts,
		})
	}
	for _, nd := range intel.SNA.Network.Nodes {
		out.NetNodes = append(out.NetNodes, glimmer.NetNode{
			UID:    nd.UID,
			Name:   nd.Name,
			Dept:   nd.L2Dept,
			Weight: nd.Weight,
			Role:   nd.Role,
			IsSelf: nd.IsSelf,
		})
	}
	for _, ed := range intel.SNA.Network.Edges {
		out.NetEdges = append(out.NetEdges, glimmer.NetEdge{
			Source: ed.Source,
			Target: ed.Target,
			Weight: ed.Weight,
		})
	}
	totDeptEps := 0
	for _, dm := range intel.SNA.DeptMatrix {
		totDeptEps += dm.SharedEpisodes
	}
	for _, dm := range intel.SNA.DeptMatrix {
		sh := 0.0
		if totDeptEps > 0 {
			sh = float64(dm.SharedEpisodes) / float64(totDeptEps)
		}
		out.DeptMatrix = append(out.DeptMatrix, glimmer.DeptRow{
			Dept:      dm.L2Dept,
			Messages:  dm.SharedEpisodes,
			People:    dm.ExtPeopleCount,
			Share:     sh,
			TopPeople: dm.TopPeople,
		})
	}
	return out
}
