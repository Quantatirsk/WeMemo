package session

import (
	"context"
	"strings"
	"time"

	"wememo/internal/engine"
	"wememo/internal/glimmer"
	"wememo/internal/kg"
)

// BuildGlimmerBase builds or loads the cached full-history Glimmer v5 BaseStore from an Engine's
// consumer-agnostic archive snapshot and org directory.
func BuildGlimmerBase(eng *engine.Engine, cachePath string, force bool) (*glimmer.BaseStore, error) {
	snap, err := eng.ArchiveDBSnapshot()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cachePath) == "" {
		cachePath = glimmer.DefaultBaseCachePath()
	}
	fingerprint := glimmer.ComputeDBFingerprint(snap.FingerprintPaths...)
	if snap.HasDirectory {
		dir := eng.ArchiveDirectory()
		convs := make([]glimmer.CorpusConversation, len(dir.Conversations))
		for i, c := range dir.Conversations {
			convs[i] = glimmer.CorpusConversation{
				LID:        c.LID,
				RID:        c.RID,
				ConvType:   c.ConvType,
				Title:      c.Title,
				MemberUIDs: c.MemberUIDs,
			}
		}
		return glimmer.LoadOrBuildBaseStoreWithDirectory(cachePath, fingerprint, snap.InfoDB, glimmer.CorpusDirectory{
			SelfUID:       dir.SelfUID,
			UserNames:     dir.UserNames,
			UserDepts:     dir.UserDepts,
			UserL2Depts:   dir.UserL2Depts,
			Conversations: convs,
		}, force)
	}
	return glimmer.LoadOrBuildBaseStore(cachePath, fingerprint, snap.InfoDB, snap.SessionDB, snap.SelfUID, force)
}

func (c *Controller) getGlimmerBase(force bool) (*glimmer.BaseStore, error) {
	epoch := c.eng.StateEpoch()
	c.glimmerMu.Lock()
	cached := c.glimmerBase
	cachedEpoch := c.glimmerEpoch
	cachePath := c.glimmerCachePath
	c.glimmerMu.Unlock()

	if !force && cached != nil && cachedEpoch == epoch {
		return cached, nil
	}
	store, err := BuildGlimmerBase(c.eng, cachePath, force)
	if err != nil {
		return nil, err
	}
	c.glimmerMu.Lock()
	if c.eng.StateEpoch() == epoch {
		c.glimmerBase = store
		c.glimmerEpoch = epoch
	}
	c.glimmerMu.Unlock()
	return store, nil
}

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
	base, err := c.getGlimmerBase(forceRefresh)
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
				Note:            "深度索引尚未构建，当前基于本地聊天记录展示基础统计",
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
					Note:            "尚未完成索引构建，当前展示基础统计",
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
				Note:            "深度分析正在后台准备中，完成后将自动刷新",
			},
		}, time.Now())

	case <-ctx.Done():
		bgCancel()
		return glimmer.AssembleArchive(base, normScope, nil, time.Now())
	}
}
