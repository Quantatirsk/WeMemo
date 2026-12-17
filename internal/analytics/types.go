package analytics

import (
	"regexp"
	"sort"
	"strings"

	"wememo/internal/protobuf"
)

const (
	// CurrentStatsVersion invalidates older caches when analytics algorithms or wire contracts evolve
	// (v4: strongly typed YearGlimmer structs replacing map[string]any tuples).
	CurrentStatsVersion = 4

	// MinValidTimestamp and MaxValidTimestamp bound realistic Unix timestamps (1998..2039).
	MinValidTimestamp = protobuf.MinValidTimestamp
	MaxValidTimestamp = protobuf.MaxValidTimestamp
)

// BeijingTZ is UTC+8 used for all calendar days, hours, streaks, and clocks.
var BeijingTZ = protobuf.BeijingTZ

// WordCount holds a ranked keyword, quick reply, or emoji label and its frequency.
type WordCount struct {
	Word  string `json:"word"`
	Count int    `json:"count"`
}

// StreakInfo summarizes the longest consecutive active day streak within a year.
type StreakInfo struct {
	Days  int    `json:"days"`
	Start string `json:"start"`
	End   string `json:"end"`
}

// PeakDayGlimmer summarizes a single high-activity day.
type PeakDayGlimmer struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
	Chats int    `json:"chats"`
}

// ContactRank holds annual DM statistics for one ranked colleague.
type ContactRank struct {
	SharedDays int    `json:"sharedDays"`
	Total      int    `json:"total"`
	ChatID     string `json:"chatId"`
	Name       string `json:"name"`
	Sent       int    `json:"sent"`
	Monthly    []int  `json:"monthly"`
}

// RoomRank holds annual group statistics for one ranked room.
type RoomRank struct {
	ActiveDays int    `json:"activeDays"`
	Sent       int    `json:"sent"`
	ChatID     string `json:"chatId"`
	Total      int    `json:"total"`
	Name       string `json:"name"`
	Monthly    []int  `json:"monthly"`
}

// HeatEntry holds monthly activity and mutual-laughter series for a DM contact.
type HeatEntry struct {
	ChatID  string `json:"chatId"`
	Name    string `json:"name"`
	Monthly []int  `json:"monthly"`
	Laugh   []int  `json:"laugh"`
}

// YearGlimmer holds all strongly-typed Glimmer (拾光) metrics for a single calendar year.
type YearGlimmer struct {
	Heat        []HeatEntry     `json:"heat"`
	Cloud       []WordCount     `json:"cloud"`
	Late        string          `json:"late"`
	NextAfter   string          `json:"nextAfter"`
	LateType    string          `json:"lateType"`
	FirstSent   string          `json:"firstSent"`
	Early       string          `json:"early"`
	Quick       []WordCount     `json:"quick"`
	DMRank      []ContactRank   `json:"dmRank"`
	PeakChats   int             `json:"peakChats"`
	PeakHr      string          `json:"peakHr"`
	PeakHrN     int             `json:"peakHrN"`
	BurstAt     string          `json:"burstAt"`
	BurstN      int             `json:"burstN"`
	Total       int             `json:"total"`
	AllDays     int             `json:"allDays"`
	Count       int             `json:"count"`
	First       string          `json:"first"`
	Last        string          `json:"last"`
	Sent        int             `json:"sent"`
	Chars       int             `json:"chars"`
	Active      int             `json:"active"`
	Peak        []PeakDayGlimmer `json:"peak"`
	Streak      StreakInfo      `json:"streak"`
	Hours       []int           `json:"hours"`
	Months      []int           `json:"months"`
	Words       []WordCount     `json:"words"`
	Faces       []WordCount     `json:"faces"`
	Night       int             `json:"night"`
	DM          int             `json:"dm"`
	Groups      int             `json:"groups"`
	Friends     []ContactRank   `json:"friends"`
	Rooms       []RoomRank      `json:"rooms"`
	Text        int             `json:"text"`
	Photos      int             `json:"photos"`
	Files       int             `json:"files"`
	Emoji       int             `json:"emoji"`
	Voice       int             `json:"voice"`
	Videos      int             `json:"videos"`
	InFiles     int             `json:"inFiles"`
	InPhotos    int             `json:"inPhotos"`
	AllDM       int             `json:"allDM"`
	AllRooms    int             `json:"allRooms"`
	Weekdays    []int           `json:"weekdays"`
	HourDayGrid [][]int         `json:"hourDayGrid"`
	DayCalendar map[string]int  `json:"dayCalendar"`
}

// Stats holds the top-level serialized Glimmer (拾光) summary payload
// emitted straight into TypeScript by `mygo generate`.
type Stats struct {
	Version int                    `json:"version"`
	Years   map[string]YearGlimmer `json:"years"`
	Total   int                   `json:"total"`
	Chats   int                   `json:"chats"`
	Undated int                   `json:"undated"`
	First   string                `json:"first"`
	Last    string                `json:"last"`
	Span    int                   `json:"span"`
	Links   bool                  `json:"links"`
}

// LaughEvent represents a single playful/laughter message inside a DM conversation.
type LaughEvent struct {
	DayKey int // YYYYMMDD in Beijing time
	Month  int // 1..12
	TS     int64
	Mine   bool
}

var (
	ignoredKinds = map[string]bool{
		"系统消息":     true,
		"服务消息":     true,
		"空白或未识别消息": true,
	}
	nightKinds = map[string]bool{
		"文本": true, "文件": true, "图片": true, "表情": true,
		"图文": true, "语音": true, "视频": true, "链接": true, "合并转发": true,
	}
	botTitleKeywords = []string{
		"文件传输助手", "服务通知", "小助手", "服务台", "机器人", "系统通知", "邮件提醒", "待办提醒",
	}

	wordsList = []string{
		"收到", "好的", "谢谢", "辛苦", "可以", "哈哈", "麻烦", "没问题", "明天", "稍等",
		"你好", "一起", "加油", "确认", "马上", "请查收", "开会", "下班", "晚安", "拜拜",
		"再见", "早上好", "感谢", "安排", "没事", "搞定", "没关系", "周末", "回头", "再聊", "出发",
	}

	// Strictly multi-character (>= 2 runes/chars) quick replies.
	quickReplies = map[string]bool{
		"收到": true, "好嘞": true, "好的": true, "可以": true, "谢谢": true,
		"没问题": true, "嗯嗯": true, "哈哈哈": true, "哈哈": true, "OK": true,
		"辛苦了": true, "稍等": true, "马上": true, "不客气": true, "明白": true, "了解": true,
		"在的": true, "谢谢啦": true, "加油": true, "搞定": true, "好哒": true, "好滴": true,
		"好呀": true, "好啊": true, "辛苦啦": true, "好吧": true, "来了": true, "对的": true,
		"是的": true, "可以的": true, "不用谢": true, "确认": true, "晚安": true,
	}

	facesList = []string{
		"呲牙", "握手", "捂脸", "强", "抱拳", "偷笑", "爱心", "微笑", "玫瑰", "破涕为笑",
		"愉快", "笑脸", "旺柴", "咖啡", "太阳", "OK", "加油", "鼓掌", "憨笑", "机智",
		"嘿哈", "合十", "耶", "赞", "比心",
	}

	funRe  = regexp.MustCompile(`哈{2,}|嘿{2,}|嘻{2,}|笑死|笑哭|笑喷|笑不活|笑疯|笑鼠|绷不住|[😂🤣😆😹]|[Hh][Aa][Hh][Aa]|[Dd][Oo][Gg][Ee]|\[(?:呲牙|偷笑|捂脸|破涕为笑|笑哭|憨笑|坏笑|斜眼笑|大笑|旺柴|嘿哈|捂脸笑|奸笑|捂嘴笑|笑脸|狗头)\]`)
	wordRe *regexp.Regexp
	faceRe *regexp.Regexp
)

func init() {
	sorted := make([]string, len(wordsList))
	copy(sorted, wordsList)
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	escaped := make([]string, len(sorted))
	for i, w := range sorted {
		escaped[i] = regexp.QuoteMeta(w)
	}
	wordRe = regexp.MustCompile(strings.Join(escaped, "|"))

	fEsc := make([]string, len(facesList))
	for i, f := range facesList {
		fEsc[i] = regexp.QuoteMeta(f)
	}
	faceRe = regexp.MustCompile(`\[(` + strings.Join(fEsc, "|") + `)\]`)
}
