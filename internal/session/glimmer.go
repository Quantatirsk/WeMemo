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
		return glimmer.AssembleArchive(base, normScope, &glimmer.KGEnrichment{
			Capability: glimmer.Capability{
				Level:           glimmer.SourceBase,
				KGState:         kgState,
				EmbeddingOnline: false,
				Note:            "拾光图谱尚未启用或正在初始化，当前使用本地 SQLite 基础统计（含词法议题与词典原型近似）",
			},
		}, time.Now())
	}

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
					Note:            "拾光图谱暂无可用向量数据，请先执行一次构建；当前使用基础统计",
				},
			}, time.Now())
		}
		return glimmer.AssembleArchive(base, normScope, glimmer.EnrichmentFromKG(res.resp, kgState, embOnline), time.Now())

	case <-time.After(waitBudget):
		cb := c.onGlimmerEnriched
		go func() {
			defer bgCancel()
			res := <-ch
			if cb == nil || bgCtx.Err() != nil || res.err != nil || !res.resp.Ready {
				return
			}
			enriched := glimmer.AssembleArchive(base, normScope, glimmer.EnrichmentFromKG(res.resp, kgState, embOnline), time.Now())
			cb(enriched)
		}()
		return glimmer.AssembleArchive(base, normScope, &glimmer.KGEnrichment{
			Capability: glimmer.Capability{
				Level:           glimmer.SourceBase,
				KGState:         kgState,
				EmbeddingOnline: embOnline,
				Note:            "语义与图谱正在后台计算，完成后将自动无感补全",
			},
		}, time.Now())

	case <-ctx.Done():
		bgCancel()
		return glimmer.AssembleArchive(base, normScope, nil, time.Now())
	}
}
