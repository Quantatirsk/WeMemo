package kg

import (
	"context"
	"time"
)

// Counts holds live entity, vector, and relationship counts inside the active RelateDB store.
type Counts struct {
	Persons           int   `json:"persons"`
	Departments       int   `json:"departments"`
	Conversations     int   `json:"conversations"`
	Episodes          int   `json:"episodes"`
	Assets            int   `json:"assets"`
	EmbeddedEpisodes  int   `json:"embeddedEpisodes"`
	PendingEpisodes   int   `json:"pendingEpisodes"`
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
	Stage        string `json:"stage"` // "idle"|"scan"|"graph"|"embed_episodes"|"embed_assets"|"embed_docs"|"precompute"|"checkpoint"|"done"|"paused"|"canceled"|"error"
	StageLabel   string `json:"stageLabel"`
	Percent      int    `json:"percent"`
	Done         int    `json:"done"`
	Total        int    `json:"total"`
	Detail       string `json:"detail,omitempty"`
	ETAText      string `json:"etaText,omitempty"`
	LastSyncUnix int64  `json:"lastSyncUnix"`
	LastSyncText string `json:"lastSyncText,omitempty"`
	LastSyncedID int64  `json:"lastSyncedLid"`
	LastError    string `json:"lastError,omitempty"`
}

// LocalAIStatus describes the installation & runtime state of WeMemo's built-in
// zero-config local multimodal engine (llama-server + WeMM-Embedding-Omni-0.9B-GGUF).
type LocalAIStatus struct {
	Supported        bool                   `json:"supported"`
	UnsupportedNote  string                 `json:"unsupportedNote,omitempty"`
	RuntimeInstalled bool                   `json:"runtimeInstalled"`
	RuntimeVersion   string                 `json:"runtimeVersion"`
	RuntimePath      string                 `json:"runtimePath,omitempty"`
	ModelInstalled   bool                   `json:"modelInstalled"`
	VisionInstalled  bool                   `json:"visionInstalled"`
	ModelDir         string                 `json:"modelDir,omitempty"`
	ModelFile        string                 `json:"modelFile,omitempty"`
	ModelBytes       int64                  `json:"modelBytes"`
	Ready            bool                   `json:"ready"`      // both runtime and model installed
	Running          bool                   `json:"running"`    // sidecar currently awake
	AccelMode        string                 `json:"accelMode"`  // "metal"|"vulkan"|"cpu"|"sleeping"
	IdleSleepMin     int                    `json:"idleSleepMin"`
	Install          LocalAIInstallProgress `json:"install"`
}

// LocalAIInstallProgress tracks live resumable download & extraction progress for local AI setup.
type LocalAIInstallProgress struct {
	Running    bool   `json:"running"`
	Stage      string `json:"stage"` // "idle"|"runtime"|"model"|"mmproj"|"extract"|"done"|"canceled"|"error"
	StageLabel string `json:"stageLabel"`
	FileName   string `json:"fileName,omitempty"`
	Percent    int    `json:"percent"`
	BytesDone  int64  `json:"bytesDone"`
	BytesTotal int64  `json:"bytesTotal"`
	SpeedBps   int64  `json:"speedBps"`
	Detail     string `json:"detail,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Status is the complete runtime status snapshot exposed to the desktop UI.
type Status struct {
	State            string         `json:"state"` // "disabled"|"starting"|"ready"|"error"
	Config           Config         `json:"config"`
	RelateBin        string         `json:"relateBin,omitempty"`
	RelateAvailable  bool           `json:"relateAvailable"`
	RelateVersion    string         `json:"relateVersion,omitempty"`
	AnydocAvailable  bool           `json:"anydocAvailable"`
	AnydocVersion    string         `json:"anydocVersion,omitempty"`
	PDFRenderer      string         `json:"pdfRenderer,omitempty"`
	StorePath        string         `json:"storePath,omitempty"`
	MCPURL           string         `json:"mcpUrl,omitempty"`
	MCPToken         string         `json:"mcpToken,omitempty"`
	MCPReadOnly      bool           `json:"mcpReadOnly"`
	MCPError         string         `json:"mcpError,omitempty"`
	EndpointHealthy  bool           `json:"endpointHealthy"`
	EndpointModel    string         `json:"endpointModel,omitempty"`
	EndpointLatency  int64          `json:"endpointLatencyMs,omitempty"`
	EndpointError    string         `json:"endpointError,omitempty"`
	LocalAI          *LocalAIStatus `json:"localAi,omitempty"`
	Counts              Counts         `json:"counts"`
	AvailableYears      []string       `json:"availableYears,omitempty"`
	Sync                SyncProgress   `json:"sync"`
	NextAutoSyncText    string         `json:"nextAutoSyncText,omitempty"`
	IndexMismatch       bool           `json:"indexMismatch,omitempty"`
	IndexMismatchReason string         `json:"indexMismatchReason,omitempty"`
	IndexedEmbedSpec    string         `json:"indexedEmbedSpec,omitempty"`
	LastError           string         `json:"lastError,omitempty"`
}

// SearchReq configures a unified multimodal / graph-constrained hybrid WRRF query.
type SearchReq struct {
	Query       string `json:"query"`
	ImageBase64 string `json:"imageBase64,omitempty"`
	Modality    string `json:"modality,omitempty"` // "all"|"episode"|"image"|"audio"|"video"|"file"
	ConvLID     string `json:"convLid,omitempty"`
	SenderUID   string `json:"senderUid,omitempty"`
	Year        string `json:"year,omitempty"` // "2026" or "2026-10"
	Mode        string `json:"mode,omitempty"` // "hybrid"|"vector"|"fulltext"
	EgoOnly     bool   `json:"egoOnly,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// Hit represents one ranked Episode, Asset, or DocUnit returned by RelateDB.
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
	IsFavorited bool    `json:"isFavorited,omitempty"`
	MatchReason string  `json:"matchReason,omitempty"`
}

// SearchResult wraps ranked search hits with execution telemetry.
type SearchResult struct {
	Items        []Hit  `json:"items"`
	ElapsedMs    int64  `json:"elapsedMs"`
	Mode         string `json:"mode"`
	UsedVector   bool   `json:"usedVector"`
	UsedFulltext bool   `json:"usedFulltext"`
	FallbackNote string `json:"fallbackNote,omitempty"`
}

// ExpertEvidence is one concrete document or episode backing an expert's ranking.
type ExpertEvidence struct {
	Kind      string  `json:"kind"` // "doc"|"episode"|"asset"
	Title     string  `json:"title"`
	ConvTitle string  `json:"convTitle"`
	ConvLID   string  `json:"convLid"`
	MsgLID    string  `json:"msgLid"`
	TimeText  string  `json:"timeText"`
	Score     float64 `json:"score"`
}

// TopicExpert ranks people who contribute to a topic across episodes, DocUnits, and multimodal assets.
type TopicExpert struct {
	UID          string           `json:"uid"`
	Name         string           `json:"name"`
	Dept         string           `json:"dept,omitempty"`
	L2Dept       string           `json:"l2Dept,omitempty"`
	Job          string           `json:"job,omitempty"`
	Role         string           `json:"role"` // "output"|"dual"|"discuss"
	RoleLabel    string           `json:"roleLabel"`
	EpisodeHits  int              `json:"episodeHits"`
	DocHits      int              `json:"docHits"`
	DocUnitHits  int              `json:"docUnitHits"`
	AssetHits    int              `json:"assetHits"`
	DiscussScore float64          `json:"discussScore"`
	OutputScore  float64          `json:"outputScore"`
	Score        float64          `json:"score"`
	TopConvTitle string           `json:"topConvTitle,omitempty"`
	SampleMsgID  string           `json:"sampleMsgLid,omitempty"`
	SampleConvID string           `json:"sampleConvLid,omitempty"`
	Evidence     []ExpertEvidence `json:"evidence"`
}

// ExpertResp wraps 3-modality Topic Expert Finder results.
type ExpertResp struct {
	Topic     string        `json:"topic"`
	Year      string        `json:"year,omitempty"`
	Experts   []TopicExpert `json:"experts"`
	ElapsedMs int64         `json:"elapsedMs"`
}

// TopicMonthPoint captures one month's volume and share for a topic dossier.
type TopicMonthPoint struct {
	YM    string  `json:"ym"`
	Count int     `json:"count"`
	Share float64 `json:"share"`
}

// DossierDoc is a semantically aligned document / PDF page attached to a topic dossier.
type DossierDoc struct {
	AssetID    string  `json:"assetId"`
	FileName   string  `json:"fileName"`
	FileExt    string  `json:"fileExt,omitempty"`
	UnitKind   string  `json:"unitKind,omitempty"`
	PageNum    int     `json:"pageNum,omitempty"`
	ConvTitle  string  `json:"convTitle"`
	ConvLID    string  `json:"convLid"`
	MsgLID     string  `json:"msgLid"`
	SenderName string  `json:"senderName,omitempty"`
	TimeText   string  `json:"timeText"`
	Snippet    string  `json:"snippet,omitempty"`
	LocalPath  string  `json:"localPath,omitempty"`
	MediaURL   string  `json:"mediaUrl,omitempty"`
	Score      float64 `json:"score"`
}

// DossierImage is a semantically aligned image attached to a topic dossier.
type DossierImage struct {
	AssetID    string  `json:"assetId"`
	FileName   string  `json:"fileName,omitempty"`
	ConvTitle  string  `json:"convTitle"`
	ConvLID    string  `json:"convLid"`
	MsgLID     string  `json:"msgLid"`
	SenderName string  `json:"senderName,omitempty"`
	TimeText   string  `json:"timeText"`
	Context    string  `json:"context,omitempty"`
	LocalPath  string  `json:"localPath,omitempty"`
	MediaURL   string  `json:"mediaUrl,omitempty"`
	Score      float64 `json:"score"`
}

// DossierMedia is an audio/video highlight attached to a topic dossier.
type DossierMedia struct {
	AssetID    string  `json:"assetId"`
	Modality   string  `json:"modality"` // "audio"|"video"
	FileName   string  `json:"fileName,omitempty"`
	ConvTitle  string  `json:"convTitle"`
	ConvLID    string  `json:"convLid"`
	MsgLID     string  `json:"msgLid"`
	SenderName string  `json:"senderName,omitempty"`
	TimeText   string  `json:"timeText"`
	MediaURL   string  `json:"mediaUrl,omitempty"`
	Score      float64 `json:"score"`
}

// TopicDriver identifies a key colleague driving a topic cluster.
type TopicDriver struct {
	UID          string `json:"uid"`
	Name         string `json:"name"`
	Dept         string `json:"dept,omitempty"`
	L2Dept       string `json:"l2Dept,omitempty"`
	EpisodeCount int    `json:"episodeCount"`
}

// TopicDossier is a cross-group semantic project/topic discovered via modality-centered,
// DM-debiased, group-boosted Louvain community detection, enriched with cross-modal assets.
type TopicDossier struct {
	ID            int               `json:"id"`
	Label         string            `json:"label"`
	Keywords      []string          `json:"keywords"`
	Count         int               `json:"count"`
	Share         float64           `json:"share"`
	MsgCount      int               `json:"msgCount"`
	NightCount    int               `json:"nightCount"`
	ConvCount     int               `json:"convCount"`
	TopConvTitle  string            `json:"topConvTitle,omitempty"`
	PeakMonth     string            `json:"peakMonth,omitempty"`
	SampleSnippet string            `json:"sampleSnippet,omitempty"`
	SampleConvID  string            `json:"sampleConvLid,omitempty"`
	SampleMsgID   string            `json:"sampleMsgLid,omitempty"`
	Monthly       []TopicMonthPoint `json:"monthly"`
	Drivers       []TopicDriver     `json:"drivers"`
	TopDocs       []DossierDoc      `json:"topDocs"`
	TopImages     []DossierImage    `json:"topImages"`
	TopMedia      []DossierMedia    `json:"topMedia"`
}

// MonthlyDrift quantifies cosine distance shift between consecutive months' semantic centroids (0..100%).
type MonthlyDrift struct {
	FromYM   string  `json:"fromYm"`
	ToYM     string  `json:"toYm"`
	DriftPct float64 `json:"driftPct"`
}

// ArchetypeEpisode is a top representative Episode scored against a work archetype anchor.
type ArchetypeEpisode struct {
	EpID      string  `json:"epId"`
	ConvLID   string  `json:"convLid"`
	ConvTitle string  `json:"convTitle"`
	MsgLID    string  `json:"msgLid"`
	TimeText  string  `json:"timeText"`
	Snippet   string  `json:"snippet"`
	Score     float64 `json:"score"`
}

// ArchetypeScore captures one axis of the 6-axis general enterprise work archetype profile.
// Score uses thresholded excess-mass normalization (no artificial flat 76..100 floor) alongside DomShare.
type ArchetypeScore struct {
	Key         string             `json:"key"`
	Label       string             `json:"label"`
	Subtitle    string             `json:"subtitle"`
	Score       float64            `json:"score"`      // 0..100 excess-mass intensity
	ExcessMass  float64            `json:"excessMass"` // raw mean(max(0, cos - 0.12))
	HitCount    int                `json:"hitCount"`   // episodes assigned as dominant axis (cos >= 0.14)
	DomShare    float64            `json:"domShare"`   // fraction of assigned episodes (0..1)
	TopEpisodes []ArchetypeEpisode `json:"topEpisodes"`
}

// ArchetypeYearPoint holds one year's 6-axis archetype excess-mass scores for multi-year radar overlay.
type ArchetypeYearPoint struct {
	Year        string             `json:"year"`
	Total       int                `json:"total"`
	DominantKey string             `json:"dominantKey,omitempty"`
	Scores      map[string]float64 `json:"scores"` // archetypeKey -> 0..100 score
}

// ArchetypeMonthPoint holds one month's archetype distribution for longitudinal rhythm tracking.
type ArchetypeMonthPoint struct {
	YM          string             `json:"ym"`
	Total       int                `json:"total"`
	DominantKey string             `json:"dominantKey,omitempty"`
	Shares      map[string]float64 `json:"shares"` // archetypeKey -> 0..1 share among assigned episodes
}

// VisualSample is one representative image in a zero-OCR visual taxonomy bucket.
type VisualSample struct {
	AssetID    string  `json:"assetId"`
	FileName   string  `json:"fileName,omitempty"`
	ConvTitle  string  `json:"convTitle"`
	ConvLID    string  `json:"convLid"`
	MsgLID     string  `json:"msgLid"`
	SenderName string  `json:"senderName,omitempty"`
	TimeText   string  `json:"timeText"`
	MediaURL   string  `json:"mediaUrl,omitempty"`
	LocalPath  string  `json:"localPath,omitempty"`
	Score      float64 `json:"score"`
}

// VisualCategoryBucket aggregates images classified zero-OCR by WeMM-Omni double-centering + abstention gate.
type VisualCategoryBucket struct {
	Key      string         `json:"key"`
	Label    string         `json:"label"`
	Subtitle string         `json:"subtitle"`
	Count    int            `json:"count"`
	Share    float64        `json:"share"`
	Samples  []VisualSample `json:"samples"`
}

// ResonanceEpisode is a genuine discussion episode sparked by a document (echo-filtered).
type ResonanceEpisode struct {
	EpID      string  `json:"epId"`
	ConvTitle string  `json:"convTitle"`
	ConvLID   string  `json:"convLid"`
	MsgLID    string  `json:"msgLid"`
	TimeText  string  `json:"timeText"`
	Snippet   string  `json:"snippet"`
	Score     float64 `json:"score"`
}

// DocResonanceItem quantifies how strongly a document sparked cross-group/multi-episode discussions.
type DocResonanceItem struct {
	AssetID      string             `json:"assetId"`
	FileName     string             `json:"fileName"`
	FileExt      string             `json:"fileExt,omitempty"`
	ConvTitle    string             `json:"convTitle"`
	ConvLID      string             `json:"convLid"`
	MsgLID       string             `json:"msgLid"`
	SenderName   string             `json:"senderName,omitempty"`
	TimeText     string             `json:"timeText"`
	LocalPath    string             `json:"localPath,omitempty"`
	MediaURL     string             `json:"mediaUrl,omitempty"`
	Tier         string             `json:"tier"` // "high"|"local"|"silent"
	EpisodeCount int                `json:"episodeCount"`
	ConvCount    int                `json:"convCount"`
	MaxScore     float64            `json:"maxScore"`
	VersionCount int                `json:"versionCount"`
	TopEpisodes  []ResonanceEpisode `json:"topEpisodes"`
}

// ResonanceSummary reports corpus-wide document impact distribution.
type ResonanceSummary struct {
	TotalDocs   int `json:"totalDocs"`
	HighCount   int `json:"highCount"`
	LocalCount  int `json:"localCount"`
	SilentCount int `json:"silentCount"`
}

// SemanticLineageFile is one version node inside a document evolution chain.
type SemanticLineageFile struct {
	AssetID    string  `json:"assetId"`
	FileName   string  `json:"fileName"`
	FileExt    string  `json:"fileExt,omitempty"`
	ConvTitle  string  `json:"convTitle"`
	ConvLID    string  `json:"convLid"`
	MsgLID     string  `json:"msgLid"`
	SenderName string  `json:"senderName,omitempty"`
	TimeText   string  `json:"timeText"`
	Similarity float64 `json:"similarity,omitempty"` // similarity to previous/anchor version
}

// SemanticLineage tracks document evolution discovered via DocUnit centroid cosine (>=0.95, |dt|<=120d)
// fused with exact filename-stem lineages (catching cross-format .pptx->.pdf, scanned PDFs & renames).
type SemanticLineage struct {
	ID             string                `json:"id"`
	Title          string                `json:"title"`
	MatchKind      string                `json:"matchKind"` // "semantic"|"stem"|"hybrid"
	HasCrossFormat bool                  `json:"hasCrossFormat"`
	VersionCount   int                   `json:"versionCount"`
	ConvCount      int                   `json:"convCount"`
	AvgSimilarity  float64               `json:"avgSimilarity"`
	FirstTime      string                `json:"firstTime"`
	LastTime       string                `json:"lastTime"`
	LatestMsgID    string                `json:"latestMsgLid,omitempty"`
	LatestConvID   string                `json:"latestConvLid,omitempty"`
	Files          []SemanticLineageFile `json:"files"`
}

// PropagationHop captures one chronological forwarding step in a file's propagation chain.
type PropagationHop struct {
	SenderUID    string `json:"senderUid"`
	SenderName   string `json:"senderName"`
	SenderL2Dept string `json:"senderL2Dept,omitempty"`
	IsSelf       bool   `json:"isSelf"`
	ConvLID      string `json:"convLid"`
	ConvTitle    string `json:"convTitle"`
	ConvCategory string `json:"convCategory"`
	MsgLID       string `json:"msgLid"`
	FileName     string `json:"fileName"`
	Renamed      bool   `json:"renamed"`
	TimeText     string `json:"timeText"`
	DeltaText    string `json:"deltaText,omitempty"`
}

// AssetPropagationChain traces a file shared across multiple conversations with full sender/time hops.
type AssetPropagationChain struct {
	MD5          string           `json:"md5"`
	FileName     string           `json:"fileName"`
	FileExt      string           `json:"fileExt,omitempty"`
	Kind         string           `json:"kind"` // "cascade" (sender_cnt>=2) | "broadcast" (sender_cnt==1)
	ConvCount    int              `json:"convCount"`
	SenderCount  int              `json:"senderCount"`
	ShareCount   int              `json:"shareCount"`
	HasRename    bool             `json:"hasRename"`
	SpanText     string           `json:"spanText"`
	FirstTime    string           `json:"firstTime"`
	LastTime     string           `json:"lastTime"`
	SampleMsgID  string           `json:"sampleMsgLid,omitempty"`
	SampleConvID string           `json:"sampleConvLid,omitempty"`
	Hops         []PropagationHop `json:"hops"`
}

// AssetIntelligence bundles all multimodal asset analytics (Zero-OCR vision, Doc resonance, DocUnit lineage, cascades).
type AssetIntelligence struct {
	VisualAvailable  bool                    `json:"visualAvailable"`
	VisualNote       string                  `json:"visualNote,omitempty"`
	TotalImages      int                     `json:"totalImages"`
	ClassifiedImages int                     `json:"classifiedImages"`
	VisualTaxonomy   []VisualCategoryBucket  `json:"visualTaxonomy"`
	ResonanceSummary ResonanceSummary        `json:"resonanceSummary"`
	DocResonances    []DocResonanceItem      `json:"docResonances"`
	SemanticLineages []SemanticLineage       `json:"semanticLineages"`
	Cascades         []AssetPropagationChain `json:"cascades"`
	Broadcasts       []AssetPropagationChain `json:"broadcasts"`
}

// EgoCollaborator quantifies directed, recency-weighted collaboration between self and one colleague.
type EgoCollaborator struct {
	UID            string  `json:"uid"`
	Name           string  `json:"name"`
	Dept           string  `json:"dept,omitempty"`
	L2Dept         string  `json:"l2Dept,omitempty"`
	Job            string  `json:"job,omitempty"`
	RecencyScore   float64 `json:"recencyScore"`
	SharedEpisodes int     `json:"sharedEpisodes"`
	DMBiEpisodes   int     `json:"dmBiEpisodes"`
	DMInOnly       int     `json:"dmInOnly"`
	DMOutOnly      int     `json:"dmOutOnly"`
	SmallGroupEps  int     `json:"smallGroupEps"`
	InboundAt      int     `json:"inboundAt"`
	OutboundAt     int     `json:"outboundAt"`
	InboundReply   int     `json:"inboundReply"`
	OutboundReply  int     `json:"outboundReply"`
	InboundAssets  int     `json:"inboundAssets"`
	OutboundAssets int     `json:"outboundAssets"`
	DirectionRole  string  `json:"directionRole"` // "mutual"|"inbound"|"outbound"|"light"
	DirectionLabel string  `json:"directionLabel"`
	Trend          string  `json:"trend"`      // "heating"|"stable"|"cooling"|"new"
	TrendLabel     string  `json:"trendLabel"` // "近期升温↑" | "持续稳定→" | "近期降温↓" | "近期新建"
	TrendRatio     float64 `json:"trendRatio"`
	LastActiveText string  `json:"lastActiveText,omitempty"`
}

// StructuralBroker identifies a true cross-department connector via weighted Brandes betweenness + L2 dept entropy.
type StructuralBroker struct {
	UID           string   `json:"uid"`
	Name          string   `json:"name"`
	Dept          string   `json:"dept,omitempty"`
	L2Dept        string   `json:"l2Dept,omitempty"`
	Job           string   `json:"job,omitempty"`
	BrokerScore   float64  `json:"brokerScore"` // 0..100 composite score
	Betweenness   float64  `json:"betweenness"` // weighted Brandes BC
	DeptEntropy   float64  `json:"deptEntropy"` // Shannon entropy across external L2 depts
	ExtDeptCount  int      `json:"extDeptCount"`
	ExternalRatio float64  `json:"externalRatio"`
	BridgedDepts  []string `json:"bridgedDepts"`
}

// DeptCollabRow summarizes collaboration between self's unit (or ego) and one external L2 organizational unit.
type DeptCollabRow struct {
	L2Dept         string   `json:"l2Dept"`
	SharedEpisodes int      `json:"sharedEpisodes"`
	DMEpisodes     int      `json:"dmEpisodes"`
	GroupEpisodes  int      `json:"groupEpisodes"`
	ExtPeopleCount int      `json:"extPeopleCount"`
	AssetCount     int      `json:"assetCount"`
	TopPeople      []string `json:"topPeople"`
	TopConvs       []string `json:"topConvs"`
	SampleFiles    []string `json:"sampleFiles"`
}

// CollabGraphNode represents one person in the interactive collaboration constellation.
type CollabGraphNode struct {
	UID         string  `json:"uid"`
	Name        string  `json:"name"`
	L2Dept      string  `json:"l2Dept,omitempty"`
	IsSelf      bool    `json:"isSelf"`
	Role        string  `json:"role"` // "self"|"mutual"|"inbound"|"outbound"|"broker"
	Weight      float64 `json:"weight"`
	BrokerScore float64 `json:"brokerScore,omitempty"`
}

// CollabGraphEdge represents a weighted collaboration tie between two nodes.
type CollabGraphEdge struct {
	Source   string  `json:"source"`
	Target   string  `json:"target"`
	Weight   float64 `json:"weight"`
	Episodes int     `json:"episodes"`
	Directed bool    `json:"directed,omitempty"`
}

// CollabNetwork holds the interactive ego + broker collaboration graph payload.
type CollabNetwork struct {
	Nodes []CollabGraphNode `json:"nodes"`
	Edges []CollabGraphEdge `json:"edges"`
}

// OrgSNA bundles ego-centric directed collaboration, structural brokers, L2 dept matrix, and network graph.
type OrgSNA struct {
	SelfUID       string            `json:"selfUid,omitempty"`
	SelfName      string            `json:"selfName,omitempty"`
	SelfDept      string            `json:"selfDept,omitempty"`
	SelfL2Dept    string            `json:"selfL2Dept,omitempty"`
	Collaborators []EgoCollaborator `json:"collaborators"`
	Brokers       []StructuralBroker `json:"brokers"`
	DeptMatrix    []DeptCollabRow   `json:"deptMatrix"`
	Network       CollabNetwork     `json:"network"`
}

// IntelligenceResp is the unified v2 knowledge intelligence payload consumed by Glimmer (拾光)
// and KnowledgeView, backed by sync-versioned precompute caching for 0ms UI open.
type IntelligenceResp struct {
	Ready               bool                  `json:"ready"`
	Year                string                `json:"year,omitempty"`
	Scope               string                `json:"scope"` // "ego"|"all"
	AvailableYears      []string              `json:"availableYears"`
	SelfUID             string                `json:"selfUid,omitempty"`
	SelfName            string                `json:"selfName,omitempty"`
	SelfL2Dept          string                `json:"selfL2Dept,omitempty"`
	TotalEpisodes       int                   `json:"totalEpisodes"`
	AnalyzedEpisodes    int                   `json:"analyzedEpisodes"`
	NoiseFilteredCount  int                   `json:"noiseFilteredCount"`
	Months              []string              `json:"months"`
	Topics              []TopicDossier        `json:"topics"`
	Drifts              []MonthlyDrift        `json:"drifts"`
	ArchetypesAvailable bool                  `json:"archetypesAvailable"`
	ArchetypesNote      string                `json:"archetypesNote,omitempty"`
	Archetypes          []ArchetypeScore      `json:"archetypes"`
	ArchetypeYearly     []ArchetypeYearPoint  `json:"archetypeYearly,omitempty"`
	ArchetypeMonthly    []ArchetypeMonthPoint `json:"archetypeMonthly"`
	Assets              AssetIntelligence     `json:"assets"`
	SNA                 OrgSNA                `json:"sna"`
	CacheHit            bool                  `json:"cacheHit"`
	GeneratedAt         string                `json:"generatedAt,omitempty"`
	ElapsedMs           int64                 `json:"elapsedMs"`
}

// TopicDossierReq requests an on-demand cross-modal dossier for any free-text project or topic.
type TopicDossierReq struct {
	Query   string `json:"query"`
	Year    string `json:"year,omitempty"`
	Scope   string `json:"scope,omitempty"` // "ego"|"all"
	Limit   int    `json:"limit,omitempty"`
}

// DossierTimelineItem is one chronologically ordered episode hit in an on-demand topic dossier.
type DossierTimelineItem struct {
	EpID      string  `json:"epId"`
	YM        string  `json:"ym"`
	ConvLID   string  `json:"convLid"`
	ConvTitle string  `json:"convTitle"`
	MsgLID    string  `json:"msgLid"`
	TimeText  string  `json:"timeText"`
	Snippet   string  `json:"snippet"`
	Score     float64 `json:"score"`
}

// TopicDossierResp is the real-time cross-modal dossier for a user-queried topic/project.
type TopicDossierResp struct {
	Query        string                `json:"query"`
	Year         string                `json:"year,omitempty"`
	Scope        string                `json:"scope"`
	EpisodeCount int                   `json:"episodeCount"`
	Monthly      []TopicMonthPoint     `json:"monthly"`
	Timeline     []DossierTimelineItem `json:"timeline"`
	Docs         []DossierDoc          `json:"docs"`
	Images       []DossierImage        `json:"images"`
	Media        []DossierMedia        `json:"media"`
	Experts      []TopicExpert         `json:"experts"`
	ElapsedMs    int64                 `json:"elapsedMs"`
	FallbackNote string                `json:"fallbackNote,omitempty"`
}

// PersonWorkstream is one semantic cluster of shared work between self and a colleague.
type PersonWorkstream struct {
	ID            int     `json:"id"`
	Label         string  `json:"label"`
	Count         int     `json:"count"`
	Cohesion      float64 `json:"cohesion"`
	TopConvTitle  string  `json:"topConvTitle,omitempty"`
	SampleSnippet string  `json:"sampleSnippet,omitempty"`
	SampleConvID  string  `json:"sampleConvLid,omitempty"`
	SampleMsgID   string  `json:"sampleMsgLid,omitempty"`
	TimeSpan      string  `json:"timeSpan,omitempty"`
}

// PersonExchangedAsset is a key file or image exchanged with a colleague.
type PersonExchangedAsset struct {
	AssetID   string `json:"assetId"`
	Direction string `json:"direction"` // "in"|"out"
	Modality  string `json:"modality"`
	FileName  string `json:"fileName"`
	FileExt   string `json:"fileExt,omitempty"`
	ConvTitle string `json:"convTitle"`
	ConvLID   string `json:"convLid"`
	MsgLID    string `json:"msgLid"`
	TimeText  string `json:"timeText"`
	LocalPath string `json:"localPath,omitempty"`
	MediaURL  string `json:"mediaUrl,omitempty"`
}

// PersonCollabResp is the real-time (<15ms DB) relationship intelligence card for one colleague.
type PersonCollabResp struct {
	Ready           bool                   `json:"ready"`
	UID             string                 `json:"uid"`
	Name            string                 `json:"name"`
	Dept            string                 `json:"dept,omitempty"`
	L2Dept          string                 `json:"l2Dept,omitempty"`
	Job             string                 `json:"job,omitempty"`
	Year            string                 `json:"year,omitempty"`
	SharedEpisodes  int                    `json:"sharedEpisodes"`
	DMBiEpisodes    int                    `json:"dmBiEpisodes"`
	DMInOnly        int                    `json:"dmInOnly"`
	DMOutOnly       int                    `json:"dmOutOnly"`
	SmallGroupEps   int                    `json:"smallGroupEps"`
	InboundAt       int                    `json:"inboundAt"`
	OutboundAt      int                    `json:"outboundAt"`
	InboundReply    int                    `json:"inboundReply"`
	OutboundReply   int                    `json:"outboundReply"`
	InboundAssets   int                    `json:"inboundAssets"`
	OutboundAssets  int                    `json:"outboundAssets"`
	DirectionRole   string                 `json:"directionRole"`
	DirectionLabel  string                 `json:"directionLabel"`
	SelfReplyMedSec int                    `json:"selfReplyMedSec,omitempty"`
	PeerReplyMedSec int                    `json:"peerReplyMedSec,omitempty"`
	ReplyTurns      int                    `json:"replyTurns,omitempty"`
	Monthly         []TopicMonthPoint      `json:"monthly"`
	Workstreams     []PersonWorkstream     `json:"workstreams"`
	ExchangedFiles  []PersonExchangedAsset `json:"exchangedFiles"`
	ExchangedImages []PersonExchangedAsset `json:"exchangedImages"`
	ElapsedMs       int64                  `json:"elapsedMs"`
}

// SourceDepartment describes a node in the enterprise organizational tree from Session.db.
type SourceDepartment struct {
	DeptID   int64
	ParentID int64
	Name     string
	Level    int
	L2Name   string
	Path     string
}

// SourcePerson describes a user's enriched org & job profile.
type SourcePerson struct {
	UID    int64
	Name   string
	DeptID int64
	Dept   string
	L2Dept string
	Job    string
}

// SourceConversation describes a conversation's hygiene & participation metadata.
type SourceConversation struct {
	ConvLID      int64
	Title        string
	Category     string
	IsBot        bool
	IsBroadcast  bool
	IsSticky     bool
	IsExited     bool
	MemberCount  int
	SelfMsgRatio float64
}

// SourceMetadata bundles organizational hierarchy, conversation hygiene, and favorite bookmarks for v2 KG sync.
type SourceMetadata struct {
	SelfUID          int64
	Departments      []SourceDepartment
	Persons          []SourcePerson
	Conversations    []SourceConversation
	FavoritedMsgLIDs map[int64]int64 // msgLID -> favUnix
}

// SourceMessage is a normalized read-only chat message record supplied by engine.Engine to the KG indexer.
type SourceMessage struct {
	LID          int64
	ConvLID      int64
	ConvTitle    string
	ConvCategory string // "dm"|"group"|"app"|"system"|"filehelper"|"wedoc"
	SenderUID    int64
	SenderName   string
	SenderDeptID int64
	SenderDept   string
	SenderL2Dept string
	SenderJob    string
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
	IsFavorited  bool
	HasForward   bool
}

// SourceConvMember represents membership in a conversation.
type SourceConvMember struct {
	ConvLID int64
	UID     int64
	Name    string
	DeptID  int64
	Dept    string
	L2Dept  string
	Job     string
}

// GraphExplorerReq requests either the collaboration ecosystem ("ego") or live storage model ("schema") graph,
// with optional focusNodeId to expand 1-hop neighbors of any clicked entity on demand.
type GraphExplorerReq struct {
	View        string `json:"view"`                  // "ego" | "schema"
	FocusNodeID string `json:"focusNodeId,omitempty"` // optional: "person:<uid>" | "dept:<id>" | "conv:<id>" | "asset:<id>"
	Limit       int    `json:"limit,omitempty"`       // optional cap on peers/neighbors (default 20)
}

// GraphExplorerNode is a single interactive vertex rendered in the Knowledge Graph explorer canvas.
type GraphExplorerNode struct {
	ID         string            `json:"id"`
	Label      string            `json:"label"`
	Type       string            `json:"type"`
	Kind       string            `json:"kind"` // "person"|"dept"|"conv"|"asset"|"schema"
	Properties map[string]string `json:"properties,omitempty"`
	UID        string            `json:"uid,omitempty"`
	ConvLID    string            `json:"convLid,omitempty"`
	MsgLID     string            `json:"msgLid,omitempty"`
	FileName   string            `json:"fileName,omitempty"`
	FileExt    string            `json:"fileExt,omitempty"`
	LocalPath  string            `json:"localPath,omitempty"`
	MediaURL   string            `json:"mediaUrl,omitempty"`
	Expandable bool              `json:"expandable,omitempty"`
}

// GraphExplorerEdge is a directed semantic relationship connecting two GraphExplorerNode vertices.
type GraphExplorerEdge struct {
	ID         string            `json:"id"`
	Source     string            `json:"source"`
	Target     string            `json:"target"`
	Predicate  string            `json:"predicate"`
	Weight     int               `json:"weight,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
}

// GraphExplorerResp carries a bounded interactive graph slice plus full-store totals.
type GraphExplorerResp struct {
	View            string              `json:"view"`
	Title           string              `json:"title"`
	Subtitle        string              `json:"subtitle"`
	TotalStoreNodes int                 `json:"totalStoreNodes"`
	TotalStoreEdges int                 `json:"totalStoreEdges"`
	Nodes           []GraphExplorerNode `json:"nodes"`
	Edges           []GraphExplorerEdge `json:"edges"`
	ElapsedMs       int64               `json:"elapsedMs"`
}

// GraphEdgeDetailReq requests the shared conversations and concrete episodes behind a graph edge or node pair.
type GraphEdgeDetailReq struct {
	SourceID string `json:"sourceId"`
	TargetID string `json:"targetId"`
	Limit    int    `json:"limit,omitempty"`
}

// GraphEdgeEpisode is one concrete chat episode snippet that supports direct jump-to-message penetration.
type GraphEdgeEpisode struct {
	EpisodeID string `json:"episodeId"`
	ConvLID   string `json:"convLid"`
	MsgLID    string `json:"msgLid"`
	TimeText  string `json:"timeText"`
	MsgCount  int    `json:"msgCount"`
	Snippet   string `json:"snippet"`
}

// GraphEdgeConversation aggregates shared dialogue activity between two graph entities inside one conversation.
type GraphEdgeConversation struct {
	ConvLID       string             `json:"convLid"`
	ConvTitle     string             `json:"convTitle"`
	Category      string             `json:"category"` // "dm" | "group"
	EpisodeCount  int                `json:"episodeCount"`
	LastTimeText  string             `json:"lastTimeText"`
	LatestMsgLID  string             `json:"latestMsgLid"`
	SampleSnippet string             `json:"sampleSnippet,omitempty"`
	Episodes      []GraphEdgeEpisode `json:"episodes,omitempty"`
}

// GraphEdgeDetailResp returns the drill-down conversation & episode list behind a graph relationship.
type GraphEdgeDetailResp struct {
	SourceID           string                  `json:"sourceId"`
	TargetID           string                  `json:"targetId"`
	TotalConversations int                     `json:"totalConversations"`
	TotalEpisodes      int                     `json:"totalEpisodes"`
	MentionCount       int                     `json:"mentionCount,omitempty"`
	ReplyCount         int                     `json:"replyCount,omitempty"`
	Conversations      []GraphEdgeConversation `json:"conversations"`
	ElapsedMs          int64                   `json:"elapsedMs"`
}

// DataSource decouples internal/kg from internal/engine and internal/mirror.
type DataSource interface {
	// SelfUID returns the detected current user's UID (0 if unknown).
	SelfUID() int64
	// ExportKGMetadata reads org hierarchy, enriched persons, conversation hygiene flags, and favorites.
	ExportKGMetadata(ctx context.Context) (SourceMetadata, error)
	// ExportKGDelta reads messages after afterLID (0 = full history) ordered by (send_time, lid).
	ExportKGDelta(ctx context.Context, afterLID int64) ([]SourceMessage, []SourceConvMember, error)
	// MediaCacheFingerprint refreshes the live local media index and returns a lightweight digest.
	MediaCacheFingerprint() string
	// ExportCachedMediaAssets scans media-bearing messages up to upToLID (skipping knownCachedLIDs)
	// and returns only those that now resolve to an existing local cached file on disk.
	ExportCachedMediaAssets(ctx context.Context, upToLID int64, knownCachedLIDs map[int64]struct{}) ([]SourceMessage, error)
	// ResolveMediaURL builds a loopback MediaServer URL for a local file path or message attachment.
	ResolveMediaURL(localPath string) string
	// LookupSnippet returns a hydrated snippet and conversation title for a message LID (from Info.db).
	LookupSnippet(convLID, msgLID int64) (convTitle, senderName, snippet, timeText string)
	// LookupReplyLatency computes on-demand DM median reply latency (seconds) between self and peerUID.
	// When minTS > 0 or maxTS > 0, restricts messages to [minTS, maxTS).
	LookupReplyLatency(peerUID, minTS, maxTS int64) (selfMedSec, peerMedSec, turns int)
}

// FormatUnixBeijing formats a Unix timestamp in Asia/Shanghai (UTC+8) for UI display.
func FormatUnixBeijing(ts int64) string {
	if ts <= 0 {
		return ""
	}
	loc := time.FixedZone("CST", 8*3600)
	return time.Unix(ts, 0).In(loc).Format("2006-01-02 15:04")
}
