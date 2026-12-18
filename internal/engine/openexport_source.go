package engine

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"

	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/openexport"
	"wememo/internal/protobuf"
)

// ProtectedRoots implements openexport.Source, returning WeCom source directories that
// exports must never write into.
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

// StreamOpenExport implements openexport.Source, streaming decoded messages, metadata, and
// resolved local media paths directly from WeMemo's active read-only mirror (live or offline).
func (e *Engine) StreamOpenExport(
	ctx context.Context,
	filter openexport.Filter,
	onMeta func(users []openexport.User, convs []openexport.Conversation, totalEstimate int),
	onMsg func(openexport.Message) error,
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

	// Build flat sorted user table.
	uids := make([]int64, 0, len(st.userNames))
	for uid := range st.userNames {
		if uid > 0 {
			uids = append(uids, uid)
		}
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	users := make([]openexport.User, 0, len(uids))
	for _, uid := range uids {
		users = append(users, openexport.User{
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

	// Build flat conversation metadata list.
	convs := make([]openexport.Conversation, 0, len(st.convList))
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
		convs = append(convs, openexport.Conversation{
			ConvID:      strconv.FormatInt(idx.lid, 10),
			Title:       idx.summary.Title,
			Type:        normalizeOpenExportConvType(idx.summary.Category),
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

	vmJoin := ""
	vmCol := "''"
	if st.hasVMContent {
		vmJoin = "LEFT JOIN VMCONTENT_content v ON v.docid = m.LID"
		vmCol = "COALESCE(v.c0content, '')"
	}

	query := `SELECT m.LID, m.conv_id, m.message_type, m.sender_id, m.content_type, m.send_time,
	                 m.flag, m.content, m.extras, m.extracontent, ` + vmCol + `
	          FROM MESSAGE m ` + vmJoin + whereSQL + `
	          ORDER BY m.send_time ASC, m.LID ASC`

	rows, err := infoDB.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		if ctx.Err() != nil {
			return ctx.Err()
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

		idx := st.convByKey[convKey{rid: convRID, convType: msgType}]
		if idx == nil {
			continue
		}
		if convAllowed != nil && !convAllowed[idx.lid] {
			continue
		}

		me := protobuf.DecodeMessageExtras(extras)
		senderName := st.resolveUserName(senderUID, me.SenderName)
		convType := normalizeOpenExportConvType(idx.summary.Category)

		msg := openexport.Message{
			ID:         strconv.FormatInt(lid, 10),
			ConvID:     strconv.FormatInt(idx.lid, 10),
			ConvTitle:  idx.summary.Title,
			ConvType:   convType,
			TS:         sendTime,
			Time:       protobuf.FormatTimestamp(sendTime),
			SenderID:   strconv.FormatInt(senderUID, 10),
			SenderName: senderName,
			SenderDept: e.userDeptName(st, senderUID),
			IsSelf:     st.selfUID > 0 && senderUID == st.selfUID,
		}

		if protobuf.IsRevoked(flag) {
			msg.Type = "recall"
			msg.Text = "[已撤回消息]"
			if err := onMsg(msg); err != nil {
				return err
			}
			continue
		}

		dec := protobuf.DecodeMessage(contentType, content, st.userNames)
		ec := protobuf.DecodeMessageExtraContentWithUsers(extraCont, st.userNames)

		txt := strings.TrimSpace(dec.Text)
		if txt == "" && dec.Kind == "文本" && vmContent != "" {
			txt = strings.TrimSpace(protobuf.StripInvisibles(vmContent))
		}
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

		// Mentions
		seenMention := make(map[int64]bool)
		addMention := func(m protobuf.MentionInfo) {
			if m.IsAll {
				msg.Mentions = append(msg.Mentions, openexport.Mention{UID: "all", Name: "所有人"})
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
			msg.Mentions = append(msg.Mentions, openexport.Mention{
				UID:  strconv.FormatInt(m.UID, 10),
				Name: name,
			})
		}
		for _, m := range dec.Mentions {
			addMention(m)
		}

		// Quote
		if ec.Quote != nil && (strings.TrimSpace(ec.Quote.PreviewText) != "" || ec.Quote.SenderUID > 0 || ec.Quote.SenderName != "") {
			qSender := strings.TrimSpace(ec.Quote.SenderName)
			if qSender == "" && ec.Quote.SenderUID > 0 {
				qSender = st.resolveUserName(ec.Quote.SenderUID, "")
			}
			msg.Quote = &openexport.Quote{
				MsgID:      strings.TrimSpace(ec.Quote.QuotedAppInfo),
				SenderName: qSender,
				Text:       strings.TrimSpace(ec.Quote.PreviewText),
			}
		}

		// Link / Card
		if dec.Card != nil && (dec.Card.Title != "" || dec.Card.URL != "" || dec.Card.WeDriveLink != "") {
			linkURL := strings.TrimSpace(dec.Card.URL)
			if linkURL == "" {
				linkURL = strings.TrimSpace(dec.Card.WeDriveLink)
			}
			msg.Link = &openexport.LinkCard{
				Title: strings.TrimSpace(dec.Card.Title),
				Desc:  strings.TrimSpace(dec.Card.Desc),
				URL:   linkURL,
			}
			if txt == "" && msg.Link.Title != "" {
				txt = msg.Link.Title
			}
		}

		// Merged forward (ct=4)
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
					fiType = mapOpenExportMsgType(fi.ContentType, fi.Message.Kind)
					fiText = strings.TrimSpace(fi.Message.Text)
					if fiText == "" && fi.Message.Media != nil && fi.Message.Media.FileName != "" {
						fiText = "[" + fi.Message.Kind + "] " + fi.Message.Media.FileName
					} else if fiText == "" && fi.Message.Card != nil && fi.Message.Card.Title != "" {
						fiText = fi.Message.Card.Title
					}
				}
				msg.ForwardItems = append(msg.ForwardItems, openexport.ForwardItem{
					SenderName: fiSender,
					Time:       protobuf.FormatTimestamp(fi.SendTime),
					Type:       fiType,
					Text:       fiText,
				})
			}
		}

		// Mixed segments (ct=123)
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
				msg.Attachments = append(msg.Attachments, buildOpenExportAttachment(lid, attKind, seg.Media, res))
			}
		}

		// Primary media attachment
		if dec.Media != nil {
			attKind := mediaKindFromDecoded(contentType, dec.Kind)
			msg.Attachments = append(msg.Attachments, buildOpenExportAttachment(lid, attKind, dec.Media, res))
		}

		msg.Type = mapOpenExportMsgType(contentType, dec.Kind)
		msg.Text = txt

		if err := onMsg(msg); err != nil {
			return err
		}
	}

	return rows.Err()
}

func buildOpenExportAttachment(msgLID int64, kind string, meta *protobuf.MediaMeta, res *media.Resolver) openexport.Attachment {
	att := openexport.Attachment{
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
	// Prefer decoded WAV for voice attachments so exported audio plays directly in browsers/players.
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

func normalizeOpenExportConvType(category string) string {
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

func mapOpenExportMsgType(contentType int, kind string) string {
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
