package engine

import (
	"errors"

	"wememo/internal/analytics"
	"wememo/internal/mirror"
)

// GetGlimmerStats returns Glimmer (拾光) analytics computed directly from mirrored Info.db + Session.db,
// backed by a fingerprint-keyed JSON cache (< 3 ms warm).
func (e *Engine) GetGlimmerStats() (*analytics.Stats, error) {
	e.mu.RLock()
	cached := e.glimmerStats
	cachePath := e.insightsCachePath
	mgr := e.mgr
	epoch := e.stateEpoch
	st := e.state
	e.mu.RUnlock()

	if cached != nil {
		return cached, nil
	}
	if mgr == nil {
		return nil, errors.New("镜像管理器未初始化")
	}
	if st == nil {
		st = newEmptyState()
	}

	infoDB := mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return nil, errors.New("消息数据库未就绪")
	}
	sessDB := mgr.DB(mirror.DBSession)

	// Prefer stable source DB (+WAL) paths so insights.json survives mirror rebuilds across restarts.
	status := mgr.Status()
	var fpPaths []string
	for _, key := range []string{mirror.DBInfo, mirror.DBSession} {
		ds, ok := status.DBStatuses[key]
		if !ok {
			continue
		}
		if ds.SourcePath != "" {
			fpPaths = append(fpPaths, ds.SourcePath)
		} else if ds.MirrorPath != "" {
			fpPaths = append(fpPaths, ds.MirrorPath)
		}
	}
	fingerprint := analytics.ComputeDBFingerprint(fpPaths...)

	stats, err := analytics.LoadOrBuildCache(cachePath, fingerprint, infoDB, sessDB, st.selfUID)
	if err != nil {
		return nil, err
	}

	e.mu.Lock()
	if e.stateEpoch == epoch {
		e.glimmerStats = stats
	}
	e.mu.Unlock()
	return stats, nil
}
