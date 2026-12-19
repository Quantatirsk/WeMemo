package kg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"wememo/internal/storage"
)

const anchorCacheFileName = "glimmer_anchors_v1.json"

type persistedAnchorStore struct {
	Version int                             `json:"version"`
	Entries map[string]map[string][]float64 `json:"entries"`
}

// anchorCache unifies RAM + on-disk semantic anchor caching behind one instance-scoped lock,
// eliminating package-global mutex contention and duplicated archetype/visual anchor resolvers.
type anchorCache struct {
	mu      sync.Mutex
	entries map[string]map[string][]float64 // cacheKey -> anchorName -> L2-normalized vector
}

func newAnchorCache() *anchorCache {
	return &anchorCache{
		entries: make(map[string]map[string][]float64),
	}
}

func (c *anchorCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.entries)
	c.mu.Unlock()
}

func anchorPromptKey(kind string, cfg Config, prompts []string) string {
	mode, model, dim, _ := effectiveEmbedIdentity(cfg)
	h := sha256.New()
	for _, p := range prompts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	sum := hex.EncodeToString(h.Sum(nil))[:16]
	return kind + "|" + mode + ":" + strings.TrimSpace(model) + "|" + strconv.Itoa(dim) + "|" + sum
}

func (c *anchorCache) Resolve(
	ctx context.Context,
	storePath, kind string,
	cfg Config,
	names, prompts []string,
	emb embedderPort,
) (map[string][]float64, error) {
	if len(names) == 0 || len(names) != len(prompts) {
		return nil, errors.New("锚点定义无效")
	}
	cacheKey := anchorPromptKey(kind, cfg, prompts)

	c.mu.Lock()
	if cached, ok := c.entries[cacheKey]; ok && len(cached) == len(names) {
		c.mu.Unlock()
		return cached, nil
	}
	if diskVecs, ok := c.loadDiskLocked(storePath, cacheKey, len(names)); ok {
		c.entries[cacheKey] = diskVecs
		c.mu.Unlock()
		return diskVecs, nil
	}
	c.mu.Unlock()

	if emb == nil {
		return nil, errors.New("向量客户端未初始化")
	}
	vecs, err := emb.EmbedTexts(ctx, prompts)
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(names) {
		return nil, errors.New("语义锚点向量数量不匹配")
	}
	res := make(map[string][]float64, len(names))
	for i, name := range names {
		res[name] = normalizeVec(vecs[i], 0)
	}

	c.mu.Lock()
	c.entries[cacheKey] = res
	c.saveDiskLocked(storePath, cacheKey, res)
	c.mu.Unlock()
	return res, nil
}

func (c *anchorCache) loadDiskLocked(storePath, key string, expectedKeys int) (map[string][]float64, bool) {
	if storePath == "" || key == "" {
		return nil, false
	}
	raw, err := os.ReadFile(filepath.Join(storePath, anchorCacheFileName))
	if err != nil {
		return nil, false
	}
	var st persistedAnchorStore
	if err := json.Unmarshal(raw, &st); err != nil || st.Version != 1 {
		return nil, false
	}
	vecs, ok := st.Entries[key]
	if !ok || len(vecs) != expectedKeys {
		return nil, false
	}
	for _, v := range vecs {
		if len(v) == 0 {
			return nil, false
		}
	}
	return vecs, true
}

func (c *anchorCache) saveDiskLocked(storePath, key string, vecs map[string][]float64) {
	if storePath == "" || key == "" || len(vecs) == 0 {
		return
	}
	path := filepath.Join(storePath, anchorCacheFileName)
	st := persistedAnchorStore{
		Version: 1,
		Entries: make(map[string]map[string][]float64),
	}
	if raw, err := os.ReadFile(path); err == nil {
		var prev persistedAnchorStore
		if json.Unmarshal(raw, &prev) == nil && prev.Version == 1 && prev.Entries != nil {
			st.Entries = prev.Entries
		}
	}
	st.Entries[key] = vecs
	if data, err := json.Marshal(st); err == nil {
		_ = storage.WriteFileAtomic(path, data, 0o600)
	}
}
