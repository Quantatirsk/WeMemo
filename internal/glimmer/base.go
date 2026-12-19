package glimmer

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"wememo/internal/storage"
	"wememo/internal/wecom"
)

// BaseStore is the cached, scope-independent full-history summary extracted from Info.db + Session.db
// in a single sequential scan. Any scope ("all" or "YYYY") can be materialized from BaseStore in <5ms.
type BaseStore struct {
	Version     int                   `json:"version"`
	Fingerprint string                `json:"fingerprint"`
	GeneratedAt string                `json:"generatedAt"`
	Self        SelfInfo              `json:"self"`
	Years       []string              `json:"years"` // descending, e.g. ["2026","2025",...]
	Months      []string              `json:"months"`
	MonthTotals []int                 `json:"monthTotals"`
	MonthSent   []int                 `json:"monthSent"`
	DayCalendar map[string]int        `json:"dayCalendar"`
	DayChats    map[string]int        `json:"dayChats"`
	DayTopConv  map[string]string     `json:"dayTopConv"`
	DaySnippet  map[string]string     `json:"daySnippet"`
	YearSlices  map[string]*YearSlice `json:"yearSlices"`
	People      []PersonLife          `json:"people"`
	Groups      []GroupLife           `json:"groups"`
	YearFlow    []TieFlow             `json:"yearFlow"`
	GroupFlow   []GroupFlowYear       `json:"groupFlow"`
	DeptDepts   []string              `json:"deptDepts"`
	DeptYears   []DeptYear            `json:"deptYears"`
	DeptByYear  map[string][]DeptRow  `json:"deptByYear"`
	DeptAll     []DeptRow             `json:"deptAll"`
	PeerEdges   []BasePeerEdge        `json:"peerEdges"`
	Files       []BaseFileEvent       `json:"files"`
	LexYears    []LexYear             `json:"lexYears"`
	LexAll      LexYear               `json:"lexAll"`
	Chrono      []ChronoYear          `json:"chrono"`
	AssetYears  []AssetYear           `json:"assetYears"`
	FirstMsg    DayMoment             `json:"firstMsg"`
	LatestList  []ClockMoment         `json:"latestList"`
	EarliestAll ClockMoment           `json:"earliestAll"`
	// Compact text samples for L1 lexical topics & lexicon archetypes (and era labels)
	ConvTopics   []BaseConvTopicSeed `json:"convTopics"`
	ArchByYear   []ArchYear          `json:"archByYear"`
	ArchMonthly  []ArchMonth         `json:"archMonthly"`
	ArchExamples []ArchExample       `json:"archExamples"`
	// Base totals (uncapped)
	TotalMessages int `json:"totalMessages"`
	TotalSent     int `json:"totalSent"`
	TotalReceived int `json:"totalReceived"`
	TotalChats    int `json:"totalChats"`
	TotalPeople   int `json:"totalPeople"`
	TotalGroups   int `json:"totalGroups"`
	TotalChars    int `json:"totalChars"`
	Undated       int `json:"undated"`
}

// YearSlice stores per-year counters so slicing Archive to a single year is instant.
type YearSlice struct {
	Year            string      `json:"year"`
	First           string      `json:"first"`
	Last            string      `json:"last"`
	Messages        int         `json:"messages"`
	Sent            int         `json:"sent"`
	Received        int         `json:"received"`
	Chats           int         `json:"chats"`
	People          int         `json:"people"`
	Groups          int         `json:"groups"`
	ActiveDays      int         `json:"activeDays"`
	Chars           int         `json:"chars"`
	Files           int         `json:"files"`
	Images          int         `json:"images"`
	Voice           int         `json:"voice"`
	Videos          int         `json:"videos"`
	Links           int         `json:"links"`
	Stickers        int         `json:"stickers"`
	FilesSent       int         `json:"filesSent"`
	ImagesSent      int         `json:"imagesSent"`
	Hours           []int       `json:"hours"`
	Weekdays        []int       `json:"weekdays"`
	HourWeek        [][]int     `json:"hourWeek"`
	NightCount      int         `json:"nightCount"`
	WeekendCount    int         `json:"weekendCount"`
	LatestNight     ClockMoment `json:"latestNight"`
	EarliestMorning ClockMoment `json:"earliestMorning"`
	FileTypes       []WordCount `json:"fileTypes"`
}

// BasePeerEdge stores co-participation edge weights for L1 in-memory Brandes SNA.
type BasePeerEdge struct {
	UID1   string `json:"u1"`
	Name1  string `json:"n1"`
	Dept1  string `json:"d1"`
	UID2   string `json:"u2"`
	Name2  string `json:"n2"`
	Dept2  string `json:"d2"`
	Weight int    `json:"w"`
	Year   string `json:"y,omitempty"`
}

// BaseFileEvent captures one file message for L1 lineages, resonance, and MD5 cascades.
type BaseFileEvent struct {
	MsgLID     string `json:"msgLid"`
	ConvLID    string `json:"convLid"`
	ConvTitle  string `json:"convTitle"`
	SenderUID  string `json:"senderUid"`
	SenderName string `json:"senderName"`
	SenderDept string `json:"senderDept,omitempty"`
	IsSelf     bool   `json:"isSelf"`
	FileName   string `json:"fileName"`
	Ext        string `json:"ext"`
	Stem       string `json:"stem"`
	MD5        string `json:"md5,omitempty"`
	TS         int64  `json:"ts"`
	YM         string `json:"ym"`
	Resonance  int    `json:"res"` // non-file discussion msgs in same conv within ±3 days
}

// BaseConvTopicSeed stores compact lexical terms per (conversation, month) for L1 Louvain topics.
type BaseConvTopicSeed struct {
	ConvLID   string   `json:"cid"`
	ConvTitle string   `json:"title"`
	Category  string   `json:"cat"` // dm | group
	YM        string   `json:"ym"`
	Count     int      `json:"cnt"`
	Terms     []string `json:"terms"`
	Drivers   []string `json:"drivers,omitempty"`
	Sample    string   `json:"sample,omitempty"`
	SampleMsg string   `json:"sampleMsg,omitempty"`
}

var (
	ignoredKinds = map[string]bool{
		"系统消息":     true,
		"服务消息":     true,
		"空白或未识别消息": true,
	}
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
	politeWords = []string{"请", "谢谢", "感谢", "辛苦", "麻烦", "您好", "劳烦", "打扰"}
	funRe       = regexp.MustCompile(`哈{2,}|嘿{2,}|嘻{2,}|笑死|笑哭|笑喷|笑不活|笑疯|笑鼠|绷不住|[😂🤣😆😹]|[Hh][Aa][Hh][Aa]|[Dd][Oo][Gg][Ee]|\[(?:呲牙|偷笑|捂脸|破涕为笑|笑哭|憨笑|坏笑|斜眼笑|大笑|旺柴|嘿哈|捂脸笑|奸笑|捂嘴笑|笑脸|狗头)\]`)
	faceRe      *regexp.Regexp
)

func init() {
	fEsc := make([]string, len(facesList))
	for i, f := range facesList {
		fEsc[i] = regexp.QuoteMeta(f)
	}
	faceRe = regexp.MustCompile(`\[(` + strings.Join(fEsc, "|") + `)\]`)
}

// Playful reports whether a message represents laughter or playfulness.
func Playful(kind, text string) bool {
	if (kind != "文本" && kind != "表情") || text == "" {
		return false
	}
	return funRe.MatchString(text)
}

// ComputeStreak returns the longest consecutive active day streak for YYYY-MM-DD keys.
func ComputeStreak(days map[string]int) StreakInfo {
	if len(days) == 0 {
		return StreakInfo{}
	}
	keys := make([]string, 0, len(days))
	for k, v := range days {
		if v > 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var start, prev, left, right time.Time
	best := 0
	for i, k := range keys {
		d, err := time.Parse("2006-01-02", k)
		if err != nil {
			continue
		}
		if i == 0 || d.Sub(prev) != 24*time.Hour {
			start = d
		}
		span := int(d.Sub(start)/(24*time.Hour)) + 1
		if span > best {
			best = span
			left = start
			right = d
		}
		prev = d
	}
	if best == 0 {
		return StreakInfo{}
	}
	return StreakInfo{Days: best, Start: left.Format("2006-01-02"), End: right.Format("2006-01-02")}
}

// DetectSelfUID infers the current user's UID from Info.db outgoing messages ((flag & 0x10) == 0),
// with fallback heuristics on Info.db and Session.db.
func DetectSelfUID(infoDB, sessionDB *sql.DB) int64 {
	if infoDB != nil {
		var uid int64
		if err := infoDB.QueryRow(`
			SELECT sender_id
			FROM (
				SELECT sender_id FROM MESSAGE
				WHERE sender_id > 0 AND (COALESCE(flag, 0) & 16) = 0
				  AND content_type < 1000 AND COALESCE(message_type, 0) IN (0, 1)
				LIMIT 5000
			)
			GROUP BY sender_id
			ORDER BY COUNT(*) DESC
			LIMIT 1
		`).Scan(&uid); err == nil && uid > 0 {
			return uid
		}
		if err := infoDB.QueryRow(`
			SELECT sender_id
			FROM (
				SELECT sender_id FROM MESSAGE
				WHERE sender_id > 0 AND (COALESCE(flag, 0) & 16) = 0 AND content_type < 1000
				LIMIT 5000
			)
			GROUP BY sender_id
			ORDER BY COUNT(*) DESC
			LIMIT 1
		`).Scan(&uid); err == nil && uid > 0 {
			return uid
		}
		if err := infoDB.QueryRow(`
			SELECT sender_id
			FROM MESSAGE
			WHERE sender_id > 0 AND sender_id <> conv_id AND content_type < 1000
			GROUP BY sender_id
			ORDER BY COUNT(DISTINCT conv_id) DESC, COUNT(*) DESC
			LIMIT 1
		`).Scan(&uid); err == nil && uid > 0 {
			return uid
		}
	}
	if sessionDB != nil {
		var uid int64
		if err := sessionDB.QueryRow(`SELECT rid FROM SaaSUserData WHERE rid > 0 LIMIT 1`).Scan(&uid); err == nil && uid > 0 {
			return uid
		}
	}
	return 0
}

type orgDirectory struct {
	names   map[int64]string
	depts   map[int64]string // uid -> leaf dept name
	l2Depts map[int64]string // uid -> L2 dept name
}

func loadOrgDirectory(sessionDB *sql.DB) orgDirectory {
	dir := orgDirectory{
		names:   make(map[int64]string, 4096),
		depts:   make(map[int64]string, 4096),
		l2Depts: make(map[int64]string, 4096),
	}
	if sessionDB == nil {
		return dir
	}
	if storage.TableExists(sessionDB, "USER") {
		if rows, err := sessionDB.Query(`SELECT RID, name FROM USER WHERE name IS NOT NULL AND length(name) > 0`); err == nil {
			for rows.Next() {
				var rid int64
				var name sql.NullString
				if rows.Scan(&rid, &name) == nil && name.Valid {
					if s := strings.TrimSpace(name.String); s != "" {
						dir.names[rid] = s
					}
				}
			}
			rows.Close()
		}
	}
	deptByID := make(map[int64]wecom.DeptNode, 2048)
	if storage.TableExists(sessionDB, "DEPARTMENT") {
		if rows, err := sessionDB.Query(`SELECT RID, COALESCE(name, ''), COALESCE(parent_RID, 0) FROM DEPARTMENT`); err == nil {
			for rows.Next() {
				var rid, parent int64
				var name string
				if rows.Scan(&rid, &name, &parent) == nil && rid > 0 {
					deptByID[rid] = wecom.DeptNode{RID: rid, ParentRID: parent, Name: strings.TrimSpace(name)}
				}
			}
			rows.Close()
		}
	}
	if storage.TableExists(sessionDB, "MYHEAD") && len(deptByID) > 0 {
		if rows, err := sessionDB.Query(`SELECT UID, departmentid FROM MYHEAD`); err == nil {
			for rows.Next() {
				var uid, did int64
				if rows.Scan(&uid, &did) == nil && uid > 0 && did > 0 {
					if _, exists := dir.depts[uid]; exists {
						continue
					}
					_, leaf, l2, _ := wecom.ResolveDeptHierarchy(deptByID, did)
					if leaf != "" {
						dir.depts[uid] = leaf
					}
					if l2 != "" {
						dir.l2Depts[uid] = l2
					}
				}
			}
			rows.Close()
		}
	}
	return dir
}

type convKey struct {
	rid      int64
	convType int
}

type convMeta struct {
	lid        int64
	rid        int64
	name       string
	convType   int
	memberUIDs []int64
}

func loadConversations(infoDB *sql.DB) (map[convKey]*convMeta, map[int64]*convMeta) {
	byKey := make(map[convKey]*convMeta, 1024)
	byRID := make(map[int64]*convMeta, 1024)
	ridAmbiguous := make(map[int64]bool)

	rows, err := infoDB.Query(`SELECT LID, RID, COALESCE(name, ''), COALESCE(conversationtype, -1), member_bin FROM CONVERSATION`)
	if err != nil {
		return byKey, byRID
	}
	defer rows.Close()

	for rows.Next() {
		var lid, rid int64
		var name string
		var convType int
		var memberBin []byte
		if err := rows.Scan(&lid, &rid, &name, &convType, &memberBin); err != nil {
			continue
		}
		trimmed := strings.TrimSpace(name)
		var memberUIDs []int64
		if len(memberBin) > 0 {
			memberUIDs = parseMemberBin(memberBin, 64)
		}
		meta := &convMeta{
			lid:        lid,
			rid:        rid,
			name:       trimmed,
			convType:   convType,
			memberUIDs: memberUIDs,
		}
		byKey[convKey{rid: rid, convType: convType}] = meta
		if _, exists := byRID[rid]; exists {
			ridAmbiguous[rid] = true
		} else {
			byRID[rid] = meta
		}
	}
	for rid := range ridAmbiguous {
		delete(byRID, rid)
	}
	return byKey, byRID
}

// CorpusConversation is one pre-decoded conversation record passed across the Engine -> Glimmer seam.
type CorpusConversation struct {
	LID        int64
	RID        int64
	ConvType   int
	Title      string
	MemberUIDs []int64
}

// CorpusDirectory carries pre-decoded WeCom users, L2 department roll-ups, and conversations
// from Engine's warm in-memory state so Glimmer does not re-query Session.db or CONVERSATION.
type CorpusDirectory struct {
	SelfUID       int64
	UserNames     map[int64]string
	UserDepts     map[int64]string
	UserL2Depts   map[int64]string
	Conversations []CorpusConversation
}

func indexCorpusConversations(convs []CorpusConversation) (map[convKey]*convMeta, map[int64]*convMeta) {
	byKey := make(map[convKey]*convMeta, len(convs))
	byRID := make(map[int64]*convMeta, len(convs))
	ridAmbiguous := make(map[int64]bool)
	for _, c := range convs {
		meta := &convMeta{
			lid:        c.LID,
			rid:        c.RID,
			name:       strings.TrimSpace(c.Title),
			convType:   c.ConvType,
			memberUIDs: c.MemberUIDs,
		}
		byKey[convKey{rid: c.RID, convType: c.ConvType}] = meta
		if _, exists := byRID[c.RID]; exists {
			ridAmbiguous[c.RID] = true
		} else {
			byRID[c.RID] = meta
		}
	}
	for rid := range ridAmbiguous {
		delete(byRID, rid)
	}
	return byKey, byRID
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > maxRunes {
		r = r[:maxRunes]
	}
	return string(r)
}

func convCategory(convType int) string {
	switch convType {
	case 0:
		return "dm"
	case 1:
		return "group"
	default:
		return "other"
	}
}

func resolveConvTitle(ck convKey, meta *convMeta, users map[int64]string, selfUID int64, senders map[int64]int) string {
	if meta != nil && meta.name != "" {
		return meta.name
	}
	if ck.convType == 0 {
		if u := users[ck.rid]; u != "" {
			return u
		}
	}
	if meta != nil && len(meta.memberUIDs) > 0 {
		seen := make(map[string]struct{}, 4)
		var names []string
		for _, uid := range meta.memberUIDs {
			if uid == selfUID {
				continue
			}
			if u := users[uid]; u != "" {
				if _, dup := seen[u]; !dup {
					seen[u] = struct{}{}
					names = append(names, u)
					if len(names) >= 3 {
						break
					}
				}
			}
		}
		if len(names) > 0 {
			return strings.Join(names, "、")
		}
	}
	if len(senders) > 0 {
		type kv struct {
			name string
			cnt  int
		}
		list := make([]kv, 0, len(senders))
		for uid, cnt := range senders {
			if u := users[uid]; u != "" {
				list = append(list, kv{name: u, cnt: cnt})
			}
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].cnt != list[j].cnt {
				return list[i].cnt > list[j].cnt
			}
			return list[i].name < list[j].name
		})
		var names []string
		for i := 0; i < len(list) && i < 3; i++ {
			names = append(names, list[i].name)
		}
		if len(names) > 0 {
			return strings.Join(names, "、")
		}
	}
	if ck.convType == 0 {
		return "一位同事"
	}
	if ck.convType == 1 {
		return "一个群聊"
	}
	return "会话"
}

// BuildBaseStore scans Info.db + Session.db once sequentially to produce a full-history BaseStore.
func BuildBaseStore(infoDB, sessionDB *sql.DB, selfUID int64) (*BaseStore, error) {
	if infoDB == nil {
		return nil, errors.New("glimmer: infoDB is nil")
	}

	var (
		dir       orgDirectory
		convByKey map[convKey]*convMeta
		convByRID map[int64]*convMeta
		wg        sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		dir = loadOrgDirectory(sessionDB)
	}()
	convByKey, convByRID = loadConversations(infoDB)
	if selfUID == 0 {
		selfUID = DetectSelfUID(infoDB, nil)
	}
	wg.Wait()
	if selfUID == 0 && sessionDB != nil {
		selfUID = DetectSelfUID(nil, sessionDB)
	}
	return buildBaseStoreWithMaps(infoDB, selfUID, dir, convByKey, convByRID)
}

// BuildBaseStoreFromDirectory builds a full-history BaseStore using pre-decoded Engine directory metadata
// without re-querying Session.db or CONVERSATION.
func BuildBaseStoreFromDirectory(infoDB *sql.DB, corpus CorpusDirectory) (*BaseStore, error) {
	if infoDB == nil {
		return nil, errors.New("glimmer: infoDB is nil")
	}
	dir := orgDirectory{
		names:   corpus.UserNames,
		depts:   corpus.UserDepts,
		l2Depts: corpus.UserL2Depts,
	}
	if dir.names == nil {
		dir.names = map[int64]string{}
	}
	if dir.depts == nil {
		dir.depts = map[int64]string{}
	}
	if dir.l2Depts == nil {
		dir.l2Depts = map[int64]string{}
	}
	selfUID := corpus.SelfUID
	if selfUID == 0 {
		selfUID = DetectSelfUID(infoDB, nil)
	}
	convByKey, convByRID := indexCorpusConversations(corpus.Conversations)
	return buildBaseStoreWithMaps(infoDB, selfUID, dir, convByKey, convByRID)
}

func buildBaseStoreWithMaps(
	infoDB *sql.DB,
	selfUID int64,
	dir orgDirectory,
	convByKey map[convKey]*convMeta,
	convByRID map[int64]*convMeta,
) (*BaseStore, error) {
	st, err := scanArchiveMessages(infoDB, selfUID, dir, convByKey, convByRID)
	if err != nil {
		return nil, err
	}
	st.buildTimelineAndCoparticipation()
	cl := st.buildLexiconAndChrono()
	po := st.buildPeopleGroupsAndOrg(cl.yearSlices)
	ft := st.buildFilesTopicsAndArchetypes()

	firstMsg := DayMoment{
		Date:    st.firstDayAll,
		TopConv: st.convTitleByID[st.firstConvID],
		Snippet: st.firstSnipAll,
	}
	selfUIDStr := ""
	if selfUID > 0 {
		selfUIDStr = strconv.FormatInt(selfUID, 10)
	}
	return &BaseStore{
		Version:       ArchiveVersion,
		GeneratedAt:   time.Now().In(BeijingTZ).Format("2006-01-02 15:04"),
		Self:          SelfInfo{UID: selfUIDStr, Name: dir.names[selfUID], Dept: dir.depts[selfUID], L2Dept: firstNonEmpty(dir.l2Depts[selfUID], dir.depts[selfUID])},
		Years:         st.yearsDesc,
		Months:        st.months,
		MonthTotals:   st.mTotals,
		MonthSent:     st.mSent,
		DayCalendar:   st.dayCalendar,
		DayChats:      cl.dayChats,
		DayTopConv:    cl.dayTopConv,
		DaySnippet:    st.daySnippet,
		YearSlices:    cl.yearSlices,
		People:        po.people,
		Groups:        po.groups,
		YearFlow:      po.yearFlow,
		GroupFlow:     po.groupFlow,
		DeptDepts:     po.topDepts,
		DeptYears:     po.deptYears,
		DeptByYear:    po.deptByYear,
		DeptAll:       po.deptAll,
		PeerEdges:     po.peerEdges,
		Files:         st.fileEvents,
		LexYears:      cl.lexYears,
		LexAll:        cl.lexAll,
		Chrono:        cl.chrono,
		AssetYears:    cl.assetYears,
		FirstMsg:      firstMsg,
		LatestList:    cl.latestList,
		EarliestAll:   cl.earliestAll,
		ConvTopics:    ft.convTopics,
		ArchByYear:    ft.archByYear,
		ArchMonthly:   ft.archMonthly,
		ArchExamples:  ft.archExamples,
		TotalMessages: st.totalRows,
		TotalSent:     st.totalSent,
		TotalReceived: st.totalRecv,
		TotalChats:    len(st.convList),
		TotalPeople:   po.totalPeople,
		TotalGroups:   po.totalGroups,
		TotalChars:    st.totalChars,
		Undated:       st.undatedCount,
	}, nil
}

func buildContinuousMonths(minYM, maxYM string) []string {
	if len(minYM) != 7 || len(maxYM) != 7 || minYM > maxYM {
		return nil
	}
	y1, _ := strconv.Atoi(minYM[:4])
	m1, _ := strconv.Atoi(minYM[5:7])
	y2, _ := strconv.Atoi(maxYM[:4])
	m2, _ := strconv.Atoi(maxYM[5:7])
	if y1 <= 0 || y2 < y1 || y2-y1 > 30 {
		return []string{minYM}
	}
	var out []string
	y, m := y1, m1
	for y < y2 || (y == y2 && m <= m2) {
		out = append(out, fmt.Sprintf("%04d-%02d", y, m))
		m++
		if m > 12 {
			m = 1
			y++
		}
	}
	return out
}

func medianInt(vals []int) int {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]int(nil), vals...)
	sort.Ints(cp)
	return cp[len(cp)/2]
}

func formatSecClock(sec int) string {
	if sec <= 0 {
		return "--:--"
	}
	sec = sec % 86400
	return fmt.Sprintf("%02d:%02d", sec/3600, (sec%3600)/60)
}

func topWordCounts(m map[string]int, limit int) []WordCount {
	list := make([]WordCount, 0, len(m))
	for k, v := range m {
		if v > 0 {
			list = append(list, WordCount{Word: k, Count: v})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Count != list[j].Count {
			return list[i].Count > list[j].Count
		}
		return list[i].Word < list[j].Word
	})
	if len(list) > limit {
		list = list[:limit]
	}
	return list
}

func topMapKeys(m map[string]int, limit int) []string {
	wc := topWordCounts(m, limit)
	out := make([]string, len(wc))
	for i, item := range wc {
		out[i] = item.Word
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
