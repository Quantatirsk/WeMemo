package crypto

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"wememo/internal/platform"
)

// ErrKeyNotFound indicates no cached key cryptographically matched the target database.
var ErrKeyNotFound = errors.New("未在本地缓存中找到匹配的解密密钥")

type cachedKeyEntry struct {
	Alg string `json:"alg"`
	Key string `json:"key"`
}

// KeyStore manages read-only lookup across multiple keys.json paths (current + legacy)
// and writes newly extracted keys only to the primary path with 0600 permissions.
type KeyStore struct {
	mu          sync.RWMutex
	primaryPath string
	lookupPaths []string
}

// NewKeyStore returns a KeyStore configured with platform.PrimaryKeyStorePath and
// platform.KeyStorePaths.
func NewKeyStore() *KeyStore {
	paths := platform.KeyStorePaths()
	primary := platform.PrimaryKeyStorePath()
	return NewKeyStoreWithPaths(primary, paths...)
}

// NewKeyStoreWithPaths constructs a KeyStore with explicit primary and lookup paths (useful for tests).
func NewKeyStoreWithPaths(primaryPath string, lookupPaths ...string) *KeyStore {
	seen := make(map[string]struct{}, len(lookupPaths)+1)
	ordered := make([]string, 0, len(lookupPaths)+1)
	if primaryPath != "" {
		ordered = append(ordered, primaryPath)
		seen[primaryPath] = struct{}{}
	}
	for _, p := range lookupPaths {
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		ordered = append(ordered, p)
	}
	return &KeyStore{
		primaryPath: primaryPath,
		lookupPaths: ordered,
	}
}

func profileFingerprint(dbPath string) (string, bool) {
	hdr8, err := ReadFirst(dbPath, 8)
	if err != nil || len(hdr8) < 8 {
		return "", false
	}
	prof := strings.ToLower(filepath.Base(filepath.Dir(filepath.Dir(dbPath))))
	return prof + ":" + hex.EncodeToString(hdr8), true
}

func loadRawStoreFile(path string) map[string]cachedKeyEntry {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := make(map[string]cachedKeyEntry)
	if err := json.Unmarshal(data, &out); err != nil {
		return nil
	}
	return out
}

func decodeCachedEntry(item cachedKeyEntry) (DBKey, bool) {
	if (item.Alg != "local" && item.Alg != "saas") || len(item.Key) != 32 {
		return DBKey{}, false
	}
	keyBytes, err := hex.DecodeString(item.Key)
	if err != nil || len(keyBytes) != 16 {
		return DBKey{}, false
	}
	return DBKey{Alg: item.Alg, Key: keyBytes}, true
}

type storeSnapshot struct {
	path     string
	priority int // lower index = higher priority
	modTime  time.Time
	entries  map[string]cachedKeyEntry
}

// loadMerged reads all existing store files, merging entries with newest files taking precedence,
// and produces a newest-first deduplicated list of all candidate DBKeys.
func (ks *KeyStore) loadMerged() (map[string]cachedKeyEntry, []DBKey) {
	var snaps []storeSnapshot
	for idx, p := range ks.lookupPaths {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		entries := loadRawStoreFile(p)
		if len(entries) == 0 {
			continue
		}
		snaps = append(snaps, storeSnapshot{
			path:     p,
			priority: idx,
			modTime:  st.ModTime(),
			entries:  entries,
		})
	}
	if len(snaps) == 0 {
		return nil, nil
	}

	// Sort newest first; on equal ModTime, higher lookup priority (lower index) comes first.
	sort.Slice(snaps, func(i, j int) bool {
		if !snaps[i].modTime.Equal(snaps[j].modTime) {
			return snaps[i].modTime.After(snaps[j].modTime)
		}
		return snaps[i].priority < snaps[j].priority
	})

	merged := make(map[string]cachedKeyEntry)
	seenKeys := make(map[string]struct{})
	var candidates []DBKey

	// Walk newest -> oldest: first seen map key wins in merged, and candidates stay ordered newest-first.
	for _, snap := range snaps {
		// Deterministic key order within each file.
		mapKeys := make([]string, 0, len(snap.entries))
		for k := range snap.entries {
			mapKeys = append(mapKeys, k)
		}
		sort.Strings(mapKeys)

		for _, mk := range mapKeys {
			entry := snap.entries[mk]
			if _, exists := merged[mk]; !exists {
				merged[mk] = entry
			}
			dbKey, ok := decodeCachedEntry(entry)
			if !ok {
				continue
			}
			dedup := entry.Alg + ":" + strings.ToLower(entry.Key)
			if _, dup := seenKeys[dedup]; dup {
				continue
			}
			seenKeys[dedup] = struct{}{}
			candidates = append(candidates, dbKey)
		}
	}
	return merged, candidates
}

// FindMatchingKey locates and cryptographically verifies a cached key for dbPath.
// Lookup order:
//  1. Exact path match in merged keys.json stores (verified via PageCipher.Fits)
//  2. Profile+header8 fingerprint match (verified via PageCipher.Fits)
//  3. Every remaining cached key across all stores, newest-first (verified via PageCipher.Fits)
//
// This ensures sibling databases (Session.db, Collection.db, CorpAppService.db, qydiskv3.db,
// SessionFTS.db, Calendar_tmp19.db) automatically reuse the matching profile key even when
// keys.json only stored an entry under Info.db.
func (ks *KeyStore) FindMatchingKey(dbPath string) (*DBKey, error) {
	hdr, err := ReadFirst(dbPath, 144)
	if err != nil {
		return nil, err
	}
	if len(hdr) < 128 {
		return nil, ErrKeyNotFound
	}

	ks.mu.RLock()
	merged, candidates := ks.loadMerged()
	ks.mu.RUnlock()

	if len(candidates) == 0 {
		return nil, ErrKeyNotFound
	}

	tryEntry := func(entry cachedKeyEntry) (*DBKey, bool) {
		k, ok := decodeCachedEntry(entry)
		if !ok {
			return nil, false
		}
		pc, err := NewPageCipher(k)
		if err != nil {
			return nil, false
		}
		if pc.Fits(hdr) {
			matched := pc.Key()
			return &matched, true
		}
		return nil, false
	}

	// 1. Exact path match (raw & absolute).
	if entry, ok := merged[dbPath]; ok {
		if matched, fits := tryEntry(entry); fits {
			return matched, nil
		}
	}
	if absPath, err := filepath.Abs(dbPath); err == nil && absPath != dbPath {
		if entry, ok := merged[absPath]; ok {
			if matched, fits := tryEntry(entry); fits {
				return matched, nil
			}
		}
	}

	// 2. Profile + 8-byte header fingerprint match.
	if fp, ok := profileFingerprint(dbPath); ok {
		if entry, exists := merged[fp]; exists {
			if matched, fits := tryEntry(entry); fits {
				return matched, nil
			}
		}
	}

	// 3. Try all cached keys across merged stores (newest-first).
	for _, cand := range candidates {
		pc, err := NewPageCipher(cand)
		if err != nil {
			continue
		}
		if pc.Fits(hdr) {
			matched := pc.Key()
			return &matched, nil
		}
	}

	return nil, ErrKeyNotFound
}

// LoadMatchingKeys returns verified cached keys for each matching path in dbPaths.
func (ks *KeyStore) LoadMatchingKeys(dbPaths []string) map[string]DBKey {
	matched := make(map[string]DBKey)
	for _, p := range dbPaths {
		if key, err := ks.FindMatchingKey(p); err == nil && key != nil {
			matched[p] = *key
		}
	}
	return matched
}

// SaveKeys merges and writes verified keys ONLY to the primary store path with 0600 permissions.
func (ks *KeyStore) SaveKeys(keys map[string]DBKey) (string, error) {
	ks.mu.Lock()
	defer ks.mu.Unlock()

	store := loadRawStoreFile(ks.primaryPath)
	if store == nil {
		store = make(map[string]cachedKeyEntry)
	}
	for dbPath, ctx := range keys {
		if (ctx.Alg != "local" && ctx.Alg != "saas") || len(ctx.Key) != 16 {
			continue
		}
		entry := cachedKeyEntry{Alg: ctx.Alg, Key: hex.EncodeToString(ctx.Key)}
		if fp, ok := profileFingerprint(dbPath); ok {
			store[fp] = entry
		} else if dbPath != "" {
			store[dbPath] = entry
		}
	}

	dir := filepath.Dir(ks.primaryPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	platform.ChownToSudoUser(dir)
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp(dir, ".keys-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, ks.primaryPath); err != nil {
		return "", err
	}
	cleanupTmp = false
	_ = os.Chmod(ks.primaryPath, 0o600)
	platform.ChownToSudoUser(ks.primaryPath)
	return ks.primaryPath, nil
}

// Clear removes ONLY the primary keys.json file, leaving legacy stores untouched.
func (ks *KeyStore) Clear() bool {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	return os.Remove(ks.primaryPath) == nil
}

// KeyStorePath returns the active keys.json path (first existing lookup path, or primary path).
func KeyStorePath() string {
	for _, p := range platform.KeyStorePaths() {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return platform.PrimaryKeyStorePath()
}

// LoadMatchingContexts returns cached keys that cryptographically verify against each dbPath.
func LoadMatchingContexts(dbPaths []string) map[string]DBKey {
	return NewKeyStore().LoadMatchingKeys(dbPaths)
}

// SaveVerifiedContexts persists cryptographically verified keys to the primary keys.json with 0600 permissions.
func SaveVerifiedContexts(contexts map[string]DBKey) (string, error) {
	return NewKeyStore().SaveKeys(contexts)
}

// ClearKeyStore removes the primary cached keys.json file.
func ClearKeyStore() bool {
	return NewKeyStore().Clear()
}
