package engine

import (
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"errors"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"wememo/internal/mirror"
	"wememo/internal/protobuf"
)

// ListConversations returns filtered, paginated conversation summaries along with per-tab counts.
func (e *Engine) ListConversations(filter ConvFilter) ConvPage {
	st := e.snapshot()

	tab := strings.ToLower(strings.TrimSpace(filter.Tab))
	if tab == "" {
		tab = "all"
	}
	q := strings.ToLower(strings.TrimSpace(filter.Query))
	qPinyin, _ := normalizePinyinQuery(q)

	var counts ConvTabCounts
	type rankedConv struct {
		summary ConvSummary
		rank    int
	}
	ranked := make([]rankedConv, 0, len(st.convList))

	for _, idx := range st.convList {
		c := idx.summary
		active := !c.IsExited && !c.IsHidden
		if active {
			counts.All++
			switch c.Category {
			case "dm":
				counts.DM++
			case "group":
				counts.Group++
			case "app", "system", "filehelper":
				counts.App++
			case "wedoc":
				counts.WeDoc++
			}
			if c.IsSticky {
				counts.Pinned++
			}
			if c.IsMuted {
				counts.Muted++
			}
		} else {
			counts.Archived++
		}

		if !convMatchesTab(c, tab, filter.IncludeHidden) {
			continue
		}
		rank := 0
		if q != "" {
			rank = convMatchRank(c, idx, q, qPinyin)
			if rank == 0 {
				continue
			}
		}
		ranked = append(ranked, rankedConv{summary: c, rank: rank})
	}

	if q != "" && len(ranked) > 1 {
		sort.SliceStable(ranked, func(i, j int) bool {
			return ranked[i].rank < ranked[j].rank
		})
	}

	total := len(ranked)
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	if offset >= total {
		return ConvPage{
			Items:   []ConvSummary{},
			Total:   total,
			Offset:  offset,
			HasMore: false,
			Counts:  counts,
		}
	}
	end := offset + limit
	if end > total {
		end = total
	}
	pageItems := make([]ConvSummary, end-offset)
	for i := offset; i < end; i++ {
		pageItems[i-offset] = ranked[i].summary
	}

	return ConvPage{
		Items:   pageItems,
		Total:   total,
		Offset:  offset,
		HasMore: end < total,
		Counts:  counts,
	}
}

func convMatchesTab(c ConvSummary, tab string, includeHidden bool) bool {
	active := !c.IsExited && !c.IsHidden
	switch tab {
	case "", "all":
		return active || includeHidden
	case "dm":
		return (active || includeHidden) && c.Category == "dm"
	case "group":
		return (active || includeHidden) && c.Category == "group"
	case "app":
		return (active || includeHidden) && (c.Category == "app" || c.Category == "system" || c.Category == "filehelper")
	case "wedoc":
		return (active || includeHidden) && c.Category == "wedoc"
	case "pinned":
		return active && c.IsSticky
	case "muted":
		return active && c.IsMuted
	case "archived":
		return !active
	default:
		return active || includeHidden
	}
}

// convMatchRank scores how well a conversation matches a search query (0 = no match;
// lower positive numbers rank higher: exact title/pinyin > prefix > substring/remark/phone > member > preview).
func convMatchRank(c ConvSummary, idx *convIndex, qLower string, qPinyin string) int {
	titleLower := strings.ToLower(c.Title)

	// Tier 10: Exact title or full-title pinyin initial / full-pinyin match (e.g. "wxg" -> "王喜贵")
	if titleLower == qLower {
		return 10
	}
	var titlePinyinMatch pinyinMatchKind
	if qPinyin != "" && idx != nil && idx.titlePinyin != nil {
		titlePinyinMatch = idx.titlePinyin.match(qPinyin)
		if titlePinyinMatch == pinyinExact {
			return 10
		}
	}

	// Tier 20: Title prefix or title pinyin prefix match (e.g. "sjsc" -> "审计三处工作群")
	if strings.HasPrefix(titleLower, qLower) || titlePinyinMatch == pinyinPrefix {
		return 20
	}

	// Tier 30: Title substring, remark (direct/pinyin), or peer contact phone
	if strings.Contains(titleLower, qLower) || titlePinyinMatch == pinyinSubstring {
		return 30
	}
	if strings.Contains(strings.ToLower(c.PeerRemark), qLower) ||
		strings.Contains(strings.ToLower(c.PeerMobile), qLower) ||
		strings.Contains(strings.ToLower(c.PeerPhone), qLower) {
		return 30
	}
	if qPinyin != "" && idx != nil && idx.remarkPinyin != nil && idx.remarkPinyin.match(qPinyin) != pinyinNoMatch {
		return 30
	}

	// Tier 40: Group member name (direct or pinyin initial/full when query has >= 2 chars)
	if idx != nil {
		if idx.memberSearchBlob != "" && strings.Contains(idx.memberSearchBlob, qLower) {
			return 40
		}
		if len(qPinyin) >= 2 && len(idx.memberPinyins) > 0 {
			for _, mp := range idx.memberPinyins {
				if mp.match(qPinyin) != pinyinNoMatch {
					return 40
				}
			}
		}
	}

	// Tier 50: Job, WeDoc title, draft, or last message preview
	if strings.Contains(strings.ToLower(c.PeerJob), qLower) ||
		strings.Contains(strings.ToLower(c.WeDocTitle), qLower) ||
		strings.Contains(strings.ToLower(c.Draft), qLower) ||
		strings.Contains(strings.ToLower(c.LastPreview), qLower) {
		return 50
	}

	return 0
}

type rawMsgRow struct {
	lid          int64
	rid          int64
	convID       int64
	msgType      int
	senderUID    int64
	contentType  int
	sendTime     int64
	flag         int64
	content      []byte
	extras       []byte
	extraContent []byte
	vmContent    string
}

// GetMessageWindow returns a bidirectional virtual-scroll slice of messages inside one conversation.
func (e *Engine) GetMessageWindow(req MessageWindowReq) MessageWindowResp {
	st := e.snapshot()
	convLID := parseID(req.ConvLID)
	anchorLID := parseID(req.AnchorLID)
	idx := st.convByLID[convLID]
	if idx == nil {
		return MessageWindowResp{Items: []MessageItem{}, AnchorIndex: -1}
	}
	infoDB := e.mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return MessageWindowResp{Conv: idx.summary, Items: []MessageItem{}, AnchorIndex: -1}
	}

	limit := req.Limit
	if limit <= 0 {
		limit = 60
	}
	if limit > 200 {
		limit = 200
	}

	whereParts := []string{"m.conv_id = ?", "m.message_type = ?"}
	args := []any{idx.rid, idx.summary.ConvType}

	if req.Year > 0 {
		startTS, endTS, ok := beijingDateRange(req.Year, req.Month, req.Day)
		if !ok {
			return MessageWindowResp{Conv: idx.summary, Items: []MessageItem{}, AnchorIndex: -1}
		}
		whereParts = append(whereParts, "m.send_time >= ? AND m.send_time < ?")
		args = append(args, startTS, endTS)
	}

	if kindClause := sqlClauseForKind(req.Kind); kindClause != "" {
		whereParts = append(whereParts, kindClause)
	}

	if senderStr := strings.TrimSpace(req.Sender); senderStr != "" {
		var scopedUIDs []int64
		if len(idx.members) > 0 {
			scopedUIDs = make([]int64, 0, len(idx.members))
			for _, m := range idx.members {
				if m.UID > 0 {
					scopedUIDs = append(scopedUIDs, m.UID)
				}
			}
		} else if idx.summary.ConvType == 0 {
			if idx.peerUID > 0 {
				scopedUIDs = append(scopedUIDs, idx.peerUID)
			}
			if st.selfUID > 0 && st.selfUID != idx.peerUID {
				scopedUIDs = append(scopedUIDs, st.selfUID)
			}
		}
		uids := resolveSenderFilterUIDs(senderStr, st, scopedUIDs)
		if len(uids) == 0 {
			return MessageWindowResp{Conv: idx.summary, Items: []MessageItem{}, AnchorIndex: -1}
		}
		if len(uids) == 1 {
			whereParts = append(whereParts, "m.sender_id = ?")
			args = append(args, uids[0])
		} else {
			ph := make([]string, len(uids))
			for i, u := range uids {
				ph[i] = "?"
				args = append(args, u)
			}
			whereParts = append(whereParts, "m.sender_id IN ("+strings.Join(ph, ",")+")")
		}
	}

	whereSQL := strings.Join(whereParts, " AND ")
	queryStr := strings.TrimSpace(req.Query)

	vmJoin := ""
	vmCol := "''"
	if st.hasVMContent {
		vmJoin = "LEFT JOIN VMCONTENT_content v ON v.docid = m.LID"
		vmCol = "COALESCE(v.c0content, '')"
	}

	// Fast indexed path when no text query filter is active
	if queryStr == "" {
		var total int
		if err := infoDB.QueryRow(`SELECT COUNT(*) FROM MESSAGE m WHERE `+whereSQL, args...).Scan(&total); err != nil || total == 0 {
			return MessageWindowResp{Conv: idx.summary, Items: []MessageItem{}, AnchorIndex: -1}
		}

		offset := req.Offset
		anchored := false
		if anchorLID > 0 {
			var anchorTS int64
			if err := infoDB.QueryRow(
				`SELECT COALESCE(send_time, 0) FROM MESSAGE WHERE LID = ? AND conv_id = ? AND message_type = ?`,
				anchorLID, idx.rid, idx.summary.ConvType,
			).Scan(&anchorTS); err == nil {
				rankArgs := append(append([]any(nil), args...), anchorTS, anchorTS, anchorLID)
				var rank int
				if err := infoDB.QueryRow(
					`SELECT COUNT(*) FROM MESSAGE m WHERE `+whereSQL+` AND (COALESCE(m.send_time, 0) < ? OR (COALESCE(m.send_time, 0) = ? AND m.LID < ?))`,
					rankArgs...,
				).Scan(&rank); err == nil {
					offset = rank - limit/2
					anchored = true
				}
			}
		}
		if !anchored && offset < 0 {
			offset = total - limit
		}
		if anchored {
			maxOffset := total - limit
			if maxOffset < 0 {
				maxOffset = 0
			}
			if offset > maxOffset {
				offset = maxOffset
			}
		}
		if offset < 0 {
			offset = 0
		}
		if offset > total {
			offset = total
		}

		// When reading the tail half (e.g., initial latest window offset = total-limit),
		// scan MESSAGE_INDEX backwards with small OFFSET and reverse in memory — avoids
		// skipping thousands of rows + VMCONTENT_content joins (~60x faster on large groups).
		useDesc := offset > total/2
		var qArgs []any
		var sqlStr string
		if useDesc {
			end := offset + limit
			if end > total {
				end = total
			}
			descLimit := end - offset
			descOffset := total - end
			if descLimit <= 0 {
				return MessageWindowResp{
					Conv:        idx.summary,
					Items:       []MessageItem{},
					Total:       total,
					Offset:      offset,
					HasBefore:   offset > 0,
					HasAfter:    false,
					AnchorIndex: -1,
				}
			}
			qArgs = append(append([]any(nil), args...), descLimit, descOffset)
			sqlStr = `SELECT m.LID, COALESCE(m.RID,0), m.conv_id, COALESCE(m.message_type,0), COALESCE(m.sender_id,0), COALESCE(m.content_type,0), COALESCE(m.send_time,0), COALESCE(m.flag,0), m.content, m.extras, m.extracontent, ` + vmCol +
				` FROM MESSAGE m ` + vmJoin +
				` WHERE ` + whereSQL +
				` ORDER BY m.send_time DESC, m.LID DESC LIMIT ? OFFSET ?`
		} else {
			qArgs = append(append([]any(nil), args...), limit, offset)
			sqlStr = `SELECT m.LID, COALESCE(m.RID,0), m.conv_id, COALESCE(m.message_type,0), COALESCE(m.sender_id,0), COALESCE(m.content_type,0), COALESCE(m.send_time,0), COALESCE(m.flag,0), m.content, m.extras, m.extracontent, ` + vmCol +
				` FROM MESSAGE m ` + vmJoin +
				` WHERE ` + whereSQL +
				` ORDER BY m.send_time ASC, m.LID ASC LIMIT ? OFFSET ?`
		}

		rows, err := infoDB.Query(sqlStr, qArgs...)
		if err != nil {
			return MessageWindowResp{Conv: idx.summary, Items: []MessageItem{}, AnchorIndex: -1}
		}

		rawRows := make([]rawMsgRow, 0, limit)
		for rows.Next() {
			var r rawMsgRow
			if err := rows.Scan(&r.lid, &r.rid, &r.convID, &r.msgType, &r.senderUID, &r.contentType, &r.sendTime, &r.flag, &r.content, &r.extras, &r.extraContent, &r.vmContent); err != nil {
				continue
			}
			rawRows = append(rawRows, r)
		}
		_ = rows.Close()
		if useDesc && len(rawRows) > 1 {
			for i, j := 0, len(rawRows)-1; i < j; i, j = i+1, j-1 {
				rawRows[i], rawRows[j] = rawRows[j], rawRows[i]
			}
		}

		items := make([]MessageItem, 0, len(rawRows))
		anchorIndex := -1
		for _, r := range rawRows {
			item := e.hydrateMessage(infoDB, st, idx.lid, r)
			if anchorLID > 0 && r.lid == anchorLID {
				anchorIndex = len(items)
			}
			items = append(items, item)
		}

		return MessageWindowResp{
			Conv:        idx.summary,
			Items:       items,
			Total:       total,
			Offset:      offset,
			AnchorIndex: anchorIndex,
			HasBefore:   offset > 0,
			HasAfter:    offset+len(items) < total,
		}
	}

	// Text query path: scan conversation rows matching SQL filters and match against VMCONTENT + decoded text/metadata
	qLower := strings.ToLower(queryStr)
	sqlStr := `SELECT m.LID, COALESCE(m.RID,0), m.conv_id, COALESCE(m.message_type,0), COALESCE(m.sender_id,0), COALESCE(m.content_type,0), COALESCE(m.send_time,0), COALESCE(m.flag,0), m.content, m.extras, m.extracontent, ` + vmCol +
		` FROM MESSAGE m ` + vmJoin +
		` WHERE ` + whereSQL +
		` ORDER BY m.send_time ASC, m.LID ASC`

	rows, err := infoDB.Query(sqlStr, args...)
	if err != nil {
		return MessageWindowResp{Conv: idx.summary, Items: []MessageItem{}, AnchorIndex: -1}
	}

	matchedRows := make([]rawMsgRow, 0, 128)
	anchorMatchIdx := -1
	for rows.Next() {
		var r rawMsgRow
		if err := rows.Scan(&r.lid, &r.rid, &r.convID, &r.msgType, &r.senderUID, &r.contentType, &r.sendTime, &r.flag, &r.content, &r.extras, &r.extraContent, &r.vmContent); err != nil {
			continue
		}
		if !rawMessageMatchesQuery(r, qLower, st) {
			continue
		}
		if anchorLID > 0 && r.lid == anchorLID {
			anchorMatchIdx = len(matchedRows)
		}
		matchedRows = append(matchedRows, r)
	}
	_ = rows.Close()

	total := len(matchedRows)
	if total == 0 {
		return MessageWindowResp{Conv: idx.summary, Items: []MessageItem{}, AnchorIndex: -1}
	}

	offset := req.Offset
	anchored := false
	if anchorLID > 0 && anchorMatchIdx >= 0 {
		offset = anchorMatchIdx - limit/2
		anchored = true
	} else if offset < 0 {
		offset = total - limit
	}
	if anchored {
		maxOffset := total - limit
		if maxOffset < 0 {
			maxOffset = 0
		}
		if offset > maxOffset {
			offset = maxOffset
		}
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return MessageWindowResp{Conv: idx.summary, Items: []MessageItem{}, Total: total, Offset: offset, AnchorIndex: -1, HasBefore: total > 0}
	}
	end := offset + limit
	if end > total {
		end = total
	}

	items := make([]MessageItem, 0, end-offset)
	anchorIndex := -1
	for _, r := range matchedRows[offset:end] {
		item := e.hydrateMessage(infoDB, st, idx.lid, r)
		if anchorLID > 0 && r.lid == anchorLID {
			anchorIndex = len(items)
		}
		items = append(items, item)
	}

	return MessageWindowResp{
		Conv:        idx.summary,
		Items:       items,
		Total:       total,
		Offset:      offset,
		AnchorIndex: anchorIndex,
		HasBefore:   offset > 0,
		HasAfter:    end < total,
	}
}

func rawMessageMatchesQuery(r rawMsgRow, qLower string, st *engineState) bool {
	dec := protobuf.DecodeMessage(r.contentType, r.content, st.userNames)
	if protobuf.IsRevoked(r.flag) || dec.Kind == "已撤回" {
		me := protobuf.DecodeMessageExtras(r.extras)
		isSelf := st.selfUID > 0 && r.senderUID == st.selfUID
		senderName := st.resolveUserName(r.senderUID, me.SenderName)
		notice := formatRevokedNotice(isSelf, r.senderUID, senderName, dec.Text)
		return strings.Contains(strings.ToLower(notice), qLower)
	}
	if r.vmContent != "" && strings.Contains(strings.ToLower(r.vmContent), qLower) {
		return true
	}
	if dec.Text != "" && strings.Contains(strings.ToLower(dec.Text), qLower) {
		return true
	}
	if dec.Media != nil && dec.Media.FileName != "" && strings.Contains(strings.ToLower(dec.Media.FileName), qLower) {
		return true
	}
	if dec.Card != nil {
		if strings.Contains(strings.ToLower(dec.Card.Title), qLower) ||
			strings.Contains(strings.ToLower(dec.Card.Desc), qLower) ||
			strings.Contains(strings.ToLower(dec.Card.URL), qLower) {
			return true
		}
	}
	if dec.Location != nil {
		if strings.Contains(strings.ToLower(dec.Location.POIName), qLower) ||
			strings.Contains(strings.ToLower(dec.Location.Address), qLower) {
			return true
		}
	}
	if dec.ContactCard != nil && strings.Contains(strings.ToLower(dec.ContactCard.Name), qLower) {
		return true
	}
	if dec.Forward != nil && strings.Contains(strings.ToLower(dec.Forward.Title), qLower) {
		return true
	}
	return false
}

func (e *Engine) hydrateMessage(infoDB *sql.DB, st *engineState, convLID int64, r rawMsgRow) MessageItem {
	dec := protobuf.DecodeMessage(r.contentType, r.content, st.userNames)
	me := protobuf.DecodeMessageExtras(r.extras)
	ec := protobuf.DecodeMessageExtraContentWithUsers(r.extraContent, st.userNames)

	isSelf := false
	if st.selfUID > 0 {
		isSelf = r.senderUID == st.selfUID
	} else if r.senderUID > 0 && r.contentType < protobuf.MsgSystemMin {
		isSelf = !protobuf.IsIncoming(r.flag)
	}

	timeText := protobuf.FormatTimestamp(r.sendTime)
	dateKey := ""
	if len(timeText) >= 10 {
		dateKey = timeText[:10]
	}

	senderName := st.resolveUserName(r.senderUID, me.SenderName)
	if ec.WeDocActor != nil && ec.WeDocActor.Name != "" && (r.senderUID == 0 || strings.HasPrefix(senderName, "成员 ")) {
		senderName = ec.WeDocActor.Name
	}

	isRevoked := protobuf.IsRevoked(r.flag) || dec.Kind == "已撤回"
	kind := dec.Kind

	text := dec.Text
	if text == "" && kind == "文本" && r.vmContent != "" {
		text = protobuf.StripInvisibles(r.vmContent)
	}

	var systemText string
	if isRevoked {
		kind = "已撤回"
		systemText = formatRevokedNotice(isSelf, r.senderUID, senderName, dec.Text)
		text = systemText
	} else if dec.SystemEvent != nil {
		actor := r.senderUID
		if ec.InviteChain != nil && ec.InviteChain.ActorUID > 0 && dec.SystemEvent.ActorUID == 0 {
			actor = ec.InviteChain.ActorUID
		}
		systemText = protobuf.RenderSystemEvent(dec.SystemEvent, actor, st.userNames)
		if text == "" {
			text = systemText
		}
	}

	var msgMedia *MessageMedia
	if dec.Media != nil {
		msgMedia = e.resolveMedia(r.lid, dec.Media)
	}

	var mixedItems []MixedItem
	if len(dec.MixedItems) > 0 {
		mixedItems = make([]MixedItem, 0, len(dec.MixedItems))
		for _, seg := range dec.MixedItems {
			mi := MixedItem{
				Type:        seg.Type,
				ContentType: seg.ContentType,
				Text:        seg.Text,
				Mentions:    mentionItemsFromProto(seg.Mentions),
			}
			if seg.Media != nil {
				mi.Media = e.resolveMedia(r.lid, seg.Media)
			}
			mixedItems = append(mixedItems, mi)
		}
	}

	var forwardCount int
	var forwardTitle string
	if dec.Forward != nil {
		forwardTitle = dec.Forward.Title
		forwardCount = len(dec.Forward.Items)
	}

	var quote *QuoteInfo
	if ec.Quote != nil {
		qTargetLID := int64(0)
		qTargetConvLID := int64(0)
		if ec.Quote.QuotedAppInfo != "" {
			if lid, ok := st.appInfoToLID[ec.Quote.QuotedAppInfo]; ok {
				qTargetLID = lid
				qTargetConvLID = lookupConvLIDForMsg(infoDB, st, lid)
			}
		}
		if qTargetConvLID == 0 && ec.Quote.ConvID > 0 {
			if ci, ok := st.convByKey[convKey{rid: ec.Quote.ConvID, convType: ec.Quote.ConvType}]; ok {
				qTargetConvLID = ci.lid
			}
		}
		if qTargetConvLID == 0 && qTargetLID > 0 {
			qTargetConvLID = convLID
		}
		qSenderName := ec.Quote.SenderName
		if qSenderName == "" && ec.Quote.SenderUID > 0 {
			qSenderName = st.resolveUserName(ec.Quote.SenderUID, "")
		}
		quote = &QuoteInfo{
			SenderUID:     formatID(ec.Quote.SenderUID),
			SenderName:    qSenderName,
			SendTime:      ec.Quote.SendTime,
			TimeText:      protobuf.FormatTimestamp(ec.Quote.SendTime),
			Preview:       ec.Quote.PreviewText,
			PreviewKind:   ec.Quote.PreviewKind,
			TargetLID:     formatID(qTargetLID),
			TargetConvLID: formatID(qTargetConvLID),
		}
	}

	isAnnouncement := !isRevoked && (protobuf.IsAnnouncement(r.flag) || r.contentType == protobuf.MsgAnnouncement)

	contactCard := contactCardItemFromProto(dec.ContactCard)
	if contactCard != nil && dec.ContactCard != nil {
		contactCard.AvatarURL = e.resolveContactCardAvatar(st, dec.ContactCard)
	}

	return MessageItem{
		LID:              formatID(r.lid),
		RID:              formatID(r.rid),
		ConvLID:          formatID(convLID),
		SendTime:         r.sendTime,
		TimeText:         timeText,
		DateKey:          dateKey,
		SenderUID:        formatID(r.senderUID),
		SenderName:       senderName,
		SenderAvatarURL:  e.userAvatarURL(st, r.senderUID),
		SenderJob:        st.userJobs[r.senderUID],
		SenderRemark:     st.userRemarks[r.senderUID],
		SenderWorkStatus: st.userWorkStatuses[r.senderUID],
		IsSelf:           isSelf,
		ContentType:      r.contentType,
		Kind:             kind,
		Text:             text,
		Mentions:         mentionItemsFromProto(dec.Mentions),
		Media:            msgMedia,
		Card:             cardItemFromProto(dec.Card),
		ContactCard:      contactCard,
		Location:         dec.Location,
		ForwardCount:     forwardCount,
		ForwardTitle:     forwardTitle,
		MixedItems:       mixedItems,
		SystemText:       systemText,
		AIMarkdown:       ec.AIMarkdown,
		WeDocPreview:     weDocPreviewItemFromProto(ec.WeDocPreview),
		VoiceTranscript:  me.VoiceTranscript,
		Quote:            quote,
		ReadCount:        len(me.ReadUIDs),
		UnreadCount:      len(me.UnreadUIDs),
		HasMentionMe:     protobuf.HasMentionMe(r.flag),
		IsRevoked:        isRevoked,
		IsScheduled:      protobuf.IsScheduled(r.flag),
		IsAnnouncement:   isAnnouncement,
	}
}

func lookupConvLIDForMsg(infoDB *sql.DB, st *engineState, msgLID int64) int64 {
	if infoDB == nil || msgLID <= 0 {
		return 0
	}
	var cid int64
	var mt int
	if err := infoDB.QueryRow(`SELECT conv_id, COALESCE(message_type, 0) FROM MESSAGE WHERE LID = ?`, msgLID).Scan(&cid, &mt); err != nil {
		return 0
	}
	if ci, ok := st.convByKey[convKey{rid: cid, convType: mt}]; ok {
		return ci.lid
	}
	return 0
}

// GetReadReceipts decodes MESSAGE.extras for msgLID and resolves all read & unread recipients.
func (e *Engine) GetReadReceipts(msgLID string) ReadReceiptDetail {
	lid := parseID(msgLID)
	res := ReadReceiptDetail{
		MsgLID:      formatID(lid),
		ReadUsers:   []MiniUser{},
		UnreadUsers: []MiniUser{},
	}
	infoDB := e.mgr.DB(mirror.DBInfo)
	if infoDB == nil || lid <= 0 {
		return res
	}
	var extras []byte
	if err := infoDB.QueryRow(`SELECT extras FROM MESSAGE WHERE LID = ?`, lid).Scan(&extras); err != nil {
		return res
	}
	me := protobuf.DecodeMessageExtras(extras)
	st := e.snapshot()

	res.ReadCount = len(me.ReadUIDs)
	res.UnreadCount = len(me.UnreadUIDs)
	for _, uid := range me.ReadUIDs {
		res.ReadUsers = append(res.ReadUsers, e.miniUser(st, uid))
	}
	for _, uid := range me.UnreadUIDs {
		res.UnreadUsers = append(res.UnreadUsers, e.miniUser(st, uid))
	}
	return res
}

// GetConvFilterMeta returns available Beijing-time years and active senders for one conversation.
func (e *Engine) GetConvFilterMeta(convLID string) FilterMeta {
	out := FilterMeta{Years: []int{}, Senders: []SenderOption{}}
	st := e.snapshot()
	idx := st.convByLID[parseID(convLID)]
	if idx == nil {
		return out
	}
	infoDB := e.mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return out
	}

	// Distinct years in Beijing time (UTC+8 = +28800s)
	yRows, err := infoDB.Query(`
		SELECT DISTINCT CAST(strftime('%Y', send_time + 28800, 'unixepoch') AS INTEGER) AS yr
		FROM MESSAGE
		WHERE conv_id = ? AND message_type = ? AND send_time > ? AND send_time < ?
		ORDER BY yr DESC`,
		idx.rid, idx.summary.ConvType, protobuf.MinValidTimestamp, protobuf.MaxValidTimestamp,
	)
	if err == nil {
		for yRows.Next() {
			var y int
			if err := yRows.Scan(&y); err == nil && y > 1990 && y < 2100 {
				out.Years = append(out.Years, y)
			}
		}
		yRows.Close()
	}

	// Top senders inside conversation
	sRows, err := infoDB.Query(`
		SELECT sender_id, COUNT(*) AS cnt
		FROM MESSAGE
		WHERE conv_id = ? AND message_type = ? AND sender_id > 0
		GROUP BY sender_id
		ORDER BY cnt DESC, sender_id ASC
		LIMIT 100`,
		idx.rid, idx.summary.ConvType,
	)
	if err == nil {
		for sRows.Next() {
			var uid int64
			var cnt int
			if err := sRows.Scan(&uid, &cnt); err == nil {
				out.Senders = append(out.Senders, SenderOption{
					UID:   formatID(uid),
					Name:  st.resolveUserName(uid, ""),
					Count: cnt,
				})
			}
		}
		sRows.Close()
	}
	return out
}

// GetGlobalFilterMeta returns distinct years across Info.db and top active senders.
func (e *Engine) GetGlobalFilterMeta() FilterMeta {
	out := FilterMeta{Years: []int{}, Senders: []SenderOption{}}
	st := e.snapshot()
	infoDB := e.mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return out
	}

	yRows, err := infoDB.Query(`
		SELECT DISTINCT CAST(strftime('%Y', send_time + 28800, 'unixepoch') AS INTEGER) AS yr
		FROM MESSAGE
		WHERE send_time > ? AND send_time < ?
		ORDER BY yr DESC`,
		protobuf.MinValidTimestamp, protobuf.MaxValidTimestamp,
	)
	if err == nil {
		for yRows.Next() {
			var y int
			if err := yRows.Scan(&y); err == nil && y > 1990 && y < 2100 {
				out.Years = append(out.Years, y)
			}
		}
		yRows.Close()
	}

	sRows, err := infoDB.Query(`
		SELECT sender_id, COUNT(*) AS cnt
		FROM MESSAGE
		WHERE sender_id > 0
		GROUP BY sender_id
		ORDER BY cnt DESC, sender_id ASC
		LIMIT 100`)
	if err == nil {
		for sRows.Next() {
			var uid int64
			var cnt int
			if err := sRows.Scan(&uid, &cnt); err == nil {
				out.Senders = append(out.Senders, SenderOption{
					UID:   formatID(uid),
					Name:  st.resolveUserName(uid, ""),
					Count: cnt,
				})
			}
		}
		sRows.Close()
	}
	return out
}

// SearchMessages performs fast archive-wide message search leveraging VMCONTENT_content joined with MESSAGE.
func (e *Engine) SearchMessages(req GlobalSearchReq) []SearchHit {
	st := e.snapshot()
	infoDB := e.mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return []SearchHit{}
	}

	q := strings.TrimSpace(req.Query)
	senderStr := strings.TrimSpace(req.Sender)
	hasDate := req.Year > 0
	if q == "" && senderStr == "" && !hasDate {
		return []SearchHit{}
	}

	limit := req.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	tab := strings.ToLower(strings.TrimSpace(req.Tab))

	var whereParts []string
	var args []any

	if req.Year > 0 {
		startTS, endTS, ok := beijingDateRange(req.Year, req.Month, req.Day)
		if !ok {
			return []SearchHit{}
		}
		whereParts = append(whereParts, "m.send_time >= ? AND m.send_time < ?")
		args = append(args, startTS, endTS)
	}

	if senderStr != "" {
		uids := resolveSenderFilterUIDs(senderStr, st, nil)
		if len(uids) == 0 {
			return []SearchHit{}
		}
		if len(uids) == 1 {
			whereParts = append(whereParts, "m.sender_id = ?")
			args = append(args, uids[0])
		} else {
			ph := make([]string, len(uids))
			for i, u := range uids {
				ph[i] = "?"
				args = append(args, u)
			}
			whereParts = append(whereParts, "m.sender_id IN ("+strings.Join(ph, ",")+")")
		}
	}

	// Check whether VMCONTENT_content actually has rows when doing text search
	useVM := false
	if q != "" && st.hasVMContent {
		var dummy int
		if err := infoDB.QueryRow(`SELECT 1 FROM VMCONTENT_content LIMIT 1`).Scan(&dummy); err == nil {
			useVM = true
		}
	}

	hits := make([]SearchHit, 0, min(limit, 64))
	seenLID := make(map[int64]struct{}, limit)

	if useVM {
		vmWhere := append([]string{`LOWER(v.c0content) LIKE ? ESCAPE '\'`, `(COALESCE(m.flag, 0) & 32) = 0`}, whereParts...)
		vmArgs := append([]any{"%" + escapeLikePattern(strings.ToLower(q)) + "%"}, args...)
		// Fetch slightly more than limit to allow tab filtering cleanly
		fetchCap := limit * 4
		if fetchCap > 2000 {
			fetchCap = 2000
		}
		vmArgs = append(vmArgs, fetchCap)
		sqlStr := `SELECT m.LID, m.conv_id, COALESCE(m.message_type,0), COALESCE(m.sender_id,0), COALESCE(m.content_type,0), COALESCE(m.send_time,0), COALESCE(m.flag,0), m.content, m.extras, v.c0content
			FROM VMCONTENT_content v
			JOIN MESSAGE m ON m.LID = v.docid
			WHERE ` + strings.Join(vmWhere, " AND ") + `
			ORDER BY m.send_time DESC, m.LID DESC
			LIMIT ?`

		rows, err := infoDB.Query(sqlStr, vmArgs...)
		if err == nil {
			for rows.Next() {
				var lid, convID, senderUID, sendTime, flag int64
				var msgType, ct int
				var content, extras []byte
				var vmText string
				if err := rows.Scan(&lid, &convID, &msgType, &senderUID, &ct, &sendTime, &flag, &content, &extras, &vmText); err != nil {
					continue
				}
				if protobuf.IsRevoked(flag) {
					continue
				}
				ci := st.convByKey[convKey{rid: convID, convType: msgType}]
				if ci == nil {
					continue
				}
				if tab != "" && tab != "all" && !convMatchesTab(ci.summary, tab, true) {
					continue
				}
				dec := protobuf.DecodeMessage(ct, content, st.userNames)
				if dec.Kind == "已撤回" {
					continue
				}
				me := protobuf.DecodeMessageExtras(extras)
				senderName := st.resolveUserName(senderUID, me.SenderName)
				kind := dec.Kind
				snippet := dec.Text
				if snippet == "" {
					snippet = protobuf.StripInvisibles(vmText)
				}
				if snippet == "" {
					snippet = buildPreviewText(&dec, senderUID, st.userNames)
				}
				seenLID[lid] = struct{}{}
				hits = append(hits, SearchHit{
					ConvLID:   ci.summary.LID,
					MsgLID:    formatID(lid),
					Title:     ci.summary.Title,
					Category:  ci.summary.Category,
					SenderUID: formatID(senderUID),
					Sender:    senderName,
					Kind:      kind,
					Text:      truncatePreview(snippet, 160),
					SendTime:  sendTime,
					TimeText:  protobuf.FormatTimestamp(sendTime),
				})
				if len(hits) >= limit {
					break
				}
			}
			rows.Close()
		}
		if len(hits) > 0 {
			return hits
		}
	}

	// Fallback direct MESSAGE scan (handles date/sender-only searches, fixtures without VMCONTENT_content, or non-indexed filenames/cards)
	whereSQL := "1=1"
	if len(whereParts) > 0 {
		whereSQL = strings.Join(whereParts, " AND ")
	}
	scanLimit := limit * 10
	if q != "" {
		scanLimit = 25000
	}
	scanArgs := append(append([]any(nil), args...), scanLimit)
	sqlStr := `SELECT m.LID, m.conv_id, COALESCE(m.message_type,0), COALESCE(m.sender_id,0), COALESCE(m.content_type,0), COALESCE(m.send_time,0), COALESCE(m.flag,0), m.content, m.extras
		FROM MESSAGE m
		WHERE ` + whereSQL + `
		ORDER BY m.send_time DESC, m.LID DESC
		LIMIT ?`

	rows, err := infoDB.Query(sqlStr, scanArgs...)
	if err != nil {
		return hits
	}
	defer rows.Close()

	qLower := strings.ToLower(q)
	for rows.Next() {
		var lid, convID, senderUID, sendTime, flag int64
		var msgType, ct int
		var content, extras []byte
		if err := rows.Scan(&lid, &convID, &msgType, &senderUID, &ct, &sendTime, &flag, &content, &extras); err != nil {
			continue
		}
		if _, dup := seenLID[lid]; dup {
			continue
		}
		ci := st.convByKey[convKey{rid: convID, convType: msgType}]
		if ci == nil {
			continue
		}
		if tab != "" && tab != "all" && !convMatchesTab(ci.summary, tab, true) {
			continue
		}
		dec := protobuf.DecodeMessage(ct, content, st.userNames)
		me := protobuf.DecodeMessageExtras(extras)
		senderName := st.resolveUserName(senderUID, me.SenderName)
		kind := dec.Kind
		var snippet string
		if protobuf.IsRevoked(flag) || dec.Kind == "已撤回" {
			kind = "已撤回"
			snippet = formatRevokedNotice(st.selfUID > 0 && senderUID == st.selfUID, senderUID, senderName, dec.Text)
		} else {
			snippet = dec.Text
			if snippet == "" {
				snippet = buildPreviewText(&dec, senderUID, st.userNames)
			}
		}
		if qLower != "" {
			matched := strings.Contains(strings.ToLower(snippet), qLower)
			if !matched && kind != "已撤回" && dec.Media != nil && strings.Contains(strings.ToLower(dec.Media.FileName), qLower) {
				matched = true
			}
			if !matched && kind != "已撤回" && dec.Card != nil &&
				(strings.Contains(strings.ToLower(dec.Card.Title), qLower) || strings.Contains(strings.ToLower(dec.Card.Desc), qLower)) {
				matched = true
			}
			if !matched {
				continue
			}
		}
		hits = append(hits, SearchHit{
			ConvLID:   ci.summary.LID,
			MsgLID:    formatID(lid),
			Title:     ci.summary.Title,
			Category:  ci.summary.Category,
			SenderUID: formatID(senderUID),
			Sender:    senderName,
			Kind:      kind,
			Text:      truncatePreview(snippet, 160),
			SendTime:  sendTime,
			TimeText:  protobuf.FormatTimestamp(sendTime),
		})
		if len(hits) >= limit {
			break
		}
	}
	return hits
}

// GetForwardDetail decodes a ct=4 merged-forward message directly from MESSAGE,
// resolving nested sender names and embedded media URLs.
func (e *Engine) GetForwardDetail(msgLID string) (ForwardDetail, error) {
	lid := parseID(msgLID)
	if lid <= 0 {
		return ForwardDetail{}, errors.New("未找到该合并转发消息")
	}
	infoDB := e.mgr.DB(mirror.DBInfo)
	if infoDB == nil {
		return ForwardDetail{}, errors.New("消息数据库未就绪")
	}
	var convID int64
	var msgType, ct int
	var content []byte
	if err := infoDB.QueryRow(`SELECT conv_id, COALESCE(message_type,0), COALESCE(content_type,0), content FROM MESSAGE WHERE LID = ?`, lid).
		Scan(&convID, &msgType, &ct, &content); err != nil {
		return ForwardDetail{}, errors.New("未找到该合并转发消息")
	}

	st := e.snapshot()
	dec := protobuf.DecodeMessage(ct, content, st.userNames)
	if dec.Forward == nil {
		return ForwardDetail{}, errors.New("该消息不包含合并转发聊天记录")
	}

	var convLID int64
	if ci := st.convByKey[convKey{rid: convID, convType: msgType}]; ci != nil {
		convLID = ci.lid
	}

	title := dec.Forward.Title
	if title == "" {
		title = "聊天记录"
	}

	entries := e.convertForwardItems(st, dec.Forward.Items)
	groups := groupForwardEntriesByDate(entries)

	return ForwardDetail{
		MsgLID:     formatID(lid),
		ConvLID:    formatID(convLID),
		Title:      title,
		TotalCount: len(entries),
		Groups:     groups,
	}, nil
}

func (e *Engine) convertForwardItems(st *engineState, items []protobuf.ForwardItem) []ForwardEntryItem {
	out := make([]ForwardEntryItem, 0, len(items))
	for _, it := range items {
		senderName := it.SenderName
		if senderName == "" && it.SenderUID > 0 {
			senderName = st.resolveUserName(it.SenderUID, "")
		}
		var dateHeader, timeLabel string
		if it.SendTime > protobuf.MinValidTimestamp && it.SendTime < protobuf.MaxValidTimestamp {
			t := time.Unix(it.SendTime, 0).In(protobuf.BeijingTZ)
			dateHeader = t.Format("2006/01/02")
			timeLabel = t.Format("1月2日 15:04")
		}
		senderAvatarURL := e.userAvatarURL(st, it.SenderUID)
		if senderAvatarURL == "" && strings.TrimSpace(it.AvatarURL) != "" {
			key := "fwd_" + strconv.FormatInt(it.SenderUID, 10)
			if it.SenderUID <= 0 {
				sum := md5.Sum([]byte(strings.TrimSpace(it.AvatarURL)))
				key = "fwd_" + hex.EncodeToString(sum[:8])
			}
			senderAvatarURL = e.remoteIconURL(key, it.AvatarURL)
		}
		entry := ForwardEntryItem{
			SenderUID:       formatID(it.SenderUID),
			SenderName:      senderName,
			SenderAvatarURL: senderAvatarURL,
			CorpName:        it.CorpName,
			SendTime:        it.SendTime,
			TimeLabel:       timeLabel,
			DateHeader:      dateHeader,
			ContentType:     it.ContentType,
		}
		if it.Message != nil {
			entry.Kind = it.Message.Kind
			entry.Text = it.Message.Text
			entry.Card = cardItemFromProto(it.Message.Card)
			entry.ContactCard = contactCardItemFromProto(it.Message.ContactCard)
			if entry.ContactCard != nil && it.Message.ContactCard != nil {
				entry.ContactCard.AvatarURL = e.resolveContactCardAvatar(st, it.Message.ContactCard)
			}
			entry.Location = it.Message.Location
			if it.Message.Media != nil {
				entry.Media = e.resolveMedia(0, it.Message.Media)
			}
			if it.Message.Forward != nil {
				entry.ForwardTitle = it.Message.Forward.Title
				entry.ForwardCount = len(it.Message.Forward.Items)
				entry.SubItems = e.convertForwardItems(st, it.Message.Forward.Items)
			}
		}
		out = append(out, entry)
	}
	return out
}

func groupForwardEntriesByDate(entries []ForwardEntryItem) []ForwardDateGroup {
	if len(entries) == 0 {
		return []ForwardDateGroup{}
	}
	var groups []ForwardDateGroup
	for _, entry := range entries {
		if len(groups) == 0 || groups[len(groups)-1].DateHeader != entry.DateHeader {
			groups = append(groups, ForwardDateGroup{
				DateHeader: entry.DateHeader,
				Items:      []ForwardEntryItem{entry},
			})
		} else {
			last := len(groups) - 1
			groups[last].Items = append(groups[last].Items, entry)
		}
	}
	return groups
}

func (e *Engine) buildConvMembers(st *engineState, idx *convIndex) []MemberItem {
	adminSet := make(map[int64]bool, len(idx.extras.AdminUIDs))
	for _, aid := range idx.extras.AdminUIDs {
		adminSet[aid] = true
	}
	if len(idx.members) > 0 {
		type sortableMember struct {
			uid  int64
			item MemberItem
		}
		sortable := make([]sortableMember, 0, len(idx.members))
		for _, m := range idx.members {
			name := st.resolveUserName(m.UID, m.Nickname)
			sortable = append(sortable, sortableMember{
				uid: m.UID,
				item: MemberItem{
					UID:          formatID(m.UID),
					Name:         name,
					AvatarURL:    e.userAvatarURL(st, m.UID),
					Job:          st.userJobs[m.UID],
					Remark:       st.userRemarks[m.UID],
					WorkStatus:   st.userWorkStatuses[m.UID],
					DeptShort:    st.shortDeptForUser(m.UID),
					IsAdmin:      adminSet[m.UID],
					IsCreator:    idx.creatorUID > 0 && m.UID == idx.creatorUID,
					JoinTime:     m.JoinTime,
					JoinTimeText: protobuf.FormatTimestamp(m.JoinTime),
					InviterUID:   formatID(m.InviterUID),
					InviterName:  inviterDisplayName(m.InviterUID, st),
				},
			})
		}
		sort.Slice(sortable, func(i, j int) bool {
			if sortable[i].item.IsCreator != sortable[j].item.IsCreator {
				return sortable[i].item.IsCreator
			}
			if sortable[i].item.IsAdmin != sortable[j].item.IsAdmin {
				return sortable[i].item.IsAdmin
			}
			if sortable[i].item.JoinTime != sortable[j].item.JoinTime {
				return sortable[i].item.JoinTime < sortable[j].item.JoinTime
			}
			return sortable[i].uid < sortable[j].uid
		})
		out := make([]MemberItem, len(sortable))
		for i, sm := range sortable {
			out[i] = sm.item
		}
		return out
	}
	if idx.summary.ConvType == 0 && idx.peerUID > 0 {
		out := make([]MemberItem, 0, 2)
		for _, uid := range []int64{idx.peerUID, st.selfUID} {
			if uid <= 0 {
				continue
			}
			out = append(out, MemberItem{
				UID:        formatID(uid),
				Name:       st.resolveUserName(uid, ""),
				AvatarURL:  e.userAvatarURL(st, uid),
				Job:        st.userJobs[uid],
				Remark:     st.userRemarks[uid],
				WorkStatus: st.userWorkStatuses[uid],
				DeptShort:  st.shortDeptForUser(uid),
			})
		}
		return out
	}
	return []MemberItem{}
}

// GetConversationSidecar returns lightweight in-memory members and announcement for fast chat switching
// (zero SQLite queries, zero shared-media disk resolution).
func (e *Engine) GetConversationSidecar(convLID string) ConvSidecar {
	lid := parseID(convLID)
	st := e.snapshot()
	idx := st.convByLID[lid]
	if idx == nil {
		return ConvSidecar{Members: []MemberItem{}}
	}
	out := ConvSidecar{
		Members: e.buildConvMembers(st, idx),
	}
	if ann := idx.extras.Announcement; ann != nil && (ann.Text != "" || ann.PublishTime > 0) {
		out.Announcement = &AnnouncementInfo{
			Text:          ann.Text,
			PublishTime:   ann.PublishTime,
			TimeText:      protobuf.FormatTimestamp(ann.PublishTime),
			PublisherUID:  formatID(ann.PublisherUID),
			PublisherName: st.resolveUserName(ann.PublisherUID, ""),
		}
	}
	return out
}

// GetConversationInspector returns announcement, resolved pinned messages, member roster,
// shared files/images/links, and DM peer profile + shared groups.
func (e *Engine) GetConversationInspector(convLID string) (ConvInspector, error) {
	lid := parseID(convLID)
	st := e.snapshot()
	idx := st.convByLID[lid]
	if idx == nil {
		return ConvInspector{}, errors.New("未找到指定会话")
	}

	out := ConvInspector{
		Conv:           idx.summary,
		PinnedMessages: []PinnedMessageItem{},
		Members:        e.buildConvMembers(st, idx),
		SharedFiles:    []SharedMediaItem{},
		SharedImages:   []SharedMediaItem{},
		SharedLinks:    []SharedMediaItem{},
	}

	// Announcement
	if ann := idx.extras.Announcement; ann != nil && (ann.Text != "" || ann.PublishTime > 0) {
		out.Announcement = &AnnouncementInfo{
			Text:          ann.Text,
			PublishTime:   ann.PublishTime,
			TimeText:      protobuf.FormatTimestamp(ann.PublishTime),
			PublisherUID:  formatID(ann.PublisherUID),
			PublisherName: st.resolveUserName(ann.PublisherUID, ""),
		}
	}

	infoDB := e.mgr.DB(mirror.DBInfo)

	// Pinned messages resolved via MSG_APPINFO
	for _, ref := range idx.extras.PinnedMessages {
		pm := PinnedMessageItem{
			PinnerUID:   formatID(ref.PinnerUID),
			PinnerName:  st.resolveUserName(ref.PinnerUID, ""),
			PinTime:     ref.PinTime,
			PinTimeText: protobuf.FormatTimestamp(ref.PinTime),
			AppInfo:     ref.AppInfo,
		}
		if ref.AppInfo != "" {
			if targetLID, ok := st.appInfoToLID[ref.AppInfo]; ok && targetLID > 0 {
				pm.TargetLID = formatID(targetLID)
				pm.TargetConvLID = idx.summary.LID
				if infoDB != nil {
					var senderUID, sendTime, flag int64
					var ct int
					var content, extras []byte
					if err := infoDB.QueryRow(`SELECT COALESCE(sender_id,0), COALESCE(content_type,0), COALESCE(send_time,0), COALESCE(flag,0), content, extras FROM MESSAGE WHERE LID = ?`, targetLID).
						Scan(&senderUID, &ct, &sendTime, &flag, &content, &extras); err == nil {
						dec := protobuf.DecodeMessage(ct, content, st.userNames)
						me := protobuf.DecodeMessageExtras(extras)
						senderName := st.resolveUserName(senderUID, me.SenderName)
						pm.SenderUID = formatID(senderUID)
						pm.SenderName = senderName
						if protobuf.IsRevoked(flag) || dec.Kind == "已撤回" {
							pm.Kind = "已撤回"
							pm.Preview = formatRevokedNotice(st.selfUID > 0 && senderUID == st.selfUID, senderUID, senderName, dec.Text)
						} else {
							pm.Kind = dec.Kind
							pm.Preview = buildPreviewText(&dec, senderUID, st.userNames)
						}
						pm.SendTimeText = protobuf.FormatTimestamp(sendTime)
					}
				}
			}
		}
		out.PinnedMessages = append(out.PinnedMessages, pm)
	}

	// Shared files, images, and links (top 30 each)
	if infoDB != nil {
		out.SharedFiles = e.queryConvSharedMedia(infoDB, st, idx, "8, 15, 102, 221", 30)
		out.SharedImages = e.queryConvSharedMedia(infoDB, st, idx, "7, 14, 48, 101", 30)
		out.SharedLinks = e.queryConvSharedMedia(infoDB, st, idx, "13, 35, 38, 78, 120, 520, 531, 565", 30)
	}

	// DM peer profile + shared groups
	if idx.summary.ConvType == 0 && idx.peerUID > 0 {
		if prof, err := e.getUserProfileByID(idx.peerUID); err == nil {
			out.PeerProfile = &prof
			out.SharedGroups = prof.SharedGroups
		}
	}

	return out, nil
}

func inviterDisplayName(inviterUID int64, st *engineState) string {
	if inviterUID <= 0 {
		return ""
	}
	return st.resolveUserName(inviterUID, "")
}

func (e *Engine) queryConvSharedMedia(infoDB *sql.DB, st *engineState, idx *convIndex, ctInClause string, limit int) []SharedMediaItem {
	rows, err := infoDB.Query(`
		SELECT LID, COALESCE(sender_id,0), COALESCE(content_type,0), COALESCE(send_time,0), content
		FROM MESSAGE
		WHERE conv_id = ? AND message_type = ? AND content_type IN (`+ctInClause+`)
		ORDER BY send_time DESC, LID DESC
		LIMIT ?`,
		idx.rid, idx.summary.ConvType, limit,
	)
	if err != nil {
		return []SharedMediaItem{}
	}
	defer rows.Close()

	out := make([]SharedMediaItem, 0, limit)
	for rows.Next() {
		var lid, senderUID, sendTime int64
		var ct int
		var content []byte
		if err := rows.Scan(&lid, &senderUID, &ct, &sendTime, &content); err != nil {
			continue
		}
		dec := protobuf.DecodeMessage(ct, content, st.userNames)
		item := SharedMediaItem{
			MsgLID:     formatID(lid),
			ConvLID:    idx.summary.LID,
			SenderUID:  formatID(senderUID),
			SenderName: st.resolveUserName(senderUID, ""),
			SendTime:   sendTime,
			TimeText:   protobuf.FormatTimestamp(sendTime),
			Kind:       dec.Kind,
		}
		if dec.Media != nil {
			resolved := e.resolveMedia(lid, dec.Media)
			item.FileName = resolved.FileName
			item.FileSize = resolved.FileSize
			item.Ext = strings.ToLower(strings.TrimPrefix(filepath.Ext(resolved.FileName), "."))
			item.MediaURL = resolved.MediaURL
			item.LocalPath = resolved.LocalPath
			item.Exists = resolved.MediaExists
			item.MediaMime = resolved.MediaMime
			item.Width = resolved.Width
			item.Height = resolved.Height
			item.Title = resolved.FileName
		}
		if dec.Card != nil {
			if item.Title == "" {
				item.Title = dec.Card.Title
			}
			item.Desc = dec.Card.Desc
			item.URL = dec.Card.URL
			if item.URL == "" {
				item.URL = dec.Card.WeDriveLink
			}
		}
		out = append(out, item)
	}
	return out
}

func sqlClauseForKind(kind string) string {
	switch strings.TrimSpace(kind) {
	case "", "全部":
		return ""
	case "图片":
		return "m.content_type IN (7, 14, 48, 101, 123)"
	case "文件":
		return "m.content_type IN (8, 15, 102, 221)"
	case "语音":
		return "m.content_type = 16"
	case "视频":
		return "m.content_type = 17"
	case "链接":
		return "m.content_type IN (13, 31, 35, 38, 78, 120, 520, 526, 531, 565, 573)"
	case "合并转发":
		return "m.content_type = 4"
	case "群公告":
		return "(m.content_type = 570 OR (COALESCE(m.flag, 0) & 65536) != 0)"
	case "@我":
		return "(COALESCE(m.flag, 0) & 8) != 0"
	default:
		return ""
	}
}

func beijingDateRange(year, month, day int) (startTS, endTS int64, ok bool) {
	if year <= 0 {
		return 0, 0, false
	}
	if month == 0 {
		s := time.Date(year, time.January, 1, 0, 0, 0, 0, protobuf.BeijingTZ)
		e := time.Date(year+1, time.January, 1, 0, 0, 0, 0, protobuf.BeijingTZ)
		return s.Unix(), e.Unix(), true
	}
	if month < 1 || month > 12 {
		return 0, 0, false
	}
	if day == 0 {
		s := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, protobuf.BeijingTZ)
		e := s.AddDate(0, 1, 0)
		return s.Unix(), e.Unix(), true
	}
	if day < 1 || day > 31 {
		return 0, 0, false
	}
	s := time.Date(year, time.Month(month), day, 0, 0, 0, 0, protobuf.BeijingTZ)
	if s.Year() != year || int(s.Month()) != month || s.Day() != day {
		return 0, 0, false
	}
	e := s.AddDate(0, 0, 1)
	return s.Unix(), e.Unix(), true
}

func resolveSenderFilterUIDs(sender string, st *engineState, scopedUIDs []int64) []int64 {
	if uid, err := strconv.ParseInt(sender, 10, 64); err == nil && uid > 0 {
		return []int64{uid}
	}
	lower := strings.ToLower(sender)
	var out []int64
	seen := make(map[int64]struct{})

	// 1. Check conversation-scoped members first so large global directories never crowd them out.
	for _, uid := range scopedUIDs {
		if uid <= 0 {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		if strings.Contains(strings.ToLower(st.userNames[uid]), lower) ||
			strings.Contains(strings.ToLower(st.userRemarks[uid]), lower) {
			seen[uid] = struct{}{}
			out = append(out, uid)
			if len(out) >= 200 {
				return out
			}
		}
	}

	// 2. Fall back to global user directory (covers departed group members and global search).
	for uid, name := range st.userNames {
		if _, dup := seen[uid]; dup {
			continue
		}
		if strings.Contains(strings.ToLower(name), lower) {
			seen[uid] = struct{}{}
			out = append(out, uid)
			if len(out) >= 200 {
				return out
			}
		}
	}
	for uid, remark := range st.userRemarks {
		if _, dup := seen[uid]; dup {
			continue
		}
		if strings.Contains(strings.ToLower(remark), lower) {
			seen[uid] = struct{}{}
			out = append(out, uid)
			if len(out) >= 200 {
				return out
			}
		}
	}
	return out
}
