package protobuf

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// MESSAGE.flag verified bitmask constants.
const (
	FlagSynced       int64 = 1 << 1  // 0x00000002
	FlagLocalMedia   int64 = 1 << 2  // 0x00000004
	FlagMentionMe    int64 = 1 << 3  // 0x00000008
	FlagIncoming     int64 = 1 << 4  // 0x00000010
	FlagRevoked      int64 = 1 << 5  // 0x00000020
	FlagScheduled    int64 = 1 << 6  // 0x00000040
	FlagReply        int64 = 1 << 9  // 0x00000200
	FlagAnnouncement int64 = 1 << 16 // 0x00010000
	FlagModernProto  int64 = 1 << 17 // 0x00020000
	FlagWeDrivePush  int64 = 1 << 29 // 0x20000000
)

// MessageFlag wraps MESSAGE.flag for bitmask inspection.
type MessageFlag int64

// HasMentionMe reports whether flag indicates an @me or @all mention (bit 3).
func (f MessageFlag) HasMentionMe() bool { return int64(f)&FlagMentionMe != 0 }

// IsIncoming reports whether flag indicates a received message (bit 4).
func (f MessageFlag) IsIncoming() bool { return int64(f)&FlagIncoming != 0 }

// IsRevoked reports whether flag indicates a revoked/recalled message (bit 5).
func (f MessageFlag) IsRevoked() bool { return int64(f)&FlagRevoked != 0 }

// IsScheduled reports whether flag indicates a scheduled/reminder message (bit 6).
func (f MessageFlag) IsScheduled() bool { return int64(f)&FlagScheduled != 0 }

// IsReply reports whether flag indicates a quote/reply message (bit 9).
func (f MessageFlag) IsReply() bool { return int64(f)&FlagReply != 0 }

// IsAnnouncement reports whether flag indicates a group announcement / @all broadcast (bit 16).
func (f MessageFlag) IsAnnouncement() bool { return int64(f)&FlagAnnouncement != 0 }

// HasMentionMe reports whether MESSAGE.flag has bit 3 set.
func HasMentionMe(flag int64) bool { return MessageFlag(flag).HasMentionMe() }

// IsIncoming reports whether MESSAGE.flag has bit 4 set.
func IsIncoming(flag int64) bool { return MessageFlag(flag).IsIncoming() }

// IsRevoked reports whether MESSAGE.flag has bit 5 set.
func IsRevoked(flag int64) bool { return MessageFlag(flag).IsRevoked() }

// IsScheduled reports whether MESSAGE.flag has bit 6 set.
func IsScheduled(flag int64) bool { return MessageFlag(flag).IsScheduled() }

// IsReply reports whether MESSAGE.flag has bit 9 set.
func IsReply(flag int64) bool { return MessageFlag(flag).IsReply() }

// IsAnnouncement reports whether MESSAGE.flag has bit 16 set.
func IsAnnouncement(flag int64) bool { return MessageFlag(flag).IsAnnouncement() }

// GroupAnnouncement holds the current group announcement from CONVERSATION.extras.#102.#23.
type GroupAnnouncement struct {
	Text         string `json:"text"`
	PublishTime  int64  `json:"publishTime,omitempty"`
	PublisherUID int64  `json:"publisherUid,omitempty"`
}

// WeDocThreadMeta holds WeDoc comment thread metadata from CONVERSATION.extras.#102.#25.
type WeDocThreadMeta struct {
	ThreadID   string `json:"threadId,omitempty"`
	DocType    int64  `json:"docType,omitempty"`
	DocID      string `json:"docId,omitempty"`
	URL        string `json:"url,omitempty"`
	Title      string `json:"title,omitempty"`
	CreatorUID int64  `json:"creatorUid,omitempty"`
	CreateTime int64  `json:"createTime,omitempty"`
}

// PinnedMessageRef holds a pinned group message pointer from CONVERSATION.extras.#102.#35.
type PinnedMessageRef struct {
	PinnerUID int64  `json:"pinnerUid,omitempty"`
	PinTime   int64  `json:"pinTime,omitempty"`
	AppInfo   string `json:"appInfo,omitempty"`
}

// ConvExtras holds decoded fields from CONVERSATION.extras.
type ConvExtras struct {
	LastReadRID     int64              `json:"lastReadRid,omitempty"`
	MuteMask        uint64             `json:"muteMask,omitempty"`
	IsMuted         bool               `json:"isMuted"`
	RoomKey         string             `json:"roomKey,omitempty"`
	LastReadTime    int64              `json:"lastReadTime,omitempty"`
	Draft           string             `json:"draft,omitempty"`
	MentionAppInfos []string           `json:"mentionAppInfos,omitempty"`
	AppIconURL      string             `json:"appIconUrl,omitempty"`
	AppHomeURL      string             `json:"appHomeUrl,omitempty"`
	AdminUIDs       []int64            `json:"adminUids,omitempty"`
	Announcement    *GroupAnnouncement `json:"announcement,omitempty"`
	WeDocThread     *WeDocThreadMeta   `json:"weDocThread,omitempty"`
	PinnedMessages  []PinnedMessageRef `json:"pinnedMessages,omitempty"`
}

func decodeAppInfoField(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if s := StripInvisibles(DecodeUTF8(raw)); s != "" {
		return s
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func decodeConvAnnouncement(raw []byte) *GroupAnnouncement {
	am := FieldMap(raw)
	if len(am) == 0 {
		return nil
	}
	// Prefer #2 (rich announcement)
	if richBytes := FirstBytes(am, 2); len(richBytes) > 0 {
		rm := FieldMap(richBytes)
		body, _ := extractAnnouncementBody(rm)
		pubTime, _ := FirstVarint(rm, 3)
		pubUID, _ := FirstVarint(rm, 4)
		if body != "" || pubTime > 0 || pubUID > 0 {
			return &GroupAnnouncement{
				Text:         body,
				PublishTime:  int64(pubTime),
				PublisherUID: int64(pubUID),
			}
		}
	}
	// Fallback #1 (legacy plain text: #1.#1.#2 text, #2 publish_ts, #3 publisher_uid)
	if legBytes := FirstBytes(am, 1); len(legBytes) > 0 {
		lm := FieldMap(legBytes)
		text := ""
		if l1 := FirstBytes(lm, 1); len(l1) > 0 {
			l1m := FieldMap(l1)
			if l11 := FirstBytes(l1m, 1); len(l11) > 0 {
				l11m := FieldMap(l11)
				text = FirstString(l11m, 2)
				if text == "" {
					text = FirstString(l11m, 1)
				}
			}
			if text == "" {
				text = FirstString(l1m, 2)
			}
			if text == "" {
				text = DecodeUTF8(l1)
			}
		}
		pubTime, _ := FirstVarint(lm, 2)
		pubUID, _ := FirstVarint(lm, 3)
		text = StripInvisibles(text)
		if text != "" || pubTime > 0 || pubUID > 0 {
			return &GroupAnnouncement{
				Text:         text,
				PublishTime:  int64(pubTime),
				PublisherUID: int64(pubUID),
			}
		}
	}
	// Fallback #3 (embedded ct=570 announcement snapshot in #2)
	if embBytes := FirstBytes(am, 3); len(embBytes) > 0 {
		em := FieldMap(embBytes)
		inner := FirstBytes(em, 2)
		if len(inner) == 0 {
			inner = embBytes
		}
		dec := decodeAnnouncementMessage(MsgAnnouncement, inner)
		if dec.Text != "" || (dec.Card != nil && dec.Card.PublishTime > 0) {
			ann := &GroupAnnouncement{Text: dec.Text}
			if dec.Card != nil {
				ann.PublishTime = dec.Card.PublishTime
				ann.PublisherUID = dec.Card.CreatorUID
			}
			return ann
		}
	}
	return nil
}

// DecodeConvExtras decodes CONVERSATION.extras protobuf payload.
func DecodeConvExtras(blob []byte) ConvExtras {
	var out ConvExtras
	m := FieldMap(blob)
	if len(m) == 0 {
		return out
	}

	if v, ok := FirstVarint(m, 1); ok {
		out.LastReadRID = int64(v)
	}
	if v, ok := FirstVarint(m, 2); ok {
		out.MuteMask = v
		out.IsMuted = (v & 1) != 0
	}
	out.RoomKey = FirstString(m, 3)
	if v, ok := FirstVarint(m, 4); ok {
		out.LastReadTime = int64(v)
	}

	// #101: Local UI state (draft + unread @me appinfos)
	if uiBytes := FirstBytes(m, 101); len(uiBytes) > 0 {
		ui := FieldMap(uiBytes)
		if draftRaw := FirstBytes(ui, 1); len(draftRaw) > 0 {
			dm := FieldMap(draftRaw)
			draft := ""
			if inner := FirstBytes(dm, 1); len(inner) > 0 {
				if s := StripInvisibles(DecodeUTF8(inner)); s != "" {
					draft = s
				} else if t, _, ok := decodeRichSegmentsWithMentions(inner, nil); ok {
					draft = t
				}
			}
			if draft == "" {
				draft = StripInvisibles(DecodeUTF8(draftRaw))
			}
			out.Draft = draft
		}
		for _, appBytes := range AllBytes(ui, 22) {
			if s := decodeAppInfoField(appBytes); s != "" {
				out.MentionAppInfos = append(out.MentionAppInfos, s)
			}
		}
	}

	// #102: Rich conversation extension
	if extBytes := FirstBytes(m, 102); len(extBytes) > 0 {
		ext := FieldMap(extBytes)
		out.AppIconURL = FirstString(ext, 1)
		out.AppHomeURL = FirstString(ext, 14)

		seenAdmin := make(map[int64]struct{})
		for _, ab := range AllBytes(ext, 7) {
			am := FieldMap(ab)
			if uid, ok := FirstVarint(am, 1); ok && uid > 0 {
				id := int64(uid)
				if _, dup := seenAdmin[id]; !dup {
					seenAdmin[id] = struct{}{}
					out.AdminUIDs = append(out.AdminUIDs, id)
				}
			}
		}

		if annBytes := FirstBytes(ext, 23); len(annBytes) > 0 {
			out.Announcement = decodeConvAnnouncement(annBytes)
		}

		if docBytes := FirstBytes(ext, 25); len(docBytes) > 0 {
			dm := FieldMap(docBytes)
			threadID := FirstString(dm, 1)
			if threadID == "" {
				if tid, ok := FirstVarint(dm, 1); ok && tid > 0 {
					threadID = strconv.FormatUint(tid, 10)
				}
			}
			docType, _ := FirstVarint(dm, 2)
			docID := FirstString(dm, 3)
			docURL := FirstString(dm, 4)
			title := FirstString(dm, 5)
			creatorUID, _ := FirstVarint(dm, 6)
			createTime, _ := FirstVarint(dm, 8)
			if threadID != "" || docID != "" || docURL != "" || title != "" {
				out.WeDocThread = &WeDocThreadMeta{
					ThreadID:   threadID,
					DocType:    int64(docType),
					DocID:      docID,
					URL:        docURL,
					Title:      title,
					CreatorUID: int64(creatorUID),
					CreateTime: int64(createTime),
				}
			}
		}

		for _, pinBytes := range AllBytes(ext, 35) {
			pm := FieldMap(pinBytes)
			pinnerUID, _ := FirstVarint(pm, 1)
			pinTime, _ := FirstVarint(pm, 2)
			appInfo := decodeAppInfoField(FirstBytes(pm, 3))
			if pinnerUID > 0 || pinTime > 0 || appInfo != "" {
				out.PinnedMessages = append(out.PinnedMessages, PinnedMessageRef{
					PinnerUID: int64(pinnerUID),
					PinTime:   int64(pinTime),
					AppInfo:   appInfo,
				})
			}
		}
	}

	return out
}

// ConvMember represents one group/conversation member decoded from CONVERSATION.member_bin.
type ConvMember struct {
	UID        int64  `json:"uid"`
	JoinTime   int64  `json:"joinTime,omitempty"`
	InviterUID int64  `json:"inviterUid,omitempty"`
	Nickname   string `json:"nickname,omitempty"`
	Extra      []byte `json:"-"`
}

// DecodeMemberBin parses WeCom's packed CONVERSATION.member_bin wire stream:
// repeated [0x02][varint length][MemberPB{#1: UID, #2: JoinTime, #3: InviterUID, #4: Extra}].
func DecodeMemberBin(blob []byte) []ConvMember {
	if len(blob) == 0 {
		return nil
	}
	var members []ConvMember
	off := 0
	for off < len(blob) {
		if blob[off] != 0x02 {
			break
		}
		off++
		size, nextOff, err := DecodeVarint(blob, off)
		if err != nil {
			break
		}
		off = nextOff
		if size > uint64(len(blob)-off) {
			break
		}
		item := blob[off : off+int(size)]
		off += int(size)

		m := FieldMap(item)
		if len(m) == 0 {
			continue
		}
		uid, _ := FirstVarint(m, 1)
		joinTime, _ := FirstVarint(m, 2)
		inviterUID, _ := FirstVarint(m, 3)
		extra := FirstBytes(m, 4)
		nickname := ""
		if len(extra) > 0 {
			if em := FieldMap(extra); len(em) > 0 {
				nickname = StripInvisibles(FirstString(em, 1))
			}
			if nickname == "" {
				nickname = StripInvisibles(DecodeUTF8(extra))
			}
		}
		members = append(members, ConvMember{
			UID:        int64(uid),
			JoinTime:   int64(joinTime),
			InviterUID: int64(inviterUID),
			Nickname:   nickname,
			Extra:      extra,
		})
	}
	return members
}

// MessageExtras holds decoded fields from MESSAGE.extras.
type MessageExtras struct {
	ReadUIDs        []int64 `json:"readUids,omitempty"`
	PeerUID         int64   `json:"peerUid,omitempty"`
	SenderName      string  `json:"senderName,omitempty"`
	UnreadUIDs      []int64 `json:"unreadUids,omitempty"`
	VoiceTranscript string  `json:"voiceTranscript,omitempty"`
}

// DecodeMessageExtras decodes MESSAGE.extras protobuf payload.
func DecodeMessageExtras(blob []byte) MessageExtras {
	var out MessageExtras
	m := FieldMap(blob)
	if len(m) == 0 {
		return out
	}

	if reads := AllVarints(m, 2); len(reads) > 0 {
		out.ReadUIDs = make([]int64, 0, len(reads))
		for _, u := range reads {
			out.ReadUIDs = append(out.ReadUIDs, int64(u))
		}
	}
	if peer, ok := FirstVarint(m, 3); ok {
		out.PeerUID = int64(peer)
	}
	out.SenderName = StripInvisibles(FirstString(m, 4))
	if unreads := AllVarints(m, 5); len(unreads) > 0 {
		out.UnreadUIDs = make([]int64, 0, len(unreads))
		for _, u := range unreads {
			out.UnreadUIDs = append(out.UnreadUIDs, int64(u))
		}
	}
	if voiceBytes := FirstBytes(m, 20); len(voiceBytes) > 0 {
		vm := FieldMap(voiceBytes)
		out.VoiceTranscript = StripInvisibles(FirstString(vm, 7))
	}
	return out
}

// QuoteMeta holds decoded quote/reply metadata from MESSAGE.extracontent.#1002.
type QuoteMeta struct {
	SenderUID     int64  `json:"senderUid,omitempty"`
	SenderName    string `json:"senderName,omitempty"`
	SendTime      int64  `json:"sendTime,omitempty"`
	ContentType   int    `json:"contentType"`
	ConvName      string `json:"convName,omitempty"`
	ConvType      int    `json:"convType,omitempty"`
	ConvID        int64  `json:"convId,omitempty"`
	PreviewText   string `json:"previewText,omitempty"`
	PreviewKind   string `json:"previewKind,omitempty"`
	QuotedAppInfo string `json:"quotedAppInfo,omitempty"`
}

// WeDocPreview holds inline WeDoc preview metadata from MESSAGE.extracontent.#1034.
type WeDocPreview struct {
	URL        string `json:"url,omitempty"`
	Title      string `json:"title,omitempty"`
	DocID      string `json:"docId,omitempty"`
	CreatorUID int64  `json:"creatorUid,omitempty"`
	CorpID     int64  `json:"corpId,omitempty"`
	ThumbURL   string `json:"thumbUrl,omitempty"`
	SCode      string `json:"scode,omitempty"`
}

// WeDocActorJSON holds WeDoc comment thread actor JSON from MESSAGE.extracontent.#3017.
type WeDocActorJSON struct {
	Name     string `json:"name,omitempty"`
	VID      string `json:"vid,omitempty"`
	CorpName string `json:"corpName,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
	Type     int    `json:"type,omitempty"`
	Summary  string `json:"summary,omitempty"`
}

// InviteChainMeta holds group invite attribution from MESSAGE.extracontent.#1031.
type InviteChainMeta struct {
	RoomKey   string `json:"roomKey,omitempty"`
	Timestamp int64  `json:"timestamp,omitempty"`
	ActorUID  int64  `json:"actorUid,omitempty"`
	TargetUID int64  `json:"targetUid,omitempty"`
}

// MessageExtraContent holds decoded fields from MESSAGE.extracontent.
type MessageExtraContent struct {
	Quote        *QuoteMeta       `json:"quote,omitempty"`
	ScheduleTime int64            `json:"scheduleTime,omitempty"`
	SendTimeMs   int64            `json:"sendTimeMs,omitempty"`
	WeDocPreview *WeDocPreview    `json:"weDocPreview,omitempty"`
	WeDocActor   *WeDocActorJSON  `json:"weDocActor,omitempty"`
	AIMarkdown   string           `json:"aiMarkdown,omitempty"`
	InviteChain  *InviteChainMeta `json:"inviteChain,omitempty"`
	AutoLinkURL  string           `json:"autoLinkUrl,omitempty"`
}

// DecodeMessageExtraContent decodes MESSAGE.extracontent without a user lookup table.
func DecodeMessageExtraContent(blob []byte) MessageExtraContent {
	return DecodeMessageExtraContentWithUsers(blob, nil)
}

// DecodeMessageExtraContentWithUsers decodes MESSAGE.extracontent using optional user names.
func DecodeMessageExtraContentWithUsers(blob []byte, users map[int64]string) MessageExtraContent {
	var out MessageExtraContent
	m := FieldMap(blob)
	if len(m) == 0 {
		return out
	}

	// #1001: Scheduled/reminder timestamp
	if schedBytes := FirstBytes(m, 1001); len(schedBytes) > 0 {
		sm := FieldMap(schedBytes)
		if ts, ok := FirstVarint(sm, 1); ok {
			out.ScheduleTime = int64(ts)
		}
	}

	// #1002: Quote / Reply
	if qBytes := FirstBytes(m, 1002); len(qBytes) > 0 {
		qm := FieldMap(qBytes)
		q := &QuoteMeta{
			QuotedAppInfo: decodeAppInfoField(FirstBytes(qm, 2)),
		}
		if origBytes := FirstBytes(qm, 1); len(origBytes) > 0 {
			om := FieldMap(origBytes)
			if v, ok := FirstVarint(om, 1); ok {
				q.SenderUID = int64(v)
			}
			if v, ok := FirstVarint(om, 2); ok {
				q.SendTime = int64(v)
			}
			if v, ok := FirstVarint(om, 5); ok {
				q.ContentType = int(v)
			}
			q.ConvName = FirstString(om, 6)
			if v, ok := FirstVarint(om, 9); ok {
				q.ConvType = int(v)
			}
			if v, ok := FirstVarint(om, 10); ok {
				q.ConvID = int64(v)
			}
			q.SenderName = StripInvisibles(FirstString(om, 11))
			if q.SenderName == "" && q.SenderUID != 0 && users != nil {
				q.SenderName = StripInvisibles(users[q.SenderUID])
			}

			subCT, subPayload := extractSubContent(om)
			if q.ContentType == 0 && subCT != 0 {
				q.ContentType = subCT
			}
			dec := DecodeMessage(subCT, subPayload, users)
			q.PreviewKind = dec.Kind
			q.PreviewText = dec.Text
			if q.PreviewText == "" && dec.Kind != "" && dec.Kind != "文本" {
				q.PreviewText = "[" + dec.Kind + "]"
			}
		}
		if q.QuotedAppInfo != "" || q.SenderUID != 0 || q.PreviewText != "" || q.SenderName != "" {
			out.Quote = q
		}
	}

	// #1012: Millisecond send timestamp (#23)
	if msBytes := FirstBytes(m, 1012); len(msBytes) > 0 {
		msm := FieldMap(msBytes)
		if ts, ok := FirstVarint(msm, 23); ok {
			out.SendTimeMs = int64(ts)
		}
	}

	// #1031: Group invite chain
	if invBytes := FirstBytes(m, 1031); len(invBytes) > 0 {
		im := FieldMap(invBytes)
		ic := &InviteChainMeta{}
		if target, ok := FirstVarint(im, 3); ok {
			ic.TargetUID = int64(target)
		}
		for _, fn := range []int{1, 2} {
			if sub := FieldMap(FirstBytes(im, fn)); len(sub) > 0 {
				if rk := FirstString(sub, 1); rk != "" && ic.RoomKey == "" {
					ic.RoomKey = rk
				}
				if ts, ok := FirstVarint(sub, 2); ok && ts > 0 && ic.Timestamp == 0 {
					ic.Timestamp = int64(ts)
				}
				if actor, ok := FirstVarint(sub, 3); ok && actor > 0 && ic.ActorUID == 0 {
					ic.ActorUID = int64(actor)
				}
			}
		}
		if ic.ActorUID != 0 || ic.TargetUID != 0 || ic.RoomKey != "" {
			out.InviteChain = ic
		}
	}

	// #1032: Auto-detected link preview (#4)
	if linkBytes := FirstBytes(m, 1032); len(linkBytes) > 0 {
		lm := FieldMap(linkBytes)
		out.AutoLinkURL = FirstString(lm, 4)
	}

	// #1034: Inline WeDoc rich preview card
	if docBytes := FirstBytes(m, 1034); len(docBytes) > 0 {
		dm := FieldMap(docBytes)
		wp := &WeDocPreview{
			URL: FirstString(dm, 1),
		}
		if sub := FieldMap(FirstBytes(dm, 2)); len(sub) > 0 {
			if v, ok := FirstVarint(sub, 1); ok {
				wp.CreatorUID = int64(v)
			}
			if v, ok := FirstVarint(sub, 2); ok {
				wp.CorpID = int64(v)
			}
			wp.DocID = FirstString(sub, 4)
			wp.Title = FirstString(sub, 6)
			wp.ThumbURL = FirstString(sub, 8)
			wp.SCode = FirstString(sub, 10)
		}
		if wp.URL != "" || wp.Title != "" || wp.DocID != "" {
			out.WeDocPreview = wp
		}
	}

	// #3017: WeDoc comment thread actor JSON
	if actorRaw := FirstString(m, 3017); actorRaw != "" {
		if actor := parseWeDocActorJSON(actorRaw); actor != nil {
			out.WeDocActor = actor
		}
	}

	// #10018: AI assistant markdown response (#2)
	if aiBytes := FirstBytes(m, 10018); len(aiBytes) > 0 {
		am := FieldMap(aiBytes)
		out.AIMarkdown = FirstString(am, 2)
	}

	return out
}

func parseWeDocActorJSON(raw string) *WeDocActorJSON {
	var parsed struct {
		User struct {
			Avatar   string          `json:"avatar"`
			Name     string          `json:"name"`
			VID      json.RawMessage `json:"vid"`
			CorpName string          `json:"corp_name"`
		} `json:"user"`
		Type    int    `json:"type"`
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}
	vid := ""
	if len(parsed.User.VID) > 0 {
		var s string
		if err := json.Unmarshal(parsed.User.VID, &s); err == nil {
			vid = s
		} else {
			var n int64
			if err := json.Unmarshal(parsed.User.VID, &n); err == nil {
				vid = strconv.FormatInt(n, 10)
			} else {
				vid = strings.Trim(string(parsed.User.VID), `"`)
			}
		}
	}
	if parsed.User.Name == "" && vid == "" && parsed.Summary == "" {
		return nil
	}
	return &WeDocActorJSON{
		Name:     parsed.User.Name,
		VID:      vid,
		CorpName: parsed.User.CorpName,
		Avatar:   parsed.User.Avatar,
		Type:     parsed.Type,
		Summary:  parsed.Summary,
	}
}

// UserCustomField holds a custom enterprise profile attribute from USER.extras.#7.#1.
type UserCustomField struct {
	Label   string `json:"label"`
	Value   string `json:"value"`
	FieldID string `json:"fieldId,omitempty"`
	Type    int64  `json:"type,omitempty"`
}

// UserWorkStatus holds a colleague's personal work status from USER.extras.#21.
type UserWorkStatus struct {
	IconID   int64  `json:"iconId,omitempty"`
	Text     string `json:"text,omitempty"`
	SetTime  int64  `json:"setTime,omitempty"`
	StatusID string `json:"statusId,omitempty"`
}

// DeptChainNode holds one cached department ancestor node from USER.extras.#1003.#2.#1.
type DeptChainNode struct {
	RID       int64  `json:"rid"`
	ParentRID int64  `json:"parentRid"`
	Name      string `json:"name"`
}

// UserExtras holds decoded fields from Session.db USER.extras.
type UserExtras struct {
	CustomFields []UserCustomField `json:"customFields,omitempty"`
	WorkStatus   *UserWorkStatus   `json:"workStatus,omitempty"`
	Remark       string            `json:"remark,omitempty"`
	SaasVID      int64             `json:"saasVid,omitempty"`
	DeptChain    []DeptChainNode   `json:"deptChain,omitempty"`
}

func firstStringOrVarint(m map[int][]Field, num int) string {
	if s := FirstString(m, num); s != "" {
		return s
	}
	if v, ok := FirstVarint(m, num); ok && v > 0 {
		return fmt.Sprintf("%d", v)
	}
	return ""
}

// DecodeUserExtras decodes Session.db USER.extras protobuf payload.
func DecodeUserExtras(blob []byte) UserExtras {
	var out UserExtras
	m := FieldMap(blob)
	if len(m) == 0 {
		return out
	}

	// #7: Custom enterprise profile fields (repeated #1)
	if customBytes := FirstBytes(m, 7); len(customBytes) > 0 {
		cm := FieldMap(customBytes)
		for _, itemBytes := range AllBytes(cm, 1) {
			im := FieldMap(itemBytes)
			label := StripInvisibles(FirstString(im, 1))
			val := StripInvisibles(FirstString(im, 2))
			fieldID := firstStringOrVarint(im, 3)
			ft, _ := FirstVarint(im, 4)
			if label != "" || val != "" {
				out.CustomFields = append(out.CustomFields, UserCustomField{
					Label:   label,
					Value:   val,
					FieldID: fieldID,
					Type:    int64(ft),
				})
			}
		}
	}

	// #21: Personal work status
	if wsBytes := FirstBytes(m, 21); len(wsBytes) > 0 {
		wm := FieldMap(wsBytes)
		iconID, _ := FirstVarint(wm, 1)
		text := StripInvisibles(FirstString(wm, 2))
		setTime, _ := FirstVarint(wm, 4)
		statusID := firstStringOrVarint(wm, 5)
		if text != "" || iconID > 0 {
			out.WorkStatus = &UserWorkStatus{
				IconID:   int64(iconID),
				Text:     text,
				SetTime:  int64(setTime),
				StatusID: statusID,
			}
		}
	}

	// #35: Personal remark / alias
	out.Remark = StripInvisibles(FirstString(m, 35))

	// #1002: Mapped SaaS VID
	if v, ok := FirstVarint(m, 1002); ok {
		out.SaasVID = int64(v)
	}

	// #1003: Cached department ancestor chain (#2 -> repeated #1)
	if deptRootBytes := FirstBytes(m, 1003); len(deptRootBytes) > 0 {
		dm := FieldMap(deptRootBytes)
		for _, chainBytes := range AllBytes(dm, 2) {
			cm := FieldMap(chainBytes)
			for _, nodeBytes := range AllBytes(cm, 1) {
				nm := FieldMap(nodeBytes)
				rid, _ := FirstVarint(nm, 1)
				parentRID, _ := FirstVarint(nm, 2)
				name := StripInvisibles(FirstString(nm, 3))
				if rid > 0 || name != "" {
					out.DeptChain = append(out.DeptChain, DeptChainNode{
						RID:       int64(rid),
						ParentRID: int64(parentRID),
						Name:      name,
					})
				}
			}
		}
	}

	return out
}
