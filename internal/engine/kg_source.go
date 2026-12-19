package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"wememo/internal/kg"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/protobuf"
)

const kgMediaContentTypesSQL = "7, 8, 14, 15, 16, 17, 48, 101, 102, 123, 221"

var kgBotTitleKeywords = []string{
	"提醒", "小助手", "通知", "移动oa", "新版oa", "健康上报", "企业邮箱", "待办", "智能客服", "微盘", "文件传输助手", "微信团队",
}

func isBotConvTitle(title string) bool {
	lower := strings.ToLower(strings.TrimSpace(title))
	if lower == "" {
		return false
	}
	for _, kw := range kgBotTitleKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// resolveDeptHierarchy returns (level, l2Name, fullPath) for deptRID inside st.deptByRID.
// Level 1 is the enterprise root; Level 2 is the primary business unit / HQ division.
func (e *Engine) resolveDeptHierarchy(st *engineState, deptRID int64) (level int, l2Name, path string) {
	if st == nil || deptRID <= 0 {
		return 0, "", ""
	}
	var chain []deptRecord
	visited := make(map[int64]struct{}, 12)
	cur := deptRID
	for cur > 0 {
		if _, loop := visited[cur]; loop {
			break
		}
		visited[cur] = struct{}{}
		rec, ok := st.deptByRID[cur]
		if !ok {
			break
		}
		chain = append(chain, rec)
		if rec.ParentRID <= 0 || rec.ParentRID == cur {
			break
		}
		cur = rec.ParentRID
	}
	if len(chain) == 0 {
		return 0, "", ""
	}
	// Reverse to root -> leaf order.
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	names := make([]string, 0, len(chain))
	for _, rec := range chain {
		if rec.Name != "" {
			names = append(names, rec.Name)
		}
	}
	level = len(chain)
	path = strings.Join(names, " / ")
	switch {
	case len(names) >= 2:
		l2Name = names[1]
	case len(names) == 1:
		l2Name = names[0]
	}
	return level, l2Name, path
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
	if rec, ok := st.deptByRID[deptID]; ok {
		deptName = rec.Name
	}
	_, l2Dept, _ = e.resolveDeptHierarchy(st, deptID)
	if l2Dept == "" {
		l2Dept = deptName
	}
	return deptID, deptName, l2Dept, job
}

func (e *Engine) userDeptName(st *engineState, uid int64) string {
	_, deptName, _, _ := e.userOrgProfile(st, uid)
	return deptName
}

// ExportKGMetadata implements kg.DataSource, exporting the referenced organizational tree,
// enriched person profiles (L2 dept + job), conversation hygiene flags (bot / broadcast / self ratio),
// and favorited message LIDs from Collection.db.
func (e *Engine) ExportKGMetadata(ctx context.Context) (kg.SourceMetadata, error) {
	e.mu.RLock()
	mgr := e.mgr
	st := e.state
	e.mu.RUnlock()

	if st == nil {
		st = newEmptyState()
	}
	meta := kg.SourceMetadata{
		SelfUID:          st.selfUID,
		FavoritedMsgLIDs: make(map[int64]int64),
	}
	if mgr == nil {
		return meta, nil
	}
	infoDB := mgr.DB(mirror.DBInfo)

	// 1. Per-conversation total vs self message counts from Info.db for accurate bot/broadcast classification.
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

	// 2. Collect all conversations + referenced UIDs.
	referencedUIDs := make(map[int64]struct{}, 2048)
	if st.selfUID > 0 {
		referencedUIDs[st.selfUID] = struct{}{}
	}
	meta.Conversations = make([]kg.SourceConversation, 0, len(st.convList))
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
		isBot := cat == "app" || cat == "system" || cat == "filehelper" || cat == "wedoc" || isBotConvTitle(title)
		if cat == "dm" && !isBot && cs.self == 0 && cs.other >= 10 {
			// Detect one-way automated notification DMs (e.g. 三峡行云提醒 misclassified as dm with no dept).
			peerDept := ""
			if conv.peerUID > 0 {
				if did := st.userPrimaryDept[conv.peerUID]; did > 0 {
					peerDept = st.deptByRID[did].Name
				}
			}
			if peerDept == "" {
				isBot = true
			}
		}
		isBroadcast := false
		if cat == "group" && !isBot {
			if (cs.total >= 20 && cs.self == 0) || (conv.summary.MemberCount >= 40 && selfRatio < 0.02) {
				isBroadcast = true
			}
		}
		meta.Conversations = append(meta.Conversations, kg.SourceConversation{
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

	// Include active message senders from Info.db so external/former group speakers also get org profiles.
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

	// 3. Build ancestor-closed Department tree for referenced persons + enriched Person records.
	deptSeen := make(map[int64]struct{}, 1024)
	meta.Persons = make([]kg.SourcePerson, 0, len(referencedUIDs))
	for uid := range referencedUIDs {
		deptID, deptName, l2Dept, job := e.userOrgProfile(st, uid)
		meta.Persons = append(meta.Persons, kg.SourcePerson{
			UID:    uid,
			Name:   st.resolveUserName(uid, ""),
			DeptID: deptID,
			Dept:   deptName,
			L2Dept: l2Dept,
			Job:    job,
		})
		// Walk ancestors to root so PARENT_OF chains are complete.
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

	meta.Departments = make([]kg.SourceDepartment, 0, len(deptSeen))
	for deptID := range deptSeen {
		rec := st.deptByRID[deptID]
		lvl, l2Name, path := e.resolveDeptHierarchy(st, deptID)
		meta.Departments = append(meta.Departments, kg.SourceDepartment{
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

	// 4. Resolve favorited message LIDs from Collection.db via MSG_APPINFO.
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

// LookupReplyLatency implements kg.DataSource, computing on-demand median DM reply turnaround
// (in seconds, capped at 24h turn gaps) directly from mirrored Info.db in <10ms.
// When minTS > 0 or maxTS > 0, restricts messages to [minTS, maxTS).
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

// ExportKGDelta implements kg.DataSource, reading incremental chat messages, conversation members,
// mentions, quote replies, and resolved local media paths directly from WeMemo's read-only mirrors.
func (e *Engine) ExportKGDelta(ctx context.Context, afterLID int64) ([]kg.SourceMessage, []kg.SourceConvMember, error) {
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

	// Collect conversation members from warm in-memory state (no extra SQL needed).
	members := make([]kg.SourceConvMember, 0, 512)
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
				members = append(members, kg.SourceConvMember{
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
			members = append(members, kg.SourceConvMember{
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
				members = append(members, kg.SourceConvMember{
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

	vmJoin := ""
	vmCol := "''"
	if st.hasVMContent {
		vmJoin = "LEFT JOIN VMCONTENT_content v ON v.docid = m.LID"
		vmCol = "COALESCE(v.c0content, '')"
	}

	whereParts := []string{"m.content_type < 1000"}
	var args []any
	if afterLID > 0 {
		whereParts = append(whereParts, "m.LID > ?")
		args = append(args, afterLID)
	}

	query := `SELECT m.LID, m.conv_id, m.message_type, m.sender_id, m.content_type, m.send_time,
	                 m.flag, m.content, m.extras, m.extracontent, ` + vmCol + `
	          FROM MESSAGE m ` + vmJoin + `
	          WHERE ` + strings.Join(whereParts, " AND ") + `
	          ORDER BY m.send_time ASC, m.LID ASC`

	rows, err := infoDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	out := make([]kg.SourceMessage, 0, 1024)
	for rows.Next() {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		var (
			lid         int64
			convRID     int64
			msgType     int
			senderUID   int64
			contentType int
			sendTime    int64
			flag        int64
			content     []byte
			extras      []byte
			extraCont   []byte
			vmContent   string
		)
		if err := rows.Scan(&lid, &convRID, &msgType, &senderUID, &contentType, &sendTime, &flag, &content, &extras, &extraCont, &vmContent); err != nil {
			continue
		}
		if protobuf.IsRevoked(flag) {
			continue
		}

		idx := st.convByKey[convKey{rid: convRID, convType: msgType}]
		if idx == nil {
			continue
		}

		sm := e.buildKGSourceMessage(st, res, idx, lid, senderUID, contentType, sendTime, content, extras, extraCont, vmContent)
		out = append(out, sm)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	return out, members, nil
}

func (e *Engine) buildKGSourceMessage(
	st *engineState,
	res *media.Resolver,
	idx *convIndex,
	lid, senderUID int64,
	contentType int,
	sendTime int64,
	content, extras, extraCont []byte,
	vmContent string,
) kg.SourceMessage {
	dec := protobuf.DecodeMessage(contentType, content, st.userNames)
	me := protobuf.DecodeMessageExtras(extras)
	ec := protobuf.DecodeMessageExtraContentWithUsers(extraCont, st.userNames)

	txt := strings.TrimSpace(dec.Text)
	if txt == "" && dec.Kind == "文本" && vmContent != "" {
		txt = strings.TrimSpace(protobuf.StripInvisibles(vmContent))
	}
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

	deptID, deptName, l2Dept, job := e.userOrgProfile(st, senderUID)

	sm := kg.SourceMessage{
		LID:          lid,
		ConvLID:      idx.lid,
		ConvTitle:    idx.summary.Title,
		ConvCategory: idx.summary.Category,
		SenderUID:    senderUID,
		SenderName:   st.resolveUserName(senderUID, me.SenderName),
		SenderDeptID: deptID,
		SenderDept:   deptName,
		SenderL2Dept: l2Dept,
		SenderJob:    job,
		Kind:         dec.Kind,
		SendTime:     sendTime,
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
			rm := res.ResolveMessageMedia(lid, mediaMeta)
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

// ExportCachedMediaAssets implements kg.DataSource, scanning media-bearing historical messages
// up to upToLID (excluding knownCachedLIDs) and returning only items that now resolve on disk.
func (e *Engine) ExportCachedMediaAssets(ctx context.Context, upToLID int64, knownCachedLIDs map[int64]struct{}) ([]kg.SourceMessage, error) {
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

	query := `SELECT m.LID, m.conv_id, m.message_type, m.sender_id, m.content_type, m.send_time,
	                 m.flag, m.content, m.extras, m.extracontent
	          FROM MESSAGE m
	          WHERE m.LID <= ? AND m.content_type IN (` + kgMediaContentTypesSQL + `)
	          ORDER BY m.send_time DESC, m.LID DESC`
	rows, err := infoDB.QueryContext(ctx, query, upToLID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []kg.SourceMessage
	for rows.Next() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var (
			lid         int64
			convRID     int64
			msgType     int
			senderUID   int64
			contentType int
			sendTime    int64
			flag        int64
			content     []byte
			extras      []byte
			extraCont   []byte
		)
		if err := rows.Scan(&lid, &convRID, &msgType, &senderUID, &contentType, &sendTime, &flag, &content, &extras, &extraCont); err != nil {
			continue
		}
		if _, already := knownCachedLIDs[lid]; already {
			continue
		}
		if protobuf.IsRevoked(flag) {
			continue
		}
		idx := st.convByKey[convKey{rid: convRID, convType: msgType}]
		if idx == nil {
			continue
		}
		sm := e.buildKGSourceMessage(st, res, idx, lid, senderUID, contentType, sendTime, content, extras, extraCont, "")
		hasLocal := (sm.MediaPath != "" && !sm.IsPosterOnly) || sm.AudioWavPath != ""
		if !hasLocal {
			continue
		}
		out = append(out, sm)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ResolveMediaURL implements kg.DataSource, returning a tokenized loopback MediaServer URL for a local media file.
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

// LookupSnippet implements kg.DataSource, hydrating conversation title, sender, snippet, and timestamp from Info.db.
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
