package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// OpenReadOnlySQLite opens a local SQLite database strictly read-only with busy_timeout
// and verifies B-tree readability via sqlite_master.
func OpenReadOnlySQLite(ctx context.Context, path string, maxOpen, maxIdle int) (*sql.DB, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	slashPath := filepath.ToSlash(absPath)
	if runtime.GOOS == "windows" && !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	u := &url.URL{
		Scheme:   "file",
		Path:     slashPath,
		RawQuery: "mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(3000)",
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	if maxOpen > 0 {
		db.SetMaxOpenConns(maxOpen)
	}
	if maxIdle > 0 {
		db.SetMaxIdleConns(maxIdle)
	}

	var tblCount int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master").Scan(&tblCount); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("校验 SQLite 只读可读性失败: %w", err)
	}
	return db, nil
}

const maxCachedSchemaHandles = 64

type dbSchemaInfo struct {
	mu      sync.RWMutex
	tables  map[string]bool
	columns map[string]map[string]bool
}

var (
	schemaCacheMu    sync.RWMutex
	schemaCacheMap   = make(map[*sql.DB]*dbSchemaInfo)
	schemaCacheOrder []*sql.DB
)

func getDBSchemaInfo(db *sql.DB) *dbSchemaInfo {
	schemaCacheMu.RLock()
	if info, ok := schemaCacheMap[db]; ok {
		schemaCacheMu.RUnlock()
		return info
	}
	schemaCacheMu.RUnlock()

	schemaCacheMu.Lock()
	defer schemaCacheMu.Unlock()
	if info, ok := schemaCacheMap[db]; ok {
		return info
	}
	// Bounded FIFO eviction guarantees retired *sql.DB handles never leak memory indefinitely.
	for len(schemaCacheOrder) >= maxCachedSchemaHandles {
		oldest := schemaCacheOrder[0]
		schemaCacheOrder = schemaCacheOrder[1:]
		delete(schemaCacheMap, oldest)
	}
	info := &dbSchemaInfo{
		tables:  make(map[string]bool),
		columns: make(map[string]map[string]bool),
	}
	schemaCacheMap[db] = info
	schemaCacheOrder = append(schemaCacheOrder, db)
	return info
}

// EvictSchemaCache drops cached table/column metadata for a closed or retired *sql.DB handle.
func EvictSchemaCache(db *sql.DB) {
	if db == nil {
		return
	}
	schemaCacheMu.Lock()
	defer schemaCacheMu.Unlock()
	if _, ok := schemaCacheMap[db]; !ok {
		return
	}
	delete(schemaCacheMap, db)
	for i, existing := range schemaCacheOrder {
		if existing == db {
			schemaCacheOrder = append(schemaCacheOrder[:i], schemaCacheOrder[i+1:]...)
			break
		}
	}
}

// TableExists reports whether tableName (table or view) exists in db, using a bounded per-handle cache.
func TableExists(db *sql.DB, tableName string) bool {
	if db == nil || tableName == "" {
		return false
	}
	info := getDBSchemaInfo(db)
	info.mu.RLock()
	exists, cached := info.tables[tableName]
	info.mu.RUnlock()
	if cached {
		return exists
	}

	var dummy int
	err := db.QueryRow(`SELECT 1 FROM sqlite_master WHERE type IN ('table','view') AND name = ? LIMIT 1`, tableName).Scan(&dummy)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false
	}
	exists = err == nil

	info.mu.Lock()
	info.tables[tableName] = exists
	info.mu.Unlock()
	return exists
}

// ColumnExists reports whether colName exists on tableName (case-insensitive), safely quoting tableName.
func ColumnExists(db *sql.DB, tableName, colName string) bool {
	if db == nil || tableName == "" || colName == "" {
		return false
	}
	info := getDBSchemaInfo(db)
	lowerCol := strings.ToLower(colName)
	info.mu.RLock()
	cols, cached := info.columns[tableName]
	if cached {
		exists := cols[lowerCol]
		info.mu.RUnlock()
		return exists
	}
	info.mu.RUnlock()

	quoted := strings.ReplaceAll(tableName, `"`, `""`)
	rows, err := db.Query(`PRAGMA table_info("` + quoted + `")`)
	if err != nil {
		return false
	}
	defer rows.Close()
	loaded := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			loaded[strings.ToLower(name)] = true
		}
	}
	if err := rows.Err(); err != nil {
		return false
	}

	info.mu.Lock()
	info.columns[tableName] = loaded
	info.mu.Unlock()
	return loaded[lowerCol]
}
