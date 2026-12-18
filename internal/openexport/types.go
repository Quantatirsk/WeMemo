package openexport

import (
	"context"
	"path/filepath"
	"strings"
)

// FormatVersion is the version of the WeMemo Open Export schema.
const FormatVersion = 1

// Media archiving modes.
const (
	MediaModeNone  = "none"  // text & metadata only (no media file copies)
	MediaModeLight = "light" // images, documents & decoded WAV voices (skip videos)
	MediaModeFull  = "full"  // all resolved media files (deduplicated by SHA-256)
)

// OpenExportRequest configures an open, analysis- and viewer-friendly chat export.
type OpenExportRequest struct {
	TargetDir     string   `json:"targetDir,omitempty"`
	ConvLIDs      []string `json:"convLids,omitempty"`  // empty = all conversations
	StartDate     string   `json:"startDate,omitempty"` // optional "YYYY-MM-DD" (Beijing UTC+8, inclusive)
	EndDate       string   `json:"endDate,omitempty"`   // optional "YYYY-MM-DD" (Beijing UTC+8, inclusive)
	IncludeCSV    bool     `json:"includeCsv"`
	IncludeSQLite bool     `json:"includeSqlite"`
	IncludeHTML   bool     `json:"includeHtml"`
	MediaMode     string   `json:"mediaMode,omitempty"` // "none" | "light" | "full"
}

// OpenExportProgress reports live stage telemetry during an asynchronous open export.
type OpenExportProgress struct {
	Running      bool     `json:"running"`
	Stage        string   `json:"stage"` // "idle"|"prepare"|"stream"|"finalize"|"done"|"canceled"|"error"
	StageLabel   string   `json:"stageLabel"`
	Percent      int      `json:"percent"`
	Done         int      `json:"done"`
	Total        int      `json:"total"`
	Detail       string   `json:"detail,omitempty"`
	OutputDir    string   `json:"outputDir,omitempty"`
	Files        []string `json:"files,omitempty"`
	MessageCount int      `json:"messageCount"`
	ConvCount    int      `json:"convCount"`
	MediaCount   int      `json:"mediaCount"`
	MediaBytes   int64    `json:"mediaBytes"`
	ElapsedMs    int64    `json:"elapsedMs"`
	Error        string   `json:"error,omitempty"`
}

// OpenExportManifest describes the exported dataset so downstream scripts and BI platforms can inspect it cleanly.
type OpenExportManifest struct {
	FormatVersion int      `json:"formatVersion"`
	Schema        string   `json:"schema"`
	AppVersion    string   `json:"appVersion"`
	ExportedAt    int64    `json:"exportedAt"`
	ExportedAtTxt string   `json:"exportedAtText"`
	MediaMode     string   `json:"mediaMode"`
	StartDate     string   `json:"startDate,omitempty"`
	EndDate       string   `json:"endDate,omitempty"`
	ConvCount    int      `json:"convCount"`
	UserCount    int      `json:"userCount"`
	MessageCount int      `json:"messageCount"`
	MediaCount   int      `json:"mediaCount"`
	MediaBytes   int64    `json:"mediaBytes"`
	Files        []string `json:"files"`
}

// User is a flat participant record exported into users.json and archive.sqlite.
type User struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
	Dept string `json:"dept,omitempty"`
}

// Conversation is a flat conversation metadata record exported into conversations.json and archive.sqlite.
type Conversation struct {
	ConvID       string   `json:"conv_id"`
	Title        string   `json:"title"`
	Type         string   `json:"type"` // "dm" | "group" | "app" | "system" | "filehelper" | "wedoc"
	MemberCount  int      `json:"member_count"`
	Members      []string `json:"members,omitempty"`
	MessageCount int      `json:"message_count"`
	FirstTS      int64    `json:"first_ts,omitempty"`
	LastTS       int64    `json:"last_ts,omitempty"`
	FirstTime    string   `json:"first_time,omitempty"`
	LastTime     string   `json:"last_time,omitempty"`
}

// Mention represents one @-mentioned participant inside a message.
type Mention struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

// Quote represents a quoted/replied-to message snippet.
type Quote struct {
	MsgID      string `json:"msg_id,omitempty"`
	SenderName string `json:"sender_name,omitempty"`
	Text       string `json:"text,omitempty"`
}

// LinkCard holds structured link/mini-program card fields when present.
type LinkCard struct {
	Title string `json:"title,omitempty"`
	Desc  string `json:"desc,omitempty"`
	URL   string `json:"url,omitempty"`
}

// ForwardItem is one child message inside a merged-forward record (ct=4).
type ForwardItem struct {
	SenderName string `json:"sender_name,omitempty"`
	Time       string `json:"time,omitempty"`
	Type       string `json:"type,omitempty"`
	Text       string `json:"text,omitempty"`
}

// Attachment describes one decoded media attachment associated with a message.
type Attachment struct {
	Kind       string `json:"kind"` // "image" | "file" | "voice" | "video"
	Name       string `json:"name,omitempty"`
	Size       int64  `json:"size,omitempty"`
	MD5        string `json:"md5,omitempty"`
	Mime       string `json:"mime,omitempty"`
	Path       string `json:"path,omitempty"`       // relative path inside export dir (e.g. "media/ab/ab12_report.pdf")
	SourcePath string `json:"-"`                    // internal resolved local source path (never written to JSON)
	IsPoster   bool   `json:"is_poster,omitempty"`  // true if WeCom only cached video poster thumbnail
}

// Message is the canonical flat, fully-decoded JSONL message record.
type Message struct {
	ID           string        `json:"id"`
	ConvID       string        `json:"conv_id"`
	ConvTitle    string        `json:"conv_title"`
	ConvType     string        `json:"conv_type"`
	TS           int64         `json:"ts"`
	Time         string        `json:"time"`
	SenderID     string        `json:"sender_id"`
	SenderName   string        `json:"sender_name"`
	SenderDept   string        `json:"sender_dept,omitempty"`
	IsSelf       bool          `json:"is_self"`
	Type         string        `json:"type"` // "text"|"image"|"file"|"voice"|"video"|"link"|"forward"|"mixed"|"recall"|"system"
	Text         string        `json:"text"`
	Mentions     []Mention     `json:"mentions,omitempty"`
	Quote        *Quote        `json:"quote,omitempty"`
	Link         *LinkCard     `json:"link,omitempty"`
	ForwardTitle string        `json:"forward_title,omitempty"`
	ForwardItems []ForwardItem `json:"forward_items,omitempty"`
	Attachments  []Attachment  `json:"attachments,omitempty"`
}

// Filter scopes which conversations and Beijing time range Source streams.
type Filter struct {
	ConvLIDs  []int64
	StartUnix int64 // inclusive; 0 = unbounded
	EndUnix   int64 // inclusive; 0 = unbounded
}

// Source decouples internal/openexport from internal/engine and internal/mirror.
type Source interface {
	// ProtectedRoots returns read-only WeCom source directories that exports must never write into.
	ProtectedRoots() []string
	// StreamOpenExport streams metadata and decoded messages matching filter in chronological order.
	// totalEstimate is the approximate number of rows for progress reporting (may be 0).
	StreamOpenExport(
		ctx context.Context,
		filter Filter,
		onMeta func(users []User, convs []Conversation, totalEstimate int),
		onMsg func(Message) error,
	) error
}

// NormalizeRequest cleans user inputs and defaults MediaMode to "light".
func NormalizeRequest(req OpenExportRequest) OpenExportRequest {
	req.TargetDir = strings.TrimSpace(req.TargetDir)
	req.StartDate = strings.TrimSpace(req.StartDate)
	req.EndDate = strings.TrimSpace(req.EndDate)
	switch strings.ToLower(strings.TrimSpace(req.MediaMode)) {
	case MediaModeNone:
		req.MediaMode = MediaModeNone
	case MediaModeFull:
		req.MediaMode = MediaModeFull
	default:
		req.MediaMode = MediaModeLight
	}
	if req.TargetDir != "" {
		if abs, err := filepath.Abs(req.TargetDir); err == nil {
			req.TargetDir = filepath.Clean(abs)
		} else {
			req.TargetDir = filepath.Clean(req.TargetDir)
		}
	}
	return req
}
