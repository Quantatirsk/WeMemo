// Package glimmer builds the 拾光 v5 "时光档案馆" archive: a full-history, multi-dimensional work
// archive (eras, rhythm, relationships, org atlas, topic river, archetypes, knowledge assets, lexicon,
// moments, signature) computed from the read-only WeCom mirror, optionally enriched by the RelateDB
// knowledge graph. Every chapter degrades independently across three capability levels:
//
//	semantic : knowledge graph ready + embedding service online
//	graph    : knowledge graph ready, embedding offline (stored vectors + persisted anchors)
//	base     : no knowledge graph (pure SQLite statistics, lexical topics, lexicon-approximated archetypes)
package glimmer

import "wememo/internal/protobuf"

const (
	// ArchiveVersion invalidates cached base archives whenever algorithms or wire contracts evolve.
	ArchiveVersion = 6

	MinValidTimestamp = protobuf.MinValidTimestamp
	MaxValidTimestamp = protobuf.MaxValidTimestamp

	SourceSemantic = "semantic"
	SourceGraph    = "graph"
	SourceBase     = "base"
	SourceApprox   = "approx"
)

// BeijingTZ is UTC+8 used for all calendar days, hours, streaks, and clocks.
var BeijingTZ = protobuf.BeijingTZ

// WordCount holds a ranked word, quick reply, emoji label, or file extension and its frequency.
type WordCount struct {
	Word  string `json:"word"`
	Count int    `json:"count"`
}

// StreakInfo summarizes the longest consecutive active day streak.
type StreakInfo struct {
	Days  int    `json:"days"`
	Start string `json:"start"`
	End   string `json:"end"`
}

// Capability reports which data engine level powers this archive.
type Capability struct {
	Level           string `json:"level"` // semantic | graph | base
	KGState         string `json:"kgState"`
	EmbeddingOnline bool   `json:"embeddingOnline"`
	KGEpisodes      int    `json:"kgEpisodes"`
	Note            string `json:"note,omitempty"`
}

// ChapterSources names the data source actually used by each chapter.
type ChapterSources struct {
	Eras       string `json:"eras"`
	Rhythm     string `json:"rhythm"`
	Relations  string `json:"relations"`
	Org        string `json:"org"`
	Topics     string `json:"topics"`
	Archetypes string `json:"archetypes"`
	Assets     string `json:"assets"`
	Lexicon    string `json:"lexicon"`
	Moments    string `json:"moments"`
}

// SelfInfo identifies the archive owner.
type SelfInfo struct {
	UID    string `json:"uid,omitempty"`
	Name   string `json:"name,omitempty"`
	Dept   string `json:"dept,omitempty"`
	L2Dept string `json:"l2Dept,omitempty"`
}

// Overview holds headline totals and the generated narrative for the selected scope.
type Overview struct {
	First      string     `json:"first"`
	Last       string     `json:"last"`
	SpanDays   int        `json:"spanDays"`
	ActiveDays int        `json:"activeDays"`
	Messages   int        `json:"messages"`
	Sent       int        `json:"sent"`
	Received   int        `json:"received"`
	Chats      int        `json:"chats"`
	People     int        `json:"people"`
	Groups     int        `json:"groups"`
	Files      int        `json:"files"`
	Images     int        `json:"images"`
	Voice      int        `json:"voice"`
	Videos     int        `json:"videos"`
	Links      int        `json:"links"`
	Stickers   int        `json:"stickers"`
	Chars      int        `json:"chars"`
	Streak     StreakInfo `json:"streak"`
	Headline   string     `json:"headline"`
	Narrative  string     `json:"narrative"`
}

// Timeline is the continuous full-history monthly axis shared by lifelines, eras, and rivers.
type Timeline struct {
	Months []string `json:"months"`
	Totals []int    `json:"totals"`
	Sent   []int    `json:"sent"`
}

// Era is one automatically detected career period.
type Era struct {
	Index     int      `json:"index"`
	Label     string   `json:"label"`
	Subtitle  string   `json:"subtitle"`
	StartYM   string   `json:"startYm"`
	EndYM     string   `json:"endYm"`
	StartIdx  int      `json:"startIdx"`
	EndIdx    int      `json:"endIdx"`
	Months    int      `json:"months"`
	Messages  int      `json:"messages"`
	Share     float64  `json:"share"`
	Topics    []string `json:"topics"`
	Partners  []string `json:"partners"`
	Groups    []string `json:"groups"`
	Docs      []string `json:"docs"`
	Archetype string   `json:"archetype,omitempty"`
	Drift     float64  `json:"drift"` // % semantic/lexical distribution shift from previous era
}

// ChronoYear captures one year's work rhythm.
type ChronoYear struct {
	Year           string  `json:"year"`
	Messages       int     `json:"messages"`
	Sent           int     `json:"sent"`
	ActiveDays     int     `json:"activeDays"`
	FirstMedian    string  `json:"firstMedian"`
	LastMedian     string  `json:"lastMedian"`
	NightShare     float64 `json:"nightShare"`
	WeekendShare   float64 `json:"weekendShare"`
	ReplyMedianSec int     `json:"replyMedianSec"`
	PeakHour       int     `json:"peakHour"`
}

// ClockMoment pins a notable time-of-day event (latest night, earliest morning).
type ClockMoment struct {
	Date      string `json:"date"`
	Time      string `json:"time"`
	ConvTitle string `json:"convTitle,omitempty"`
	Kind      string `json:"kind,omitempty"`
}

// Rhythm is chapter 02.
type Rhythm struct {
	DayCalendar     map[string]int `json:"dayCalendar"`
	Hours           []int          `json:"hours"`
	Weekdays        []int          `json:"weekdays"`
	HourWeek        [][]int        `json:"hourWeek"`
	Chrono          []ChronoYear   `json:"chrono"`
	PeakHour        int            `json:"peakHour"`
	NightShare      float64        `json:"nightShare"`
	WeekendShare    float64        `json:"weekendShare"`
	LatestNight     ClockMoment    `json:"latestNight"`
	EarliestMorning ClockMoment    `json:"earliestMorning"`
	Streak          StreakInfo     `json:"streak"`
}

// PersonLife is one colleague's full relationship lifecycle (Monthly aligned with Timeline.Months).
type PersonLife struct {
	UID          string  `json:"uid"`
	Name         string  `json:"name"`
	Dept         string  `json:"dept,omitempty"`
	L2Dept       string  `json:"l2Dept,omitempty"`
	ChatID       string  `json:"chatId,omitempty"`
	First        string  `json:"first"`
	Last         string  `json:"last"`
	PeakYM       string  `json:"peakYm"`
	Monthly      []int   `json:"monthly"`
	Total        int     `json:"total"`
	ScopeTotal   int     `json:"scopeTotal"`
	DMSent       int     `json:"dmSent"`
	DMRecv       int     `json:"dmRecv"`
	GroupInt     int     `json:"groupInt"`
	Mentions     int     `json:"mentions"`
	Reciprocity  float64 `json:"reciprocity"`
	ActiveMonths int     `json:"activeMonths"`
	SpanDays     int     `json:"spanDays"`
	Status       string  `json:"status"` // active | cooling | dormant | new
	Trend        string  `json:"trend"`  // heating | stable | cooling
	Role         string  `json:"role,omitempty"`
	Direction    string  `json:"direction,omitempty"`
	FirstDate    string  `json:"firstDate,omitempty"`
	FirstSnippet string  `json:"firstSnippet,omitempty"`
}

// TieFlow counts new / continued / lost working ties for one year.
type TieFlow struct {
	Year      string `json:"year"`
	New       int    `json:"new"`
	Continued int    `json:"continued"`
	Lost      int    `json:"lost"`
	Active    int    `json:"active"`
}

// Broker is a cross-department connector.
type Broker struct {
	UID     string   `json:"uid"`
	Name    string   `json:"name"`
	Dept    string   `json:"dept,omitempty"`
	Score   float64  `json:"score"`
	Bridged []string `json:"bridged"`
}

// NetNode / NetEdge render the ego constellation.
type NetNode struct {
	UID    string  `json:"uid"`
	Name   string  `json:"name"`
	Dept   string  `json:"dept,omitempty"`
	Weight float64 `json:"weight"`
	Role   string  `json:"role"`
	IsSelf bool    `json:"isSelf"`
}

type NetEdge struct {
	Source string  `json:"source"`
	Target string  `json:"target"`
	Weight float64 `json:"weight"`
}

// Relations is chapter 03.
type Relations struct {
	People        []PersonLife `json:"people"`
	YearFlow      []TieFlow    `json:"yearFlow"`
	Brokers       []Broker     `json:"brokers"`
	Nodes         []NetNode    `json:"nodes"`
	Edges         []NetEdge    `json:"edges"`
	LongestName   string       `json:"longestName,omitempty"`
	LongestDays   int          `json:"longestDays"`
	ActiveTies    int          `json:"activeTies"`
	NewTies       int          `json:"newTies"`
	DormantTies   int          `json:"dormantTies"`
	Reciprocity   float64      `json:"reciprocity"`
	NetworkSource string       `json:"networkSource"`
}

// GroupLife is one group chat's lifecycle and the owner's role in it.
type GroupLife struct {
	ChatID       string  `json:"chatId"`
	Name         string  `json:"name"`
	Members      int     `json:"members"`
	First        string  `json:"first"`
	Last         string  `json:"last"`
	Total        int     `json:"total"`
	Sent         int     `json:"sent"`
	ScopeTotal   int     `json:"scopeTotal"`
	MyShare      float64 `json:"myShare"`
	Role         string  `json:"role"` // 发起者 | 核心 | 参与者 | 潜水
	Monthly      []int   `json:"monthly"`
	ActiveMonths int     `json:"activeMonths"`
}

// DeptYear holds one year's L2-department collaboration distribution.
type DeptYear struct {
	Year   string    `json:"year"`
	Values []float64 `json:"values"` // aligned with OrgAtlas.Depts (shares, sum ≈ 1)
	Reach  int       `json:"reach"`
	People int       `json:"people"`
}

// DeptRow summarizes collaboration with one L2 department in scope.
type DeptRow struct {
	Dept      string   `json:"dept"`
	Messages  int      `json:"messages"`
	People    int      `json:"people"`
	Share     float64  `json:"share"`
	TopPeople []string `json:"topPeople"`
}

// GroupFlowYear counts group chats joined / active / gone dormant per year.
type GroupFlowYear struct {
	Year    string `json:"year"`
	Joined  int    `json:"joined"`
	Active  int    `json:"active"`
	Dormant int    `json:"dormant"`
}

// OrgAtlas is chapter 04.
type OrgAtlas struct {
	Depts     []string        `json:"depts"`
	YearShare []DeptYear      `json:"yearShare"`
	Matrix    []DeptRow       `json:"matrix"`
	Groups    []GroupLife     `json:"groups"`
	GroupFlow []GroupFlowYear `json:"groupFlow"`
	RoleMix   []WordCount     `json:"roleMix"`
}

// DocRef / ImageRef are clickable attachments.
type DocRef struct {
	Name      string  `json:"name"`
	ConvTitle string  `json:"convTitle,omitempty"`
	ConvLID   string  `json:"convLid,omitempty"`
	MsgLID    string  `json:"msgLid,omitempty"`
	Time      string  `json:"time,omitempty"`
	Sender    string  `json:"sender,omitempty"`
	Score     float64 `json:"score,omitempty"`
	LocalPath string  `json:"localPath,omitempty"`
}

type ImageRef struct {
	MediaURL  string `json:"mediaUrl,omitempty"`
	ConvTitle string `json:"convTitle,omitempty"`
	ConvLID   string `json:"convLid,omitempty"`
	MsgLID    string `json:"msgLid,omitempty"`
	Time      string `json:"time,omitempty"`
	Sender    string `json:"sender,omitempty"`
}

// Topic is one stream in the topic river (Monthly aligned with TopicRiver.Months).
type Topic struct {
	ID            int       `json:"id"`
	Label         string    `json:"label"`
	Keywords      []string  `json:"keywords"`
	Monthly       []float64 `json:"monthly"`
	Total         float64   `json:"total"`
	Share         float64   `json:"share"`
	PeakYM        string    `json:"peakYm"`
	FirstYM       string    `json:"firstYm"`
	LastYM        string    `json:"lastYm"`
	SpanMonths    int       `json:"spanMonths"`
	Status        string    `json:"status"` // 主线 | 复燃 | 新兴 | 休眠 | 阶段
	TopConv       string    `json:"topConv,omitempty"`
	Drivers       []string  `json:"drivers"`
	Docs          []DocRef  `json:"docs"`
	Images        []ImageRef `json:"images"`
	Sample        string    `json:"sample,omitempty"`
	SampleConvLID string    `json:"sampleConvLid,omitempty"`
	SampleMsgLID  string    `json:"sampleMsgLid,omitempty"`
}

// TopicRiver is chapter 05.
type TopicRiver struct {
	Months   []string `json:"months"`
	Topics   []Topic  `json:"topics"`
	Mainline string   `json:"mainline,omitempty"`
	Note     string   `json:"note,omitempty"`
}

// AxisDef / ArchYear / ArchMonth / ArchExample make up chapter 06.
type AxisDef struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Subtitle string `json:"subtitle"`
}

type ArchYear struct {
	Year     string    `json:"year"`
	Values   []float64 `json:"values"` // 0..100 aligned with Axes
	Dominant string    `json:"dominant"`
	Samples  int       `json:"samples"`
}

type ArchMonth struct {
	YM       string    `json:"ym"`
	Dominant string    `json:"dominant"`
	Shares   []float64 `json:"shares"`
}

type ArchExample struct {
	Axis      string `json:"axis"`
	Snippet   string `json:"snippet"`
	ConvTitle string `json:"convTitle,omitempty"`
	ConvLID   string `json:"convLid,omitempty"`
	MsgLID    string `json:"msgLid,omitempty"`
	Time      string `json:"time,omitempty"`
}

type Archetypes struct {
	Axes     []AxisDef     `json:"axes"`
	Years    []ArchYear    `json:"years"`
	Monthly  []ArchMonth   `json:"monthly"`
	Shift    string        `json:"shift,omitempty"`
	Examples []ArchExample `json:"examples"`
	Note     string        `json:"note,omitempty"`
}

// AssetYear / LineageVersion / Lineage / DocHeat / CascadeHop / Cascade / VisualBucket: chapter 07.
type AssetYear struct {
	Year       string `json:"year"`
	Files      int    `json:"files"`
	Images     int    `json:"images"`
	Voice      int    `json:"voice"`
	Videos     int    `json:"videos"`
	Links      int    `json:"links"`
	FilesSent  int    `json:"filesSent"`
	ImagesSent int    `json:"imagesSent"`
}

type LineageVersion struct {
	Name      string `json:"name"`
	Time      string `json:"time"`
	Sender    string `json:"sender,omitempty"`
	ConvTitle string `json:"convTitle,omitempty"`
	ConvLID   string `json:"convLid,omitempty"`
	MsgLID    string `json:"msgLid,omitempty"`
	TS        int64  `json:"-"`
}

type Lineage struct {
	Title       string           `json:"title"`
	Kind        string           `json:"kind"` // semantic | stem | hybrid
	CrossFormat bool             `json:"crossFormat"`
	SpanDays    int              `json:"spanDays"`
	Versions    []LineageVersion `json:"versions"`
	FirstTS     int64            `json:"-"`
	LastTS      int64            `json:"-"`
}

type DocHeat struct {
	Name      string  `json:"name"`
	Sender    string  `json:"sender,omitempty"`
	ConvTitle string  `json:"convTitle,omitempty"`
	ConvLID   string  `json:"convLid,omitempty"`
	MsgLID    string  `json:"msgLid,omitempty"`
	Time      string  `json:"time"`
	Score     float64 `json:"score"`
	Replies   int     `json:"replies"`
	Convs     int     `json:"convs"`
	Tier      string  `json:"tier"` // high | local
	TS        int64   `json:"-"`
}

type CascadeHop struct {
	Sender    string `json:"sender"`
	Dept      string `json:"dept,omitempty"`
	IsSelf    bool   `json:"isSelf"`
	ConvTitle string `json:"convTitle"`
	ConvLID   string `json:"convLid,omitempty"`
	MsgLID    string `json:"msgLid,omitempty"`
	Time      string `json:"time"`
	Renamed   bool   `json:"renamed"`
}

type Cascade struct {
	Name    string       `json:"name"`
	Kind    string       `json:"kind"` // cascade | broadcast
	Convs   int          `json:"convs"`
	Senders int          `json:"senders"`
	Span    string       `json:"span"`
	Hops    []CascadeHop `json:"hops"`
	FirstTS int64        `json:"-"`
	LastTS  int64        `json:"-"`
}

type VisualBucket struct {
	Key     string     `json:"key"`
	Label   string     `json:"label"`
	Count   int        `json:"count"`
	Share   float64    `json:"share"`
	Samples []ImageRef `json:"samples"`
}

type Assets struct {
	Yearly     []AssetYear    `json:"yearly"`
	Lineages   []Lineage      `json:"lineages"`
	Resonance  []DocHeat      `json:"resonance"`
	Cascades   []Cascade      `json:"cascades"`
	Visual     []VisualBucket `json:"visual"`
	VisualNote string         `json:"visualNote,omitempty"`
	FileTypes  []WordCount    `json:"fileTypes"`
	Classified int            `json:"classified"`
	Images     int            `json:"images"`
}

// LexYear captures one year's language fingerprint of the owner's sent texts.
type LexYear struct {
	Year          string      `json:"year"`
	Texts         int         `json:"texts"`
	Words         []WordCount `json:"words"`
	Quick         []WordCount `json:"quick"`
	Faces         []WordCount `json:"faces"`
	LaughPer1k    float64     `json:"laughPer1k"`
	PolitePer1k   float64     `json:"politePer1k"`
	QuestionPer1k float64     `json:"questionPer1k"`
	AvgLen        float64     `json:"avgLen"`
}

type Lexicon struct {
	Years  []LexYear   `json:"years"`
	Cloud  []WordCount `json:"cloud"`
	Quick  []WordCount `json:"quick"`
	Faces  []WordCount `json:"faces"`
	Rising []WordCount `json:"rising"`
	Fading []WordCount `json:"fading"`
	Steady []WordCount `json:"steady"`
}

// DayMoment / OnThisDay / Milestone: chapter 09.
type DayMoment struct {
	Date    string  `json:"date"`
	Count   int     `json:"count"`
	Chats   int     `json:"chats"`
	TopConv string  `json:"topConv,omitempty"`
	Snippet string  `json:"snippet,omitempty"`
	Ratio   float64 `json:"ratio,omitempty"`
}

type OnThisDay struct {
	Year    string `json:"year"`
	Date    string `json:"date"`
	Count   int    `json:"count"`
	TopConv string `json:"topConv,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

type Milestone struct {
	Date  string `json:"date"`
	Title string `json:"title"`
	Desc  string `json:"desc"`
	Kind  string `json:"kind"`
}

type Moments struct {
	PeakDays     []DayMoment   `json:"peakDays"`
	Bursts       []DayMoment   `json:"bursts"`
	OnThisDay    []OnThisDay   `json:"onThisDay"`
	LatestNights []ClockMoment `json:"latestNights"`
	Milestones   []Milestone   `json:"milestones"`
	FirstMessage DayMoment     `json:"firstMessage"`
}

// SignatureStat is one key/value on the exportable signature card.
type SignatureStat struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type Signature struct {
	Title     string          `json:"title"`
	Subtitle  string          `json:"subtitle"`
	Stats     []SignatureStat `json:"stats"`
	Eras      []string        `json:"eras"`
	Companion string          `json:"companion,omitempty"`
	Archetype string          `json:"archetype,omitempty"`
	Lines     []string        `json:"lines"`
}

// Archive is the complete 拾光 v5 payload for one scope ("all" or a 4-digit year).
type Archive struct {
	Version     int            `json:"version"`
	HasData     bool           `json:"hasData"`
	Scope       string         `json:"scope"`
	Years       []string       `json:"years"`
	GeneratedAt string         `json:"generatedAt"`
	Semantic    bool           `json:"semantic"`
	Capability  Capability     `json:"capability"`
	Sources     ChapterSources `json:"sources"`
	Self        SelfInfo       `json:"self"`
	Overview    Overview       `json:"overview"`
	Timeline    Timeline       `json:"timeline"`
	ScopeStart  int            `json:"scopeStart"`
	ScopeEnd    int            `json:"scopeEnd"`
	Eras        []Era          `json:"eras"`
	Rhythm      Rhythm         `json:"rhythm"`
	Relations   Relations      `json:"relations"`
	Org         OrgAtlas       `json:"org"`
	Topics      TopicRiver     `json:"topics"`
	Archetypes  Archetypes     `json:"archetypes"`
	Assets      Assets         `json:"assets"`
	Lexicon     Lexicon        `json:"lexicon"`
	Moments     Moments        `json:"moments"`
	Signature   Signature      `json:"signature"`
}
