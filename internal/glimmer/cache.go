package glimmer

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"wememo/internal/platform"
	"wememo/internal/storage"
)

var baseCacheMu sync.RWMutex

// DefaultBaseCachePath returns the local cache path for Glimmer v5 BaseStore.
func DefaultBaseCachePath() string {
	return filepath.Join(filepath.Dir(platform.InsightsCachePath()), "glimmer_base_v5.json")
}

// ComputeDBFingerprint builds a lightweight, read-only stat fingerprint over SQLite DB files and their -wal siblings.
func ComputeDBFingerprint(dbPaths ...string) string {
	parts := make([]string, 0, len(dbPaths)*2)
	for _, p := range dbPaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		base := filepath.Base(p)
		for _, suffix := range []string{"", "-wal"} {
			target := p + suffix
			st, err := os.Stat(target)
			if err != nil {
				parts = append(parts, base+suffix+":none")
				continue
			}
			parts = append(parts, fmt.Sprintf("%s%s:%d:%d", base, suffix, st.Size(), st.ModTime().UnixNano()))
		}
	}
	return strings.Join(parts, "|")
}

// LoadBaseCache reads a cached BaseStore from disk if version and fingerprint match.
func LoadBaseCache(cachePath, fingerprint string) (*BaseStore, bool) {
	if cachePath == "" || fingerprint == "" {
		return nil, false
	}
	baseCacheMu.RLock()
	defer baseCacheMu.RUnlock()

	raw, err := os.ReadFile(cachePath)
	if err != nil {
		return nil, false
	}
	var st BaseStore
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, false
	}
	if st.Version != ArchiveVersion || st.Fingerprint != fingerprint || len(st.Years) == 0 {
		return nil, false
	}
	return &st, true
}

// SaveBaseCache atomically persists a BaseStore to disk (0600).
func SaveBaseCache(cachePath string, st *BaseStore) error {
	if cachePath == "" || st == nil {
		return nil
	}
	baseCacheMu.Lock()
	defer baseCacheMu.Unlock()

	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return storage.WriteFileAtomic(cachePath, raw, 0o600)
}

// LoadOrBuildBaseStore loads the cached BaseStore when the DB fingerprint matches,
// or rebuilds it in a single streaming pass over Info.db + Session.db and persists it.
func LoadOrBuildBaseStore(cachePath, fingerprint string, infoDB, sessionDB *sql.DB, selfUID int64, force bool) (*BaseStore, error) {
	if !force {
		if cached, ok := LoadBaseCache(cachePath, fingerprint); ok {
			return cached, nil
		}
	}
	st, err := BuildBaseStore(infoDB, sessionDB, selfUID)
	if err != nil {
		return nil, err
	}
	st.Fingerprint = fingerprint
	_ = SaveBaseCache(cachePath, st)
	return st, nil
}

// LoadOrBuildBaseStoreWithDirectory loads the cached BaseStore when the DB fingerprint matches,
// or rebuilds it using Engine's pre-decoded CorpusDirectory without re-reading Session.db or CONVERSATION.
func LoadOrBuildBaseStoreWithDirectory(cachePath, fingerprint string, infoDB *sql.DB, corpus CorpusDirectory, force bool) (*BaseStore, error) {
	if !force {
		if cached, ok := LoadBaseCache(cachePath, fingerprint); ok {
			return cached, nil
		}
	}
	st, err := BuildBaseStoreFromDirectory(infoDB, corpus)
	if err != nil {
		return nil, err
	}
	st.Fingerprint = fingerprint
	_ = SaveBaseCache(cachePath, st)
	return st, nil
}
