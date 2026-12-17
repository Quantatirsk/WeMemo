package protobuf

// DecodedFavorite holds decoded fields from Collection.db tb_favorite.data.
type DecodedFavorite struct {
	SenderUID   int64           `json:"senderUid,omitempty"`
	ConvID      int64           `json:"convId,omitempty"`
	FavTime     int64           `json:"favTime,omitempty"`
	ItemType    int64           `json:"itemType,omitempty"`
	OrigMsgRID  int64           `json:"origMsgRid,omitempty"`
	FilterType  int64           `json:"filterType,omitempty"`
	AppInfo     string          `json:"appInfo,omitempty"`
	SenderName  string          `json:"senderName,omitempty"`
	ConvName    string          `json:"convName,omitempty"`
	Preview     string          `json:"preview,omitempty"`
	EmbeddedMsg *DecodedMessage `json:"embeddedMsg,omitempty"`
}

// DecodeFavoriteBlob decodes a Collection.db tb_favorite.data blob.
func DecodeFavoriteBlob(blob []byte) DecodedFavorite {
	return DecodeFavoriteBlobWithUsers(blob, nil)
}

// DecodeFavoriteBlobWithUsers decodes a Collection.db tb_favorite.data blob with optional user names.
func DecodeFavoriteBlobWithUsers(blob []byte, users map[int64]string) DecodedFavorite {
	var out DecodedFavorite
	m := FieldMap(blob)
	if len(m) == 0 {
		return out
	}

	if v, ok := FirstVarint(m, 1); ok {
		out.SenderUID = int64(v)
	}
	if v, ok := FirstVarint(m, 2); ok {
		out.ConvID = int64(v)
	}
	if v, ok := FirstVarint(m, 3); ok {
		out.FavTime = int64(v)
	}
	if v, ok := FirstVarint(m, 5); ok {
		out.ItemType = int64(v)
	}
	if v, ok := FirstVarint(m, 7); ok {
		out.OrigMsgRID = int64(v)
	}
	if v, ok := FirstVarint(m, 8); ok {
		out.FilterType = int64(v)
	}

	// #6.#1: embedded full Message protobuf snapshot
	if wrapBytes := FirstBytes(m, 6); len(wrapBytes) > 0 {
		wm := FieldMap(wrapBytes)
		msgBytes := FirstBytes(wm, 1)
		if len(msgBytes) > 0 {
			snap := DecodeMessageSnapshot(msgBytes, users)
			if snap != nil {
				out.AppInfo = snap.AppInfo
				out.EmbeddedMsg = snap.Decoded
				if out.SenderUID == 0 && snap.SenderUID != 0 {
					out.SenderUID = snap.SenderUID
				}
				if out.ConvID == 0 && snap.ConvID != 0 {
					out.ConvID = snap.ConvID
				}
				if out.SenderName == "" && snap.Extras.SenderName != "" {
					out.SenderName = snap.Extras.SenderName
				}
			}
		}
	}

	// #9: source summary (#1: {uid, sender_name}, #2: {rid, conv_name}, #3: preview)
	if sumBytes := FirstBytes(m, 9); len(sumBytes) > 0 {
		sm := FieldMap(sumBytes)
		if uBytes := FirstBytes(sm, 1); len(uBytes) > 0 {
			if um := FieldMap(uBytes); len(um) > 0 {
				if uid, ok := FirstVarint(um, 1); ok && out.SenderUID == 0 {
					out.SenderUID = int64(uid)
				}
				if name := StripInvisibles(FirstString(um, 2)); name != "" {
					out.SenderName = name
				}
			}
			if out.SenderName == "" {
				out.SenderName = StripInvisibles(DecodeUTF8(uBytes))
			}
		}
		if cBytes := FirstBytes(sm, 2); len(cBytes) > 0 {
			if cm := FieldMap(cBytes); len(cm) > 0 {
				if cid, ok := FirstVarint(cm, 1); ok && out.ConvID == 0 {
					out.ConvID = int64(cid)
				}
				if cname := StripInvisibles(FirstString(cm, 2)); cname != "" {
					out.ConvName = cname
				}
			}
			if out.ConvName == "" {
				out.ConvName = StripInvisibles(DecodeUTF8(cBytes))
			}
		}
		out.Preview = StripInvisibles(FirstString(sm, 3))
	}

	if out.SenderName == "" && out.SenderUID != 0 && users != nil {
		out.SenderName = StripInvisibles(users[out.SenderUID])
	}
	if out.Preview == "" && out.EmbeddedMsg != nil {
		out.Preview = out.EmbeddedMsg.Text
	}
	return out
}
