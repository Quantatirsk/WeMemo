package glimmer

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"wememo/internal/protobuf"
	"wememo/internal/redact"
	"wememo/internal/storage"
	"wememo/internal/textseg"
	"wememo/internal/wecom"
)

type yearAcc struct {
	slice           *YearSlice
	chats           map[convKey]struct{}
	daySet          map[string]struct{}
	dayFirstSentSec map[string]int
	dayLastSentSec  map[string]int
	replyDeltas     []int
	lateSec         int
	lateTS          int64
	hasLate         bool
	earlySec        int
	earlyTS         int64
	hasEarly        bool
	texts           []string
	quick           map[string]int
	faces           map[string]int
	fileExts        map[string]int
	laughCnt        int
	politeCnt       int
	questionCnt     int
	textLenSum      int
	textCnt         int
}

type dmTurn struct {
	ts   int64
	mine bool
	year int
}

type convTrack struct {
	key           convKey
	meta          *convMeta
	chatID        int64
	cat           string
	total         int
	sent          int
	firstTS       int64
	lastTS        int64
	monthly       map[string]int
	senders       map[int64]int
	dmTurns       []dmTurn
	nonFileTS     []int64
	monthTexts    map[string][]string
	monthDrivers  map[string]map[int64]int
	monthSample   map[string]string
	monthSampleID map[string]int64
	daySenders    map[int]map[int64]struct{}
}

type personTrack struct {
	uid          int64
	chatID       int64
	dmSent       int
	dmRecv       int
	groupInt     int
	mentions     int
	monthly      map[string]int
	firstTS      int64
	lastTS       int64
	firstDate    string
	firstSnippet string
	yearActive   map[int]bool
}

type archBest struct {
	score  float64
	snip   string
	convID int64
	msgLID int64
	ts     int64
}

type pairKey struct {
	u1, u2 int64
	year   string
}

type baseScanState struct {
	selfUID         int64
	dir             orgDirectory
	yearMap         map[int]*yearAcc
	convByChat      map[int64]*convTrack
	convList        []*convTrack
	peopleMap       map[int64]*personTrack
	dayCalendar     map[string]int
	dayConvCounts   map[string]map[int64]int
	daySnippet      map[string]string
	monthTotals     map[string]int
	monthSent       map[string]int
	fileEvents      []BaseFileEvent
	archMonthScores map[string]*[6]float64
	archYearScores  map[int]*[6]float64
	archYearSamples map[int]int
	archTop         [6]archBest

	totalRows    int
	totalSent    int
	totalRecv    int
	totalChars   int
	undatedCount int
	firstTSAll   int64
	firstDayAll  string
	firstConvID  int64
	firstSnipAll string

	// Populated in stage 2 (timeline & co-participation)
	months          []string
	ymIdx           map[string]int
	mTotals         []int
	mSent           []int
	yearInts        []int
	yearsAsc        []string
	yearsDesc       []string
	convTitleByID   map[int64]string
	convIsBot       map[int64]bool
	peerPairWeights map[pairKey]int
}

func (st *baseScanState) getPerson(uid int64) *personTrack {
	if p, ok := st.peopleMap[uid]; ok {
		return p
	}
	p := &personTrack{
		uid:        uid,
		monthly:    make(map[string]int, 12),
		yearActive: make(map[int]bool, 6),
	}
	st.peopleMap[uid] = p
	return p
}

func cleanSnippet(s string, maxRunes int) string {
	cleaned := redact.Snippet(strings.ReplaceAll(s, "\n", " "))
	return truncateRunes(cleaned, maxRunes)
}

// Stage 1: Single sequential B-tree scan over Info.db MESSAGE rows.
func scanArchiveMessages(
	infoDB *sql.DB,
	selfUID int64,
	dir orgDirectory,
	convByKey map[convKey]*convMeta,
	convByRID map[int64]*convMeta,
) (*baseScanState, error) {
	hasVMContent := storage.TableExists(infoDB, "VMCONTENT_content")
	query := `
		SELECT LID, conv_id, COALESCE(message_type, 0), COALESCE(sender_id, 0),
		       COALESCE(content_type, 0), COALESCE(send_time, 0), COALESCE(flag, 0),
		       CASE WHEN content_type IN (0, 2, 8, 15, 102, 123, 221, 570) THEN content ELSE NULL END,
		       ''
		FROM MESSAGE
	`
	if hasVMContent {
		query = `
			SELECT m.LID, m.conv_id, COALESCE(m.message_type, 0), COALESCE(m.sender_id, 0),
			       COALESCE(m.content_type, 0), COALESCE(m.send_time, 0), COALESCE(m.flag, 0),
			       CASE WHEN m.content_type IN (0, 2, 8, 15, 102, 123, 221, 570) THEN m.content ELSE NULL END,
			       CASE WHEN m.content_type IN (0, 2, 123, 570) AND (m.content IS NULL OR length(m.content) = 0)
			            THEN COALESCE((SELECT v.c0content FROM VMCONTENT_content v WHERE v.docid = m.LID), '')
			            ELSE '' END
			FROM MESSAGE m
		`
	}

	rows, err := infoDB.Query(query)
	if err != nil {
		return nil, fmt.Errorf("glimmer: query MESSAGE: %w", err)
	}
	defer rows.Close()

	st := &baseScanState{
		selfUID:         selfUID,
		dir:             dir,
		yearMap:         make(map[int]*yearAcc, 8),
		convByChat:      make(map[int64]*convTrack, 1024),
		peopleMap:       make(map[int64]*personTrack, 1024),
		dayCalendar:     make(map[string]int, 1500),
		dayConvCounts:   make(map[string]map[int64]int, 1500),
		daySnippet:      make(map[string]string, 1500),
		monthTotals:     make(map[string]int, 72),
		monthSent:       make(map[string]int, 72),
		archMonthScores: make(map[string]*[6]float64, 72),
		archYearScores:  make(map[int]*[6]float64, 8),
		archYearSamples: make(map[int]int, 8),
	}

	getYear := func(y int) *yearAcc {
		if a, ok := st.yearMap[y]; ok {
			return a
		}
		hw := make([][]int, 7)
		for i := range hw {
			hw[i] = make([]int, 24)
		}
		a := &yearAcc{
			slice: &YearSlice{
				Year:     strconv.Itoa(y),
				Hours:    make([]int, 24),
				Weekdays: make([]int, 7),
				HourWeek: hw,
			},
			chats:           make(map[convKey]struct{}),
			daySet:          make(map[string]struct{}),
			dayFirstSentSec: make(map[string]int, 366),
			dayLastSentSec:  make(map[string]int, 366),
			quick:           make(map[string]int),
			faces:           make(map[string]int),
			fileExts:        make(map[string]int),
		}
		st.yearMap[y] = a
		return a
	}

	convByRaw := make(map[convKey]*convTrack, 1024)
	getConv := func(raw convKey) *convTrack {
		if ct, ok := convByRaw[raw]; ok {
			return ct
		}
		meta := convByKey[raw]
		if meta == nil {
			meta = convByRID[raw.rid]
		}
		effType := raw.convType
		chatID := raw.rid
		if meta != nil {
			chatID = meta.lid
			if meta.convType >= 0 {
				effType = meta.convType
			}
		}
		if ct, ok := st.convByChat[chatID]; ok {
			convByRaw[raw] = ct
			return ct
		}
		ct := &convTrack{
			key:           convKey{rid: raw.rid, convType: effType},
			meta:          meta,
			chatID:        chatID,
			cat:           convCategory(effType),
			monthly:       make(map[string]int, 16),
			senders:       make(map[int64]int, 8),
			monthTexts:    make(map[string][]string, 8),
			monthDrivers:  make(map[string]map[int64]int, 8),
			monthSample:   make(map[string]string, 8),
			monthSampleID: make(map[string]int64, 8),
			daySenders:    make(map[int]map[int64]struct{}, 16),
		}
		st.convByChat[chatID] = ct
		convByRaw[raw] = ct
		st.convList = append(st.convList, ct)
		return ct
	}

	dayStrCache := make(map[int]string, 2048)
	ymStrCache := make(map[int]string, 96)
	formatDay := func(y, m, d, key int) string {
		if s, ok := dayStrCache[key]; ok {
			return s
		}
		s := fmt.Sprintf("%04d-%02d-%02d", y, m, d)
		dayStrCache[key] = s
		return s
	}
	formatYM := func(y, m int) string {
		k := y*100 + m
		if s, ok := ymStrCache[k]; ok {
			return s
		}
		s := fmt.Sprintf("%04d-%02d", y, m)
		ymStrCache[k] = s
		return s
	}

	var rawContent sql.RawBytes
	for rows.Next() {
		var lid, convID, senderID, sendTime, flag int64
		var msgType, contentType int
		var vmFallback string
		if err := rows.Scan(&lid, &convID, &msgType, &senderID, &contentType, &sendTime, &flag, &rawContent, &vmFallback); err != nil {
			return nil, fmt.Errorf("glimmer: scan MESSAGE: %w", err)
		}
		if protobuf.IsRevoked(flag) {
			continue
		}
		st.totalRows++
		if sendTime <= MinValidTimestamp || sendTime >= MaxValidTimestamp {
			st.undatedCount++
			continue
		}

		sig := extractMessageSignals(contentType, rawContent, vmFallback, dir.names)
		if ignoredKinds[sig.kind] {
			continue
		}

		dt := time.Unix(sendTime, 0).In(BeijingTZ)
		y, mo, d := dt.Date()
		month := int(mo)
		dayKey := y*10000 + month*100 + d
		dayStr := formatDay(y, month, d, dayKey)
		ym := formatYM(y, month)
		hr := dt.Hour()
		secOfDay := hr*3600 + dt.Minute()*60 + dt.Second()
		wd := (int(dt.Weekday()) + 6) % 7 // Mon=0..Sun=6

		isMine := false
		if selfUID > 0 {
			isMine = senderID == selfUID
		} else {
			isMine = (flag&0x10) == 0 && senderID > 0
		}

		ya := getYear(y)
		ya.slice.Messages++
		if ya.slice.First == "" || dayStr < ya.slice.First {
			ya.slice.First = dayStr
		}
		if ya.slice.Last == "" || dayStr > ya.slice.Last {
			ya.slice.Last = dayStr
		}
		ya.daySet[dayStr] = struct{}{}
		ya.slice.Hours[hr]++
		ya.slice.Weekdays[wd]++
		ya.slice.HourWeek[wd][hr]++
		if hr >= 22 || hr < 5 {
			ya.slice.NightCount++
		}
		if wd >= 5 {
			ya.slice.WeekendCount++
		}

		st.dayCalendar[dayStr]++
		st.monthTotals[ym]++

		ct := getConv(convKey{rid: convID, convType: msgType})
		ya.chats[ct.key] = struct{}{}
		ct.total++
		ct.monthly[ym]++
		if ct.firstTS == 0 || sendTime < ct.firstTS {
			ct.firstTS = sendTime
		}
		if sendTime > ct.lastTS {
			ct.lastTS = sendTime
		}
		if senderID > 0 && senderID != selfUID {
			ct.senders[senderID]++
		}

		dcc := st.dayConvCounts[dayStr]
		if dcc == nil {
			dcc = make(map[int64]int, 4)
			st.dayConvCounts[dayStr] = dcc
		}
		dcc[ct.chatID]++
		if sig.text != "" && len([]rune(sig.text)) >= 6 {
			if prev := st.daySnippet[dayStr]; prev == "" || (isMine && len([]rune(sig.text)) > len([]rune(prev)) && len([]rune(prev)) < 24) {
				if sn := cleanSnippet(sig.text, 64); sn != "" {
					st.daySnippet[dayStr] = sn
				}
			}
		}

		if st.firstTSAll == 0 || sendTime < st.firstTSAll {
			if sn := cleanSnippet(sig.text, 80); sn != "" {
				st.firstTSAll = sendTime
				st.firstDayAll = dayStr
				st.firstConvID = ct.chatID
				st.firstSnipAll = sn
			}
		}

		switch sig.kind {
		case "文件":
			ya.slice.Files++
			if isMine {
				ya.slice.FilesSent++
			}
			if sig.fileName != "" {
				ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(sig.fileName), "."))
				if ext != "" && len(ext) <= 8 {
					ya.fileExts[ext]++
				}
				if len(st.fileEvents) < 25000 {
					st.fileEvents = append(st.fileEvents, BaseFileEvent{
						MsgLID:    strconv.FormatInt(lid, 10),
						ConvLID:   strconv.FormatInt(ct.chatID, 10),
						SenderUID: strconv.FormatInt(senderID, 10),
						IsSelf:    isMine,
						FileName:  sig.fileName,
						Ext:       ext,
						Stem:      normalizeFileStem(sig.fileName),
						MD5:       sig.fileMD5,
						TS:        sendTime,
						YM:        ym,
					})
				}
			}
		case "图片":
			ya.slice.Images++
			if isMine {
				ya.slice.ImagesSent++
			}
		case "语音":
			ya.slice.Voice++
		case "视频":
			ya.slice.Videos++
		case "链接":
			ya.slice.Links++
		case "表情":
			ya.slice.Stickers++
		}

		if sig.kind != "文件" && len(ct.nonFileTS) < 4000 {
			ct.nonFileTS = append(ct.nonFileTS, sendTime)
		}

		if ct.cat == "dm" {
			peerUID := ct.key.rid
			if peerUID > 0 && peerUID != selfUID {
				p := st.getPerson(peerUID)
				if p.chatID == 0 {
					p.chatID = ct.chatID
				}
				p.monthly[ym]++
				p.yearActive[y] = true
				if p.firstTS == 0 || sendTime < p.firstTS {
					p.firstTS = sendTime
					p.firstDate = dayStr
					if sn := cleanSnippet(sig.text, 60); sn != "" && len([]rune(sn)) >= 4 {
						p.firstSnippet = sn
					}
				} else if p.firstSnippet == "" {
					if sn := cleanSnippet(sig.text, 60); sn != "" && len([]rune(sn)) >= 4 {
						p.firstSnippet = sn
					}
				}
				if sendTime > p.lastTS {
					p.lastTS = sendTime
				}
				if isMine {
					p.dmSent++
				} else {
					p.dmRecv++
				}
				if len(ct.dmTurns) < 20000 {
					ct.dmTurns = append(ct.dmTurns, dmTurn{ts: sendTime, mine: isMine, year: y})
				}
			}
		} else if ct.cat == "group" {
			if senderID > 0 {
				ds := ct.daySenders[dayKey]
				if ds == nil {
					ds = make(map[int64]struct{}, 6)
					ct.daySenders[dayKey] = ds
				}
				if len(ds) < 16 {
					ds[senderID] = struct{}{}
				}
			}
			for _, mUID := range sig.mentionUIDs {
				if isMine && mUID > 0 && mUID != selfUID {
					p := st.getPerson(mUID)
					p.mentions++
					p.monthly[ym]++
					p.yearActive[y] = true
				} else if !isMine && mUID == selfUID && senderID > 0 && senderID != selfUID {
					p := st.getPerson(senderID)
					p.mentions++
					p.monthly[ym]++
					p.yearActive[y] = true
				}
			}
		}

		if (ct.cat == "dm" || ct.cat == "group") && sig.text != "" && len([]rune(sig.text)) >= 4 {
			if len(ct.monthTexts[ym]) < 24 {
				ct.monthTexts[ym] = append(ct.monthTexts[ym], sig.text)
			}
			if ct.monthSample[ym] == "" && len([]rune(sig.text)) >= 8 {
				if sn := cleanSnippet(sig.text, 80); sn != "" {
					ct.monthSample[ym] = sn
					ct.monthSampleID[ym] = lid
				}
			}
			if senderID > 0 && senderID != selfUID {
				dm := ct.monthDrivers[ym]
				if dm == nil {
					dm = make(map[int64]int, 4)
					ct.monthDrivers[ym] = dm
				}
				dm[senderID]++
			}
		}

		if !isMine {
			st.totalRecv++
			ya.slice.Received++
			continue
		}

		st.totalSent++
		ya.slice.Sent++
		ct.sent++
		st.monthSent[ym]++

		if prev, ok := ya.dayFirstSentSec[dayStr]; !ok || secOfDay < prev {
			ya.dayFirstSentSec[dayStr] = secOfDay
		}
		if prev, ok := ya.dayLastSentSec[dayStr]; !ok || secOfDay > prev {
			ya.dayLastSentSec[dayStr] = secOfDay
		}

		if hr >= 22 || hr < 5 {
			nightSec := secOfDay
			if hr < 5 {
				nightSec += 86400
			}
			if !ya.hasLate || nightSec > ya.lateSec || (nightSec == ya.lateSec && sendTime > ya.lateTS) {
				ya.hasLate = true
				ya.lateSec = nightSec
				ya.lateTS = sendTime
				ya.slice.LatestNight = ClockMoment{
					Date:      dayStr,
					Time:      dt.Format("15:04"),
					Kind:      sig.kind,
					ConvTitle: strconv.FormatInt(ct.chatID, 10),
				}
			}
		}
		if hr >= 5 && hr < 12 {
			if !ya.hasEarly || secOfDay < ya.earlySec || (secOfDay == ya.earlySec && sendTime < ya.earlyTS) {
				ya.hasEarly = true
				ya.earlySec = secOfDay
				ya.earlyTS = sendTime
				ya.slice.EarliestMorning = ClockMoment{
					Date:      dayStr,
					Time:      dt.Format("15:04"),
					Kind:      sig.kind,
					ConvTitle: strconv.FormatInt(ct.chatID, 10),
				}
			}
		}

		if sig.kind == "文本" && sig.text != "" {
			nChars := 0
			for _, r := range sig.text {
				if !unicode.IsSpace(r) {
					nChars++
				}
			}
			st.totalChars += nChars
			ya.slice.Chars += nChars
			ya.textCnt++
			ya.textLenSum += nChars

			stripped := strings.TrimSpace(strings.Trim(strings.TrimSpace(sig.text), "。！!，,.~～"))
			if quickReplies[stripped] {
				ya.quick[stripped]++
			} else if strings.EqualFold(stripped, "OK") {
				ya.quick["OK"]++
			}
			if Playful(sig.kind, sig.text) {
				ya.laughCnt++
			}
			if strings.ContainsAny(sig.text, "?？") {
				ya.questionCnt++
			}
			for _, pw := range politeWords {
				if strings.Contains(sig.text, pw) {
					ya.politeCnt++
					break
				}
			}
			if strings.IndexByte(sig.text, '[') >= 0 {
				for _, m := range faceRe.FindAllStringSubmatch(sig.text, -1) {
					if len(m) > 1 {
						ya.faces[m[1]]++
					}
				}
			}
			ya.texts = append(ya.texts, sig.text)

			if nChars >= 6 {
				sc := wecom.ScoreLexiconArchetypes(sig.text)
				hit := false
				for ax := 0; ax < 6; ax++ {
					if sc[ax] > 0 {
						hit = true
						if sc[ax] > st.archTop[ax].score {
							st.archTop[ax] = archBest{
								score:  sc[ax],
								snip:   cleanSnippet(sig.text, 90),
								convID: ct.chatID,
								msgLID: lid,
								ts:     sendTime,
							}
						}
					}
				}
				if hit {
					ymArr := st.archMonthScores[ym]
					if ymArr == nil {
						ymArr = &[6]float64{}
						st.archMonthScores[ym] = ymArr
					}
					yrArr := st.archYearScores[y]
					if yrArr == nil {
						yrArr = &[6]float64{}
						st.archYearScores[y] = yrArr
					}
					for ax := 0; ax < 6; ax++ {
						ymArr[ax] += sc[ax]
						yrArr[ax] += sc[ax]
					}
					st.archYearSamples[y]++
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("glimmer: iterate MESSAGE: %w", err)
	}
	if len(st.yearMap) == 0 {
		return nil, errors.New("glimmer: no dated messages found")
	}
	return st, nil
}

// computeDMReplyDeltas sorts out-of-order DM messages by timestamp before measuring reply delays.
func (st *baseScanState) computeDMReplyDeltas() {
	for _, ct := range st.convList {
		if ct.cat != "dm" || len(ct.dmTurns) < 2 {
			continue
		}
		sorted := true
		for i := 1; i < len(ct.dmTurns); i++ {
			if ct.dmTurns[i].ts < ct.dmTurns[i-1].ts {
				sorted = false
				break
			}
		}
		if !sorted {
			sort.SliceStable(ct.dmTurns, func(i, j int) bool {
				return ct.dmTurns[i].ts < ct.dmTurns[j].ts
			})
		}
		var lastOthTS int64
		var lastOthYear int
		for _, turn := range ct.dmTurns {
			if turn.mine {
				if lastOthTS > 0 && lastOthYear == turn.year {
					delta := int(turn.ts - lastOthTS)
					if delta > 0 && delta <= 4*3600 {
						if ya := st.yearMap[turn.year]; ya != nil {
							ya.replyDeltas = append(ya.replyDeltas, delta)
						}
					}
					lastOthTS = 0
				}
			} else {
				lastOthTS = turn.ts
				lastOthYear = turn.year
			}
		}
		ct.dmTurns = nil
	}
}

// Stage 2: Continuous monthly axis, conversation title/bot resolution, and small-group co-participation.
func (st *baseScanState) buildTimelineAndCoparticipation() {
	st.computeDMReplyDeltas()

	minYM, maxYM := "", ""
	for ym := range st.monthTotals {
		if minYM == "" || ym < minYM {
			minYM = ym
		}
		if maxYM == "" || ym > maxYM {
			maxYM = ym
		}
	}
	st.months = buildContinuousMonths(minYM, maxYM)
	st.ymIdx = make(map[string]int, len(st.months))
	st.mTotals = make([]int, len(st.months))
	st.mSent = make([]int, len(st.months))
	for i, ym := range st.months {
		st.ymIdx[ym] = i
		st.mTotals[i] = st.monthTotals[ym]
		st.mSent[i] = st.monthSent[ym]
	}

	st.convTitleByID = make(map[int64]string, len(st.convList))
	st.convIsBot = make(map[int64]bool, len(st.convList))
	for _, ct := range st.convList {
		title := resolveConvTitle(ct.key, ct.meta, st.dir.names, st.selfUID, ct.senders)
		st.convTitleByID[ct.chatID] = title
		st.convIsBot[ct.chatID] = ct.cat == "other" || wecom.IsBotTitle(title)
	}

	st.peerPairWeights = make(map[pairKey]int, 2048)
	for _, ct := range st.convList {
		if ct.cat != "group" || st.convIsBot[ct.chatID] || len(ct.senders) > 40 {
			continue
		}
		for dayKey, speakers := range ct.daySenders {
			if len(speakers) < 2 || len(speakers) > 10 {
				continue
			}
			y := dayKey / 10000
			m := (dayKey / 100) % 100
			ym := fmt.Sprintf("%04d-%02d", y, m)
			yrStr := strconv.Itoa(y)
			_, selfHere := speakers[st.selfUID]
			uids := make([]int64, 0, len(speakers))
			for u := range speakers {
				uids = append(uids, u)
				if selfHere && u != st.selfUID {
					p := st.getPerson(u)
					p.groupInt++
					p.monthly[ym]++
					p.yearActive[y] = true
					if p.firstTS == 0 {
						p.firstDate = fmt.Sprintf("%04d-%02d-%02d", y, m, dayKey%100)
					}
				}
			}
			sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
			for i := 0; i < len(uids); i++ {
				if uids[i] == st.selfUID {
					continue
				}
				for j := i + 1; j < len(uids); j++ {
					if uids[j] == st.selfUID {
						continue
					}
					st.peerPairWeights[pairKey{u1: uids[i], u2: uids[j], year: yrStr}]++
				}
			}
		}
	}

	st.yearInts = make([]int, 0, len(st.yearMap))
	for y := range st.yearMap {
		st.yearInts = append(st.yearInts, y)
	}
	sort.Ints(st.yearInts)
	st.yearsAsc = make([]string, len(st.yearInts))
	st.yearsDesc = make([]string, len(st.yearInts))
	for i, y := range st.yearInts {
		st.yearsAsc[i] = strconv.Itoa(y)
		st.yearsDesc[len(st.yearInts)-1-i] = strconv.Itoa(y)
	}
}

type chronoLexResult struct {
	lexYears    []LexYear
	lexAll      LexYear
	yearSlices  map[string]*YearSlice
	chrono      []ChronoYear
	assetYears  []AssetYear
	latestList  []ClockMoment
	earliestAll ClockMoment
	dayChats    map[string]int
	dayTopConv  map[string]string
}

func (st *baseScanState) acquireTextAnalyzer() *textseg.Analyzer {
	personList := make([]string, 0, len(st.dir.names))
	for _, nm := range st.dir.names {
		if nm != "" {
			personList = append(personList, nm)
		}
	}
	deptList := make([]string, 0, len(st.dir.depts))
	for _, dp := range st.dir.depts {
		if dp != "" {
			deptList = append(deptList, dp)
		}
	}
	groupTitleList := make([]string, 0, len(st.convTitleByID))
	for cid, title := range st.convTitleByID {
		if !st.convIsBot[cid] && title != "" {
			groupTitleList = append(groupTitleList, title)
		}
	}
	return textseg.AcquireAnalyzer(textseg.DomainEntities{
		Persons:     personList,
		Depts:       deptList,
		GroupTitles: groupTitleList,
	})
}

// Stage 3: Parallel lexicon mining + per-year chronotype, asset volume, and day attribution.
func (st *baseScanState) buildLexiconAndChrono() chronoLexResult {
	segAnalyzer := st.acquireTextAnalyzer()
	lexYears := make([]LexYear, len(st.yearInts))
	var lexWG sync.WaitGroup
	var allTexts []string
	allQuick := make(map[string]int)
	allFaces := make(map[string]int)
	allLaugh, allPolite, allQ, allLenSum, allTextCnt := 0, 0, 0, 0, 0
	for i, y := range st.yearInts {
		ya := st.yearMap[y]
		allTexts = append(allTexts, ya.texts...)
		for k, v := range ya.quick {
			allQuick[k] += v
		}
		for k, v := range ya.faces {
			allFaces[k] += v
		}
		allLaugh += ya.laughCnt
		allPolite += ya.politeCnt
		allQ += ya.questionCnt
		allLenSum += ya.textLenSum
		allTextCnt += ya.textCnt

		lexWG.Add(1)
		go func(idx int, yr string, acc *yearAcc) {
			defer lexWG.Done()
			words := wordFrequenciesWithAnalyzer(segAnalyzer, acc.texts)
			if len(words) > 48 {
				words = words[:48]
			}
			scale := 1000.0 / float64(max(1, acc.textCnt))
			lexYears[idx] = LexYear{
				Year:          yr,
				Texts:         acc.textCnt,
				Words:         words,
				Quick:         topWordCounts(acc.quick, 14),
				Faces:         topWordCounts(acc.faces, 14),
				LaughPer1k:    round1(float64(acc.laughCnt) * scale),
				PolitePer1k:   round1(float64(acc.politeCnt) * scale),
				QuestionPer1k: round1(float64(acc.questionCnt) * scale),
				AvgLen:        round1(float64(acc.textLenSum) / float64(max(1, acc.textCnt))),
			}
		}(i, st.yearsAsc[i], ya)
	}
	var allWords []WordCount
	lexWG.Add(1)
	go func() {
		defer lexWG.Done()
		allWords = wordFrequenciesWithAnalyzer(segAnalyzer, allTexts)
		if len(allWords) > 64 {
			allWords = allWords[:64]
		}
	}()
	lexWG.Wait()

	allScale := 1000.0 / float64(max(1, allTextCnt))
	lexAll := LexYear{
		Year:          "all",
		Texts:         allTextCnt,
		Words:         allWords,
		Quick:         topWordCounts(allQuick, 16),
		Faces:         topWordCounts(allFaces, 16),
		LaughPer1k:    round1(float64(allLaugh) * allScale),
		PolitePer1k:   round1(float64(allPolite) * allScale),
		QuestionPer1k: round1(float64(allQ) * allScale),
		AvgLen:        round1(float64(allLenSum) / float64(max(1, allTextCnt))),
	}

	yearSlices := make(map[string]*YearSlice, len(st.yearInts))
	chrono := make([]ChronoYear, len(st.yearInts))
	assetYears := make([]AssetYear, len(st.yearInts))
	var latestList []ClockMoment
	var earliestAll ClockMoment
	earliestSecAll := 999999

	for i, y := range st.yearInts {
		ya := st.yearMap[y]
		yrStr := st.yearsAsc[i]
		ya.slice.Chats = len(ya.chats)
		ya.slice.ActiveDays = len(ya.daySet)
		ya.slice.FileTypes = topWordCounts(ya.fileExts, 8)
		if ya.slice.LatestNight.ConvTitle != "" {
			if cid, err := strconv.ParseInt(ya.slice.LatestNight.ConvTitle, 10, 64); err == nil {
				ya.slice.LatestNight.ConvTitle = st.convTitleByID[cid]
			}
			latestList = append(latestList, ya.slice.LatestNight)
		}
		if ya.slice.EarliestMorning.ConvTitle != "" {
			if cid, err := strconv.ParseInt(ya.slice.EarliestMorning.ConvTitle, 10, 64); err == nil {
				ya.slice.EarliestMorning.ConvTitle = st.convTitleByID[cid]
			}
			if ya.hasEarly && ya.earlySec < earliestSecAll {
				earliestSecAll = ya.earlySec
				earliestAll = ya.slice.EarliestMorning
			}
		}
		yearSlices[yrStr] = ya.slice

		peakHr, peakCnt := 0, -1
		for h, c := range ya.slice.Hours {
			if c > peakCnt {
				peakCnt = c
				peakHr = h
			}
		}
		firstVals := make([]int, 0, len(ya.dayFirstSentSec))
		for _, v := range ya.dayFirstSentSec {
			firstVals = append(firstVals, v)
		}
		lastVals := make([]int, 0, len(ya.dayLastSentSec))
		for _, v := range ya.dayLastSentSec {
			lastVals = append(lastVals, v)
		}
		tot := float64(max(1, ya.slice.Messages))
		chrono[i] = ChronoYear{
			Year:           yrStr,
			Messages:       ya.slice.Messages,
			Sent:           ya.slice.Sent,
			ActiveDays:     ya.slice.ActiveDays,
			FirstMedian:    formatSecClock(medianInt(firstVals)),
			LastMedian:     formatSecClock(medianInt(lastVals)),
			NightShare:     round1(float64(ya.slice.NightCount) * 100.0 / tot),
			WeekendShare:   round1(float64(ya.slice.WeekendCount) * 100.0 / tot),
			ReplyMedianSec: medianInt(ya.replyDeltas),
			PeakHour:       peakHr,
		}
		assetYears[i] = AssetYear{
			Year:       yrStr,
			Files:      ya.slice.Files,
			Images:     ya.slice.Images,
			Voice:      ya.slice.Voice,
			Videos:     ya.slice.Videos,
			Links:      ya.slice.Links,
			FilesSent:  ya.slice.FilesSent,
			ImagesSent: ya.slice.ImagesSent,
		}
	}

	dayChats := make(map[string]int, len(st.dayConvCounts))
	dayTopConv := make(map[string]string, len(st.dayConvCounts))
	for day, cm := range st.dayConvCounts {
		dayChats[day] = len(cm)
		var bestCID int64
		bestCnt := -1
		for cid, cnt := range cm {
			if cnt > bestCnt {
				bestCnt = cnt
				bestCID = cid
			}
		}
		if bestCID != 0 {
			dayTopConv[day] = st.convTitleByID[bestCID]
		}
	}

	return chronoLexResult{
		lexYears:    lexYears,
		lexAll:      lexAll,
		yearSlices:  yearSlices,
		chrono:      chrono,
		assetYears:  assetYears,
		latestList:  latestList,
		earliestAll: earliestAll,
		dayChats:    dayChats,
		dayTopConv:  dayTopConv,
	}
}

type peopleOrgResult struct {
	people      []PersonLife
	totalPeople int
	yearFlow    []TieFlow
	groups      []GroupLife
	totalGroups int
	groupFlow   []GroupFlowYear
	topDepts    []string
	deptYears   []DeptYear
	deptByYear  map[string][]DeptRow
	deptAll     []DeptRow
	peerEdges   []BasePeerEdge
}

// Stage 4: People lifecycles, group lifecycles, department matrix, and L1 peer edges.
// Also records true uncapped People/Groups totals on BaseStore and each YearSlice.
func (st *baseScanState) buildPeopleGroupsAndOrg(yearSlices map[string]*YearSlice) peopleOrgResult {
	lastMonthIdx := len(st.months) - 1
	recentCutIdx := max(0, lastMonthIdx-5)
	priorStartIdx := max(0, recentCutIdx-6)

	people := make([]PersonLife, 0, len(st.peopleMap))
	peopleYearCounts := make(map[string]int, len(st.yearsAsc))

	type deptAcc struct {
		msgs   int
		people map[string]int
	}
	deptByYearAcc := make(map[string]map[string]*deptAcc, len(st.yearsAsc))
	deptAllAcc := make(map[string]*deptAcc, 32)
	addDeptHit := func(yr, dept, pName string, w int) {
		if dept == "" || w <= 0 {
			return
		}
		ym := deptByYearAcc[yr]
		if ym == nil {
			ym = make(map[string]*deptAcc, 16)
			deptByYearAcc[yr] = ym
		}
		da := ym[dept]
		if da == nil {
			da = &deptAcc{people: make(map[string]int)}
			ym[dept] = da
		}
		da.msgs += w
		da.people[pName] += w

		aa := deptAllAcc[dept]
		if aa == nil {
			aa = &deptAcc{people: make(map[string]int)}
			deptAllAcc[dept] = aa
		}
		aa.msgs += w
		aa.people[pName] += w
	}

	for uid, pt := range st.peopleMap {
		name := st.dir.names[uid]
		if name == "" && pt.chatID != 0 {
			name = st.convTitleByID[pt.chatID]
		}
		if name == "" || wecom.IsBotTitle(name) {
			continue
		}
		if pt.dmSent == 0 && pt.groupInt == 0 && pt.mentions == 0 && pt.dmRecv > 0 && st.dir.depts[uid] == "" {
			continue
		}
		total := pt.dmSent + pt.dmRecv + pt.groupInt*2 + pt.mentions
		if total < 2 {
			continue
		}
		monthly := make([]int, len(st.months))
		firstIdx, lastIdx, peakIdx, peakVal, activeM := -1, -1, 0, -1, 0
		recentSum, priorSum := 0, 0
		l2 := firstNonEmpty(st.dir.l2Depts[uid], st.dir.depts[uid])
		activeYears := make(map[string]struct{}, 6)
		for ym, cnt := range pt.monthly {
			idx, ok := st.ymIdx[ym]
			if !ok {
				continue
			}
			monthly[idx] = cnt
			if cnt > 0 {
				activeM++
				if firstIdx < 0 || idx < firstIdx {
					firstIdx = idx
				}
				if idx > lastIdx {
					lastIdx = idx
				}
				if cnt > peakVal {
					peakVal = cnt
					peakIdx = idx
				}
				if idx >= recentCutIdx {
					recentSum += cnt
				} else if idx >= priorStartIdx {
					priorSum += cnt
				}
				if len(ym) >= 4 {
					yr := ym[:4]
					activeYears[yr] = struct{}{}
					if l2 != "" {
						addDeptHit(yr, l2, name, cnt)
					}
				}
			}
		}
		if firstIdx < 0 {
			continue
		}
		for yr := range activeYears {
			peopleYearCounts[yr]++
		}
		spanDays := 1
		if pt.firstTS > 0 && pt.lastTS > pt.firstTS {
			spanDays = int((pt.lastTS-pt.firstTS)/86400) + 1
		} else {
			spanDays = max(1, (lastIdx-firstIdx+1)*30)
		}
		recip := 0.5
		if dmTot := pt.dmSent + pt.dmRecv; dmTot > 0 {
			recip = round2(float64(pt.dmSent) / float64(dmTot))
		}
		status := "active"
		switch {
		case firstIdx >= recentCutIdx:
			status = "new"
		case lastIdx < recentCutIdx:
			status = "dormant"
		case priorSum > 0 && float64(recentSum) < 0.45*float64(priorSum):
			status = "cooling"
		}
		trend := "stable"
		if recentSum >= 4 && (priorSum == 0 || float64(recentSum) >= 1.45*float64(priorSum)) {
			trend = "heating"
		} else if priorSum >= 4 && float64(recentSum) <= 0.55*float64(priorSum) {
			trend = "cooling"
		}
		dirLabel := "双向协作"
		if pt.dmSent > 0 && pt.dmRecv > 0 {
			if recip >= 0.65 {
				dirLabel = "主动驱动"
			} else if recip <= 0.35 {
				dirLabel = "高频响应"
			}
		} else if pt.groupInt > 0 {
			dirLabel = "同群协作"
		}
		chatIDStr := ""
		if pt.chatID != 0 {
			chatIDStr = strconv.FormatInt(pt.chatID, 10)
		}
		people = append(people, PersonLife{
			UID:          strconv.FormatInt(uid, 10),
			Name:         truncateRunes(name, 24),
			Dept:         st.dir.depts[uid],
			L2Dept:       l2,
			ChatID:       chatIDStr,
			First:        st.months[firstIdx],
			Last:         st.months[lastIdx],
			PeakYM:       st.months[peakIdx],
			Monthly:      monthly,
			Total:        total,
			ScopeTotal:   total,
			DMSent:       pt.dmSent,
			DMRecv:       pt.dmRecv,
			GroupInt:     pt.groupInt,
			Mentions:     pt.mentions,
			Reciprocity:  recip,
			ActiveMonths: activeM,
			SpanDays:     spanDays,
			Status:       status,
			Trend:        trend,
			Direction:    dirLabel,
			FirstDate:    pt.firstDate,
			FirstSnippet: pt.firstSnippet,
		})
	}
	totalPeople := len(people)
	for yr, ys := range yearSlices {
		ys.People = peopleYearCounts[yr]
	}
	sort.Slice(people, func(i, j int) bool {
		if people[i].Total != people[j].Total {
			return people[i].Total > people[j].Total
		}
		return people[i].UID < people[j].UID
	})
	if len(people) > 120 {
		people = people[:120]
	}

	seenBefore := make(map[int64]bool, len(st.peopleMap))
	prevYearSet := make(map[int64]bool)
	yearFlow := make([]TieFlow, len(st.yearInts))
	for i, y := range st.yearInts {
		curSet := make(map[int64]bool)
		newCnt, contCnt := 0, 0
		for uid, pt := range st.peopleMap {
			if !pt.yearActive[y] {
				continue
			}
			if st.dir.names[uid] == "" && pt.chatID == 0 {
				continue
			}
			curSet[uid] = true
			if !seenBefore[uid] {
				newCnt++
			} else if prevYearSet[uid] {
				contCnt++
			}
		}
		lostCnt := 0
		for uid := range prevYearSet {
			if !curSet[uid] {
				lostCnt++
			}
		}
		for uid := range curSet {
			seenBefore[uid] = true
		}
		yearFlow[i] = TieFlow{
			Year:      st.yearsAsc[i],
			New:       newCnt,
			Continued: contCnt,
			Lost:      lostCnt,
			Active:    len(curSet),
		}
		prevYearSet = curSet
	}

	groups := make([]GroupLife, 0, len(st.convList))
	groupYearActive := make(map[int]map[int64]bool, len(st.yearInts))
	for _, ct := range st.convList {
		if ct.cat != "group" || st.convIsBot[ct.chatID] || ct.total < 1 {
			continue
		}
		monthly := make([]int, len(st.months))
		firstIdx, lastIdx, activeM := -1, -1, 0
		for ym, cnt := range ct.monthly {
			idx, ok := st.ymIdx[ym]
			if !ok || cnt <= 0 {
				continue
			}
			monthly[idx] = cnt
			activeM++
			if firstIdx < 0 || idx < firstIdx {
				firstIdx = idx
			}
			if idx > lastIdx {
				lastIdx = idx
			}
			if yr, err := strconv.Atoi(ym[:4]); err == nil {
				if groupYearActive[yr] == nil {
					groupYearActive[yr] = make(map[int64]bool)
				}
				groupYearActive[yr][ct.chatID] = true
			}
		}
		if firstIdx < 0 {
			continue
		}
		myShare := round3(float64(ct.sent) / float64(max(1, ct.total)))
		role := "参与者"
		switch {
		case ct.sent == 0 || myShare < 0.02:
			role = "潜水"
		case myShare >= 0.28 && ct.sent >= 10:
			role = "发起者"
		case myShare >= 0.12 && ct.sent >= 15:
			role = "核心"
		}
		members := len(ct.senders) + 1
		if ct.meta != nil && len(ct.meta.memberUIDs) > members {
			members = len(ct.meta.memberUIDs)
		}
		groups = append(groups, GroupLife{
			ChatID:       strconv.FormatInt(ct.chatID, 10),
			Name:         truncateRunes(st.convTitleByID[ct.chatID], 40),
			Members:      members,
			First:        st.months[firstIdx],
			Last:         st.months[lastIdx],
			Total:        ct.total,
			Sent:         ct.sent,
			ScopeTotal:   ct.total,
			MyShare:      myShare,
			Role:         role,
			Monthly:      monthly,
			ActiveMonths: activeM,
		})
	}
	totalGroups := len(groups)
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Sent != groups[j].Sent {
			return groups[i].Sent > groups[j].Sent
		}
		return groups[i].Total > groups[j].Total
	})
	if len(groups) > 80 {
		groups = groups[:80]
	}

	groupFlow := make([]GroupFlowYear, len(st.yearInts))
	seenGrp := make(map[int64]bool)
	prevGrp := make(map[int64]bool)
	for i, y := range st.yearInts {
		cur := groupYearActive[y]
		if ys := yearSlices[st.yearsAsc[i]]; ys != nil {
			ys.Groups = len(cur)
		}
		joined, dormant := 0, 0
		for cid := range cur {
			if !seenGrp[cid] {
				joined++
				seenGrp[cid] = true
			}
		}
		for cid := range prevGrp {
			if !cur[cid] {
				dormant++
			}
		}
		groupFlow[i] = GroupFlowYear{
			Year:    st.yearsAsc[i],
			Joined:  joined,
			Active:  len(cur),
			Dormant: dormant,
		}
		prevGrp = cur
	}

	buildDeptRows := func(m map[string]*deptAcc) []DeptRow {
		tot := 0
		for _, da := range m {
			tot += da.msgs
		}
		if tot == 0 {
			return []DeptRow{}
		}
		rows := make([]DeptRow, 0, len(m))
		for dept, da := range m {
			rows = append(rows, DeptRow{
				Dept:      dept,
				Messages:  da.msgs,
				People:    len(da.people),
				Share:     round3(float64(da.msgs) / float64(tot)),
				TopPeople: topMapKeys(da.people, 4),
			})
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].Messages != rows[j].Messages {
				return rows[i].Messages > rows[j].Messages
			}
			return rows[i].Dept < rows[j].Dept
		})
		if len(rows) > 12 {
			rows = rows[:12]
		}
		return rows
	}
	deptAll := buildDeptRows(deptAllAcc)
	deptByYear := make(map[string][]DeptRow, len(st.yearsAsc))
	for _, yr := range st.yearsAsc {
		deptByYear[yr] = buildDeptRows(deptByYearAcc[yr])
	}
	topDepts := make([]string, 0, 7)
	for i := 0; i < len(deptAll) && i < 6; i++ {
		topDepts = append(topDepts, deptAll[i].Dept)
	}
	if len(deptAll) > 6 {
		topDepts = append(topDepts, "其他单位")
	}
	deptYears := make([]DeptYear, len(st.yearsAsc))
	for i, yr := range st.yearsAsc {
		ym := deptByYearAcc[yr]
		vals := make([]float64, len(topDepts))
		tot, ppl := 0, 0
		for _, da := range ym {
			tot += da.msgs
			ppl += len(da.people)
		}
		if tot > 0 {
			used := 0
			for di, dn := range topDepts {
				if dn == "其他单位" {
					vals[di] = round3(float64(max(0, tot-used)) / float64(tot))
					continue
				}
				if da := ym[dn]; da != nil {
					vals[di] = round3(float64(da.msgs) / float64(tot))
					used += da.msgs
				}
			}
		}
		deptYears[i] = DeptYear{Year: yr, Values: vals, Reach: len(ym), People: ppl}
	}

	peerEdges := make([]BasePeerEdge, 0, min(600, len(st.peerPairWeights)))
	for pk, w := range st.peerPairWeights {
		if w < 2 {
			continue
		}
		n1, n2 := st.dir.names[pk.u1], st.dir.names[pk.u2]
		if n1 == "" || n2 == "" {
			continue
		}
		peerEdges = append(peerEdges, BasePeerEdge{
			UID1:   strconv.FormatInt(pk.u1, 10),
			Name1:  n1,
			Dept1:  firstNonEmpty(st.dir.l2Depts[pk.u1], st.dir.depts[pk.u1]),
			UID2:   strconv.FormatInt(pk.u2, 10),
			Name2:  n2,
			Dept2:  firstNonEmpty(st.dir.l2Depts[pk.u2], st.dir.depts[pk.u2]),
			Weight: w,
			Year:   pk.year,
		})
	}
	sort.Slice(peerEdges, func(i, j int) bool { return peerEdges[i].Weight > peerEdges[j].Weight })
	if len(peerEdges) > 600 {
		peerEdges = peerEdges[:600]
	}

	return peopleOrgResult{
		people:      people,
		totalPeople: totalPeople,
		yearFlow:    yearFlow,
		groups:      groups,
		totalGroups: totalGroups,
		groupFlow:   groupFlow,
		topDepts:    topDepts,
		deptYears:   deptYears,
		deptByYear:  deptByYear,
		deptAll:     deptAll,
		peerEdges:   peerEdges,
	}
}

type filesTopicsArchResult struct {
	convTopics   []BaseConvTopicSeed
	archByYear   []ArchYear
	archMonthly  []ArchMonth
	archExamples []ArchExample
}

// Stage 5: File discussion resonance, lexical topic seeds, and L1 lexicon archetypes.
func (st *baseScanState) buildFilesTopicsAndArchetypes() filesTopicsArchResult {
	for _, ct := range st.convList {
		if len(ct.nonFileTS) > 1 {
			sort.Slice(ct.nonFileTS, func(i, j int) bool { return ct.nonFileTS[i] < ct.nonFileTS[j] })
		}
	}
	for i := range st.fileEvents {
		fe := &st.fileEvents[i]
		if cid, err := strconv.ParseInt(fe.ConvLID, 10, 64); err == nil {
			fe.ConvTitle = st.convTitleByID[cid]
			if ct := st.convByChat[cid]; ct != nil && len(ct.nonFileTS) > 0 {
				lo := sort.Search(len(ct.nonFileTS), func(k int) bool { return ct.nonFileTS[k] >= fe.TS-60 })
				hi := sort.Search(len(ct.nonFileTS), func(k int) bool { return ct.nonFileTS[k] > fe.TS+3*86400 })
				if hi > lo {
					fe.Resonance = hi - lo
				}
			}
		}
		if suid, err := strconv.ParseInt(fe.SenderUID, 10, 64); err == nil {
			fe.SenderName = st.dir.names[suid]
			fe.SenderDept = firstNonEmpty(st.dir.l2Depts[suid], st.dir.depts[suid])
		}
	}

	segAnalyzer := st.acquireTextAnalyzer()
	var convTopics []BaseConvTopicSeed
	for _, ct := range st.convList {
		if st.convIsBot[ct.chatID] || (ct.cat != "dm" && ct.cat != "group") {
			continue
		}
		title := st.convTitleByID[ct.chatID]
		for ym, texts := range ct.monthTexts {
			if len(texts) < 2 {
				continue
			}
			tf := make(map[string]int, 32)
			if ct.cat == "group" {
				for _, t := range segAnalyzer.ExtractStandaloneTerms(textseg.CleanGroupTitle(title)) {
					tf[t] += 3
				}
			}
			for _, txt := range texts {
				for _, t := range segAnalyzer.ExtractStandaloneTerms(txt) {
					tf[t]++
				}
			}
			if len(tf) == 0 {
				continue
			}
			terms := topMapKeys(tf, 14)
			var drivers []string
			if dm := ct.monthDrivers[ym]; len(dm) > 0 {
				nmFreq := make(map[string]int, len(dm))
				for u, c := range dm {
					if nm := st.dir.names[u]; nm != "" {
						nmFreq[nm] += c
					}
				}
				drivers = topMapKeys(nmFreq, 3)
			}
			msgID := ""
			if mid := ct.monthSampleID[ym]; mid > 0 {
				msgID = strconv.FormatInt(mid, 10)
			}
			convTopics = append(convTopics, BaseConvTopicSeed{
				ConvLID:   strconv.FormatInt(ct.chatID, 10),
				ConvTitle: title,
				Category:  ct.cat,
				YM:        ym,
				Count:     ct.monthly[ym],
				Terms:     terms,
				Drivers:   drivers,
				Sample:    ct.monthSample[ym],
				SampleMsg: msgID,
			})
		}
	}

	archByYear := make([]ArchYear, len(st.yearInts))
	for i, y := range st.yearInts {
		vals, dom := wecom.NormalizeArchetypeScores(st.archYearScores[y])
		archByYear[i] = ArchYear{
			Year:     st.yearsAsc[i],
			Values:   vals,
			Dominant: dom,
			Samples:  st.archYearSamples[y],
		}
	}
	archMonthly := make([]ArchMonth, 0, len(st.months))
	for _, ym := range st.months {
		arr := st.archMonthScores[ym]
		if arr == nil {
			continue
		}
		shares, dom := wecom.ShareArchetypeScores(arr)
		archMonthly = append(archMonthly, ArchMonth{YM: ym, Dominant: dom, Shares: shares})
	}
	archExamples := make([]ArchExample, 0, 6)
	for ax := 0; ax < 6; ax++ {
		if st.archTop[ax].score > 0 && st.archTop[ax].snip != "" {
			archExamples = append(archExamples, ArchExample{
				Axis:      defaultArchetypeAxes[ax].Key,
				Snippet:   st.archTop[ax].snip,
				ConvTitle: st.convTitleByID[st.archTop[ax].convID],
				ConvLID:   strconv.FormatInt(st.archTop[ax].convID, 10),
				MsgLID:    strconv.FormatInt(st.archTop[ax].msgLID, 10),
				Time:      time.Unix(st.archTop[ax].ts, 0).In(BeijingTZ).Format("2006-01-02 15:04"),
			})
		}
	}

	return filesTopicsArchResult{
		convTopics:   convTopics,
		archByYear:   archByYear,
		archMonthly:  archMonthly,
		archExamples: archExamples,
	}
}
