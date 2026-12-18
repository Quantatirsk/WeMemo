package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"wememo/internal/kg"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/protobuf"
)

const kgMediaContentTypesSQL = "7, 8, 14, 15, 16, 17, 48, 101, 102, 123, 221"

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
				members = append(members, kg.SourceConvMember{
					ConvLID: conv.lid,
					UID:     m.UID,
					Name:    st.resolveUserName(m.UID, ""),
					Dept:    e.userDeptName(st, m.UID),
				})
			}
		} else if conv.peerUID > 0 {
			members = append(members, kg.SourceConvMember{
				ConvLID: conv.lid,
				UID:     conv.peerUID,
				Name:    st.resolveUserName(conv.peerUID, ""),
				Dept:    e.userDeptName(st, conv.peerUID),
			})
			if st.selfUID > 0 && st.selfUID != conv.peerUID {
				members = append(members, kg.SourceConvMember{
					ConvLID: conv.lid,
					UID:     st.selfUID,
					Name:    st.resolveUserName(st.selfUID, ""),
					Dept:    e.userDeptName(st, st.selfUID),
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
	if txt == "" && dec.Forward != nil && dec.Forward.Title != "" {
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

	sm := kg.SourceMessage{
		LID:          lid,
		ConvLID:      idx.lid,
		ConvTitle:    idx.summary.Title,
		ConvCategory: idx.summary.Category,
		SenderUID:    senderUID,
		SenderName:   st.resolveUserName(senderUID, me.SenderName),
		SenderDept:   e.userDeptName(st, senderUID),
		Kind:         dec.Kind,
		SendTime:     sendTime,
		Text:         txt,
		MentionUIDs:  mentionUIDs,
		ReplyToUID:   replyUID,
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

// MediaCacheFingerprint refreshes the live local media index and returns a lightweight digest
// combining Cache/chat file counts/sizes/mtimes with FileMapping/StorageIndex mirror timestamps.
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

func (e *Engine) userDeptName(st *engineState, uid int64) string {
	if st == nil || uid <= 0 {
		return ""
	}
	deptRID := st.userPrimaryDept[uid]
	if deptRID <= 0 {
		return ""
	}
	if d, ok := st.deptByRID[deptRID]; ok {
		return d.Name
	}
	return ""
}
