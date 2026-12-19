package assistant

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

const maxPersistedToolOutputRunes = 4000

type liveTurnState struct {
	turnID       string
	msgID        string
	model        string
	seq          int64
	compacting   bool
	text         strings.Builder
	thinking     strings.Builder
	activities   []ToolActivity
	citations    []Citation
	genMetrics   *GenerationMetrics
	contextUsage *ContextUsage
}

type liveTurnSnapshot struct {
	turnID       string
	msgID        string
	model        string
	seq          int64
	compacting   bool
	text         string
	thinking     string
	activities   []ToolActivity
	citations    []Citation
	genMetrics   *GenerationMetrics
	contextUsage *ContextUsage
}

func (l *liveTurnState) snapshotLocked(unfinishedActivityStatus string) liveTurnSnapshot {
	snap := liveTurnSnapshot{
		turnID:     l.turnID,
		msgID:      l.msgID,
		model:      l.model,
		seq:        l.seq,
		compacting: l.compacting,
		text:       l.text.String(),
		thinking:   l.thinking.String(),
		citations:  append([]Citation(nil), l.citations...),
	}
	if unfinishedActivityStatus != "" {
		snap.activities = finalizeActivitiesForPersist(l.activities, unfinishedActivityStatus)
	} else {
		snap.activities = append([]ToolActivity(nil), l.activities...)
	}
	if l.genMetrics != nil {
		cp := *l.genMetrics
		snap.genMetrics = &cp
	}
	if l.contextUsage != nil {
		cp := *l.contextUsage
		snap.contextUsage = &cp
	}
	return snap
}

func finalizeActivitiesForPersist(acts []ToolActivity, unfinishedStatus string) []ToolActivity {
	if len(acts) == 0 {
		return nil
	}
	out := make([]ToolActivity, len(acts))
	for i, a := range acts {
		if a.Status == "running" {
			a.Status = unfinishedStatus
			if unfinishedStatus == "error" {
				a.IsError = true
			}
		}
		if a.Output != "" {
			a.Output = truncateRunes(a.Output, maxPersistedToolOutputRunes)
		}
		out[i] = a
	}
	return out
}

func mergeLiveCitations(prev, added []Citation) []Citation {
	if len(added) == 0 {
		return prev
	}
	byKey := make(map[string]Citation, len(prev)+len(added))
	order := make([]string, 0, len(prev)+len(added))
	for _, c := range prev {
		k := c.ConvLID + ":" + c.MsgLID
		if _, exists := byKey[k]; !exists {
			order = append(order, k)
		}
		byKey[k] = c
	}
	for _, c := range added {
		k := c.ConvLID + ":" + c.MsgLID
		if _, exists := byKey[k]; !exists {
			order = append(order, k)
		}
		byKey[k] = c
	}
	out := make([]Citation, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	return out
}

type preparedTurnHistory struct {
	replaceUserIdx       int
	history              []sidecarHistoryMessage
	compactionSummary    string
	clearStaleCompaction bool
}

// prepareTurnHistory computes the prior message slice and compaction boundary for a new or retried turn.
func prepareTurnHistory(th Thread, replaceMessageID string) preparedTurnHistory {
	res := preparedTurnHistory{replaceUserIdx: -1}
	if replaceID := strings.TrimSpace(replaceMessageID); replaceID != "" {
		replaceIdx := -1
		for i := range th.Messages {
			if th.Messages[i].ID == replaceID {
				replaceIdx = i
				break
			}
		}
		if replaceIdx >= 0 {
			for j := replaceIdx - 1; j >= 0; j-- {
				if th.Messages[j].Role == "user" {
					res.replaceUserIdx = j
					break
				}
			}
		}
	}

	historySrc := th.Messages
	if res.replaceUserIdx >= 0 {
		historySrc = th.Messages[:res.replaceUserIdx]
	}
	if th.Compaction != nil && strings.TrimSpace(th.Compaction.Summary) != "" && th.Compaction.FirstKeptMsgID != "" {
		keptIdx := -1
		for i, msg := range historySrc {
			if msg.ID == th.Compaction.FirstKeptMsgID {
				keptIdx = i
				break
			}
		}
		if keptIdx >= 0 {
			res.compactionSummary = th.Compaction.Summary
			historySrc = historySrc[keptIdx:]
		} else if res.replaceUserIdx >= 0 && res.replaceUserIdx < len(th.Messages) && th.Messages[res.replaceUserIdx].ID == th.Compaction.FirstKeptMsgID {
			res.compactionSummary = th.Compaction.Summary
			historySrc = nil
		} else if res.replaceUserIdx >= 0 {
			res.clearStaleCompaction = true
		}
	}

	res.history = make([]sidecarHistoryMessage, 0, len(historySrc))
	for _, msg := range historySrc {
		if msg.Role != "user" && msg.Role != "assistant" {
			continue
		}
		if strings.TrimSpace(msg.Content) == "" {
			continue
		}
		res.history = append(res.history, sidecarHistoryMessage{
			ID:      msg.ID,
			Role:    msg.Role,
			Content: msg.Content,
		})
	}
	return res
}

type turnResolveDeps struct {
	ensureMCP    func(ctx context.Context) (string, string, error)
	resolveLLM   func(ctx context.Context) (sidecarLlmConfig, func(), func(), error)
	selfUserName func() string
}

// turnCoordinator owns in-flight turn tracking, live thread overlay (preventing snapshot skew on
// session switch), streaming event reduction, atomic persistence, and cancellation.
type turnCoordinator struct {
	mu       sync.Mutex
	cancels  map[string]context.CancelFunc // turnID -> cancel
	live     map[string]*liveTurnState     // threadID -> active turn
	store    *threadStore
	runner   agentRunner
	onStream func(StreamEvent)
}

func newTurnCoordinator(store *threadStore, runner agentRunner, onStream func(StreamEvent)) *turnCoordinator {
	return &turnCoordinator{
		cancels:  make(map[string]context.CancelFunc),
		live:     make(map[string]*liveTurnState),
		store:    store,
		runner:   runner,
		onStream: onStream,
	}
}

func (tc *turnCoordinator) emit(ev StreamEvent) {
	if tc.onStream != nil {
		tc.onStream(ev)
	}
}

func (tc *turnCoordinator) OverlayThread(threadID string) (Thread, error) {
	// Check live BEFORE reading disk so we never suffer snapshot skew:
	// terminal persistence writes disk BEFORE deleting live[threadID].
	tc.mu.Lock()
	preLive := tc.live[threadID]
	tc.mu.Unlock()

	th, err := tc.store.Get(threadID)
	if err != nil {
		return Thread{}, err
	}

	tc.mu.Lock()
	live := tc.live[threadID]
	if live != nil {
		snap := live.snapshotLocked("")
		tc.mu.Unlock()
		applyOverlayToThread(&th, snap)
		return th, nil
	}
	tc.mu.Unlock()

	if preLive != nil {
		if fresh, ferr := tc.store.Get(threadID); ferr == nil {
			return fresh, nil
		}
	}
	return th, nil
}

func applyOverlayToThread(th *Thread, snap liveTurnSnapshot) {
	th.ActiveTurnID = snap.turnID
	th.StreamingMessageID = snap.msgID
	th.StreamSeq = snap.seq
	th.Compacting = snap.compacting
	if snap.contextUsage != nil {
		cp := *snap.contextUsage
		th.ContextUsage = &cp
	}
	for i := range th.Messages {
		if th.Messages[i].ID == snap.msgID {
			th.Messages[i].Content = snap.text
			th.Messages[i].Thinking = snap.thinking
			th.Messages[i].Activities = snap.activities
			th.Messages[i].Citations = snap.citations
			if snap.model != "" {
				th.Messages[i].Model = snap.model
			}
			if snap.genMetrics != nil {
				th.Messages[i].GenerationMetrics = snap.genMetrics
			}
			return
		}
	}
	th.Messages = append(th.Messages, Message{
		ID:                snap.msgID,
		Role:              "assistant",
		Content:           snap.text,
		Thinking:          snap.thinking,
		Activities:        snap.activities,
		Citations:         snap.citations,
		Model:             snap.model,
		GenerationMetrics: snap.genMetrics,
		CreatedAt:         time.Now().UnixMilli(),
	})
}

func (tc *turnCoordinator) CancelThread(threadID string) {
	tc.mu.Lock()
	if live := tc.live[threadID]; live != nil {
		if cancel, ok := tc.cancels[live.turnID]; ok {
			cancel()
			delete(tc.cancels, live.turnID)
		}
		delete(tc.live, threadID)
	}
	tc.mu.Unlock()
}

func (tc *turnCoordinator) Abort(turnID string) {
	tc.mu.Lock()
	cancel := tc.cancels[turnID]
	delete(tc.cancels, turnID)
	tc.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if tc.runner != nil {
		go tc.runner.AbortTurn(turnID)
	}
}

func (tc *turnCoordinator) CancelAll() {
	tc.mu.Lock()
	for id, cancel := range tc.cancels {
		cancel()
		delete(tc.cancels, id)
	}
	clear(tc.live)
	tc.mu.Unlock()
}

func (tc *turnCoordinator) Start(req SendMessageReq, deps turnResolveDeps) (SendMessageResp, error) {
	prompt := strings.TrimSpace(req.Content)
	if prompt == "" {
		return SendMessageResp{}, errors.New("消息内容不能为空")
	}

	var (
		th  Thread
		err error
	)
	if strings.TrimSpace(req.ThreadID) == "" {
		title := strings.TrimSpace(req.Title)
		if title == "" {
			title = truncateRunes(strings.ReplaceAll(prompt, "\n", " "), 24)
		}
		th, err = tc.store.Create(title, req.Bindings)
		if err != nil {
			return SendMessageResp{}, err
		}
	} else {
		th, err = tc.store.Get(req.ThreadID)
		if err != nil {
			return SendMessageResp{}, err
		}
	}

	prep := prepareTurnHistory(th, req.ReplaceMessageID)

	now := time.Now().UnixMilli()
	turnID := newID("turn")
	userMsgID := newID("msg")
	if prep.replaceUserIdx >= 0 {
		userMsgID = th.Messages[prep.replaceUserIdx].ID
	}
	asstMsgID := newID("msg")

	activeBindings := req.Bindings
	if len(activeBindings) == 0 {
		activeBindings = th.Bindings
	}

	userMsg := Message{
		ID:        userMsgID,
		Role:      "user",
		Content:   prompt,
		Bindings:  append([]ContextBinding(nil), activeBindings...),
		CreatedAt: now,
	}
	asstPlaceholder := Message{
		ID:        asstMsgID,
		Role:      "assistant",
		Content:   "",
		CreatedAt: now + 1,
	}

	_, err = tc.store.Update(th.ID, func(cur *Thread) {
		if cur.Title == "" || cur.Title == "新对话" {
			cur.Title = truncateRunes(strings.ReplaceAll(prompt, "\n", " "), 24)
		}
		if len(req.Bindings) > 0 {
			cur.Bindings = append([]ContextBinding(nil), req.Bindings...)
		}
		if prep.clearStaleCompaction {
			cur.Compaction = nil
		}
		if prep.replaceUserIdx >= 0 && prep.replaceUserIdx < len(cur.Messages) {
			cur.Messages = append(cur.Messages[:prep.replaceUserIdx+1], asstPlaceholder)
		} else {
			cur.Messages = append(cur.Messages, userMsg, asstPlaceholder)
		}
	})
	if err != nil {
		return SendMessageResp{}, err
	}

	turnCtx, cancel := context.WithCancel(context.Background())
	live := &liveTurnState{turnID: turnID, msgID: asstMsgID}
	tc.mu.Lock()
	if prev := tc.live[th.ID]; prev != nil {
		if prevCancel, ok := tc.cancels[prev.turnID]; ok {
			prevCancel()
			delete(tc.cancels, prev.turnID)
		}
	}
	tc.cancels[turnID] = cancel
	tc.live[th.ID] = live
	tc.mu.Unlock()

	go tc.runAsync(turnCtx, cancel, live, th.ID, turnID, userMsgID, asstMsgID, prompt, prep.history, prep.compactionSummary, activeBindings, deps)

	return SendMessageResp{
		ThreadID:           th.ID,
		TurnID:             turnID,
		UserMessageID:      userMsgID,
		AssistantMessageID: asstMsgID,
	}, nil
}

func (tc *turnCoordinator) runAsync(
	ctx context.Context,
	cancel context.CancelFunc,
	live *liveTurnState,
	threadID, turnID, userMsgID, msgID, prompt string,
	history []sidecarHistoryMessage,
	compactionSummary string,
	bindings []ContextBinding,
	deps turnResolveDeps,
) {
	isCurrentLive := func() bool {
		tc.mu.Lock()
		ok := tc.live[threadID] == live
		tc.mu.Unlock()
		return ok
	}
	clearLive := func() {
		tc.mu.Lock()
		delete(tc.cancels, turnID)
		if tc.live[threadID] == live {
			delete(tc.live, threadID)
		}
		tc.mu.Unlock()
	}
	defer func() {
		clearLive()
		cancel()
	}()

	emitIfCurrent := func(ev StreamEvent) {
		if isCurrentLive() {
			tc.emit(ev)
		}
	}

	persistAndFinish := func(
		evType string,
		stopReason string,
		errMsg string,
		overrideText string,
		overrideThink string,
		overrideCites []Citation,
		overrideModel string,
		overrideMetrics *GenerationMetrics,
		overrideCtx *ContextUsage,
		durMs int64,
		preserveExistingOnError bool,
	) {
		unfinished := "completed"
		if stopReason == "aborted" {
			unfinished = "aborted"
		} else if stopReason == "error" {
			unfinished = "error"
		}

		tc.mu.Lock()
		if tc.live[threadID] != live {
			tc.mu.Unlock()
			return
		}
		live.compacting = false
		live.seq++
		snap := live.snapshotLocked(unfinished)
		tc.mu.Unlock()

		finalText := overrideText
		if finalText == "" {
			finalText = snap.text
		}
		finalThink := overrideThink
		if finalThink == "" {
			finalThink = snap.thinking
		}
		finalCites := overrideCites
		if len(finalCites) == 0 && len(snap.citations) > 0 && overrideText == "" {
			finalCites = snap.citations
		}
		finalModel := overrideModel
		if finalModel == "" {
			finalModel = snap.model
		}
		finalMetrics := overrideMetrics
		if finalMetrics == nil {
			finalMetrics = snap.genMetrics
		}
		finalCtx := overrideCtx
		if finalCtx == nil {
			finalCtx = snap.contextUsage
		}

		_, _ = tc.store.Update(threadID, func(th *Thread) {
			if finalCtx != nil && !preserveExistingOnError {
				cp := *finalCtx
				th.ContextUsage = &cp
			}
			for i := range th.Messages {
				if th.Messages[i].ID == msgID {
					if preserveExistingOnError {
						if finalText != "" {
							th.Messages[i].Content = finalText
						}
						if finalThink != "" {
							th.Messages[i].Thinking = finalThink
						}
						if len(snap.activities) > 0 {
							th.Messages[i].Activities = snap.activities
						}
						if len(finalCites) > 0 {
							th.Messages[i].Citations = finalCites
						}
						if finalModel != "" {
							th.Messages[i].Model = finalModel
						}
						th.Messages[i].Error = errMsg
						th.Messages[i].StopReason = "error"
					} else {
						th.Messages[i].Content = finalText
						th.Messages[i].Thinking = finalThink
						th.Messages[i].Activities = snap.activities
						th.Messages[i].Citations = finalCites
						if finalModel != "" {
							th.Messages[i].Model = finalModel
						}
						th.Messages[i].StopReason = stopReason
						th.Messages[i].DurationMs = durMs
						th.Messages[i].GenerationMetrics = finalMetrics
					}
					break
				}
			}
		})
		clearLive()

		if evType == "error" {
			tc.emit(StreamEvent{
				ThreadID:  threadID,
				TurnID:    turnID,
				MessageID: msgID,
				Seq:       snap.seq,
				Type:      "error",
				Error:     errMsg,
			})
			return
		}
		tc.emit(StreamEvent{
			ThreadID:          threadID,
			TurnID:            turnID,
			MessageID:         msgID,
			Seq:               snap.seq,
			Type:              "done",
			Text:              finalText,
			Thinking:          finalThink,
			Citations:         finalCites,
			Model:             finalModel,
			StopReason:        stopReason,
			DurationMs:        durMs,
			GenerationMetrics: finalMetrics,
			ContextUsage:      finalCtx,
		})
	}

	abortTurn := func() {
		persistAndFinish("done", "aborted", "", "", "", nil, "", nil, nil, 0, false)
	}
	failTurn := func(errMsg string) {
		persistAndFinish("error", "error", errMsg, "", "", nil, "", nil, nil, 0, true)
	}

	if deps.ensureMCP == nil {
		failTurn("内置只读数据接口未初始化")
		return
	}
	mcpURL, mcpToken, err := deps.ensureMCP(ctx)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			abortTurn()
			return
		}
		failTurn("连接本机只读数据服务失败：" + err.Error())
		return
	}

	llmCfg, touchLocal, releaseLocal, err := deps.resolveLLM(ctx)
	if releaseLocal != nil {
		defer releaseLocal()
	}
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			abortTurn()
			return
		}
		failTurn(err.Error())
		return
	}

	selfName := ""
	if deps.selfUserName != nil {
		selfName = strings.TrimSpace(deps.selfUserName())
	}

	var (
		finalModel   = llmCfg.Model
		terminalSent bool
	)

	tc.mu.Lock()
	live.model = finalModel
	tc.mu.Unlock()

	streamErr := tc.runner.StreamTurn(ctx, sidecarTurnReq{
		TurnID:            turnID,
		ThreadID:          threadID,
		UserMessageID:     userMsgID,
		UserMessage:       prompt,
		History:           history,
		CompactionSummary: compactionSummary,
		Bindings:          bindings,
		SelfUserName:      selfName,
		MCP:               sidecarMcpConfig{URL: mcpURL, Token: mcpToken},
		LLM:               llmCfg,
	}, func(ev sidecarTurnEvent) {
		if touchLocal != nil {
			touchLocal()
		}
		if !isCurrentLive() {
			return
		}
		switch ev.Type {
		case "start":
			if ev.Model != "" {
				finalModel = ev.Model
			}
			tc.mu.Lock()
			live.model = finalModel
			live.seq++
			seq := live.seq
			tc.mu.Unlock()
			emitIfCurrent(StreamEvent{
				ThreadID: threadID, TurnID: turnID, MessageID: msgID, Seq: seq,
				Type: "start", Model: finalModel,
			})
		case "compacting":
			tc.mu.Lock()
			live.compacting = true
			live.seq++
			seq := live.seq
			tc.mu.Unlock()
			emitIfCurrent(StreamEvent{
				ThreadID: threadID, TurnID: turnID, MessageID: msgID, Seq: seq,
				Type: "compacting",
			})
		case "compaction_done":
			tc.mu.Lock()
			live.compacting = false
			live.seq++
			seq := live.seq
			tc.mu.Unlock()
			var cs *CompactionState
			summary := strings.TrimSpace(ev.Summary)
			firstKept := strings.TrimSpace(ev.FirstKeptMsgID)
			if summary != "" && firstKept != "" {
				cs = &CompactionState{
					Summary:        summary,
					FirstKeptMsgID: firstKept,
					TokensBefore:   ev.TokensBefore,
					TokensAfter:    ev.TokensAfter,
					CompactedAt:    time.Now().UnixMilli(),
				}
				if isCurrentLive() {
					_, _ = tc.store.Update(threadID, func(th *Thread) {
						th.Compaction = cs
					})
				}
			}
			emitIfCurrent(StreamEvent{
				ThreadID: threadID, TurnID: turnID, MessageID: msgID, Seq: seq,
				Type: "compaction_done", Compaction: cs,
			})
		case "context_usage":
			if ev.ContextUsage == nil {
				return
			}
			cp := *ev.ContextUsage
			tc.mu.Lock()
			live.contextUsage = &cp
			live.seq++
			seq := live.seq
			tc.mu.Unlock()
			emitIfCurrent(StreamEvent{
				ThreadID: threadID, TurnID: turnID, MessageID: msgID, Seq: seq,
				Type: "context_usage", ContextUsage: &cp,
			})
		case "generation_metrics":
			if ev.GenerationMetrics == nil {
				return
			}
			cp := *ev.GenerationMetrics
			tc.mu.Lock()
			live.genMetrics = &cp
			live.seq++
			seq := live.seq
			tc.mu.Unlock()
			emitIfCurrent(StreamEvent{
				ThreadID: threadID, TurnID: turnID, MessageID: msgID, Seq: seq,
				Type: "generation_metrics", GenerationMetrics: &cp,
			})
		case "thinking_delta":
			tc.mu.Lock()
			live.compacting = false
			live.thinking.WriteString(ev.Delta)
			live.seq++
			seq := live.seq
			tc.mu.Unlock()
			emitIfCurrent(StreamEvent{
				ThreadID: threadID, TurnID: turnID, MessageID: msgID, Seq: seq,
				Type: "thinking_delta", Delta: ev.Delta,
			})
		case "tool_start":
			tc.mu.Lock()
			live.compacting = false
			live.activities = append(live.activities, ToolActivity{
				ID:         ev.ToolCallID,
				ToolCallID: ev.ToolCallID,
				ToolName:   ev.ToolName,
				Input:      ev.Input,
				Status:     "running",
				Timestamp:  time.Now().UnixMilli(),
			})
			live.seq++
			seq := live.seq
			tc.mu.Unlock()
			emitIfCurrent(StreamEvent{
				ThreadID: threadID, TurnID: turnID, MessageID: msgID, Seq: seq,
				Type: "tool_start", ToolCallID: ev.ToolCallID, ToolName: ev.ToolName, ToolInput: ev.Input,
			})
		case "tool_result":
			status := "completed"
			if ev.IsError {
				status = "error"
			}
			tc.mu.Lock()
			updated := false
			for i := range live.activities {
				if live.activities[i].ToolCallID == ev.ToolCallID {
					live.activities[i].Output = ev.Content
					live.activities[i].Status = status
					live.activities[i].IsError = ev.IsError
					live.activities[i].DurationMs = ev.DurationMs
					updated = true
					break
				}
			}
			if !updated {
				live.activities = append(live.activities, ToolActivity{
					ID:         ev.ToolCallID,
					ToolCallID: ev.ToolCallID,
					ToolName:   ev.ToolName,
					Input:      ev.Input,
					Output:     ev.Content,
					Status:     status,
					IsError:    ev.IsError,
					DurationMs: ev.DurationMs,
					Timestamp:  time.Now().UnixMilli(),
				})
			}
			live.citations = mergeLiveCitations(live.citations, ev.Citations)
			live.seq++
			seq := live.seq
			tc.mu.Unlock()
			emitIfCurrent(StreamEvent{
				ThreadID: threadID, TurnID: turnID, MessageID: msgID, Seq: seq,
				Type: "tool_result", ToolCallID: ev.ToolCallID, ToolName: ev.ToolName,
				ToolInput: ev.Input, ToolOutput: ev.Content, IsError: ev.IsError,
				DurationMs: ev.DurationMs, Citations: ev.Citations,
			})
		case "text_delta":
			tc.mu.Lock()
			live.compacting = false
			live.text.WriteString(ev.Delta)
			live.seq++
			seq := live.seq
			tc.mu.Unlock()
			emitIfCurrent(StreamEvent{
				ThreadID: threadID, TurnID: turnID, MessageID: msgID, Seq: seq,
				Type: "text_delta", Delta: ev.Delta,
			})
		case "done":
			terminalSent = true
			persistAndFinish(
				"done",
				ev.StopReason,
				"",
				ev.Text,
				ev.Thinking,
				ev.Citations,
				finalModel,
				ev.GenerationMetrics,
				ev.ContextUsage,
				ev.DurationMs,
				false,
			)
		case "error":
			terminalSent = true
			failTurn(ev.Error)
		}
	})

	if !terminalSent && isCurrentLive() {
		if ctx.Err() != nil || errors.Is(streamErr, context.Canceled) {
			abortTurn()
			return
		}
		if streamErr != nil {
			failTurn(streamErr.Error())
			return
		}
		failTurn("智能助手流式连接意外中断，请重试")
	}
}
