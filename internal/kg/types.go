package kg

import (
	"context"
	"time"

	"wememo/internal/platform"
)

// Config aliases platform.KGConfig so callers share one normalized configuration schema.
type Config = platform.KGConfig

// DefaultConfig returns the default Knowledge Graph & WeMM-Embedding-Omni-3B configuration.
func DefaultConfig() Config {
	return platform.DefaultKGConfig()
}

// Counts holds live entity, vector, and relationship counts inside the active RelateDB store.
type Counts struct {
	Persons          int `json:"persons"`
	Conversations    int `json:"conversations"`
	Episodes         int `json:"episodes"`
	Assets           int `json:"assets"`
	EmbeddedEpisodes int `json:"embeddedEpisodes"`
	EmbeddedImages    int   `json:"embeddedImages"`
	EmbeddedAudios    int   `json:"embeddedAudios"`
	EmbeddedVideos    int   `json:"embeddedVideos"`
	DocUnits          int   `json:"docUnits"`
	DocTextChunks     int   `json:"docTextChunks"`
	DocVisualPages    int   `json:"docVisualPages"`
	DocEmbeddedImages int   `json:"docEmbeddedImages"`
	Edges             int   `json:"edges"`
	StoreBytes        int64 `json:"storeBytes"`
}

// SyncProgress reports the live or last completed incremental KG synchronization status.
type SyncProgress struct {
	Running      bool   `json:"running"`
	Stage        string `json:"stage"` // "idle"|"scan"|"graph"|"embed_episodes"|"embed_assets"|"checkpoint"|"done"|"canceled"|"error"
	StageLabel   string `json:"stageLabel"`
	Percent      int    `json:"percent"`
	Done         int    `json:"done"`
	Total        int    `json:"total"`
	Detail       string `json:"detail,omitempty"`
	LastSyncUnix int64  `json:"lastSyncUnix"`
	LastSyncText string `json:"lastSyncText,omitempty"`
	LastSyncedID int64  `json:"lastSyncedLid"`
	LastError    string `json:"lastError,omitempty"`
}

// Status is the complete runtime status snapshot exposed to the desktop UI.
type Status struct {
	State            string       `json:"state"` // "disabled"|"starting"|"ready"|"error"
	Config           Config       `json:"config"`
	RelateBin        string       `json:"relateBin,omitempty"`
	RelateAvailable  bool         `json:"relateAvailable"`
	RelateVersion    string       `json:"relateVersion,omitempty"`
	AnydocAvailable  bool         `json:"anydocAvailable"`
	AnydocVersion    string       `json:"anydocVersion,omitempty"`
	PDFRenderer      string       `json:"pdfRenderer,omitempty"`
	StorePath        string       `json:"storePath,omitempty"`
	MCPURL           string       `json:"mcpUrl,omitempty"`
	MCPToken         string       `json:"mcpToken,omitempty"`
	MCPReadOnly      bool         `json:"mcpReadOnly"`
	MCPError         string       `json:"mcpError,omitempty"`
	EndpointHealthy  bool         `json:"endpointHealthy"`
	EndpointModel    string       `json:"endpointModel,omitempty"`
	EndpointLatency  int64        `json:"endpointLatencyMs,omitempty"`
	EndpointError    string       `json:"endpointError,omitempty"`
	Counts           Counts       `json:"counts"`
	Sync             SyncProgress `json:"sync"`
	NextAutoSyncText string       `json:"nextAutoSyncText,omitempty"`
	LastError        string       `json:"lastError,omitempty"`
}

// SearchReq configures a unified multimodal / graph-constrained hybrid WRRF query.
type SearchReq struct {
	Query       string `json:"query"`
	ImageBase64 string `json:"imageBase64,omitempty"` // optional data URI or raw base64 for image-to-image / image-to-chat
	Modality    string `json:"modality,omitempty"`    // "all"|"episode"|"image"|"audio"|"video"|"file"
	ConvLID     string `json:"convLid,omitempty"`
	SenderUID   string `json:"senderUid,omitempty"`
	Year        string `json:"year,omitempty"` // "2026"
	Mode        string `json:"mode,omitempty"` // "hybrid"|"vector"|"fulltext"
	Limit       int    `json:"limit,omitempty"`
}

// Hit represents one ranked Episode or Multimodal Asset returned by RelateDB.
type Hit struct {
	Kind        string  `json:"kind"`     // "episode"|"asset"|"doc_unit"
	Modality    string  `json:"modality"` // "text"|"mixed"|"image"|"audio"|"video"|"file"
	ID          string  `json:"id"`
	AssetID     string  `json:"assetId,omitempty"`
	Score       float64 `json:"score"`
	ConvLID     string  `json:"convLid"`
	ConvTitle   string  `json:"convTitle"`
	SenderUID   string  `json:"senderUid,omitempty"`
	SenderName  string  `json:"senderName,omitempty"`
	MsgLID      string  `json:"msgLid"`
	SendTime    int64   `json:"sendTime"`
	TimeText    string  `json:"timeText"`
	Snippet     string  `json:"snippet"`
	MediaURL    string  `json:"mediaUrl,omitempty"`
	LocalPath   string  `json:"localPath,omitempty"`
	FileName    string  `json:"fileName,omitempty"`
	FileExt     string  `json:"fileExt,omitempty"`
	UnitKind    string  `json:"unitKind,omitempty"` // "text"|"visual_page"|"embedded_image"
	PageNum     int     `json:"pageNum,omitempty"`
	MatchReason string  `json:"matchReason,omitempty"`
}

// SearchResult wraps ranked search hits with execution telemetry.
type SearchResult struct {
	Items        []Hit  `json:"items"`
	ElapsedMs    int64       `json:"elapsedMs"`
	Mode         string      `json:"mode"`
	UsedVector   bool        `json:"usedVector"`
	UsedFulltext bool        `json:"usedFulltext"`
	FallbackNote string      `json:"fallbackNote,omitempty"`
}

// CollabPair quantifies real multi-signal collaboration between two people.
type CollabPair struct {
	UID1           string `json:"uid1"`
	Name1          string `json:"name1"`
	UID2           string `json:"uid2"`
	Name2          string `json:"name2"`
	SharedEpisodes int    `json:"sharedEpisodes"`
	Mentions       int    `json:"mentions"`
	Replies        int    `json:"replies"`
	Score          int    `json:"score"`
}

// BridgePerson identifies someone connecting the widest set of groups/conversations.
type BridgePerson struct {
	UID           string `json:"uid"`
	Name          string `json:"name"`
	Dept          string `json:"dept,omitempty"`
	ConvCount     int    `json:"convCount"`
	EpisodeCount  int    `json:"episodeCount"`
	AssetCount    int    `json:"assetCount"`
	MentionedCnt  int    `json:"mentionedCount"`
}

// AssetPropagation traces an asset shared across multiple conversations via identical MD5.
type AssetPropagation struct {
	MD5         string   `json:"md5"`
	FileName    string   `json:"fileName"`
	Modality    string   `json:"modality"`
	ConvCount   int      `json:"convCount"`
	ShareCount  int      `json:"shareCount"`
	OriginConv  string   `json:"originConv"`
	TargetConvs []string `json:"targetConvs"`
	FirstTime   string   `json:"firstTime"`
	LastTime    string   `json:"lastTime"`
	SampleMsgID string   `json:"sampleMsgLid,omitempty"`
	SampleConv  string   `json:"sampleConvLid,omitempty"`
}

// VersionLineage tracks chronological multi-version document evolution (e.g. V1 -> V5).
type VersionLineage struct {
	Stem         string   `json:"stem"`
	FileExt      string   `json:"fileExt"`
	VersionCount int      `json:"versionCount"`
	ConvCount    int      `json:"convCount"`
	Files        []string `json:"files"`
	FirstTime    string   `json:"firstTime"`
	LastTime     string   `json:"lastTime"`
	LatestMsgID  string   `json:"latestMsgLid,omitempty"`
	LatestConvID string   `json:"latestConvLid,omitempty"`
}

// InsightsResp aggregates graph SNA & asset propagation analytics.
type InsightsResp struct {
	TopPairs          []CollabPair       `json:"topPairs"`
	Bridges           []BridgePerson     `json:"bridges"`
	AssetPropagations []AssetPropagation `json:"assetPropagations"`
	VersionLineages   []VersionLineage   `json:"versionLineages"`
	ElapsedMs         int64              `json:"elapsedMs"`
}

// TopicExpert ranks people who contribute most to a semantically matched topic.
type TopicExpert struct {
	UID          string  `json:"uid"`
	Name         string  `json:"name"`
	Dept         string  `json:"dept,omitempty"`
	EpisodeHits  int     `json:"episodeHits"`
	AssetHits    int     `json:"assetHits"`
	Score        float64 `json:"score"`
	TopConvTitle string  `json:"topConvTitle,omitempty"`
	SampleMsgID  string  `json:"sampleMsgLid,omitempty"`
	SampleConvID string  `json:"sampleConvLid,omitempty"`
}

// ExpertResp wraps Topic Expert Finder results.
type ExpertResp struct {
	Topic     string        `json:"topic"`
	Experts   []TopicExpert `json:"experts"`
	ElapsedMs int64         `json:"elapsedMs"`
}

// TopicMonthPoint captures one month's volume and share for a semantic topic cluster.
type TopicMonthPoint struct {
	YM    string  `json:"ym"`
	Count int     `json:"count"`
	Share float64 `json:"share"`
}

// TopicCluster is a semantically clustered discussion theme discovered via K-Means++ over Episode vectors.
type TopicCluster struct {
	ID            int               `json:"id"`
	Label         string            `json:"label"`
	Keywords      []string          `json:"keywords"`
	Count         int               `json:"count"`
	Share         float64           `json:"share"`
	TopConvTitle  string            `json:"topConvTitle,omitempty"`
	SampleSnippet string            `json:"sampleSnippet,omitempty"`
	SampleConvID  string            `json:"sampleConvLid,omitempty"`
	SampleMsgID   string            `json:"sampleMsgLid,omitempty"`
	Monthly       []TopicMonthPoint `json:"monthly"`
}

// MonthlyDrift quantifies cosine distance shift between consecutive months' semantic centroids (0..100%).
type MonthlyDrift struct {
	FromYM   string  `json:"fromYm"`
	ToYM     string  `json:"toYm"`
	DriftPct float64 `json:"driftPct"`
}

// ArchetypeEpisode is a top representative Episode scored against an operational archetype anchor.
type ArchetypeEpisode struct {
	EpID      string  `json:"epId"`
	ConvLID   string  `json:"convLid"`
	ConvTitle string  `json:"convTitle"`
	MsgLID    string  `json:"msgLid"`
	TimeText  string  `json:"timeText"`
	Snippet   string  `json:"snippet"`
	Score     float64 `json:"score"`
}

// ArchetypeScore captures one axis of the 5-axis zero-shot operational archetype radar.
type ArchetypeScore struct {
	Key         string             `json:"key"`
	Label       string             `json:"label"`
	Subtitle    string             `json:"subtitle"`
	Score       float64            `json:"score"` // 0..100 normalized radar value
	HitCount    int                `json:"hitCount"`
	Share       float64            `json:"share"`
	TopEpisodes []ArchetypeEpisode `json:"topEpisodes"`
}

// NearDuplicatePair represents two visually near-identical chat images (cos >= 0.90) with distinct MD5 hashes.
type NearDuplicatePair struct {
	AssetID1   string  `json:"assetId1"`
	AssetID2   string  `json:"assetId2"`
	Similarity float64 `json:"similarity"`
	FileName1  string  `json:"fileName1"`
	FileName2  string  `json:"fileName2"`
	ConvTitle1 string  `json:"convTitle1"`
	ConvTitle2 string  `json:"convTitle2"`
	ConvLID1   string  `json:"convLid1"`
	ConvLID2   string  `json:"convLid2"`
	MsgLID1    string  `json:"msgLid1"`
	MsgLID2    string  `json:"msgLid2"`
	TimeText1  string  `json:"timeText1"`
	TimeText2  string  `json:"timeText2"`
	MediaURL1  string  `json:"mediaUrl1,omitempty"`
	MediaURL2  string  `json:"mediaUrl2,omitempty"`
}

// SemanticInsightsResp aggregates Phase 3 semantic intelligence for Glimmer (拾光) and KnowledgeView.
type SemanticInsightsResp struct {
	Ready               bool                `json:"ready"`
	Year                string              `json:"year,omitempty"`
	EpisodeCount        int                 `json:"episodeCount"`
	Months              []string            `json:"months"`
	Topics              []TopicCluster      `json:"topics"`
	Drifts              []MonthlyDrift      `json:"drifts"`
	ArchetypesAvailable bool                `json:"archetypesAvailable"`
	ArchetypesNote      string              `json:"archetypesNote,omitempty"`
	Archetypes          []ArchetypeScore    `json:"archetypes"`
	NearDuplicates      []NearDuplicatePair `json:"nearDuplicates"`
	ElapsedMs           int64               `json:"elapsedMs"`
}

// MCPToolInfo describes one tool advertised by the local RelateDB read-only MCP endpoint.
type MCPToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// MCPProbeResp reports live Streamable HTTP MCP handshake & tool discovery results.
type MCPProbeResp struct {
	Reachable bool          `json:"reachable"`
	URL       string        `json:"url,omitempty"`
	ReadOnly  bool          `json:"readOnly"`
	LatencyMs int64         `json:"latencyMs"`
	Tools     []MCPToolInfo `json:"tools"`
	Error     string        `json:"error,omitempty"`
}

// SourceMessage is a normalized read-only chat message record supplied by engine.Engine to the KG indexer.
type SourceMessage struct {
	LID          int64
	ConvLID      int64
	ConvTitle    string
	ConvCategory string // "dm"|"group"|"app"|"system"|"filehelper"|"wedoc"
	SenderUID    int64
	SenderName   string
	SenderDept   string
	Kind         string
	SendTime     int64
	Text         string
	MentionUIDs  []int64
	ReplyToUID   int64
	MediaPath    string // absolute resolved local file path (image/video/file)
	AudioWavPath string // absolute resolved .silk.wav path for voice messages
	MediaMD5     string
	MediaName    string
	MediaSize    int64
	IsPosterOnly bool
}

// SourceConvMember represents membership in a conversation.
type SourceConvMember struct {
	ConvLID int64
	UID     int64
	Name    string
	Dept    string
}

// DataSource decouples internal/kg from internal/engine and internal/mirror.
type DataSource interface {
	// ExportKGDelta reads messages after afterLID (0 = full history) ordered by (send_time, lid).
	ExportKGDelta(ctx context.Context, afterLID int64) ([]SourceMessage, []SourceConvMember, error)
	// MediaCacheFingerprint refreshes the live local media index and returns a lightweight digest
	// that changes whenever newly downloaded images, audio, videos, or files appear in WeCom's cache.
	MediaCacheFingerprint() string
	// ExportCachedMediaAssets scans media-bearing messages up to upToLID (skipping knownCachedLIDs)
	// and returns only those that now resolve to an existing local cached file on disk.
	ExportCachedMediaAssets(ctx context.Context, upToLID int64, knownCachedLIDs map[int64]struct{}) ([]SourceMessage, error)
	// ResolveMediaURL builds a loopback MediaServer URL for a local file path or message attachment.
	ResolveMediaURL(localPath string) string
	// LookupSnippet returns a hydrated snippet and conversation title for a message LID (from Info.db).
	LookupSnippet(convLID, msgLID int64) (convTitle, senderName, snippet, timeText string)
}

// FormatUnixBeijing formats a Unix timestamp in Asia/Shanghai (UTC+8) for UI display.
func FormatUnixBeijing(ts int64) string {
	if ts <= 0 {
		return ""
	}
	loc := time.FixedZone("CST", 8*3600)
	return time.Unix(ts, 0).In(loc).Format("2006-01-02 15:04")
}
