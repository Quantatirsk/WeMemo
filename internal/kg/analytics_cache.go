package kg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"wememo/internal/storage"
)

const analyticsCacheVersion = 2

type analyticsCacheFile struct {
	Version      int                         `json:"version"`
	LastSyncedID int64                       `json:"lastSyncedLid"`
	LastSyncUnix int64                       `json:"lastSyncUnix"`
	Entries      map[string]IntelligenceResp `json:"entries"`
}

// analyticsCache stores sync-versioned precomputed IntelligenceResp snapshots on disk
// (`<storePath>/analytics_cache_v2.json`) and in RAM so Glimmer & KnowledgeView open in 0ms.
type analyticsCache struct {
	diskMu sync.Mutex // serializes disk persistence and invalidation
	mu     sync.RWMutex
	path   string
	data   analyticsCacheFile
	loaded bool
}

func newAnalyticsCache(storePath string) *analyticsCache {
	p := ""
	if storePath != "" {
		p = filepath.Join(storePath, "analytics_cache_v2.json")
	}
	return &analyticsCache{
		path: p,
		data: analyticsCacheFile{
			Version: analyticsCacheVersion,
			Entries: make(map[string]IntelligenceResp),
		},
	}
}

func cacheEntryKey(year, scope string) string {
	return fmt.Sprintf("%s|%s", year, scope)
}

func (c *analyticsCache) loadLocked() {
	if c.loaded || c.path == "" {
		c.loaded = true
		return
	}
	c.loaded = true
	raw, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var parsed analyticsCacheFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return
	}
	if parsed.Version != analyticsCacheVersion || parsed.Entries == nil {
		return
	}
	c.data = parsed
}

// Get returns a cached IntelligenceResp if the watermark matches, cloning media-bearing
// slices before re-hydrating fresh loopback MediaServer URLs so concurrent readers and
// writers never share mutable slice backing arrays.
func (c *analyticsCache) Get(lastLID, lastSyncUnix int64, year, scope string, ds DataSource) (IntelligenceResp, bool) {
	if c == nil {
		return IntelligenceResp{}, false
	}
	c.mu.Lock()
	c.loadLocked()
	if c.data.LastSyncedID != lastLID || c.data.LastSyncUnix != lastSyncUnix {
		c.mu.Unlock()
		return IntelligenceResp{}, false
	}
	entry, ok := c.data.Entries[cacheEntryKey(year, scope)]
	if ok {
		entry = cloneIntelligenceMediaSlices(entry)
	}
	c.mu.Unlock()
	if !ok {
		return IntelligenceResp{}, false
	}
	rehydrateIntelligenceMediaURLs(&entry, ds)
	entry.CacheHit = true
	entry.ElapsedMs = 0
	return entry, true
}

// Put stores one computed IntelligenceResp and persists atomically to disk.
func (c *analyticsCache) Put(lastLID, lastSyncUnix int64, year, scope string, resp IntelligenceResp) {
	if c == nil {
		return
	}
	c.diskMu.Lock()
	defer c.diskMu.Unlock()

	c.mu.Lock()
	c.loadLocked()
	if c.data.LastSyncedID != lastLID || c.data.LastSyncUnix != lastSyncUnix {
		c.data = analyticsCacheFile{
			Version:      analyticsCacheVersion,
			LastSyncedID: lastLID,
			LastSyncUnix: lastSyncUnix,
			Entries:      make(map[string]IntelligenceResp),
		}
	}
	stored := cloneIntelligenceMediaSlices(resp)
	stored.CacheHit = false
	c.data.Entries[cacheEntryKey(year, scope)] = stored
	path := c.path
	raw, err := json.Marshal(c.data)
	c.mu.Unlock()

	if err != nil || path == "" {
		return
	}
	_ = storage.WriteFileAtomic(path, raw, 0o600)
}

// Invalidate clears in-memory and on-disk cached analytics when the underlying store changes.
func (c *analyticsCache) Invalidate() {
	if c == nil {
		return
	}
	c.diskMu.Lock()
	defer c.diskMu.Unlock()

	c.mu.Lock()
	c.data = analyticsCacheFile{
		Version: analyticsCacheVersion,
		Entries: make(map[string]IntelligenceResp),
	}
	c.loaded = true
	path := c.path
	c.mu.Unlock()
	if path != "" {
		_ = os.Remove(path)
	}
}

func cloneIntelligenceMediaSlices(resp IntelligenceResp) IntelligenceResp {
	if len(resp.Topics) > 0 {
		topics := make([]TopicDossier, len(resp.Topics))
		copy(topics, resp.Topics)
		for i := range topics {
			if len(topics[i].TopDocs) > 0 {
				docs := make([]DossierDoc, len(topics[i].TopDocs))
				copy(docs, topics[i].TopDocs)
				topics[i].TopDocs = docs
			}
			if len(topics[i].TopImages) > 0 {
				imgs := make([]DossierImage, len(topics[i].TopImages))
				copy(imgs, topics[i].TopImages)
				topics[i].TopImages = imgs
			}
		}
		resp.Topics = topics
	}
	if len(resp.Assets.VisualTaxonomy) > 0 {
		buckets := make([]VisualCategoryBucket, len(resp.Assets.VisualTaxonomy))
		copy(buckets, resp.Assets.VisualTaxonomy)
		for i := range buckets {
			if len(buckets[i].Samples) > 0 {
				samples := make([]VisualSample, len(buckets[i].Samples))
				copy(samples, buckets[i].Samples)
				buckets[i].Samples = samples
			}
		}
		resp.Assets.VisualTaxonomy = buckets
	}
	if len(resp.Assets.DocResonances) > 0 {
		docs := make([]DocResonanceItem, len(resp.Assets.DocResonances))
		copy(docs, resp.Assets.DocResonances)
		resp.Assets.DocResonances = docs
	}
	return resp
}

func rehydrateIntelligenceMediaURLs(resp *IntelligenceResp, ds DataSource) {
	if resp == nil || ds == nil {
		return
	}
	for i := range resp.Topics {
		for j := range resp.Topics[i].TopDocs {
			if p := resp.Topics[i].TopDocs[j].LocalPath; p != "" {
				resp.Topics[i].TopDocs[j].MediaURL = ds.ResolveMediaURL(p)
			}
		}
		for j := range resp.Topics[i].TopImages {
			if p := resp.Topics[i].TopImages[j].LocalPath; p != "" {
				resp.Topics[i].TopImages[j].MediaURL = ds.ResolveMediaURL(p)
			}
		}
	}
	for i := range resp.Assets.VisualTaxonomy {
		for j := range resp.Assets.VisualTaxonomy[i].Samples {
			if p := resp.Assets.VisualTaxonomy[i].Samples[j].LocalPath; p != "" {
				resp.Assets.VisualTaxonomy[i].Samples[j].MediaURL = ds.ResolveMediaURL(p)
			}
		}
	}
	for i := range resp.Assets.DocResonances {
		if p := resp.Assets.DocResonances[i].LocalPath; p != "" {
			resp.Assets.DocResonances[i].MediaURL = ds.ResolveMediaURL(p)
		}
	}
}
