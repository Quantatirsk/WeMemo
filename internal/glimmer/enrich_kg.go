package glimmer

import (
	"wememo/internal/kg"
	"wememo/internal/wecom"
)

// EnrichmentFromKG projects a knowledge graph IntelligenceResp onto Glimmer's L2/L3 archive enrichment seam.
func EnrichmentFromKG(intel kg.IntelligenceResp, kgState string, embOnline bool) *KGEnrichment {
	level := SourceGraph
	note := "向量推理离线，正在使用 RelateDB 已存向量与本地锚点缓存进行图谱分析（实时自由检索降级为全文）"
	if embOnline {
		level = SourceSemantic
		note = "RelateDB 图谱与多模态向量推理全部在线"
	}

	out := &KGEnrichment{
		Capability: Capability{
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

	out.Topics = make([]Topic, 0, len(intel.Topics))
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
		docs := make([]DocRef, 0, len(t.TopDocs))
		for _, d := range t.TopDocs {
			docs = append(docs, DocRef{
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
		imgs := make([]ImageRef, 0, len(t.TopImages))
		for _, im := range t.TopImages {
			imgs = append(imgs, ImageRef{
				MediaURL:  im.MediaURL,
				ConvTitle: im.ConvTitle,
				ConvLID:   im.ConvLID,
				MsgLID:    im.MsgLID,
				Time:      im.TimeText,
				Sender:    im.SenderName,
			})
		}
		out.Topics = append(out.Topics, Topic{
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

	axisKeys := wecom.ArchetypeAxisKeys
	out.ArchetypesReady = intel.ArchetypesAvailable && len(intel.Archetypes) == len(axisKeys)
	out.ArchetypesNote = intel.ArchetypesNote
	if out.ArchetypesReady {
		if len(intel.ArchetypeYearly) > 0 {
			for _, yp := range intel.ArchetypeYearly {
				vals := make([]float64, len(axisKeys))
				for i, k := range axisKeys {
					vals[i] = yp.Scores[k]
				}
				out.ArchetypeYears = append(out.ArchetypeYears, ArchYear{
					Year:     yp.Year,
					Values:   vals,
					Dominant: yp.DominantKey,
					Samples:  yp.Total,
				})
			}
		} else {
			vals := make([]float64, len(axisKeys))
			domKey := ""
			domScore := -1.0
			scByKey := make(map[string]float64, len(axisKeys))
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
			out.ArchetypeYears = []ArchYear{{
				Year:     yrLabel,
				Values:   vals,
				Dominant: domKey,
				Samples:  intel.AnalyzedEpisodes,
			}}
		}
		for _, mp := range intel.ArchetypeMonthly {
			shares := make([]float64, len(axisKeys))
			for i, k := range axisKeys {
				shares[i] = mp.Shares[k]
			}
			out.ArchetypeMonthly = append(out.ArchetypeMonthly, ArchMonth{
				YM:       mp.YM,
				Dominant: mp.DominantKey,
				Shares:   shares,
			})
		}
		for _, a := range intel.Archetypes {
			if len(a.TopEpisodes) > 0 {
				ep := a.TopEpisodes[0]
				out.ArchetypeEx = append(out.ArchetypeEx, ArchExample{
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

	out.VisualReady = intel.Assets.VisualAvailable && len(intel.Assets.VisualTaxonomy) > 0
	out.VisualNote = intel.Assets.VisualNote
	out.VisualTotal = intel.Assets.TotalImages
	out.VisualClassified = intel.Assets.ClassifiedImages
	for _, vb := range intel.Assets.VisualTaxonomy {
		samples := make([]ImageRef, 0, len(vb.Samples))
		for _, sm := range vb.Samples {
			samples = append(samples, ImageRef{
				MediaURL:  sm.MediaURL,
				ConvTitle: sm.ConvTitle,
				ConvLID:   sm.ConvLID,
				MsgLID:    sm.MsgLID,
				Time:      sm.TimeText,
				Sender:    sm.SenderName,
			})
		}
		out.VisualBuckets = append(out.VisualBuckets, VisualBucket{
			Key:     vb.Key,
			Label:   vb.Label,
			Count:   vb.Count,
			Share:   vb.Share,
			Samples: samples,
		})
	}

	for _, sl := range intel.Assets.SemanticLineages {
		vers := make([]LineageVersion, 0, len(sl.Files))
		for _, f := range sl.Files {
			vers = append(vers, LineageVersion{
				Name:      f.FileName,
				Time:      f.TimeText,
				Sender:    f.SenderName,
				ConvTitle: f.ConvTitle,
				ConvLID:   f.ConvLID,
				MsgLID:    f.MsgLID,
			})
		}
		out.Lineages = append(out.Lineages, Lineage{
			Title:       sl.Title,
			Kind:        sl.MatchKind,
			CrossFormat: sl.HasCrossFormat,
			Versions:    vers,
		})
	}

	for _, dr := range intel.Assets.DocResonances {
		out.Resonance = append(out.Resonance, DocHeat{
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

	for _, list := range [][]kg.AssetPropagationChain{intel.Assets.Cascades, intel.Assets.Broadcasts} {
		for _, ch := range list {
			hops := make([]CascadeHop, 0, len(ch.Hops))
			for _, h := range ch.Hops {
				hops = append(hops, CascadeHop{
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
			out.Cascades = append(out.Cascades, Cascade{
				Name:    ch.FileName,
				Kind:    ch.Kind,
				Convs:   ch.ConvCount,
				Senders: ch.SenderCount,
				Span:    ch.SpanText,
				Hops:    hops,
			})
		}
	}

	for _, c := range intel.SNA.Collaborators {
		out.CollabDirection[c.UID] = c.DirectionLabel
		out.CollabTrend[c.UID] = c.Trend
	}
	for _, b := range intel.SNA.Brokers {
		dept := b.L2Dept
		if dept == "" {
			dept = b.Dept
		}
		out.Brokers = append(out.Brokers, Broker{
			UID:     b.UID,
			Name:    b.Name,
			Dept:    dept,
			Score:   b.BrokerScore,
			Bridged: b.BridgedDepts,
		})
	}
	for _, nd := range intel.SNA.Network.Nodes {
		out.NetNodes = append(out.NetNodes, NetNode{
			UID:    nd.UID,
			Name:   nd.Name,
			Dept:   nd.L2Dept,
			Weight: nd.Weight,
			Role:   nd.Role,
			IsSelf: nd.IsSelf,
		})
	}
	for _, ed := range intel.SNA.Network.Edges {
		out.NetEdges = append(out.NetEdges, NetEdge{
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
		out.DeptMatrix = append(out.DeptMatrix, DeptRow{
			Dept:      dm.L2Dept,
			Messages:  dm.SharedEpisodes,
			People:    dm.ExtPeopleCount,
			Share:     sh,
			TopPeople: dm.TopPeople,
		})
	}
	return out
}
