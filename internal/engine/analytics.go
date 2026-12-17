package engine

import (
	"errors"
	"path/filepath"

	"wememo/internal/analytics"
	"wememo/internal/mirror"
)

// GetGlimmerStats returns Glimmer (拾光) analytics computed directly from mirrored Info.db + Session.db,
// backed by a fingerprint-keyed JSON cache (< 3 ms warm). In offline bundle mode, it first loads
// precomputed <bundleDir>/insights.json for instant offline rendering before falling back to BuildFromDB.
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

	if mgr.IsOffline() {
		if bundleDir := mgr.OfflineBundleDir(); bundleDir != "" {
			insightsPath := filepath.Join(bundleDir, "insights.json")
			if stats, ok := analytics.LoadUnverifiedInsights(insightsPath); ok {
				e.mu.Lock()
				if e.stateEpoch == epoch {
					e.glimmerStats = stats
				}
				e.mu.Unlock()
				return stats, nil
			}
		}
		stats, err := analytics.BuildFromDB(infoDB, sessDB, st.selfUID)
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

	// Build fingerprint from mirrored DB (+WAL) paths, falling back to source paths only if mirror path is empty.
	status := mgr.Status()
	var fpPaths []string
	for _, key := range []string{mirror.DBInfo, mirror.DBSession} {
		ds, ok := status.DBStatuses[key]
		if !ok {
			continue
		}
		if ds.MirrorPath != "" {
			fpPaths = append(fpPaths, ds.MirrorPath)
		} else if ds.SourcePath != "" {
			fpPaths = append(fpPaths, ds.SourcePath)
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
