package kg

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"wememo/internal/docindex"
)

// syncCoordinator owns incremental/full sync execution, user pause/resume state,
// periodic auto-sync scheduling, and post-sync analytics precomputation.
type syncCoordinator struct {
	mu     sync.Mutex
	state  SyncProgress
	cancel context.CancelFunc
	done   chan struct{}
	paused bool

	autoMu       sync.Mutex
	disableAuto  bool
	initialDelay time.Duration
	intervalTest time.Duration
	autoCancel   context.CancelFunc
	autoDone     chan struct{}
	nextAutoAt   time.Time

	precomputeMu     sync.Mutex
	precomputeCancel context.CancelFunc
	precomputeDone   chan struct{}

	onProgress func(SyncProgress)
}

func newSyncCoordinator(disableAuto bool, initialDelay, intervalOverride time.Duration, onProgress func(SyncProgress)) *syncCoordinator {
	return &syncCoordinator{
		state:        SyncProgress{Stage: "idle", StageLabel: "未开始同步"},
		disableAuto:  disableAuto,
		initialDelay: initialDelay,
		intervalTest: intervalOverride,
		onProgress:   onProgress,
	}
}

func (s *syncCoordinator) Snapshot() SyncProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *syncCoordinator) Watermark() (int64, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.LastSyncedID, s.state.LastSyncUnix
}

func (s *syncCoordinator) IsActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done != nil || s.state.Running
}

func (s *syncCoordinator) IsPaused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused
}

func (s *syncCoordinator) ClearPaused() {
	s.mu.Lock()
	s.paused = false
	s.mu.Unlock()
}

func (s *syncCoordinator) HydrateWatermark(wm syncWatermark) {
	s.mu.Lock()
	s.state.LastSyncedID = wm.LastLID
	s.state.LastSyncUnix = wm.LastSyncUnix
	s.state.LastSyncText = FormatUnixBeijing(wm.LastSyncUnix)
	s.paused = wm.UserPaused
	if wm.UserPaused {
		s.state.Stage = "paused"
		s.state.StageLabel = "已暂停"
		s.state.Detail = "上次任务已暂停，点击继续即可从断点恢复"
	}
	s.mu.Unlock()
}

func (s *syncCoordinator) ResetIdle() {
	s.mu.Lock()
	s.paused = false
	s.state = SyncProgress{Stage: "idle"}
	s.mu.Unlock()
	s.emit(SyncProgress{Stage: "idle"})
}

func (s *syncCoordinator) emit(p SyncProgress) {
	if s.onProgress != nil {
		s.onProgress(p)
	}
}

func (s *syncCoordinator) NextAutoSyncTime() time.Time {
	s.autoMu.Lock()
	defer s.autoMu.Unlock()
	return s.nextAutoAt
}

func (s *syncCoordinator) StopAutoLoop() {
	s.autoMu.Lock()
	cancel := s.autoCancel
	done := s.autoDone
	s.autoCancel = nil
	s.autoDone = nil
	s.nextAutoAt = time.Time{}
	s.autoMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (s *syncCoordinator) StartAutoLoop(cfg Config, tryTick func()) {
	s.StopAutoLoop()
	s.autoMu.Lock()
	if s.disableAuto || !cfg.Enabled || cfg.AutoSyncMinutes <= 0 {
		s.autoMu.Unlock()
		return
	}
	interval := time.Duration(cfg.AutoSyncMinutes) * time.Minute
	if s.intervalTest > 0 {
		interval = s.intervalTest
	}
	initialDelay := s.initialDelay
	if initialDelay <= 0 {
		initialDelay = defaultAutoSyncInitialDelay
	}
	if initialDelay > interval {
		initialDelay = interval
	}
	autoCtx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})
	s.autoCancel = cancel
	s.autoDone = doneCh
	s.nextAutoAt = time.Now().Add(initialDelay)
	s.autoMu.Unlock()

	go func() {
		defer close(doneCh)
		firstTimer := time.NewTimer(initialDelay)
		defer firstTimer.Stop()
		select {
		case <-autoCtx.Done():
			return
		case <-firstTimer.C:
		}

		tryTick()
		s.autoMu.Lock()
		s.nextAutoAt = time.Now().Add(interval)
		s.autoMu.Unlock()

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-autoCtx.Done():
				return
			case <-ticker.C:
				tryTick()
				s.autoMu.Lock()
				s.nextAutoAt = time.Now().Add(interval)
				s.autoMu.Unlock()
			}
		}
	}()
}

// Pause pauses an active background sync while preserving flushed batches.
func (s *syncCoordinator) Pause() {
	s.mu.Lock()
	cancel := s.cancel
	if cancel != nil || s.state.Running {
		s.paused = true
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// CancelAndWait cancels any running sync and waits up to timeout (0 = wait indefinitely).
func (s *syncCoordinator) CancelAndWait(timeout time.Duration) {
	s.mu.Lock()
	cancel := s.cancel
	done := s.done
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		if timeout <= 0 {
			<-done
			return
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
	}
}

func (s *syncCoordinator) CancelPrecomputeAndWait() {
	s.precomputeMu.Lock()
	cancel := s.precomputeCancel
	done := s.precomputeDone
	s.precomputeCancel = nil
	s.precomputeDone = nil
	s.precomputeMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (s *syncCoordinator) LaunchPrecompute(fn func(ctx context.Context, curYear string)) {
	s.precomputeMu.Lock()
	if s.precomputeDone != nil {
		s.precomputeMu.Unlock()
		return
	}
	pctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	doneCh := make(chan struct{})
	s.precomputeCancel = cancel
	s.precomputeDone = doneCh
	s.precomputeMu.Unlock()

	go func() {
		defer close(doneCh)
		defer cancel()
		defer func() {
			s.precomputeMu.Lock()
			if s.precomputeDone == doneCh {
				s.precomputeCancel = nil
				s.precomputeDone = nil
			}
			s.precomputeMu.Unlock()
		}()
		curYear := strconv.Itoa(time.Now().In(time.FixedZone("CST", 8*3600)).Year())
		fn(pctx, curYear)
	}()
}

type syncRunDeps struct {
	client           graphQueryer
	embedder         embedderPort
	cfg              Config
	ds               DataSource
	docExtractor     *docindex.Extractor
	fullRebuild      bool
	isAuto           bool
	invalidateCounts func()
	stopLocalRunner  func()
	onDataChanged    func()
}

func (s *syncCoordinator) Launch(deps syncRunDeps) error {
	s.mu.Lock()
	if s.done != nil || s.state.Running {
		s.mu.Unlock()
		return errors.New("索引正在同步中，请稍候")
	}
	sctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})
	s.cancel = cancel
	s.done = doneCh
	prevState := s.state
	var initProg SyncProgress
	if !deps.isAuto {
		stageLabel := "正在准备同步数据"
		if deps.fullRebuild {
			stageLabel = "正在清空旧数据并重新构建"
		}
		initProg = SyncProgress{
			Running:      true,
			Stage:        "scan",
			StageLabel:   stageLabel,
			Percent:      1,
			LastSyncUnix: s.state.LastSyncUnix,
			LastSyncText: s.state.LastSyncText,
			LastSyncedID: s.state.LastSyncedID,
		}
		s.state = initProg
	}
	s.mu.Unlock()
	if deps.invalidateCounts != nil {
		deps.invalidateCounts()
	}
	if !deps.isAuto {
		s.emit(initProg)
	}

	go func() {
		defer close(doneCh)
		defer cancel()

		var lastEmit time.Time
		var lastStage string
		var lastLabel string
		finalProg, noOp, err := runIncrementalSync(sctx, deps.client, deps.embedder, deps.ds, deps.cfg, deps.docExtractor, deps.fullRebuild, deps.isAuto, func(p SyncProgress) {
			now := time.Now()
			s.mu.Lock()
			if p.LastSyncUnix == 0 {
				p.LastSyncUnix = s.state.LastSyncUnix
				p.LastSyncText = s.state.LastSyncText
				p.LastSyncedID = s.state.LastSyncedID
			}
			s.state = p
			stageChanged := p.Stage != lastStage
			labelChanged := p.StageLabel != lastLabel
			shouldEmit := !p.Running || stageChanged || labelChanged || p.Percent == 100 || now.Sub(lastEmit) >= 250*time.Millisecond
			if shouldEmit {
				lastStage = p.Stage
				lastLabel = p.StageLabel
				lastEmit = now
			}
			s.mu.Unlock()

			if stageChanged && deps.invalidateCounts != nil {
				deps.invalidateCounts()
			}
			if shouldEmit {
				s.emit(p)
			}
		})

		if err != nil {
			s.mu.Lock()
			pausedByUser := s.paused
			s.mu.Unlock()

			if deps.isAuto && errors.Is(err, context.Canceled) && !pausedByUser {
				if deps.invalidateCounts != nil {
					deps.invalidateCounts()
				}
				s.mu.Lock()
				wasRunning := s.state.Running
				s.state = prevState
				s.cancel = nil
				s.done = nil
				s.mu.Unlock()
				if wasRunning {
					s.emit(prevState)
				}
				return
			}
			stage := "error"
			label := "同步失败"
			detail := err.Error()
			lastErr := err.Error()
			if errors.Is(err, context.Canceled) {
				if pausedByUser {
					stage = "paused"
					label = "已暂停"
					detail = "进度已保存并释放模型内存，可随时继续"
					lastErr = ""
					cpCtx, cpCancel := context.WithTimeout(context.Background(), 3*time.Second)
					markSyncUserPaused(cpCtx, deps.client)
					cpCancel()
					if deps.stopLocalRunner != nil {
						deps.stopLocalRunner()
					}
				} else {
					stage = "canceled"
					label = "已取消同步"
				}
			}
			if deps.invalidateCounts != nil {
				deps.invalidateCounts()
			}
			s.mu.Lock()
			errProg := SyncProgress{
				Running:      false,
				Stage:        stage,
				StageLabel:   label,
				Percent:      s.state.Percent,
				Done:         s.state.Done,
				Total:        s.state.Total,
				Detail:       detail,
				LastError:    lastErr,
				LastSyncUnix: s.state.LastSyncUnix,
				LastSyncText: s.state.LastSyncText,
				LastSyncedID: s.state.LastSyncedID,
			}
			s.state = errProg
			s.cancel = nil
			s.done = nil
			s.mu.Unlock()
			s.emit(errProg)
			return
		}

		if deps.invalidateCounts != nil {
			deps.invalidateCounts()
		}
		s.mu.Lock()
		if !(deps.isAuto && noOp) {
			s.state = finalProg
		}
		s.cancel = nil
		s.done = nil
		s.mu.Unlock()

		if !noOp && deps.onDataChanged != nil {
			deps.onDataChanged()
		}
	}()

	return nil
}
