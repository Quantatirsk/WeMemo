package kg

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

// countsCache caches RelateDB entity counts and available years with generation-based invalidation
// so concurrent status polling stays fast while mid-sync transitions never overwrite fresh counts.
type countsCache struct {
	mu        sync.Mutex
	gen       uint64
	validGen  uint64
	whileSync bool
	store     string
	cached    Counts
	years     []string
	cachedAt  time.Time
}

func newCountsCache() *countsCache {
	return &countsCache{gen: 1}
}

func (c *countsCache) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.gen++
	c.validGen = 0
	c.mu.Unlock()
}

func (c *countsCache) GetOrQuery(
	ctx context.Context,
	client graphQueryer,
	storePath string,
	isSyncActive func() bool,
) (Counts, []string) {
	syncActive := isSyncActive != nil && isSyncActive()
	c.mu.Lock()
	if c.gen == 0 {
		c.gen = 1
	}
	gen := c.gen
	if c.validGen == gen && c.store == storePath {
		if !syncActive && !c.whileSync {
			out := c.cached
			yrs := slices.Clone(c.years)
			c.mu.Unlock()
			return out, yrs
		}
		if syncActive && c.whileSync && time.Since(c.cachedAt) < 1200*time.Millisecond {
			out := c.cached
			yrs := slices.Clone(c.years)
			c.mu.Unlock()
			return out, yrs
		}
	}
	c.mu.Unlock()

	storeBytes := dirOrFileSize(storePath)
	qctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	counts, ok1 := queryStoreCounts(qctx, client, storeBytes)
	years, ok2 := queryStoreAvailableYears(qctx, client)
	qErr := qctx.Err()
	cancel()

	if ok1 && ok2 && qErr == nil {
		nowActive := isSyncActive != nil && isSyncActive()
		c.mu.Lock()
		if c.gen == gen {
			c.validGen = gen
			c.whileSync = nowActive
			c.store = storePath
			c.cached = counts
			c.years = slices.Clone(years)
			c.cachedAt = time.Now()
		}
		c.mu.Unlock()
	}
	return counts, years
}

func queryStoreCounts(ctx context.Context, client graphQueryer, storeBytes int64) (Counts, bool) {
	c := Counts{StoreBytes: storeBytes}
	qr1, err1 := client.Query(ctx, `
		CALL db.stats.retrieve('GRAPH COUNTS') YIELD data
		RETURN data
	`, nil)
	if err1 == nil && qr1 != nil && len(qr1.Rows) > 0 {
		if data, ok := qr1.Rows[0]["data"].(map[string]any); ok {
			if nodes, ok := data["nodes"].([]any); ok {
				for _, item := range nodes {
					mp, ok := item.(map[string]any)
					if !ok {
						continue
					}
					cnt := asInt(mp["count"])
					switch asString(mp["label"]) {
					case "Person":
						c.Persons = cnt
					case "Department":
						c.Departments = cnt
					case "Conversation":
						c.Conversations = cnt
					case "Episode":
						c.Episodes = cnt
					case "Asset":
						c.Assets = cnt
					}
				}
			}
			if rels, ok := data["relationships"].([]any); ok {
				for _, item := range rels {
					mp, ok := item.(map[string]any)
					if !ok {
						continue
					}
					if asString(mp["relationshipType"]) == "" {
						c.Edges = asInt(mp["count"])
					}
				}
			}
		}
	}
	qr2, err2 := client.Query(ctx, `
		OPTIONAL MATCH (e:Episode)
		WITH sum(CASE WHEN e.embedding IS NOT NULL THEN 1 ELSE 0 END) AS ep_emb,
		     sum(CASE WHEN e.embedding IS NULL AND COALESCE(e.embed_skip, false) = false AND COALESCE(e.snippet, '') <> '' THEN 1 ELSE 0 END) AS ep_pend
		OPTIONAL MATCH (a:Asset) WHERE a.embedding IS NOT NULL
		WITH ep_emb, ep_pend,
		     sum(CASE WHEN a.modality = 'image' THEN 1 ELSE 0 END) AS img_emb,
		     sum(CASE WHEN a.modality = 'audio' THEN 1 ELSE 0 END) AS aud_emb,
		     sum(CASE WHEN a.modality = 'video' THEN 1 ELSE 0 END) AS vid_emb
		OPTIONAL MATCH (u:DocUnit) WHERE u.embedding IS NOT NULL
		RETURN ep_emb, ep_pend, img_emb, aud_emb, vid_emb,
		       count(u) AS doc_units,
		       sum(CASE WHEN u.unit_kind = 'text' THEN 1 ELSE 0 END) AS doc_txt,
		       sum(CASE WHEN u.unit_kind = 'visual_page' THEN 1 ELSE 0 END) AS doc_vpage,
		       sum(CASE WHEN u.unit_kind = 'embedded_image' THEN 1 ELSE 0 END) AS doc_eimg
	`, nil)
	if err2 == nil && qr2 != nil && len(qr2.Rows) > 0 {
		r := qr2.Rows[0]
		c.EmbeddedEpisodes = asInt(r["ep_emb"])
		c.PendingEpisodes = asInt(r["ep_pend"])
		c.EmbeddedImages = asInt(r["img_emb"])
		c.EmbeddedAudios = asInt(r["aud_emb"])
		c.EmbeddedVideos = asInt(r["vid_emb"])
		c.DocUnits = asInt(r["doc_units"])
		c.DocTextChunks = asInt(r["doc_txt"])
		c.DocVisualPages = asInt(r["doc_vpage"])
		c.DocEmbeddedImages = asInt(r["doc_eimg"])
	}
	return c, err1 == nil && err2 == nil
}

func queryStoreAvailableYears(ctx context.Context, client graphQueryer) ([]string, bool) {
	qr, err := client.Query(ctx, `
		MATCH (e:Episode)
		WHERE COALESCE(e.ym, '') <> ''
		RETURN DISTINCT substring(e.ym, 0, 4) AS yr
		ORDER BY yr DESC
	`, nil)
	if err != nil || qr == nil {
		return nil, false
	}
	years := make([]string, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		if yr := strings.TrimSpace(asString(r["yr"])); len(yr) == 4 {
			years = append(years, yr)
		}
	}
	return years, true
}
