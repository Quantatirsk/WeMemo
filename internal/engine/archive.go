package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/protobuf"
	"wememo/internal/wecom"
)

// ArchiveDBSnapshot captures the read-only DB handles, fingerprint source paths, and state epoch
// for downstream full-history analyzers (e.g. Glimmer) without coupling engine to them.
type ArchiveDBSnapshot struct {
	InfoDB           *sql.DB
	SessionDB        *sql.DB
	FingerprintPaths []string
	StateEpoch       uint64
	SelfUID          int64
	HasDirectory     bool
}

// ArchiveDBSnapshot returns a consistent point-in-time snapshot of Info.db, Session.db, and
// source fingerprint paths under the engine's read lock.
func (e *Engine) ArchiveDBSnapshot() (ArchiveDBSnapshot, error) {
	e.mu.RLock()
	mgr := e.mgr
	epoch := e.stateEpoch
	st := e.state
	e.mu.RUnlock()

	if mgr == nil {
		return ArchiveDBSnapshot{}, errors.New("镜像管理器未初始化")
	}
	if st == nil {
		st = newEmptyState()
	}
	infoDB := mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return ArchiveDBSnapshot{}, errors.New("消息数据库未就绪")
	}
	sessDB := mgr.DB(mirror.DBSession)

	status := mgr.Status()
	var fpPaths []string
	for _, key := range []string{mirror.DBInfo, mirror.DBSession} {
		ds, ok := status.DBStatuses[key]
		if !ok {
			continue
		}
		if ds.SourcePath != "" {
			fpPaths = append(fpPaths, ds.SourcePath)
		} else if ds.MirrorPath != "" {
			fpPaths = append(fpPaths, ds.MirrorPath)
		}
	}

	return ArchiveDBSnapshot{
		InfoDB:           infoDB,
		SessionDB:        sessDB,
		FingerprintPaths: fpPaths,
		StateEpoch:       epoch,
		SelfUID:          st.selfUID,
		HasDirectory:     len(st.convList) > 0 || len(st.userNames) > 0,
	}, nil
}

// ArchiveDepartment describes one node in the ancestor-closed WeCom department tree.
type ArchiveDepartment struct {
	DeptID   int64
	ParentID int64
	Name     string
	Level    int
	L2Name   string
	Path     string
}

// ArchivePerson describes an active archive participant enriched with org hierarchy metadata.
type ArchivePerson struct {
	UID    int64
	Name   string
	DeptID int64
	Dept   string
	L2Dept string
	Job    string
}

// ArchiveConversation describes one conversation with hygiene flags and self participation ratio.
type ArchiveConversation struct {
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

// OrgMetadata aggregates org hierarchy, referenced persons, conversations, and favorited messages.
type OrgMetadata struct {
	SelfUID          int64
	Departments      []ArchiveDepartment
	Persons          []ArchivePerson
	Conversations    []ArchiveConversation
	FavoritedMsgLIDs map[int64]int64
}

// ArchiveConvMember represents one resolved conversation participant.
type ArchiveConvMember struct {
	ConvLID int64
	UID     int64
	Name    string
	DeptID  int64
	Dept    string
	L2Dept  string
	Job     string
}

// ArchiveMessage is a decoded, consumer-agnostic message record with resolved local media metadata.
type ArchiveMessage struct {
	LID          int64
	ConvLID      int64
	ConvTitle    string
	ConvCategory string
	SenderUID    int64
	SenderName   string
	SenderDeptID int64
	SenderDept   string
	SenderL2Dept string
	SenderJob    string
	Kind         string
	SendTime     int64
	Text         string
	MediaPath    string
	AudioWavPath string
	IsPosterOnly bool
	MediaMD5     string
	MediaName    string
	MediaSize    int64
	MentionUIDs  []int64
	ReplyToUID   int64
	HasForward   bool
}

// ChatContextReq requests a window of raw decoded messages from Info.db.
type ChatContextReq struct {
	ConvLID      string
	ConvName     string
	AnchorMsgLID string
	Query        string
	Sender       string
	Year         int
	Month        int
	Day          int
	Offset       int
	HasOffset    bool
	Limit        int
}

// ChatContextMessage is one full-text archive message in a context window.
type ChatContextMessage struct {
	MsgLID        string
	SenderUID     string
	SenderName    string
	TimeText      string
	Kind          string
	Text          string
	QuoteText     string
	FileName      string
	FileExt       string
	SizeBytes     int64
	HasAttachment bool
}

// ChatContextResp is a paginated window of full archive messages.
type ChatContextResp struct {
	ConvLID     string
	ConvTitle   string
	Category    string
	Total       int
	Offset      int
	HasBefore   bool
	HasAfter    bool
	AnchorIndex int
	Items       []ChatContextMessage
}

// MessageAttachmentInfo identifies a verified cached document attachment from the archive.
type MessageAttachmentInfo struct {
	ConvLID    string
	ConvTitle  string
	MsgLID     string
	SenderName string
	TimeText   string
	FileName   string
	FileExt    string
	SizeBytes  int64
	LocalPath  string
}

// ArchiveSearchHit is a direct SQLite archive keyword match.
type ArchiveSearchHit struct {
	ConvLID    string
	ConvTitle  string
	SenderUID  string
	SenderName string
	MsgLID     string
	TimeText   string
	Snippet    string
	FileName   string
}

// ExportFilter scopes which conversations and timestamp bounds StreamExport emits.
type ExportFilter struct {
	ConvLIDs  []int64
	StartUnix int64
	EndUnix   int64
}

// ExportUser is a flat user record for archive export.
type ExportUser struct {
	UID  string
	Name string
	Dept string
}

// ExportConversation is a flat conversation record for archive export.
type ExportConversation struct {
	ConvID      string
	Title       string
	Type        string
	MemberCount int
	Members     []string
}

// ExportMention is a mention reference inside an exported message.
type ExportMention struct {
	UID  string
	Name string
}

// ExportQuote is a quote reference inside an exported message.
type ExportQuote struct {
	MsgID      string
	SenderName string
	Text       string
}

// ExportLinkCard is a link/card payload inside an exported message.
type ExportLinkCard struct {
	Title string
	Desc  string
	URL   string
}

// ExportForwardItem is one item in a merged forward message.
type ExportForwardItem struct {
	SenderName string
	Time       string
	Type       string
	Text       string
}

// ExportAttachment is a resolved media attachment for archive export.
type ExportAttachment struct {
	Kind       string
	Name       string
	Size       int64
	MD5        string
	Mime       string
	SourcePath string
	IsPoster   bool
}

// ExportMessage is a flat decoded message record streamed by StreamExport.
type ExportMessage struct {
	ID           string
	ConvID       string
	ConvTitle    string
	ConvType     string
	TS           int64
	Time         string
	SenderID     string
	SenderName   string
	SenderDept   string
	IsSelf       bool
	Type         string
	Text         string
	Mentions     []ExportMention
	Quote        *ExportQuote
	Link         *ExportLinkCard
	ForwardTitle string
	ForwardItems []ExportForwardItem
	Attachments  []ExportAttachment
}

func (e *Engine) userOrgProfile(st *engineState, uid int64) (deptID int64, deptName, l2Dept, job string) {
	if st == nil || uid <= 0 {
		return 0, "", "", ""
	}
	job = st.userJobs[uid]
	deptID = st.userPrimaryDept[uid]
	if deptID <= 0 {
		return 0, "", "", job
	}
	h := st.resolveDept(deptID)
	deptName = h.Leaf
	if deptName == "" {
		if rec, ok := st.deptByRID[deptID]; ok {
			deptName = rec.Name
		}
	}
	l2Dept = h.L2
	if l2Dept == "" {
		l2Dept = deptName
	}
	return deptID, deptName, l2Dept, job
}

func (e *Engine) userDeptName(st *engineState, uid int64) string {
	_, deptName, _, _ := e.userOrgProfile(st, uid)
	return deptName
}

// ExportOrgMetadata exports the referenced organizational tree, enriched person profiles,
// conversation hygiene flags, and favorited message LIDs from Collection.db.
func (e *Engine) ExportOrgMetadata(ctx context.Context) (OrgMetadata, error) {
	e.mu.RLock()
	mgr := e.mgr
	st := e.state
	e.mu.RUnlock()

	if st == nil {
		st = newEmptyState()
	}
	meta := OrgMetadata{
		SelfUID:          st.selfUID,
		FavoritedMsgLIDs: make(map[int64]int64),
	}
	if mgr == nil {
		return meta, nil
	}
	infoDB := mgr.DB(mirror.DBInfo)

	type convStat struct {
		total int
		self  int
		other int
	}
	convStats := make(map[convKey]convStat, len(st.convList))
	if infoDB != nil && tableExists(infoDB, "MESSAGE") {
		rows, err := infoDB.QueryContext(ctx, `
			SELECT conv_id, COALESCE(message_type, 0),
			       COUNT(*) AS tot,
			       SUM(CASE WHEN sender_id = ? THEN 1 ELSE 0 END) AS self_cnt,
			       SUM(CASE WHEN sender_id > 0 AND sender_id <> ? THEN 1 ELSE 0 END) AS other_cnt
			FROM MESSAGE
			WHERE content_type < 1000
			GROUP BY conv_id, message_type
		`, st.selfUID, st.selfUID)
		if err == nil {
			for rows.Next() {
				var rid int64
				var mt, tot, sc, oc int
				if rows.Scan(&rid, &mt, &tot, &sc, &oc) == nil {
					convStats[convKey{rid: rid, convType: mt}] = convStat{total: tot, self: sc, other: oc}
				}
			}
			rows.Close()
		}
	}

	referencedUIDs := make(map[int64]struct{}, 2048)
	if st.selfUID > 0 {
		referencedUIDs[st.selfUID] = struct{}{}
	}
	meta.Conversations = make([]ArchiveConversation, 0, len(st.convList))
	for _, conv := range st.convList {
		if conv == nil || conv.lid <= 0 {
			continue
		}
		cs := convStats[convKey{rid: conv.rid, convType: conv.summary.ConvType}]
		selfRatio := 0.0
		if cs.total > 0 {
			selfRatio = float64(cs.self) / float64(cs.total)
		}
		cat := conv.summary.Category
		title := strings.TrimSpace(conv.summary.Title)
		peerDept := ""
		if conv.peerUID > 0 {
			if did := st.userPrimaryDept[conv.peerUID]; did > 0 {
				peerDept = st.deptByRID[did].Name
			}
		}
		isBot, isBroadcast := wecom.ClassifyConversationHygiene(
			cat, title, peerDept, conv.summary.MemberCount, cs.total, cs.self, cs.other,
		)
		meta.Conversations = append(meta.Conversations, ArchiveConversation{
			ConvLID:      conv.lid,
			Title:        title,
			Category:     cat,
			IsBot:        isBot,
			IsBroadcast:  isBroadcast,
			IsSticky:     conv.summary.IsSticky,
			IsExited:     conv.summary.IsExited,
			MemberCount:  conv.summary.MemberCount,
			SelfMsgRatio: selfRatio,
		})
		for _, m := range conv.members {
			if m.UID > 0 {
				referencedUIDs[m.UID] = struct{}{}
			}
		}
		if conv.peerUID > 0 {
			referencedUIDs[conv.peerUID] = struct{}{}
		}
	}

	if infoDB != nil && tableExists(infoDB, "MESSAGE") {
		if rows, err := infoDB.QueryContext(ctx, `SELECT DISTINCT sender_id FROM MESSAGE WHERE sender_id > 0 AND content_type < 1000`); err == nil {
			for rows.Next() {
				var uid int64
				if rows.Scan(&uid) == nil && uid > 0 {
					referencedUIDs[uid] = struct{}{}
				}
			}
			rows.Close()
		}
	}

	deptSeen := make(map[int64]struct{}, 1024)
	meta.Persons = make([]ArchivePerson, 0, len(referencedUIDs))
	for uid := range referencedUIDs {
		deptID, deptName, l2Dept, job := e.userOrgProfile(st, uid)
		meta.Persons = append(meta.Persons, ArchivePerson{
			UID:    uid,
			Name:   st.resolveUserName(uid, ""),
			DeptID: deptID,
			Dept:   deptName,
			L2Dept: l2Dept,
			Job:    job,
		})
		cur := deptID
		guard := 0
		for cur > 0 && guard < 16 {
			guard++
			if _, ok := deptSeen[cur]; ok {
				break
			}
			rec, ok := st.deptByRID[cur]
			if !ok {
				break
			}
			deptSeen[cur] = struct{}{}
			if rec.ParentRID <= 0 || rec.ParentRID == cur {
				break
			}
			cur = rec.ParentRID
		}
	}

	meta.Departments = make([]ArchiveDepartment, 0, len(deptSeen))
	for deptID := range deptSeen {
		rec := st.deptByRID[deptID]
		lvl, l2Name, path := e.resolveDeptHierarchy(st, deptID)
		meta.Departments = append(meta.Departments, ArchiveDepartment{
			DeptID:   rec.RID,
			ParentID: rec.ParentRID,
			Name:     rec.Name,
			Level:    lvl,
			L2Name:   l2Name,
			Path:     path,
		})
	}
	sort.Slice(meta.Departments, func(i, j int) bool {
		if meta.Departments[i].Level != meta.Departments[j].Level {
			return meta.Departments[i].Level < meta.Departments[j].Level
		}
		return meta.Departments[i].DeptID < meta.Departments[j].DeptID
	})

	if colDB := mgr.DB(mirror.DBCollection); colDB != nil && tableExists(colDB, "tb_favorite") {
		rows, err := colDB.QueryContext(ctx, `SELECT appinfo, COALESCE(fav_time, 0), data FROM tb_favorite`)
		if err == nil {
			for rows.Next() {
				var colAppInfo, blob []byte
				var favTime int64
				if rows.Scan(&colAppInfo, &favTime, &blob) != nil {
					continue
				}
				appKey := decodeAppInfoBytesFast(colAppInfo)
				if appKey == "" && len(blob) > 0 {
					dec := protobuf.DecodeFavoriteBlobWithUsers(blob, st.userNames)
					appKey = dec.AppInfo
					if favTime == 0 {
						favTime = dec.FavTime
					}
				}
				if appKey != "" {
					if lid, ok := st.appInfoToLID[appKey]; ok && lid > 0 {
						meta.FavoritedMsgLIDs[lid] = favTime
					}
				}
			}
			rows.Close()
		}
	}

	return meta, nil
}

// LookupReplyLatency computes on-demand median DM reply turnaround (in seconds, capped at 24h turn
// gaps) directly from mirrored Info.db in <10ms.
func (e *Engine) LookupReplyLatency(peerUID, minTS, maxTS int64) (selfMedSec, peerMedSec, turns int) {
	if peerUID <= 0 {
		return 0, 0, 0
	}
	e.mu.RLock()
	mgr := e.mgr
	st := e.state
	e.mu.RUnlock()
	if mgr == nil || st == nil || st.selfUID <= 0 || peerUID == st.selfUID {
		return 0, 0, 0
	}
	dmLID := st.dmConvByPeerUID[peerUID]
	if dmLID <= 0 {
		return 0, 0, 0
	}
	ci := st.convByLID[dmLID]
	if ci == nil {
		return 0, 0, 0
	}
	infoDB := mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return 0, 0, 0
	}

	loTS := int64(protobuf.MinValidTimestamp)
	if minTS > loTS {
		loTS = minTS - 1
	}
	hiTS := int64(protobuf.MaxValidTimestamp)
	if maxTS > 0 && maxTS < hiTS {
		hiTS = maxTS
	}

	rows, err := infoDB.Query(`
		SELECT sender_id, send_time
		FROM MESSAGE
		WHERE conv_id = ? AND message_type = ? AND content_type < 1000
		  AND send_time > ? AND send_time < ?
		ORDER BY send_time ASC, LID ASC
	`, ci.rid, ci.summary.ConvType, loTS, hiTS)
	if err != nil {
		return 0, 0, 0
	}
	defer rows.Close()

	var selfGaps, peerGaps []int
	var prevSender, prevTS int64
	for rows.Next() {
		var sender, ts int64
		if rows.Scan(&sender, &ts) != nil || sender <= 0 {
			continue
		}
		if prevSender > 0 && sender != prevSender {
			gap := int(ts - prevTS)
			if gap >= 0 && gap <= 86400 {
				if sender == st.selfUID {
					selfGaps = append(selfGaps, gap)
				} else if sender == peerUID {
					peerGaps = append(peerGaps, gap)
				}
			}
		}
		prevSender = sender
		prevTS = ts
	}
	turns = len(selfGaps) + len(peerGaps)
	if len(selfGaps) > 0 {
		sort.Ints(selfGaps)
		selfMedSec = selfGaps[len(selfGaps)/2]
	}
	if len(peerGaps) > 0 {
		sort.Ints(peerGaps)
		peerMedSec = peerGaps[len(peerGaps)/2]
	}
	return selfMedSec, peerMedSec, turns
}

// ExportArchiveDelta reads incremental decoded chat messages after afterLID, conversation members,
// mentions, quote replies, and resolved local media paths from the read-only mirrors.
func (e *Engine) ExportArchiveDelta(ctx context.Context, afterLID int64) ([]ArchiveMessage, []ArchiveConvMember, error) {
	e.mu.RLock()
	mgr := e.mgr
	st := e.state
	res := e.resolver
	e.mu.RUnlock()
	if mgr == nil {
		return nil, nil, errors.New("镜像管理器未初始化")
	}
	infoDB := mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return nil, nil, errors.New("消息库尚未就绪，请先解密或刷新本地镜像")
	}
	if st == nil {
		st = newEmptyState()
	}
	if res != nil {
		_ = res.RefreshIndex()
	}

	members := make([]ArchiveConvMember, 0, 512)
	for _, conv := range st.convList {
		if conv == nil {
			continue
		}
		if len(conv.members) > 0 {
			for _, m := range conv.members {
				if m.UID <= 0 {
					continue
				}
				did, dept, l2, job := e.userOrgProfile(st, m.UID)
				members = append(members, ArchiveConvMember{
					ConvLID: conv.lid,
					UID:     m.UID,
					Name:    st.resolveUserName(m.UID, ""),
					DeptID:  did,
					Dept:    dept,
					L2Dept:  l2,
					Job:     job,
				})
			}
		} else if conv.peerUID > 0 {
			did, dept, l2, job := e.userOrgProfile(st, conv.peerUID)
			members = append(members, ArchiveConvMember{
				ConvLID: conv.lid,
				UID:     conv.peerUID,
				Name:    st.resolveUserName(conv.peerUID, ""),
				DeptID:  did,
				Dept:    dept,
				L2Dept:  l2,
				Job:     job,
			})
			if st.selfUID > 0 && st.selfUID != conv.peerUID {
				sdid, sdept, sl2, sjob := e.userOrgProfile(st, st.selfUID)
				members = append(members, ArchiveConvMember{
					ConvLID: conv.lid,
					UID:     st.selfUID,
					Name:    st.resolveUserName(st.selfUID, ""),
					DeptID:  sdid,
					Dept:    sdept,
					L2Dept:  sl2,
					Job:     sjob,
				})
			}
		}
	}

	whereParts := []string{"m.content_type < 1000"}
	var args []any
	if afterLID > 0 {
		whereParts = append(whereParts, "m.LID > ?")
		args = append(args, afterLID)
	}

	out := make([]ArchiveMessage, 0, 1024)
	err := e.streamDecodedMessages(ctx, infoDB, st, messageStreamOpts{
		WhereSQL:          strings.Join(whereParts, " AND "),
		Args:              args,
		IncludeVMFallback: true,
		SkipRevoked:       true,
	}, func(row decodedMessageRow) error {
		out = append(out, e.buildArchiveMessage(st, res, row))
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return out, members, nil
}

func (e *Engine) buildArchiveMessage(
	st *engineState,
	res *media.Resolver,
	row decodedMessageRow,
) ArchiveMessage {
	dec := row.Decoded
	ec := row.ExtraContent
	txt := row.BaseText
	if txt == "" && dec.Card != nil && dec.Card.Title != "" {
		txt = strings.TrimSpace(dec.Card.Title + " " + dec.Card.Desc)
	}
	hasForward := dec.Forward != nil && dec.Forward.Title != ""
	if txt == "" && hasForward {
		txt = strings.TrimSpace(dec.Forward.Title)
	}

	var mentionUIDs []int64
	for _, m := range dec.Mentions {
		if m.UID > 0 {
			mentionUIDs = append(mentionUIDs, m.UID)
		}
	}
	for _, seg := range dec.MixedItems {
		for _, m := range seg.Mentions {
			if m.UID > 0 {
				mentionUIDs = append(mentionUIDs, m.UID)
			}
		}
		if seg.Text != "" {
			if txt != "" {
				txt += " "
			}
			txt += strings.TrimSpace(seg.Text)
		}
	}

	var replyUID int64
	if ec.Quote != nil && ec.Quote.SenderUID > 0 {
		replyUID = ec.Quote.SenderUID
	}

	deptID, deptName, l2Dept, job := e.userOrgProfile(st, row.SenderUID)

	sm := ArchiveMessage{
		LID:          row.LID,
		ConvLID:      row.Conv.lid,
		ConvTitle:    row.Conv.summary.Title,
		ConvCategory: row.Conv.summary.Category,
		SenderUID:    row.SenderUID,
		SenderName:   row.SenderName,
		SenderDeptID: deptID,
		SenderDept:   deptName,
		SenderL2Dept: l2Dept,
		SenderJob:    job,
		Kind:         dec.Kind,
		SendTime:     row.SendTime,
		Text:         txt,
		MentionUIDs:  mentionUIDs,
		ReplyToUID:   replyUID,
		HasForward:   hasForward,
	}

	mediaMeta := dec.Media
	if sm.Kind == "图文" {
		for _, seg := range dec.MixedItems {
			if seg.Media == nil {
				continue
			}
			if mediaMeta == nil {
				mediaMeta = seg.Media
			}
			switch seg.Type {
			case "image":
				sm.Kind = "图片"
			case "file":
				sm.Kind = "文件"
			case "video":
				sm.Kind = "视频"
			}
			break
		}
	} else if mediaMeta == nil {
		for _, seg := range dec.MixedItems {
			if seg.Media != nil {
				mediaMeta = seg.Media
				break
			}
		}
	}
	if mediaMeta != nil {
		sm.MediaMD5 = mediaMeta.MD5
		sm.MediaName = mediaMeta.FileName
		sm.MediaSize = mediaMeta.Size
		if res != nil {
			rm := res.ResolveMessageMedia(row.LID, mediaMeta)
			if rm.Exists {
				sm.MediaPath = rm.LocalPath
				sm.AudioWavPath = rm.AudioWavPath
				sm.IsPosterOnly = rm.IsPosterOnly
				if rm.Size > 0 {
					sm.MediaSize = rm.Size
				}
			}
		}
	}
	return sm
}

// MediaCacheFingerprint refreshes the live local media index and returns a lightweight digest.
func (e *Engine) MediaCacheFingerprint() string {
	e.mu.RLock()
	mgr := e.mgr
	res := e.resolver
	e.mu.RUnlock()
	if res == nil {
		return ""
	}
	_ = res.RefreshIndex()
	digest := res.CacheDigest()
	var fmSig, siSig string
	if mgr != nil {
		ms := mgr.Status()
		if st, ok := ms.DBStatuses[mirror.DBFileMapping]; ok {
			fmSig = fmt.Sprintf("%d:%d", st.SourceSize, st.WALSize)
		}
		if st, ok := ms.DBStatuses[mirror.DBLocalStorageIndex]; ok {
			siSig = fmt.Sprintf("%d:%d", st.SourceSize, st.WALSize)
		}
	}
	return fmt.Sprintf("%s|fm:%s|si:%s", digest, fmSig, siSig)
}

// ExportCachedMedia scans media-bearing historical messages up to upToLID (skipping knownCachedLIDs)
// and returns only items that now resolve on disk.
func (e *Engine) ExportCachedMedia(ctx context.Context, upToLID int64, knownCachedLIDs map[int64]struct{}) ([]ArchiveMessage, error) {
	if upToLID <= 0 {
		return nil, nil
	}
	e.mu.RLock()
	mgr := e.mgr
	st := e.state
	res := e.resolver
	e.mu.RUnlock()
	if mgr == nil || res == nil {
		return nil, nil
	}
	infoDB := mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return nil, nil
	}
	if st == nil {
		st = newEmptyState()
	}

	var out []ArchiveMessage
	err := e.streamDecodedMessages(ctx, infoDB, st, messageStreamOpts{
		WhereSQL:    "m.LID <= ? AND m.content_type IN (" + protobuf.AttachableMediaContentTypesSQL + ")",
		Args:        []any{upToLID},
		OrderDesc:   true,
		SkipRevoked: true,
	}, func(row decodedMessageRow) error {
		if _, already := knownCachedLIDs[row.LID]; already {
			return nil
		}
		sm := e.buildArchiveMessage(st, res, row)
		hasLocal := (sm.MediaPath != "" && !sm.IsPosterOnly) || sm.AudioWavPath != ""
		if hasLocal {
			out = append(out, sm)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ResolveMediaURL returns a tokenized loopback MediaServer URL for a local media file.
func (e *Engine) ResolveMediaURL(localPath string) string {
	srv := e.MediaServer()
	if srv == nil || strings.TrimSpace(localPath) == "" {
		return ""
	}
	u, err := srv.MediaTokenURL(localPath)
	if err != nil {
		return ""
	}
	return u
}

// LookupSnippet hydrates conversation title, sender, snippet, and timestamp from Info.db.
func (e *Engine) LookupSnippet(convLID, msgLID int64) (convTitle, senderName, snippet, timeText string) {
	e.mu.RLock()
	mgr := e.mgr
	st := e.state
	e.mu.RUnlock()
	if st == nil {
		return "", "", "", ""
	}
	if idx := st.convByLID[convLID]; idx != nil {
		convTitle = idx.summary.Title
	}
	if msgLID <= 0 || mgr == nil {
		return convTitle, "", "", ""
	}
	infoDB := mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return convTitle, "", "", ""
	}
	var (
		senderUID   int64
		contentType int
		sendTime    int64
		content     []byte
		extras      []byte
	)
	err := infoDB.QueryRow(`SELECT sender_id, content_type, send_time, content, extras FROM MESSAGE WHERE LID = ? LIMIT 1`, msgLID).
		Scan(&senderUID, &contentType, &sendTime, &content, &extras)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return convTitle, "", "", ""
		}
		return convTitle, "", "", ""
	}
	dec := protobuf.DecodeMessage(contentType, content, st.userNames)
	me := protobuf.DecodeMessageExtras(extras)
	senderName = st.resolveUserName(senderUID, me.SenderName)
	snippet = strings.TrimSpace(dec.Text)
	if snippet == "" {
		snippet = "[" + dec.Kind + "]"
	}
	timeText = protobuf.FormatTimestamp(sendTime)
	return convTitle, senderName, snippet, timeText
}

func (e *Engine) resolveConvLIDByName(convName string) string {
	needle := strings.ToLower(strings.TrimSpace(convName))
	if needle == "" {
		return ""
	}
	e.mu.RLock()
	st := e.state
	e.mu.RUnlock()
	if st == nil {
		return ""
	}
	var (
		bestLID   int64
		bestRank  int
		bestScore int64
	)
	for _, conv := range st.convList {
		if conv == nil || conv.lid <= 0 {
			continue
		}
		title := strings.ToLower(strings.TrimSpace(conv.summary.Title))
		if title == "" {
			continue
		}
		rank := 0
		switch {
		case title == needle:
			rank = 3
		case strings.HasPrefix(title, needle):
			rank = 2
		case strings.Contains(title, needle):
			rank = 1
		default:
			continue
		}
		score := conv.summary.SortTime
		if rank > bestRank || (rank == bestRank && score > bestScore) {
			bestRank = rank
			bestScore = score
			bestLID = conv.lid
		}
	}
	if bestLID <= 0 {
		return ""
	}
	return strconv.FormatInt(bestLID, 10)
}

// ReadChatContext returns full un-truncated messages around an anchor or the latest/filtered window.
func (e *Engine) ReadChatContext(req ChatContextReq) ChatContextResp {
	convLID := strings.TrimSpace(req.ConvLID)
	if convLID == "" && strings.TrimSpace(req.ConvName) != "" {
		convLID = e.resolveConvLIDByName(req.ConvName)
		if convLID == "" {
			return ChatContextResp{}
		}
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 30
	}
	if limit > 80 {
		limit = 80
	}
	offset := req.Offset
	if !req.HasOffset && strings.TrimSpace(req.AnchorMsgLID) == "" && strings.TrimSpace(req.Query) == "" && offset == 0 {
		offset = -1
	}
	win := e.GetMessageWindow(MessageWindowReq{
		ConvLID:   convLID,
		AnchorLID: strings.TrimSpace(req.AnchorMsgLID),
		Query:     strings.TrimSpace(req.Query),
		Sender:    strings.TrimSpace(req.Sender),
		Year:      req.Year,
		Month:     req.Month,
		Day:       req.Day,
		Offset:    offset,
		Limit:     limit,
	})
	items := make([]ChatContextMessage, 0, len(win.Items))
	for _, it := range win.Items {
		text := formatMessageFullText(it)
		var quoteText string
		if it.Quote != nil && strings.TrimSpace(it.Quote.Preview) != "" {
			if it.Quote.SenderName != "" {
				quoteText = it.Quote.SenderName + ": " + strings.TrimSpace(it.Quote.Preview)
			} else {
				quoteText = strings.TrimSpace(it.Quote.Preview)
			}
		}
		var (
			fileName      string
			fileExt       string
			sizeBytes     int64
			hasAttachment bool
		)
		if it.Media != nil {
			fileName = strings.TrimSpace(it.Media.FileName)
			fileExt = strings.ToLower(filepath.Ext(fileName))
			sizeBytes = it.Media.FileSize
			hasAttachment = it.Media.MediaExists && strings.TrimSpace(it.Media.LocalPath) != ""
		}
		items = append(items, ChatContextMessage{
			MsgLID:        it.LID,
			SenderUID:     it.SenderUID,
			SenderName:    it.SenderName,
			TimeText:      it.TimeText,
			Kind:          it.Kind,
			Text:          text,
			QuoteText:     quoteText,
			FileName:      fileName,
			FileExt:       fileExt,
			SizeBytes:     sizeBytes,
			HasAttachment: hasAttachment,
		})
	}
	return ChatContextResp{
		ConvLID:     win.Conv.LID,
		ConvTitle:   win.Conv.Title,
		Category:    win.Conv.Category,
		Total:       win.Total,
		Offset:      win.Offset,
		HasBefore:   win.HasBefore,
		HasAfter:    win.HasAfter,
		AnchorIndex: win.AnchorIndex,
		Items:       items,
	}
}

func formatMessageFullText(it MessageItem) string {
	var parts []string
	if t := strings.TrimSpace(it.Text); t != "" {
		parts = append(parts, t)
	}
	if md := strings.TrimSpace(it.AIMarkdown); md != "" && md != strings.TrimSpace(it.Text) {
		parts = append(parts, md)
	}
	if tr := strings.TrimSpace(it.VoiceTranscript); tr != "" {
		parts = append(parts, "[语音转文字] "+tr)
	}
	if it.Card != nil {
		if title := strings.TrimSpace(it.Card.Title); title != "" {
			if desc := strings.TrimSpace(it.Card.Desc); desc != "" {
				parts = append(parts, fmt.Sprintf("[卡片] %s — %s", title, desc))
			} else {
				parts = append(parts, fmt.Sprintf("[卡片] %s", title))
			}
		}
	}
	if it.WeDocPreview != nil && strings.TrimSpace(it.WeDocPreview.Title) != "" {
		parts = append(parts, "[企微文档] "+strings.TrimSpace(it.WeDocPreview.Title))
	}
	if it.ForwardTitle != "" {
		parts = append(parts, fmt.Sprintf("[合并转发 · %d条] %s", it.ForwardCount, it.ForwardTitle))
	}
	if len(it.MixedItems) > 0 && len(parts) == 0 {
		for _, m := range it.MixedItems {
			if txt := strings.TrimSpace(m.Text); txt != "" {
				parts = append(parts, txt)
			} else if m.Media != nil && strings.TrimSpace(m.Media.FileName) != "" {
				parts = append(parts, "["+m.Type+": "+strings.TrimSpace(m.Media.FileName)+"]")
			}
		}
	}
	if len(parts) == 0 && it.Media != nil && strings.TrimSpace(it.Media.FileName) != "" {
		parts = append(parts, fmt.Sprintf("[%s] %s", it.Kind, strings.TrimSpace(it.Media.FileName)))
	}
	if len(parts) == 0 && strings.TrimSpace(it.SystemText) != "" {
		parts = append(parts, "[系统] "+strings.TrimSpace(it.SystemText))
	}
	if len(parts) == 0 {
		return "[" + it.Kind + "]"
	}
	return strings.Join(parts, "\n")
}

// ResolveMessageAttachment resolves a verified readable document attachment strictly from Info.db
// and WeCom's mirrored container so external callers can never supply arbitrary disk paths.
func (e *Engine) ResolveMessageAttachment(msgLID int64, convLID int64, fileName string) (MessageAttachmentInfo, bool) {
	_ = e.ensureMedia()
	st := e.snapshot()
	if st == nil || e.mgr == nil {
		return MessageAttachmentInfo{}, false
	}
	infoDB := e.mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return MessageAttachmentInfo{}, false
	}

	resolveRow := func(r rawMsgRow, targetConvLID int64) (MessageAttachmentInfo, bool) {
		if protobuf.IsRevoked(r.flag) {
			return MessageAttachmentInfo{}, false
		}
		var convTitle string
		if idx := st.convByKey[convKey{rid: r.convID, convType: r.msgType}]; idx != nil {
			targetConvLID = idx.lid
			convTitle = idx.summary.Title
		} else if targetConvLID > 0 {
			if idx := st.convByLID[targetConvLID]; idx != nil {
				convTitle = idx.summary.Title
			}
		}
		item := e.hydrateMessage(infoDB, st, targetConvLID, r)
		var med *MessageMedia
		if item.Media != nil && item.Media.MediaExists && !item.Media.IsPosterOnly && strings.TrimSpace(item.Media.LocalPath) != "" {
			med = item.Media
		} else {
			for i := range item.MixedItems {
				if item.MixedItems[i].Media != nil && item.MixedItems[i].Media.MediaExists && !item.MixedItems[i].Media.IsPosterOnly && strings.TrimSpace(item.MixedItems[i].Media.LocalPath) != "" {
					med = item.MixedItems[i].Media
					break
				}
			}
		}
		if med == nil {
			return MessageAttachmentInfo{}, false
		}
		fn := strings.TrimSpace(med.FileName)
		if fn == "" {
			fn = filepath.Base(med.LocalPath)
		}
		if !wecom.IsSupportedDocument(fn) && !wecom.IsSupportedDocument(med.LocalPath) {
			return MessageAttachmentInfo{}, false
		}
		return MessageAttachmentInfo{
			ConvLID:    formatID(targetConvLID),
			ConvTitle:  convTitle,
			MsgLID:     item.LID,
			SenderName: item.SenderName,
			TimeText:   item.TimeText,
			FileName:   fn,
			FileExt:    strings.ToLower(filepath.Ext(fn)),
			SizeBytes:  med.FileSize,
			LocalPath:  med.LocalPath,
		}, true
	}

	if msgLID > 0 {
		var r rawMsgRow
		err := infoDB.QueryRow(
			`SELECT LID, COALESCE(RID,0), conv_id, COALESCE(message_type,0), COALESCE(sender_id,0), COALESCE(content_type,0), COALESCE(send_time,0), COALESCE(flag,0), content, extras, extracontent FROM MESSAGE WHERE LID = ? LIMIT 1`,
			msgLID,
		).Scan(&r.lid, &r.rid, &r.convID, &r.msgType, &r.senderUID, &r.contentType, &r.sendTime, &r.flag, &r.content, &r.extras, &r.extraContent)
		if err != nil {
			return MessageAttachmentInfo{}, false
		}
		return resolveRow(r, 0)
	}

	needle := strings.ToLower(strings.TrimSpace(fileName))
	if needle == "" {
		return MessageAttachmentInfo{}, false
	}
	if convLID > 0 {
		win := e.GetMessageWindow(MessageWindowReq{
			ConvLID: formatID(convLID),
			Kind:    "文件",
			Query:   fileName,
			Offset:  -1,
			Limit:   20,
		})
		for i := len(win.Items) - 1; i >= 0; i-- {
			it := win.Items[i]
			if it.IsRevoked {
				continue
			}
			if it.Media != nil && it.Media.MediaExists && !it.Media.IsPosterOnly && strings.TrimSpace(it.Media.LocalPath) != "" {
				fn := strings.TrimSpace(it.Media.FileName)
				if fn == "" {
					fn = filepath.Base(it.Media.LocalPath)
				}
				if !wecom.IsSupportedDocument(fn) && !wecom.IsSupportedDocument(it.Media.LocalPath) {
					continue
				}
				return MessageAttachmentInfo{
					ConvLID:    win.Conv.LID,
					ConvTitle:  win.Conv.Title,
					MsgLID:     it.LID,
					SenderName: it.SenderName,
					TimeText:   it.TimeText,
					FileName:   fn,
					FileExt:    strings.ToLower(filepath.Ext(fn)),
					SizeBytes:  it.Media.FileSize,
					LocalPath:  it.Media.LocalPath,
				}, true
			}
		}
		return MessageAttachmentInfo{}, false
	}

	rows, err := infoDB.Query(
		`SELECT LID, COALESCE(RID,0), conv_id, COALESCE(message_type,0), COALESCE(sender_id,0), COALESCE(content_type,0), COALESCE(send_time,0), COALESCE(flag,0), content, extras, extracontent
		 FROM MESSAGE WHERE content_type IN (` + protobuf.DocumentContentTypesSQL + `) ORDER BY send_time DESC, LID DESC LIMIT 800`,
	)
	if err != nil {
		return MessageAttachmentInfo{}, false
	}
	defer rows.Close()
	for rows.Next() {
		var r rawMsgRow
		if err := rows.Scan(&r.lid, &r.rid, &r.convID, &r.msgType, &r.senderUID, &r.contentType, &r.sendTime, &r.flag, &r.content, &r.extras, &r.extraContent); err != nil {
			continue
		}
		if protobuf.IsRevoked(r.flag) {
			continue
		}
		dec := protobuf.DecodeMessage(r.contentType, r.content, st.userNames)
		matched := false
		if dec.Media != nil {
			if candName := strings.ToLower(strings.TrimSpace(dec.Media.FileName)); candName != "" && strings.Contains(candName, needle) {
				matched = true
			}
		}
		if !matched && len(dec.MixedItems) > 0 {
			for _, mi := range dec.MixedItems {
				if mi.Media != nil {
					if candName := strings.ToLower(strings.TrimSpace(mi.Media.FileName)); candName != "" && strings.Contains(candName, needle) {
						matched = true
						break
					}
				}
			}
		}
		if !matched {
			continue
		}
		if info, ok := resolveRow(r, 0); ok {
			return info, true
		}
	}
	return MessageAttachmentInfo{}, false
}

// ListCachedDocuments returns newest-first locally cached, readable chat document attachments
// (including files attached inside ct=123 mixed messages) matching optional space-separated keywords.
func (e *Engine) ListCachedDocuments(query string, limit int) []CachedDocumentItem {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	_ = e.ensureMedia()
	st := e.snapshot()
	if st == nil || e.mgr == nil {
		return []CachedDocumentItem{}
	}
	infoDB := e.mgr.DB(mirror.DBInfo)
	if infoDB == nil || !tableExists(infoDB, "MESSAGE") {
		return []CachedDocumentItem{}
	}

	rawTokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	scanLimit := 1000
	if len(rawTokens) > 0 {
		scanLimit = 4000
	}

	rows, err := infoDB.Query(
		`SELECT LID, conv_id, COALESCE(message_type,0), COALESCE(sender_id,0), COALESCE(content_type,0), COALESCE(send_time,0), COALESCE(flag,0), content
		 FROM MESSAGE
		 WHERE content_type IN (`+protobuf.DocumentContentTypesSQL+`)
		 ORDER BY send_time DESC, LID DESC
		 LIMIT ?`,
		scanLimit,
	)
	if err != nil {
		return []CachedDocumentItem{}
	}
	defer rows.Close()

	out := make([]CachedDocumentItem, 0, limit)
	seen := make(map[string]struct{}, limit*2)
	for rows.Next() {
		var lid, convRID, senderUID, sendTime, flag int64
		var msgType, ct int
		var content []byte
		if err := rows.Scan(&lid, &convRID, &msgType, &senderUID, &ct, &sendTime, &flag, &content); err != nil {
			continue
		}
		if protobuf.IsRevoked(flag) {
			continue
		}
		idx := st.convByKey[convKey{rid: convRID, convType: msgType}]
		if idx == nil {
			continue
		}
		dec := protobuf.DecodeMessage(ct, content, st.userNames)
		var candidates []*protobuf.MediaMeta
		if dec.Media != nil {
			candidates = append(candidates, dec.Media)
		}
		for _, seg := range dec.MixedItems {
			if seg.Media != nil {
				candidates = append(candidates, seg.Media)
			}
		}
		if len(candidates) == 0 {
			continue
		}

		convTitle := idx.summary.Title
		senderName := st.resolveUserName(senderUID, "")
		for _, meta := range candidates {
			fn := strings.TrimSpace(meta.FileName)
			if fn == "" || !wecom.IsSupportedDocument(fn) {
				continue
			}
			if len(rawTokens) > 0 {
				haystack := strings.ToLower(fn + " " + convTitle + " " + senderName)
				matched := true
				for _, tok := range rawTokens {
					if !strings.Contains(haystack, tok) {
						matched = false
						break
					}
				}
				if !matched {
					continue
				}
			}

			resolved := e.resolveMedia(lid, meta)
			if resolved == nil || !resolved.MediaExists || strings.TrimSpace(resolved.LocalPath) == "" || resolved.IsPosterOnly {
				continue
			}
			if resolvedName := strings.TrimSpace(resolved.FileName); resolvedName != "" {
				fn = resolvedName
			}
			dedupKey := idx.summary.LID + ":" + strings.ToLower(fn)
			if _, dup := seen[dedupKey]; dup {
				continue
			}
			seen[dedupKey] = struct{}{}

			out = append(out, CachedDocumentItem{
				MsgLID:     formatID(lid),
				ConvLID:    idx.summary.LID,
				ConvTitle:  convTitle,
				SenderName: senderName,
				FileName:   fn,
				FileExt:    strings.ToLower(strings.TrimPrefix(filepath.Ext(fn), ".")),
				FileSize:   resolved.FileSize,
				SendTime:   sendTime,
				TimeText:   protobuf.FormatTimestamp(sendTime),
			})
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

// SearchArchiveMessages performs direct SQLite keyword search across messages (scoped or archive-wide).
func (e *Engine) SearchArchiveMessages(query, convLID, sender, year string, limit int) []ArchiveSearchHit {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	if limit <= 0 {
		limit = 15
	}
	if limit > 50 {
		limit = 50
	}
	var y, m int
	year = strings.TrimSpace(year)
	if len(year) >= 4 {
		y, _ = strconv.Atoi(year[:4])
	}
	if len(year) >= 7 && year[4] == '-' {
		m, _ = strconv.Atoi(year[5:7])
	}

	if strings.TrimSpace(convLID) != "" {
		win := e.GetMessageWindow(MessageWindowReq{
			ConvLID: strings.TrimSpace(convLID),
			Query:   q,
			Sender:  strings.TrimSpace(sender),
			Year:    y,
			Month:   m,
			Offset:  -1,
			Limit:   limit,
		})
		out := make([]ArchiveSearchHit, 0, len(win.Items))
		for _, it := range win.Items {
			fn := ""
			if it.Media != nil {
				fn = strings.TrimSpace(it.Media.FileName)
			}
			out = append(out, ArchiveSearchHit{
				ConvLID:    win.Conv.LID,
				ConvTitle:  win.Conv.Title,
				SenderUID:  it.SenderUID,
				SenderName: it.SenderName,
				MsgLID:     it.LID,
				TimeText:   it.TimeText,
				Snippet:    formatMessageFullText(it),
				FileName:   fn,
			})
		}
		return out
	}

	hits := e.SearchMessages(GlobalSearchReq{
		Query:  q,
		Sender: strings.TrimSpace(sender),
		Year:   y,
		Month:  m,
		Limit:  limit,
	})
	out := make([]ArchiveSearchHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, ArchiveSearchHit{
			ConvLID:    h.ConvLID,
			ConvTitle:  h.Title,
			SenderUID:  h.SenderUID,
			SenderName: h.Sender,
			MsgLID:     h.MsgLID,
			TimeText:   h.TimeText,
			Snippet:    h.Text,
		})
	}
	return out
}

// ProtectedRoots returns WeCom source directories that exports must never write into.
func (e *Engine) ProtectedRoots() []string {
	layout := e.Layout()
	if layout == nil {
		return nil
	}
	var out []string
	for _, p := range []string{layout.ContainerRoot, layout.WeComRoot, layout.ProfileDir} {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// StreamExport streams decoded messages, flat user/conversation metadata, and resolved local media
// paths directly from the active read-only mirror (live or offline).
func (e *Engine) StreamExport(
	ctx context.Context,
	filter ExportFilter,
	onMeta func(users []ExportUser, convs []ExportConversation, totalEstimate int),
	onMsg func(ExportMessage) error,
) error {
	e.mu.RLock()
	mgr := e.mgr
	st := e.state
	res := e.resolver
	e.mu.RUnlock()

	if mgr == nil {
		return errors.New("镜像管理器未初始化")
	}
	infoDB := mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return errors.New("消息库尚未就绪，请先完成解密或加载离线副本")
	}
	if st == nil {
		st = newEmptyState()
	}

	uids := make([]int64, 0, len(st.userNames))
	for uid := range st.userNames {
		if uid > 0 {
			uids = append(uids, uid)
		}
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	users := make([]ExportUser, 0, len(uids))
	for _, uid := range uids {
		users = append(users, ExportUser{
			UID:  strconv.FormatInt(uid, 10),
			Name: st.resolveUserName(uid, ""),
			Dept: e.userDeptName(st, uid),
		})
	}

	var convAllowed map[int64]bool
	var selectedKeys []convKey
	if len(filter.ConvLIDs) > 0 {
		convAllowed = make(map[int64]bool, len(filter.ConvLIDs))
		for _, id := range filter.ConvLIDs {
			convAllowed[id] = true
			if idx := st.convByLID[id]; idx != nil {
				selectedKeys = append(selectedKeys, convKey{rid: idx.rid, convType: idx.summary.ConvType})
			}
		}
		if len(selectedKeys) == 0 {
			if onMeta != nil {
				onMeta(users, nil, 0)
			}
			return nil
		}
	}

	convs := make([]ExportConversation, 0, len(st.convList))
	for _, idx := range st.convList {
		if idx == nil {
			continue
		}
		if convAllowed != nil && !convAllowed[idx.lid] {
			continue
		}
		var memberIDs []string
		if len(idx.members) > 0 {
			memberIDs = make([]string, 0, len(idx.members))
			for _, m := range idx.members {
				if m.UID > 0 {
					memberIDs = append(memberIDs, strconv.FormatInt(m.UID, 10))
				}
			}
		} else if idx.peerUID > 0 {
			memberIDs = append(memberIDs, strconv.FormatInt(idx.peerUID, 10))
			if st.selfUID > 0 && st.selfUID != idx.peerUID {
				memberIDs = append(memberIDs, strconv.FormatInt(st.selfUID, 10))
			}
		}
		mc := len(memberIDs)
		if mc == 0 && idx.summary.MemberCount > 0 {
			mc = idx.summary.MemberCount
		}
		convs = append(convs, ExportConversation{
			ConvID:      strconv.FormatInt(idx.lid, 10),
			Title:       idx.summary.Title,
			Type:        normalizeExportConvType(idx.summary.Category),
			MemberCount: mc,
			Members:     memberIDs,
		})
	}

	var whereParts []string
	var args []any
	if len(selectedKeys) > 0 && len(selectedKeys) <= 400 {
		orParts := make([]string, 0, len(selectedKeys))
		for _, ck := range selectedKeys {
			orParts = append(orParts, "(m.conv_id = ? AND m.message_type = ?)")
			args = append(args, ck.rid, ck.convType)
		}
		whereParts = append(whereParts, "("+strings.Join(orParts, " OR ")+")")
	}
	if filter.StartUnix > 0 {
		whereParts = append(whereParts, "m.send_time >= ?")
		args = append(args, filter.StartUnix)
	}
	if filter.EndUnix > 0 {
		whereParts = append(whereParts, "m.send_time <= ?")
		args = append(args, filter.EndUnix)
	}

	whereSQL := ""
	if len(whereParts) > 0 {
		whereSQL = " WHERE " + strings.Join(whereParts, " AND ")
	}

	var totalEst int
	_ = infoDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM MESSAGE m"+whereSQL, args...).Scan(&totalEst)

	if onMeta != nil {
		onMeta(users, convs, totalEst)
	}

	return e.streamDecodedMessages(ctx, infoDB, st, messageStreamOpts{
		WhereSQL:          whereSQL,
		Args:              args,
		IncludeVMFallback: true,
	}, func(row decodedMessageRow) error {
		idx := row.Conv
		if convAllowed != nil && !convAllowed[idx.lid] {
			return nil
		}
		convType := normalizeExportConvType(idx.summary.Category)
		msg := ExportMessage{
			ID:         strconv.FormatInt(row.LID, 10),
			ConvID:     strconv.FormatInt(idx.lid, 10),
			ConvTitle:  idx.summary.Title,
			ConvType:   convType,
			TS:         row.SendTime,
			Time:       protobuf.FormatTimestamp(row.SendTime),
			SenderID:   strconv.FormatInt(row.SenderUID, 10),
			SenderName: row.SenderName,
			SenderDept: e.userDeptName(st, row.SenderUID),
			IsSelf:     st.selfUID > 0 && row.SenderUID == st.selfUID,
		}
		if row.Revoked {
			msg.Type = "recall"
			msg.Text = "[已撤回消息]"
			return onMsg(msg)
		}

		dec := row.Decoded
		ec := row.ExtraContent
		txt := row.BaseText
		lid := row.LID
		contentType := row.ContentType
		if txt == "" && dec.Location != nil {
			if dec.Location.POIName != "" {
				txt = "[位置] " + dec.Location.POIName
				if dec.Location.Address != "" {
					txt += " (" + dec.Location.Address + ")"
				}
			} else if dec.Location.Address != "" {
				txt = "[位置] " + dec.Location.Address
			}
		}
		if txt == "" && dec.ContactCard != nil && dec.ContactCard.Name != "" {
			txt = "[名片] " + dec.ContactCard.Name
			if dec.ContactCard.CorpName != "" {
				txt += " · " + dec.ContactCard.CorpName
			}
		}

		seenMention := make(map[int64]bool)
		addMention := func(m protobuf.MentionInfo) {
			if m.IsAll {
				msg.Mentions = append(msg.Mentions, ExportMention{UID: "all", Name: "所有人"})
				return
			}
			if m.UID <= 0 || seenMention[m.UID] {
				return
			}
			seenMention[m.UID] = true
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = st.resolveUserName(m.UID, "")
			}
			msg.Mentions = append(msg.Mentions, ExportMention{
				UID:  strconv.FormatInt(m.UID, 10),
				Name: name,
			})
		}
		for _, m := range dec.Mentions {
			addMention(m)
		}

		if ec.Quote != nil && (strings.TrimSpace(ec.Quote.PreviewText) != "" || ec.Quote.SenderUID > 0 || ec.Quote.SenderName != "") {
			qSender := strings.TrimSpace(ec.Quote.SenderName)
			if qSender == "" && ec.Quote.SenderUID > 0 {
				qSender = st.resolveUserName(ec.Quote.SenderUID, "")
			}
			msg.Quote = &ExportQuote{
				MsgID:      strings.TrimSpace(ec.Quote.QuotedAppInfo),
				SenderName: qSender,
				Text:       strings.TrimSpace(ec.Quote.PreviewText),
			}
		}

		if dec.Card != nil && (dec.Card.Title != "" || dec.Card.URL != "" || dec.Card.WeDriveLink != "") {
			linkURL := strings.TrimSpace(dec.Card.URL)
			if linkURL == "" {
				linkURL = strings.TrimSpace(dec.Card.WeDriveLink)
			}
			msg.Link = &ExportLinkCard{
				Title: strings.TrimSpace(dec.Card.Title),
				Desc:  strings.TrimSpace(dec.Card.Desc),
				URL:   linkURL,
			}
			if txt == "" && msg.Link.Title != "" {
				txt = msg.Link.Title
			}
		}

		if dec.Forward != nil {
			msg.ForwardTitle = strings.TrimSpace(dec.Forward.Title)
			if msg.ForwardTitle == "" {
				msg.ForwardTitle = "聊天记录"
			}
			if txt == "" {
				txt = "[合并转发] " + msg.ForwardTitle
			}
			for _, fi := range dec.Forward.Items {
				fiSender := strings.TrimSpace(fi.SenderName)
				if fiSender == "" && fi.SenderUID > 0 {
					fiSender = st.resolveUserName(fi.SenderUID, "")
				}
				fiType := "text"
				fiText := ""
				if fi.Message != nil {
					fiType = mapExportMsgType(fi.ContentType, fi.Message.Kind)
					fiText = strings.TrimSpace(fi.Message.Text)
					if fiText == "" && fi.Message.Media != nil && fi.Message.Media.FileName != "" {
						fiText = "[" + fi.Message.Kind + "] " + fi.Message.Media.FileName
					} else if fiText == "" && fi.Message.Card != nil && fi.Message.Card.Title != "" {
						fiText = fi.Message.Card.Title
					}
				}
				msg.ForwardItems = append(msg.ForwardItems, ExportForwardItem{
					SenderName: fiSender,
					Time:       protobuf.FormatTimestamp(fi.SendTime),
					Type:       fiType,
					Text:       fiText,
				})
			}
		}

		for _, seg := range dec.MixedItems {
			for _, m := range seg.Mentions {
				addMention(m)
			}
			if segTxt := strings.TrimSpace(seg.Text); segTxt != "" {
				if txt != "" {
					txt += "\n"
				}
				txt += segTxt
			}
			if seg.Media != nil {
				attKind := seg.Type
				if attKind != "image" && attKind != "file" && attKind != "video" && attKind != "voice" {
					attKind = "file"
				}
				msg.Attachments = append(msg.Attachments, buildExportAttachment(lid, attKind, seg.Media, res))
			}
		}

		if dec.Media != nil {
			attKind := mediaKindFromDecoded(contentType, dec.Kind)
			msg.Attachments = append(msg.Attachments, buildExportAttachment(lid, attKind, dec.Media, res))
		}

		msg.Type = mapExportMsgType(contentType, dec.Kind)
		msg.Text = txt

		return onMsg(msg)
	})
}

func buildExportAttachment(msgLID int64, kind string, meta *protobuf.MediaMeta, res *media.Resolver) ExportAttachment {
	att := ExportAttachment{
		Kind: kind,
		Name: strings.TrimSpace(meta.FileName),
		Size: meta.Size,
		MD5:  strings.TrimSpace(meta.MD5),
	}
	if res == nil {
		return att
	}
	rm := res.ResolveMessageMedia(msgLID, meta)
	if !rm.Exists {
		return att
	}
	if kind == "voice" && strings.TrimSpace(rm.AudioWavPath) != "" {
		att.SourcePath = rm.AudioWavPath
		att.Mime = "audio/wav"
		if att.Name == "" {
			att.Name = "voice_" + strconv.FormatInt(msgLID, 10) + ".wav"
		} else if !strings.HasSuffix(strings.ToLower(att.Name), ".wav") {
			att.Name += ".wav"
		}
	} else {
		att.SourcePath = rm.LocalPath
		att.Mime = rm.MimeType
	}
	att.IsPoster = rm.IsPosterOnly
	if rm.Size > 0 {
		att.Size = rm.Size
	}
	return att
}

func normalizeExportConvType(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "dm", "single", "direct":
		return "dm"
	case "group":
		return "group"
	case "app", "bot":
		return "app"
	case "filehelper":
		return "filehelper"
	case "wedoc":
		return "wedoc"
	case "system":
		return "system"
	default:
		if category == "" {
			return "dm"
		}
		return category
	}
}

func mediaKindFromDecoded(contentType int, kind string) string {
	switch contentType {
	case protobuf.MsgImage, protobuf.MsgImageLegacy, protobuf.MsgLocalImage, protobuf.MsgExternalImage, protobuf.MsgSticker:
		return "image"
	case protobuf.MsgVoice:
		return "voice"
	case protobuf.MsgVideo:
		return "video"
	case protobuf.MsgFile, protobuf.MsgLocalFile, protobuf.MsgExternalFile, protobuf.MsgCloudFile:
		return "file"
	}
	switch kind {
	case "图片", "表情":
		return "image"
	case "语音":
		return "voice"
	case "视频":
		return "video"
	default:
		return "file"
	}
}

func mapExportMsgType(contentType int, kind string) string {
	if contentType >= protobuf.MsgSystemMin {
		return "system"
	}
	switch contentType {
	case protobuf.MsgTextLegacy, protobuf.MsgText:
		return "text"
	case protobuf.MsgImage, protobuf.MsgImageLegacy, protobuf.MsgLocalImage, protobuf.MsgExternalImage, protobuf.MsgSticker:
		return "image"
	case protobuf.MsgFile, protobuf.MsgLocalFile, protobuf.MsgExternalFile, protobuf.MsgCloudFile:
		return "file"
	case protobuf.MsgVoice:
		return "voice"
	case protobuf.MsgVideo:
		return "video"
	case protobuf.MsgMergedForward:
		return "forward"
	case protobuf.MsgGraphicMixed:
		return "mixed"
	case protobuf.MsgLink, protobuf.MsgMiniProgram, protobuf.MsgCardLegacy, protobuf.MsgCardList,
		protobuf.MsgCardRich, protobuf.MsgCardV2, protobuf.MsgWeDriveCard, protobuf.MsgWeDriveCardLegacy,
		protobuf.MsgWeDocMention, protobuf.MsgWeDocPermChange, protobuf.MsgAnnouncement, protobuf.MsgDynamicCard:
		return "link"
	case protobuf.MsgSecurityNotice:
		return "system"
	}
	switch kind {
	case "文本":
		return "text"
	case "图片", "表情":
		return "image"
	case "文件":
		return "file"
	case "语音":
		return "voice"
	case "视频":
		return "video"
	case "合并转发":
		return "forward"
	case "图文":
		return "mixed"
	case "系统":
		return "system"
	default:
		return "text"
	}
}
