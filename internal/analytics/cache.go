package analytics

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

var cacheMu sync.RWMutex

type cacheEnvelope struct {
	Fingerprint string `json:"fingerprint"`
	Stats
}

// NamedDBPath pairs an actual filesystem path (e.g. a staged file) with the canonical
// basename under which its fingerprint should be recorded (e.g. "info.sqlite").
type NamedDBPath struct {
	CanonicalName string
	ActualPath    string
}

// DefaultCachePath returns the OS-appropriate local cache file path via internal/platform.
func DefaultCachePath() string {
	return platform.InsightsCachePath()
}

// ComputeDBFingerprint builds a lightweight, read-only stat fingerprint over one or more SQLite
// database paths and their optional `-wal` siblings (without opening or locking any file).
func ComputeDBFingerprint(dbPaths ...string) string {
	entries := make([]NamedDBPath, 0, len(dbPaths))
	for _, p := range dbPaths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		entries = append(entries, NamedDBPath{
			CanonicalName: filepath.Base(p),
			ActualPath:    p,
		})
	}
	return ComputeNamedDBFingerprint(entries)
}

// ComputeNamedDBFingerprint builds a stat fingerprint using CanonicalName for each entry
// (allowing staged exports to produce final-path fingerprints without string prefix hacks).
func ComputeNamedDBFingerprint(entries []NamedDBPath) string {
	parts := make([]string, 0, len(entries)*2)
	for _, e := range entries {
		if strings.TrimSpace(e.ActualPath) == "" {
			continue
		}
		base := strings.TrimSpace(e.CanonicalName)
		if base == "" {
			base = filepath.Base(e.ActualPath)
		}
		for _, suffix := range []string{"", "-wal"} {
			target := e.ActualPath + suffix
			st, err := os.Stat(target)
			if err != nil || st.IsDir() {
				continue
			}
			parts = append(parts, fmt.Sprintf("%s:%d:%d", base+suffix, st.Size(), st.ModTime().UnixNano()))
		}
	}
	return strings.Join(parts, "|")
}

// LoadCache attempts to read a valid cached *Stats from cachePath matching both
// CurrentStatsVersion and the non-empty fingerprint.
func LoadCache(cachePath, fingerprint string) (*Stats, bool) {
	if strings.TrimSpace(cachePath) == "" || fingerprint == "" {
		return nil, false
	}
	cacheMu.RLock()
	raw, err := os.ReadFile(cachePath)
	cacheMu.RUnlock()
	if err != nil {
		return nil, false
	}

	var env cacheEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, false
	}
	if env.Version != CurrentStatsVersion || env.Fingerprint != fingerprint || len(env.Years) == 0 {
		return nil, false
	}
	st := env.Stats
	return &st, true
}

// LoadUnverifiedInsights reads a precomputed portable insights.json file (checking only
// CurrentStatsVersion and non-empty Years, without matching host-specific mtime fingerprints).
func LoadUnverifiedInsights(insightsPath string) (*Stats, bool) {
	if strings.TrimSpace(insightsPath) == "" {
		return nil, false
	}
	raw, err := os.ReadFile(insightsPath)
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	var env cacheEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, false
	}
	if env.Version != CurrentStatsVersion || len(env.Years) == 0 {
		return nil, false
	}
	st := env.Stats
	return &st, true
}

// SaveInsightsFile atomically persists stats with its envelope and CurrentStatsVersion to dest.
func SaveInsightsFile(dest, fingerprint string, stats *Stats) error {
	if strings.TrimSpace(dest) == "" || stats == nil {
		return nil
	}
	env := cacheEnvelope{
		Fingerprint: fingerprint,
		Stats:       *stats,
	}
	env.Version = CurrentStatsVersion
	raw, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("analytics: marshal insights: %w", err)
	}
	return storage.WriteFileAtomic(dest, raw, 0o600)
}

// SaveCache atomically writes stats along with fingerprint and CurrentStatsVersion to cachePath.
func SaveCache(cachePath, fingerprint string, stats *Stats) error {
	if strings.TrimSpace(cachePath) == "" || stats == nil {
		return nil
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	return SaveInsightsFile(cachePath, fingerprint, stats)
}

// LoadOrBuildCache returns cached Annual Insights in < 3 ms when cachePath matches both
// fingerprint and CurrentStatsVersion; otherwise it computes fresh stats directly from SQLite
// and atomically persists the cache.
func LoadOrBuildCache(cachePath, fingerprint string, infoDB, sessionDB *sql.DB, selfUID int64) (*Stats, error) {
	if cached, ok := LoadCache(cachePath, fingerprint); ok {
		return cached, nil
	}

	stats, err := BuildFromDB(infoDB, sessionDB, selfUID)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(cachePath) != "" && fingerprint != "" {
		_ = SaveCache(cachePath, fingerprint, stats)
	}
	return stats, nil
}
