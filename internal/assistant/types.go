package assistant

// ContextBinding represents a pinned conversation, colleague, document, or topic attached to an assistant turn.
type ContextBinding struct {
	Kind    string `json:"kind"` // "conv" | "person" | "doc" | "topic"
	ID      string `json:"id"`
	Label   string `json:"label"`
	Meta    string `json:"meta,omitempty"`
	ConvLID string `json:"convLid,omitempty"`
	MsgLID  string `json:"msgLid,omitempty"`
}

// Citation is a verified jumpable chat message or document reference returned by read-only MCP tools.
type Citation struct {
	Index      int    `json:"index"`
	Kind       string `json:"kind"` // "chat" | "document" | "person"
	ConvLID    string `json:"convLid"`
	MsgLID     string `json:"msgLid"`
	ConvTitle  string `json:"convTitle"`
	SenderName string `json:"senderName,omitempty"`
	TimeText   string `json:"timeText,omitempty"`
	FileName   string `json:"fileName,omitempty"`
	Snippet    string `json:"snippet"`
}

// ToolActivity captures one read-only MCP tool execution step inside an assistant turn.
type ToolActivity struct {
	ID         string         `json:"id"`
	ToolCallID string         `json:"toolCallId"`
	ToolName   string         `json:"toolName"`
	Input      map[string]any `json:"input,omitempty"`
	Output     string         `json:"output,omitempty"`
	Status     string         `json:"status"` // "running" | "completed" | "error"
	IsError    bool           `json:"isError,omitempty"`
	DurationMs int64          `json:"durationMs,omitempty"`
	Timestamp  int64          `json:"timestamp"`
}

// GenerationMetrics captures output throughput for an assistant reply (MetaAgent-style).
type GenerationMetrics struct {
	OutputTokens int   `json:"outputTokens"`
	ElapsedMs    int64 `json:"elapsedMs"`
	Estimated    bool  `json:"estimated,omitempty"`
}

// ContextUsage tracks current context window occupancy and compaction threshold.
type ContextUsage struct {
	UsedTokens    int  `json:"usedTokens"`
	LimitTokens   int  `json:"limitTokens"`
	ContextWindow int  `json:"contextWindow"`
	IsEstimate    bool `json:"isEstimate,omitempty"`
}

// CompactionState stores the latest Pi Coding Agent-style context compaction checkpoint on a thread.
type CompactionState struct {
	Summary        string `json:"summary"`
	FirstKeptMsgID string `json:"firstKeptMsgId"`
	TokensBefore   int    `json:"tokensBefore"`
	TokensAfter    int    `json:"tokensAfter,omitempty"`
	CompactedAt    int64  `json:"compactedAt"`
}

// Message is one user or assistant message inside a persisted thread.
type Message struct {
	ID                string             `json:"id"`
	Role              string             `json:"role"` // "user" | "assistant"
	Content           string             `json:"content"`
	Thinking          string             `json:"thinking,omitempty"`
	Bindings          []ContextBinding   `json:"bindings,omitempty"`
	Activities        []ToolActivity     `json:"activities,omitempty"`
	Citations         []Citation         `json:"citations,omitempty"`
	Model             string             `json:"model,omitempty"`
	StopReason        string             `json:"stopReason,omitempty"`
	Error             string             `json:"error,omitempty"`
	DurationMs        int64              `json:"durationMs,omitempty"`
	GenerationMetrics *GenerationMetrics `json:"generationMetrics,omitempty"`
	CreatedAt         int64              `json:"createdAt"`
}

// ThreadSummary is a lightweight sidebar entry for an assistant conversation thread.
type ThreadSummary struct {
	ID           string           `json:"id"`
	Title        string           `json:"title"`
	Bindings     []ContextBinding `json:"bindings,omitempty"`
	MessageCount int              `json:"messageCount"`
	Preview      string           `json:"preview,omitempty"`
	CreatedAt    int64            `json:"createdAt"`
	UpdatedAt    int64            `json:"updatedAt"`
}

// Thread is a complete persisted assistant conversation thread.
type Thread struct {
	ID                 string           `json:"id"`
	Title              string           `json:"title"`
	Bindings           []ContextBinding `json:"bindings,omitempty"`
	Messages           []Message        `json:"messages"`
	Compaction         *CompactionState `json:"compaction,omitempty"`
	ContextUsage       *ContextUsage    `json:"contextUsage,omitempty"`
	CreatedAt          int64            `json:"createdAt"`
	UpdatedAt          int64            `json:"updatedAt"`
	ActiveTurnID       string           `json:"activeTurnId,omitempty"`
	StreamingMessageID string           `json:"streamingMessageId,omitempty"`
	StreamSeq          int64            `json:"streamSeq,omitempty"`
	Compacting         bool             `json:"compacting,omitempty"`
}

// LocalModelOption describes one curated offline chat model tier.
type LocalModelOption struct {
	Tier           string `json:"tier"`
	Label          string `json:"label"`
	Description    string `json:"description"`
	FileName       string `json:"fileName"`
	SizeBytes      int64  `json:"sizeBytes"`
	Installed      bool   `json:"installed"`
	HasDraft       bool   `json:"hasDraft,omitempty"`
	DraftInstalled bool   `json:"draftInstalled,omitempty"`
	Active         bool   `json:"active"`
	ModelPath      string `json:"modelPath,omitempty"`
}

// ModelInstallProgress reports live download progress for the local offline chat model.
type ModelInstallProgress struct {
	Running    bool   `json:"running"`
	Tier       string `json:"tier,omitempty"`
	Stage      string `json:"stage"` // "idle" | "runtime" | "model" | "draft" | "done" | "canceled" | "error"
	StageLabel string `json:"stageLabel"`
	Percent    int    `json:"percent"`
	BytesDone  int64  `json:"bytesDone"`
	BytesTotal int64  `json:"bytesTotal"`
	SpeedBps   int64  `json:"speedBps"`
	Detail     string `json:"detail,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Status reports overall readiness of the built-in Assistant, local offline model, and cloud config.
type Status struct {
	Ready             bool                 `json:"ready"`
	Mode              string               `json:"mode"` // "local" | "cloud"
	ActiveModelLabel  string               `json:"activeModelLabel"`
	Config            Config               `json:"config"`
	SidecarReady      bool                 `json:"sidecarReady"`
	LocalSupported    bool                 `json:"localSupported"`
	RuntimeInstalled  bool                 `json:"runtimeInstalled"`
	LocalRunning      bool                 `json:"localRunning"`
	LocalAccelMode    string               `json:"localAccelMode,omitempty"`
	SystemMemoryBytes uint64               `json:"systemMemoryBytes,omitempty"`
	LowMemoryWarning  bool                 `json:"lowMemoryWarning,omitempty"`
	LocalModels       []LocalModelOption   `json:"localModels"`
	Install           ModelInstallProgress `json:"install"`
	Hint              string               `json:"hint,omitempty"`
}

// ProbeResp reports the result of testing an assistant LLM connection.
type ProbeResp struct {
	OK        bool   `json:"ok"`
	Model     string `json:"model,omitempty"`
	LatencyMs int64  `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
}

// SendMessageReq sends a user prompt to an assistant thread (creating a thread if ThreadID is empty).
type SendMessageReq struct {
	ThreadID         string           `json:"threadId,omitempty"`
	Content          string           `json:"content"`
	Bindings         []ContextBinding `json:"bindings,omitempty"`
	Title            string           `json:"title,omitempty"`
	ReplaceMessageID string           `json:"replaceMessageId,omitempty"`
}

// SendMessageResp returns the immediately assigned IDs so the frontend can attach to live stream events.
type SendMessageResp struct {
	ThreadID           string `json:"threadId"`
	TurnID             string `json:"turnId"`
	UserMessageID      string `json:"userMessageId"`
	AssistantMessageID string `json:"assistantMessageId"`
}

// StreamEvent is broadcast over MyGo events during live Pi Agent turn execution.
type StreamEvent struct {
	ThreadID          string             `json:"threadId"`
	TurnID            string             `json:"turnId"`
	MessageID         string             `json:"messageId"`
	Seq               int64              `json:"seq,omitempty"`
	Type              string             `json:"type"` // "start" | "compacting" | "compaction_done" | "context_usage" | "generation_metrics" | "thinking_delta" | "tool_start" | "tool_result" | "text_delta" | "done" | "error"
	Delta             string             `json:"delta,omitempty"`
	ToolCallID        string             `json:"toolCallId,omitempty"`
	ToolName          string             `json:"toolName,omitempty"`
	ToolInput         map[string]any     `json:"toolInput,omitempty"`
	ToolOutput        string             `json:"toolOutput,omitempty"`
	IsError           bool               `json:"isError,omitempty"`
	DurationMs        int64              `json:"durationMs,omitempty"`
	Text              string             `json:"text,omitempty"`
	Thinking          string             `json:"thinking,omitempty"`
	Citations         []Citation         `json:"citations,omitempty"`
	Model             string             `json:"model,omitempty"`
	StopReason        string             `json:"stopReason,omitempty"`
	Error             string             `json:"error,omitempty"`
	GenerationMetrics *GenerationMetrics `json:"generationMetrics,omitempty"`
	ContextUsage      *ContextUsage      `json:"contextUsage,omitempty"`
	Compaction        *CompactionState   `json:"compaction,omitempty"`
}
