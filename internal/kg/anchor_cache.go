package kg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

var anchorDiskMu sync.Mutex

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

func loadPersistedAnchors(storePath, key string, expectedKeys int) (map[string][]float64, bool) {
	if storePath == "" || key == "" {
		return nil, false
	}
	anchorDiskMu.Lock()
	defer anchorDiskMu.Unlock()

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

func savePersistedAnchors(storePath, key string, vecs map[string][]float64) {
	if storePath == "" || key == "" || len(vecs) == 0 {
		return
	}
	anchorDiskMu.Lock()
	defer anchorDiskMu.Unlock()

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
