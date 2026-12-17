package engine

import (
	"errors"
	"strings"

	"wememo/internal/mirror"
	"wememo/internal/protobuf"
)

// ListFavorites reads Collection.db tb_favorite ordered by fav_time DESC,
// decodes embedded snapshots, resolves media URLs, and links each item back to its original chat message.
func (e *Engine) ListFavorites(filterType string, query string) []FavoriteItem {
	colDB := e.mgr.DB(mirror.DBCollection)
	if colDB == nil || !tableExists(colDB, "tb_favorite") {
		return []FavoriteItem{}
	}
	infoDB := e.mgr.DB(mirror.DBInfo)
	st := e.snapshot()

	rows, err := colDB.Query(`
		SELECT local_id, COALESCE(conv_id, 0), appinfo, COALESCE(fav_time, 0), COALESCE(filter_type, 0), COALESCE(size, 0), data
		FROM tb_favorite
		ORDER BY fav_time DESC, local_id DESC`)
	if err != nil {
		return []FavoriteItem{}
	}
	defer rows.Close()

	ftFilter := strings.ToLower(strings.TrimSpace(filterType))
	qLower := strings.ToLower(strings.TrimSpace(query))

	out := make([]FavoriteItem, 0, 64)
	for rows.Next() {
		var localID, convID, favTime, fType, size int64
		var colAppInfo []byte
		var blob []byte
		if err := rows.Scan(&localID, &convID, &colAppInfo, &favTime, &fType, &size, &blob); err != nil {
			continue
		}

		dec := protobuf.DecodeFavoriteBlobWithUsers(blob, st.userNames)
		if favTime == 0 && dec.FavTime > 0 {
			favTime = dec.FavTime
		}
		if convID == 0 && dec.ConvID > 0 {
			convID = dec.ConvID
		}

		// Resolve jump target message LID & conversation LID via MSG_APPINFO
		var targetMsgLID, targetConvLID int64
		for _, appKey := range []string{decodeAppInfoBytesFast(colAppInfo), dec.AppInfo} {
			if appKey == "" {
				continue
			}
			if lid, ok := st.appInfoToLID[appKey]; ok && lid > 0 {
				targetMsgLID = lid
				targetConvLID = lookupConvLIDForMsg(infoDB, st, lid)
				break
			}
		}
		if targetConvLID == 0 && convID > 0 {
			for _, ct := range []int{0, 1, 6, 103} {
				if ci, ok := st.convByKey[convKey{rid: convID, convType: ct}]; ok {
					targetConvLID = ci.lid
					break
				}
			}
		}

		convName := dec.ConvName
		if convName == "" && targetConvLID > 0 {
			if ci := st.convByLID[targetConvLID]; ci != nil {
				convName = ci.summary.Title
			}
		}
		senderName := dec.SenderName
		if senderName == "" && dec.SenderUID > 0 {
			senderName = st.resolveUserName(dec.SenderUID, "")
		}

		kind := "文本"
		title := ""
		text := dec.Preview
		forwardCount := 0
		var favMedia *MessageMedia
		var favCard *CardItem
		var favLoc *protobuf.LocationMeta

		if dec.EmbeddedMsg != nil {
			if dec.EmbeddedMsg.Kind != "" {
				kind = dec.EmbeddedMsg.Kind
			}
			if dec.EmbeddedMsg.Text != "" {
				text = dec.EmbeddedMsg.Text
			}
			if dec.EmbeddedMsg.Media != nil {
				favMedia = e.resolveMedia(targetMsgLID, dec.EmbeddedMsg.Media)
				if favMedia != nil && title == "" {
					title = favMedia.FileName
				}
				if size == 0 && favMedia != nil {
					size = favMedia.FileSize
				}
			}
			if dec.EmbeddedMsg.Card != nil {
				favCard = cardItemFromProto(dec.EmbeddedMsg.Card)
				if title == "" && favCard != nil {
					title = favCard.Title
				}
			}
			if dec.EmbeddedMsg.Location != nil {
				favLoc = dec.EmbeddedMsg.Location
				if title == "" {
					title = favLoc.POIName
					if title == "" {
						title = favLoc.Address
					}
				}
			}
			if dec.EmbeddedMsg.Forward != nil {
				forwardCount = len(dec.EmbeddedMsg.Forward.Items)
				if title == "" {
					title = dec.EmbeddedMsg.Forward.Title
				}
			}
		}

		cat := classifyFavoriteCategory(kind, fType)
		if ftFilter != "" && ftFilter != "all" && cat != ftFilter {
			continue
		}
		if qLower != "" {
			if !strings.Contains(strings.ToLower(title), qLower) &&
				!strings.Contains(strings.ToLower(text), qLower) &&
				!strings.Contains(strings.ToLower(senderName), qLower) &&
				!strings.Contains(strings.ToLower(convName), qLower) {
				continue
			}
		}

		out = append(out, FavoriteItem{
			LocalID:       formatID(localID),
			FilterType:    fType,
			Category:      cat,
			FavTime:       favTime,
			FavTimeText:   protobuf.FormatTimestamp(favTime),
			SenderUID:     formatID(dec.SenderUID),
			SenderName:    senderName,
			ConvID:        formatID(convID),
			ConvName:      convName,
			Kind:          kind,
			Title:         title,
			Text:          text,
			ForwardCount:  forwardCount,
			Media:         favMedia,
			Card:          favCard,
			Location:      favLoc,
			TargetConvLID: formatID(targetConvLID),
			TargetMsgLID:  formatID(targetMsgLID),
			Size:          size,
		})
	}
	return out
}

// GetFavoriteForwardDetail decodes a merged-forward chat record directly from Collection.db
// tb_favorite.data (falling back to Info.db if the favorite only holds a message link).
func (e *Engine) GetFavoriteForwardDetail(localID string) (ForwardDetail, error) {
	lid := parseID(localID)
	if lid <= 0 {
		return ForwardDetail{}, errors.New("无效的收藏记录 ID")
	}
	colDB := e.mgr.DB(mirror.DBCollection)
	if colDB == nil || !tableExists(colDB, "tb_favorite") {
		return ForwardDetail{}, errors.New("收藏数据库未就绪")
	}
	infoDB := e.mgr.DB(mirror.DBInfo)
	st := e.snapshot()

	var convID int64
	var colAppInfo []byte
	var blob []byte
	if err := colDB.QueryRow(`SELECT COALESCE(conv_id, 0), appinfo, data FROM tb_favorite WHERE local_id = ?`, lid).
		Scan(&convID, &colAppInfo, &blob); err != nil {
		return ForwardDetail{}, errors.New("未找到该收藏聊天记录")
	}

	dec := protobuf.DecodeFavoriteBlobWithUsers(blob, st.userNames)
	if convID == 0 && dec.ConvID > 0 {
		convID = dec.ConvID
	}

	var targetMsgLID, targetConvLID int64
	for _, appKey := range []string{decodeAppInfoBytesFast(colAppInfo), dec.AppInfo} {
		if appKey == "" {
			continue
		}
		if mlid, ok := st.appInfoToLID[appKey]; ok && mlid > 0 {
			targetMsgLID = mlid
			targetConvLID = lookupConvLIDForMsg(infoDB, st, mlid)
			break
		}
	}
	if targetConvLID == 0 && convID > 0 {
		for _, ct := range []int{0, 1, 6, 103} {
			if ci, ok := st.convByKey[convKey{rid: convID, convType: ct}]; ok {
				targetConvLID = ci.lid
				break
			}
		}
	}

	if dec.EmbeddedMsg == nil || dec.EmbeddedMsg.Forward == nil {
		if targetMsgLID > 0 {
			return e.GetForwardDetail(formatID(targetMsgLID))
		}
		return ForwardDetail{}, errors.New("该收藏项不包含合并转发聊天记录")
	}

	title := dec.EmbeddedMsg.Forward.Title
	if title == "" {
		title = dec.ConvName
	}
	if title == "" {
		title = "聊天记录"
	}

	entries := e.convertForwardItems(st, dec.EmbeddedMsg.Forward.Items)
	groups := groupForwardEntriesByDate(entries)

	return ForwardDetail{
		MsgLID:     formatID(targetMsgLID),
		ConvLID:    formatID(targetConvLID),
		Title:      title,
		TotalCount: len(entries),
		Groups:     groups,
	}, nil
}

func classifyFavoriteCategory(kind string, filterType int64) string {
	switch kind {
	case "文本":
		return "text"
	case "图片", "表情":
		return "image"
	case "文件":
		return "file"
	case "链接", "应用卡片", "小程序", "文档":
		return "link"
	case "语音":
		return "voice"
	case "视频":
		return "video"
	case "合并转发":
		return "forward"
	case "位置":
		return "location"
	}
	switch filterType {
	case 1:
		return "text"
	case 2:
		return "image"
	case 4:
		return "file"
	case 16:
		return "voice"
	case 32:
		return "video"
	case 128, 256:
		return "link"
	case 512:
		return "forward"
	default:
		return "other"
	}
}
