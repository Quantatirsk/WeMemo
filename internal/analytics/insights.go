package analytics

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"wememo/internal/protobuf"
	"wememo/internal/storage"
)

// Playful reports whether a message represents laughter or playfulness.
func Playful(kind, text string) bool {
	if (kind != "文本" && kind != "表情") || text == "" {
		return false
	}
	return funRe.MatchString(text)
}

// LaughDays computes the per-month count of days with mutual laughter within 30 minutes.
func LaughDays(events []LaughEvent) []int {
	out := make([]int, 12)
	if len(events) < 2 {
		return out
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].DayKey != events[j].DayKey {
			return events[i].DayKey < events[j].DayKey
		}
		if events[i].TS != events[j].TS {
			return events[i].TS < events[j].TS
		}
		return !events[i].Mine && events[j].Mine
	})
	var recent [2]*LaughEvent
	found := make(map[int]int) // dayKey -> month
	for i := range events {
		ev := events[i]
		otherIdx := 1
		if ev.Mine {
			otherIdx = 0
		}
		if other := recent[otherIdx]; other != nil && other.DayKey == ev.DayKey && ev.TS-other.TS <= 1800 {
			found[ev.DayKey] = ev.Month
		}
		selfIdx := 0
		if ev.Mine {
			selfIdx = 1
		}
		copyEv := ev
		recent[selfIdx] = &copyEv
	}
	for _, m := range found {
		if m >= 1 && m <= 12 {
			out[m-1]++
		}
	}
	return out
}

// ComputeStreak returns the longest consecutive active day streak for a set of YYYY-MM-DD keys.
func ComputeStreak(days map[string]int) StreakInfo {
	if len(days) == 0 {
		return StreakInfo{}
	}
	keys := make([]string, 0, len(days))
	for k := range days {
		keys = append(keys, k)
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

type heatRow struct {
	chatID     int64
	name       string
	monthly    []int
	laugh      []int
	sharedDays int
	sumMonthly int
	sumLaugh   int
}

func topHeat(rows []heatRow) []HeatEntry {
	byChat := make([]heatRow, len(rows))
	copy(byChat, rows)
	sort.Slice(byChat, func(i, j int) bool {
		if byChat[i].sumMonthly != byChat[j].sumMonthly {
			return byChat[i].sumMonthly > byChat[j].sumMonthly
		}
		if byChat[i].sharedDays != byChat[j].sharedDays {
			return byChat[i].sharedDays > byChat[j].sharedDays
		}
		return byChat[i].chatID < byChat[j].chatID
	})
	if len(byChat) > 10 {
		byChat = byChat[:10]
	}

	var withLaugh []heatRow
	for _, r := range rows {
		if r.sumLaugh > 0 {
			withLaugh = append(withLaugh, r)
		}
	}
	sort.Slice(withLaugh, func(i, j int) bool {
		if withLaugh[i].sumLaugh != withLaugh[j].sumLaugh {
			return withLaugh[i].sumLaugh > withLaugh[j].sumLaugh
		}
		if withLaugh[i].sumMonthly != withLaugh[j].sumMonthly {
			return withLaugh[i].sumMonthly > withLaugh[j].sumMonthly
		}
		return withLaugh[i].chatID < withLaugh[j].chatID
	})
	if len(withLaugh) > 10 {
		withLaugh = withLaugh[:10]
	}

	seen := make(map[int64]bool, len(byChat)+len(withLaugh))
	merged := make([]HeatEntry, 0, len(byChat)+len(withLaugh))
	for _, list := range [][]heatRow{byChat, withLaugh} {
		for _, r := range list {
			if seen[r.chatID] {
				continue
			}
			seen[r.chatID] = true
			merged = append(merged, HeatEntry{
				ChatID:  strconv.FormatInt(r.chatID, 10),
				Name:    r.name,
				Monthly: r.monthly,
				Laugh:   r.laugh,
			})
		}
	}
	return merged
}

type convYearBucket struct {
	myDays    map[int]struct{}
	otherDays map[int]struct{}
	sent      int
	total     int
}

func newConvYearBucket() *convYearBucket {
	return &convYearBucket{
		myDays:    make(map[int]struct{}),
		otherDays: make(map[int]struct{}),
	}
}

type dmEntry struct {
	sharedDays int
	total      int
	chatID     int64
	name       string
	sent       int
	monthly    []int
}

type roomEntry struct {
	myDays  int
	sent    int
	chatID  int64
	total   int
	name    string
	monthly []int
}

type yearAccumulator struct {
	heat        []heatRow
	cloud       []string
	records     int
	allDays     map[string]struct{}
	dayCalendar map[string]int
	weekdays    [7]int
	hourDayGrid [7][24]int
	chats       map[convKey]struct{}
	firstTS     int64
	lastTS      int64
	types       map[string]int
	groups      map[string]int
	sent        int
	chars       int
	days        map[string]int
	hours       []int
	months      []int
	words       map[string]int
	faces       map[string]int
	people      []dmEntry
	rooms       []roomEntry
	active      map[string]int
	night       int
	daysChat    map[string]map[convKey]struct{}
	timeByDay   map[string][]int64
	exact       map[string]int
	received    map[string]int
	dms         []dmEntry
	burst       map[int64]int
	hasLate     bool
	lateSec     int
	lateTS      int64
	hasEarly    bool
	earlySec    int
	earlyTS     int64
	firstSent   int64
	kindNight   string
	seenW       map[string]struct{}
}

func newYearAccumulator() *yearAccumulator {
	return &yearAccumulator{
		allDays:     make(map[string]struct{}),
		dayCalendar: make(map[string]int),
		chats:       make(map[convKey]struct{}),
		firstTS:     1_000_000_000_000,
		types:       make(map[string]int),
		groups:      make(map[string]int),
		days:        make(map[string]int),
		hours:       make([]int, 24),
		months:      make([]int, 12),
		words:       make(map[string]int),
		faces:       make(map[string]int),
		active:      make(map[string]int),
		daysChat:    make(map[string]map[convKey]struct{}),
		timeByDay:   make(map[string][]int64),
		exact:       make(map[string]int),
		received:    make(map[string]int),
		burst:       make(map[int64]int),
		seenW:       make(map[string]struct{}, 8),
	}
}

func (acc *yearAccumulator) recordSent(dt time.Time, dayStr string, month int, ts int64, ck convKey, kind, text string) {
	acc.sent++
	acc.types[kind]++
	acc.days[dayStr]++
	acc.months[month-1]++
	hr := dt.Hour()
	acc.hours[hr]++
	if acc.daysChat[dayStr] == nil {
		acc.daysChat[dayStr] = make(map[convKey]struct{})
	}
	acc.daysChat[dayStr][ck] = struct{}{}
	acc.timeByDay[dayStr] = append(acc.timeByDay[dayStr], ts)
	acc.burst[(ts/60)*60]++

	secOfDay := hr*3600 + dt.Minute()*60 + dt.Second()
	if hr >= 22 || hr < 5 {
		acc.night++
		nightSec := secOfDay
		if hr < 5 {
			nightSec += 86400
		}
		if !acc.hasLate || nightSec > acc.lateSec || (nightSec == acc.lateSec && ts > acc.lateTS) {
			acc.hasLate = true
			acc.lateSec = nightSec
			acc.lateTS = ts
			if nightKinds[kind] {
				acc.kindNight = kind
			} else {
				acc.kindNight = "消息"
			}
		}
	}
	if hr >= 5 && hr < 12 {
		if !acc.hasEarly || secOfDay < acc.earlySec || (secOfDay == acc.earlySec && ts < acc.earlyTS) {
			acc.hasEarly = true
			acc.earlySec = secOfDay
			acc.earlyTS = ts
		}
	}
	if acc.firstSent == 0 || ts < acc.firstSent {
		acc.firstSent = ts
	}
	if kind == "文本" && text != "" {
		stripped := strings.TrimSpace(strings.Trim(strings.TrimSpace(text), "。！!，,.~～"))
		if quickReplies[stripped] {
			acc.exact[stripped]++
		} else if strings.EqualFold(stripped, "OK") {
			acc.exact["OK"]++
		}
		for _, r := range text {
			if !unicode.IsSpace(r) {
				acc.chars++
			}
		}
		acc.cloud = append(acc.cloud, text)
		clear(acc.seenW)
		for _, w := range wordRe.FindAllString(text, -1) {
			if _, ok := acc.seenW[w]; !ok {
				acc.seenW[w] = struct{}{}
				acc.words[w]++
			}
		}
		if strings.IndexByte(text, '[') >= 0 {
			for _, m := range faceRe.FindAllStringSubmatch(text, -1) {
				if len(m) > 1 {
					acc.faces[m[1]]++
				}
			}
		}
	}
}

func isBotTitle(title string) bool {
	for _, kw := range botTitleKeywords {
		if strings.Contains(title, kw) {
			return true
		}
	}
	return false
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > maxRunes {
		r = r[:maxRunes]
	}
	return string(r)
}

func (acc *yearAccumulator) recordConversation(chatID int64, title, group string, bucket *convYearBucket, monthly []int, laughter []LaughEvent) {
	acc.groups[group]++
	if len(bucket.myDays) == 0 {
		return
	}
	acc.active[group]++
	if group == "单聊" && len(bucket.otherDays) > 0 && !isBotTitle(title) {
		shared := 0
		for d := range bucket.myDays {
			if _, ok := bucket.otherDays[d]; ok {
				shared++
			}
		}
		display := truncateRunes(title, 48)
		if display == "" {
			display = "一位同事"
		}
		mCopy := append([]int(nil), monthly...)
		entry := dmEntry{sharedDays: shared, total: bucket.total, chatID: chatID, name: display, sent: bucket.sent, monthly: mCopy}
		acc.dms = append(acc.dms, entry)
		ld := LaughDays(laughter)
		sumM, sumL := 0, 0
		for _, v := range monthly {
			sumM += v
		}
		for _, v := range ld {
			sumL += v
		}
		acc.heat = append(acc.heat, heatRow{
			chatID: chatID, name: display, monthly: mCopy, laugh: ld,
			sharedDays: shared, sumMonthly: sumM, sumLaugh: sumL,
		})
		if shared > 0 {
			acc.people = append(acc.people, entry)
		}
	} else if group == "群聊" {
		display := truncateRunes(title, 60)
		if display == "" {
			display = "一个群聊"
		}
		acc.rooms = append(acc.rooms, roomEntry{
			myDays: len(bucket.myDays), sent: bucket.sent, chatID: chatID, total: bucket.total, name: display, monthly: append([]int(nil), monthly...),
		})
	}
}

func dateOf(ts int64) string {
	if ts <= 0 || ts == 1_000_000_000_000 {
		return ""
	}
	return time.Unix(ts, 0).In(BeijingTZ).Format("2006-01-02")
}

func clockOf(ts int64) string {
	if ts == 0 {
		return ""
	}
	return time.Unix(ts, 0).In(BeijingTZ).Format("2006-01-02 15:04")
}

func topCounter(m map[string]int, limit int) []WordCount {
	type kv struct {
		k string
		v int
	}
	list := make([]kv, 0, len(m))
	for k, v := range m {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].v != list[j].v {
			return list[i].v > list[j].v
		}
		return list[i].k < list[j].k
	})
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]WordCount, len(list))
	for i, item := range list {
		out[i] = WordCount{Word: item.k, Count: item.v}
	}
	return out
}

func (acc *yearAccumulator) toGlimmer() YearGlimmer {
	type dayCount struct {
		day string
		cnt int
	}
	topDays := make([]dayCount, 0, len(acc.days))
	for d, c := range acc.days {
		topDays = append(topDays, dayCount{d, c})
	}
	sort.Slice(topDays, func(i, j int) bool {
		if topDays[i].cnt != topDays[j].cnt {
			return topDays[i].cnt > topDays[j].cnt
		}
		return topDays[i].day < topDays[j].day
	})

	peakDay := ""
	if len(topDays) > 0 {
		peakDay = topDays[0].day
	}
	var topTimes []int64
	if peakDay != "" {
		topTimes = append([]int64(nil), acc.timeByDay[peakDay]...)
		sort.Slice(topTimes, func(i, j int) bool { return topTimes[i] < topTimes[j] })
	}

	var followTS int64
	if acc.hasLate {
		lateDate := dateOf(acc.lateTS)
		for _, x := range acc.timeByDay[lateDate] {
			if x > acc.lateTS && x < acc.lateTS+5400 {
				if followTS == 0 || x < followTS {
					followTS = x
				}
			}
		}
	}

	var burstMin int64
	burstMax := 0
	for m, c := range acc.burst {
		if c > burstMax || (c == burstMax && m < burstMin) {
			burstMax = c
			burstMin = m
		}
	}

	peakHours := make(map[int64]int)
	for _, t := range topTimes {
		peakHours[(t/3600)*3600]++
	}
	var maxHour int64
	maxHourCnt := 0
	for h, c := range peakHours {
		if c > maxHourCnt || (c == maxHourCnt && h < maxHour) {
			maxHourCnt = c
			maxHour = h
		}
	}

	cloudTexts := acc.cloud
	acc.cloud = nil

	dmRankSrc := append([]dmEntry(nil), acc.dms...)
	sort.Slice(dmRankSrc, func(i, j int) bool {
		if dmRankSrc[i].total != dmRankSrc[j].total {
			return dmRankSrc[i].total > dmRankSrc[j].total
		}
		if dmRankSrc[i].sharedDays != dmRankSrc[j].sharedDays {
			return dmRankSrc[i].sharedDays > dmRankSrc[j].sharedDays
		}
		return dmRankSrc[i].chatID < dmRankSrc[j].chatID
	})
	if len(dmRankSrc) > 8 {
		dmRankSrc = dmRankSrc[:8]
	}
	dmRank := make([]ContactRank, len(dmRankSrc))
	for i, d := range dmRankSrc {
		dmRank[i] = ContactRank{
			SharedDays: d.sharedDays,
			Total:      d.total,
			ChatID:     strconv.FormatInt(d.chatID, 10),
			Name:       d.name,
			Sent:       d.sent,
			Monthly:    d.monthly,
		}
	}

	friendsSrc := append([]dmEntry(nil), acc.people...)
	sort.Slice(friendsSrc, func(i, j int) bool {
		if friendsSrc[i].sharedDays != friendsSrc[j].sharedDays {
			return friendsSrc[i].sharedDays > friendsSrc[j].sharedDays
		}
		if friendsSrc[i].total != friendsSrc[j].total {
			return friendsSrc[i].total > friendsSrc[j].total
		}
		return friendsSrc[i].chatID < friendsSrc[j].chatID
	})
	if len(friendsSrc) > 8 {
		friendsSrc = friendsSrc[:8]
	}
	friends := make([]ContactRank, len(friendsSrc))
	for i, d := range friendsSrc {
		friends[i] = ContactRank{
			SharedDays: d.sharedDays,
			Total:      d.total,
			ChatID:     strconv.FormatInt(d.chatID, 10),
			Name:       d.name,
			Sent:       d.sent,
			Monthly:    d.monthly,
		}
	}

	roomsSrc := append([]roomEntry(nil), acc.rooms...)
	sort.Slice(roomsSrc, func(i, j int) bool {
		if roomsSrc[i].myDays != roomsSrc[j].myDays {
			return roomsSrc[i].myDays > roomsSrc[j].myDays
		}
		if roomsSrc[i].sent != roomsSrc[j].sent {
			return roomsSrc[i].sent > roomsSrc[j].sent
		}
		return roomsSrc[i].chatID < roomsSrc[j].chatID
	})
	if len(roomsSrc) > 8 {
		roomsSrc = roomsSrc[:8]
	}
	rooms := make([]RoomRank, len(roomsSrc))
	for i, r := range roomsSrc {
		rooms[i] = RoomRank{
			ActiveDays: r.myDays,
			Sent:       r.sent,
			ChatID:     strconv.FormatInt(r.chatID, 10),
			Total:      r.total,
			Name:       r.name,
			Monthly:    r.monthly,
		}
	}

	peakLimit := 5
	if len(topDays) < peakLimit {
		peakLimit = len(topDays)
	}
	peak := make([]PeakDayGlimmer, peakLimit)
	for i := 0; i < peakLimit; i++ {
		peak[i] = PeakDayGlimmer{
			Date:  topDays[i].day,
			Count: topDays[i].cnt,
			Chats: len(acc.daysChat[topDays[i].day]),
		}
	}

	weekdaysSlice := make([]int, 7)
	copy(weekdaysSlice, acc.weekdays[:])
	hourDaySlice := make([][]int, 7)
	for d := 0; d < 7; d++ {
		row := make([]int, 24)
		copy(row, acc.hourDayGrid[d][:])
		hourDaySlice[d] = row
	}

	lateStr := ""
	if acc.hasLate {
		lateStr = clockOf(acc.lateTS)
	}
	earlyStr := ""
	if acc.hasEarly {
		earlyStr = clockOf(acc.earlyTS)
	}

	return YearGlimmer{
		Heat:        topHeat(acc.heat),
		Cloud:       WordFrequencies(cloudTexts),
		Late:        lateStr,
		NextAfter:   clockOf(followTS),
		LateType:    acc.kindNight,
		FirstSent:   clockOf(acc.firstSent),
		Early:       earlyStr,
		Quick:       topCounter(acc.exact, 6),
		DMRank:      dmRank,
		PeakChats:   len(acc.daysChat[peakDay]),
		PeakHr:      clockOf(maxHour),
		PeakHrN:     maxHourCnt,
		BurstAt:     clockOf(burstMin),
		BurstN:      burstMax,
		Total:       acc.records,
		AllDays:     len(acc.allDays),
		Count:       len(acc.chats),
		First:       dateOf(acc.firstTS),
		Last:        dateOf(acc.lastTS),
		Sent:        acc.sent,
		Chars:       acc.chars,
		Active:      len(acc.days),
		Peak:        peak,
		Streak:      ComputeStreak(acc.days),
		Hours:       acc.hours,
		Months:      acc.months,
		Words:       topCounter(acc.words, 6),
		Faces:       topCounter(acc.faces, 3),
		Night:       acc.night,
		DM:          acc.active["单聊"],
		Groups:      acc.active["群聊"],
		Friends:     friends,
		Rooms:       rooms,
		Text:        acc.types["文本"],
		Photos:      acc.types["图片"],
		Files:       acc.types["文件"],
		Emoji:       acc.types["表情"],
		Voice:       acc.types["语音"],
		Videos:      acc.types["视频"],
		InFiles:     acc.received["文件"],
		InPhotos:    acc.received["图片"],
		AllDM:       acc.groups["单聊"],
		AllRooms:    acc.groups["群聊"],
		Weekdays:    weekdaysSlice,
		HourDayGrid: hourDaySlice,
		DayCalendar: acc.dayCalendar,
	}
}

// DetectSelfUID infers the current user's UID from Info.db outgoing messages ((flag & 0x10) == 0),
// with fallback heuristics on Info.db and Session.db.
func DetectSelfUID(infoDB, sessionDB *sql.DB) int64 {
	if infoDB != nil {
		var uid int64
		// Fast sampled lookup on DM/group outgoing non-system messages.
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
		// Broader outgoing lookup across all conversation types.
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
		// Fallback: sender appearing across the highest number of distinct non-self conversations.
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

func loadSessionUsers(sessionDB *sql.DB) map[int64]string {
	users := make(map[int64]string)
	if sessionDB == nil {
		return users
	}
	rows, err := sessionDB.Query(`SELECT RID, name FROM USER WHERE name IS NOT NULL AND length(name) > 0`)
	if err != nil {
		return users
	}
	defer rows.Close()
	for rows.Next() {
		var rid int64
		var name sql.NullString
		if err := rows.Scan(&rid, &name); err == nil && name.Valid {
			if trimmed := strings.TrimSpace(name.String); trimmed != "" {
				users[rid] = trimmed
			}
		}
	}
	return users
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
		if trimmed == "" && len(memberBin) > 0 {
			memberUIDs = parseMemberBin(memberBin, 16)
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

func tableExists(db *sql.DB, name string) bool {
	return storage.TableExists(db, name)
}

func conversationGroup(convType int) string {
	switch convType {
	case 0:
		return "单聊"
	case 1:
		return "群聊"
	default:
		return "其他"
	}
}

func resolveTitle(ck convKey, meta *convMeta, users map[int64]string, selfUID int64, senderCounts map[int64]int) string {
	if meta != nil && meta.name != "" {
		return meta.name
	}
	if ck.convType == 0 {
		if u := users[ck.rid]; u != "" {
			return u
		}
	}
	// Synthesize unnamed group/chat title from CONVERSATION.member_bin + Session.db USER.name
	if meta != nil && len(meta.memberUIDs) > 0 {
		seen := make(map[string]struct{}, 4)
		var names []string
		for _, uid := range meta.memberUIDs {
			if uid == selfUID {
				continue
			}
			u := users[uid]
			if u == "" {
				continue
			}
			if _, dup := seen[u]; dup {
				continue
			}
			seen[u] = struct{}{}
			names = append(names, u)
			if len(names) >= 3 {
				break
			}
		}
		if len(names) > 0 {
			return strings.Join(names, "、")
		}
	}
	// Fallback: top active non-self senders in this conversation
	if len(senderCounts) > 0 {
		type kv struct {
			name string
			cnt  int
		}
		list := make([]kv, 0, len(senderCounts))
		for uid, cnt := range senderCounts {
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
		if len(list) > 3 {
			list = list[:3]
		}
		if len(list) > 0 {
			names := make([]string, len(list))
			for i, item := range list {
				names[i] = item.name
			}
			return strings.Join(names, "、")
		}
	}
	switch ck.convType {
	case 0:
		return "一位同事"
	case 1:
		return "一个群聊"
	default:
		s := strconv.FormatInt(ck.rid, 10)
		if len(s) > 6 {
			s = s[len(s)-6:]
		}
		return "会话 " + s
	}
}

// BuildFromDB computes the complete Annual Insights Stats payload directly from mirrored
// read-only SQLite handles (infoDB and optional sessionDB) in a single streaming pass.
func BuildFromDB(infoDB, sessionDB *sql.DB, selfUID int64) (*Stats, error) {
	if infoDB == nil {
		return nil, errors.New("analytics: infoDB is nil")
	}

	// Overlap Session.db directory loading with Info.db metadata loading & selfUID detection.
	var (
		users        map[int64]string
		convByKey    map[convKey]*convMeta
		convByRID    map[int64]*convMeta
		hasVMContent bool
		wg           sync.WaitGroup
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		users = loadSessionUsers(sessionDB)
	}()

	convByKey, convByRID = loadConversations(infoDB)
	hasVMContent = tableExists(infoDB, "VMCONTENT_content")
	if selfUID == 0 {
		selfUID = DetectSelfUID(infoDB, nil)
	}
	wg.Wait()

	if selfUID == 0 && sessionDB != nil {
		selfUID = DetectSelfUID(nil, sessionDB)
	}

	// Sequential single-pass scan over MESSAGE primary B-tree avoids random rowid seeks
	// through MESSAGE_INDEX (5x faster on 100+ MB databases), while keeping per-conversation
	// buckets in a compact map (~863 entries) flushed deterministically at the end.
	query := `
		SELECT LID, conv_id, COALESCE(message_type, 0), COALESCE(sender_id, 0),
		       COALESCE(content_type, 0), COALESCE(send_time, 0), COALESCE(flag, 0),
		       CASE WHEN content_type IN (0, 2, 123, 570) THEN content ELSE NULL END,
		       ''
		FROM MESSAGE
	`
	if hasVMContent {
		query = `
			SELECT m.LID, m.conv_id, COALESCE(m.message_type, 0), COALESCE(m.sender_id, 0),
			       COALESCE(m.content_type, 0), COALESCE(m.send_time, 0), COALESCE(m.flag, 0),
			       CASE WHEN m.content_type IN (0, 2, 123, 570) THEN m.content ELSE NULL END,
			       CASE WHEN m.content_type IN (0, 2, 123, 570) AND (m.content IS NULL OR length(m.content) = 0)
			            THEN COALESCE((SELECT v.c0content FROM VMCONTENT_content v WHERE v.docid = m.LID), '')
			            ELSE '' END
			FROM MESSAGE m
		`
	}

	rows, err := infoDB.Query(query)
	if err != nil {
		return nil, fmt.Errorf("analytics: query MESSAGE: %w", err)
	}
	defer rows.Close()

	years := make(map[int]*yearAccumulator, 8)
	getYear := func(y int) *yearAccumulator {
		acc, ok := years[y]
		if !ok {
			acc = newYearAccumulator()
			years[y] = acc
		}
		return acc
	}

	dayStrCache := make(map[int]string, 2048)
	formatDayKey := func(y, m, d, key int) string {
		if s, ok := dayStrCache[key]; ok {
			return s
		}
		s := fmt.Sprintf("%04d-%02d-%02d", y, m, d)
		dayStrCache[key] = s
		return s
	}

	type convState struct {
		rawKey   convKey
		key      convKey
		meta     *convMeta
		chatID   int64
		group    string
		yearly   map[int]*convYearBucket
		monthly  map[int][]int
		laughter map[int][]LaughEvent
		senders  map[int64]int
	}

	convStates := make(map[int64]*convState, 1024)
	rawConvCache := make(map[convKey]*convState, 1024)
	convOrder := make([]*convState, 0, 1024)
	getConv := func(rawCK convKey) *convState {
		if st, ok := rawConvCache[rawCK]; ok {
			return st
		}
		meta := convByKey[rawCK]
		if meta == nil {
			meta = convByRID[rawCK.rid]
		}
		effType := rawCK.convType
		chatID := rawCK.rid
		if meta != nil {
			chatID = meta.lid
			if meta.convType >= 0 {
				effType = meta.convType
			}
		}
		if st, ok := convStates[chatID]; ok {
			rawConvCache[rawCK] = st
			return st
		}
		st := &convState{
			rawKey:   rawCK,
			key:      convKey{rid: rawCK.rid, convType: effType},
			meta:     meta,
			chatID:   chatID,
			group:    conversationGroup(effType),
			yearly:   make(map[int]*convYearBucket, 4),
			monthly:  make(map[int][]int, 4),
			laughter: make(map[int][]LaughEvent, 2),
			senders:  make(map[int64]int, 4),
		}
		convStates[chatID] = st
		rawConvCache[rawCK] = st
		convOrder = append(convOrder, st)
		return st
	}

	var (
		totalRows    int
		undatedCount int
		rawContent   sql.RawBytes
	)

	for rows.Next() {
		var lid, convID, senderID, sendTime, flag int64
		var msgType, contentType int
		var vmFallback string
		if err := rows.Scan(&lid, &convID, &msgType, &senderID, &contentType, &sendTime, &flag, &rawContent, &vmFallback); err != nil {
			return nil, fmt.Errorf("analytics: scan MESSAGE row: %w", err)
		}
		_ = lid

		if protobuf.IsRevoked(flag) {
			continue
		}

		totalRows++
		if sendTime <= MinValidTimestamp || sendTime >= MaxValidTimestamp {
			undatedCount++
			continue
		}

		dt := time.Unix(sendTime, 0).In(BeijingTZ)
		y, mo, d := dt.Date()
		month := int(mo)
		dayKey := y*10000 + month*100 + d
		dayStr := formatDayKey(y, month, d, dayKey)

		acc := getYear(y)
		acc.records++
		acc.allDays[dayStr] = struct{}{}
		if sendTime < acc.firstTS {
			acc.firstTS = sendTime
		}
		if sendTime > acc.lastTS {
			acc.lastTS = sendTime
		}

		kind, text := classifyAndExtractMessage(contentType, rawContent, vmFallback, users)
		if ignoredKinds[kind] {
			continue
		}

		cs := getConv(convKey{rid: convID, convType: msgType})
		bucket, ok := cs.yearly[y]
		if !ok {
			bucket = newConvYearBucket()
			cs.yearly[y] = bucket
			cs.monthly[y] = make([]int, 12)
		}
		acc.chats[cs.key] = struct{}{}

		if senderID > 0 && senderID != selfUID {
			if cs.meta == nil || cs.meta.name == "" {
				cs.senders[senderID]++
			}
		}

		var isMine bool
		if selfUID > 0 {
			isMine = senderID == selfUID
		} else {
			isMine = (flag&0x10) == 0 && senderID > 0
		}

		bucket.total++
		cs.monthly[y][month-1]++
		acc.dayCalendar[dayStr]++
		wd := (int(dt.Weekday()) + 6) % 7 // Mon=0..Sun=6
		acc.weekdays[wd]++
		acc.hourDayGrid[wd][dt.Hour()]++

		if cs.group == "单聊" && Playful(kind, text) {
			cs.laughter[y] = append(cs.laughter[y], LaughEvent{
				DayKey: dayKey,
				Month:  month,
				TS:     sendTime,
				Mine:   isMine,
			})
		}

		if !isMine {
			bucket.otherDays[dayKey] = struct{}{}
			acc.received[kind]++
		} else {
			bucket.myDays[dayKey] = struct{}{}
			bucket.sent++
			acc.recordSent(dt, dayStr, month, sendTime, cs.key, kind, text)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("analytics: iterate MESSAGE: %w", err)
	}

	// Deterministic conversation flush order
	sort.Slice(convOrder, func(i, j int) bool {
		if convOrder[i].chatID != convOrder[j].chatID {
			return convOrder[i].chatID < convOrder[j].chatID
		}
		return convOrder[i].key.convType < convOrder[j].key.convType
	})
	for _, cs := range convOrder {
		title := resolveTitle(cs.key, cs.meta, users, selfUID, cs.senders)
		for y, bucket := range cs.yearly {
			getYear(y).recordConversation(cs.chatID, title, cs.group, bucket, cs.monthly[y], cs.laughter[y])
		}
	}
	totalChats := len(convOrder)

	if len(years) == 0 {
		return nil, errors.New("analytics: no dated messages found")
	}

	yearKeys := make([]int, 0, len(years))
	for y := range years {
		yearKeys = append(yearKeys, y)
	}
	sort.Ints(yearKeys)

	// Finalize per-year Glimmer snapshots (including v2 vocabulary extraction) in parallel across years.
	yearGlimmers := make([]YearGlimmer, len(yearKeys))
	var glimmerWG sync.WaitGroup
	for idx, y := range yearKeys {
		glimmerWG.Add(1)
		go func(i int, acc *yearAccumulator) {
			defer glimmerWG.Done()
			yearGlimmers[i] = acc.toGlimmer()
		}(idx, years[y])
	}
	glimmerWG.Wait()

	yearMaps := make(map[string]YearGlimmer, len(yearKeys))
	firstDayStr := ""
	lastDayStr := ""
	for i, y := range yearKeys {
		yearMaps[strconv.Itoa(y)] = yearGlimmers[i]
		for d := range years[y].allDays {
			if firstDayStr == "" || d < firstDayStr {
				firstDayStr = d
			}
			if lastDayStr == "" || d > lastDayStr {
				lastDayStr = d
			}
		}
	}

	spanDays := 1
	if t1, err1 := time.Parse("2006-01-02", firstDayStr); err1 == nil {
		if t2, err2 := time.Parse("2006-01-02", lastDayStr); err2 == nil {
			spanDays = int(t2.Sub(t1)/(24*time.Hour)) + 1
		}
	}

	return &Stats{
		Version: CurrentStatsVersion,
		Years:   yearMaps,
		Total:   totalRows,
		Chats:   totalChats,
		Undated: undatedCount,
		First:   firstDayStr,
		Last:    lastDayStr,
		Span:    spanDays,
		Links:   true,
	}, nil
}
