package engine

import (
	"errors"

	"wememo/internal/glimmer"
	"wememo/internal/mirror"
)

// GetGlimmerBase returns the full-history Glimmer v5 BaseStore computed directly from mirrored
// Info.db + Session.db, backed by a fingerprint-keyed JSON cache (< 3 ms warm).
func (e *Engine) GetGlimmerBase(force bool) (*glimmer.BaseStore, error) {
	e.mu.RLock()
	cached := e.glimmerBase
	cachePath := e.insightsCachePath
	mgr := e.mgr
	epoch := e.stateEpoch
	st := e.state
	e.mu.RUnlock()

	if !force && cached != nil {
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
	fingerprint := glimmer.ComputeDBFingerprint(fpPaths...)

	var (
		store *glimmer.BaseStore
		err   error
	)
	if len(st.convList) > 0 || len(st.userNames) > 0 {
		store, err = glimmer.LoadOrBuildBaseStoreWithDirectory(cachePath, fingerprint, infoDB, e.buildGlimmerDirectory(st), force)
	} else {
		store, err = glimmer.LoadOrBuildBaseStore(cachePath, fingerprint, infoDB, sessDB, st.selfUID, force)
	}
	if err != nil {
		return nil, err
	}

	e.mu.Lock()
	if e.stateEpoch == epoch {
		e.glimmerBase = store
	}
	e.mu.Unlock()
	return store, nil
}
