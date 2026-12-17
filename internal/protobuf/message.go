package protobuf

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// All 45 observed MESSAGE.content_type values (plus legacy card compatibility).
const (
	MsgTextLegacy         = 0
	MsgText               = 2
	MsgMergedForward      = 4
	MsgLocation           = 6
	MsgLocalImage         = 7
	MsgLocalFile          = 8
	MsgLink               = 13
	MsgImageLegacy        = 14
	MsgFile               = 15
	MsgVoice              = 16
	MsgVideo              = 17
	MsgSticker            = 29
	MsgCardLegacy         = 31
	MsgCardList           = 35
	MsgCardRich           = 38
	MsgCall               = 40
	MsgContactCard        = 41
	MsgImage              = 48
	MsgMiniProgram        = 78
	MsgExternalImage      = 101
	MsgExternalFile       = 102
	MsgWeDocMention       = 120
	MsgGraphicMixed       = 123
	MsgCloudFile          = 221
	MsgSecurityNotice     = 502
	MsgServiceCall        = 503
	MsgWeDriveCardLegacy  = 520
	MsgWeDocPermChange    = 526
	MsgCardV2             = 531
	MsgWeDriveCard        = 565
	MsgAnnouncement       = 570
	MsgDynamicCard        = 573
	MsgSystemMin          = 1000
	MsgSystemGroupRenamed = 1001
	MsgSystemMemberJoined = 1002
	MsgSystemSingleMember = 1003
	MsgSystemMemberList   = 1004
	MsgSystemDismissed    = 1005
	MsgSystemGroupCreated = 1006
	MsgSystemNotice       = 1011
	MsgSystemCallEnded    = 1018
	MsgSystemRoleChanged  = 1022
	MsgSystemMemberLeft   = 1023
	MsgSystemInviteAction = 1043
	MsgSystemBatchMember  = 1051
	MsgSystemMsgPinned    = 1052
	MsgSystemLocalError   = 1054
	MsgSystemMsgUnpinned  = 1055
)

const maxForwardDepth = 5

var (
	uidTokenRe = regexp.MustCompile(`\d{5,20}`)
)

// MentionInfo represents a resolved @mention inside a rich text message.
type MentionInfo struct {
	UID   int64  `json:"uid"`
	Name  string `json:"name"`
	IsAll bool   `json:"isAll,omitempty"`
}

// MediaMeta holds extracted attachment metadata from media-bearing messages.
type MediaMeta struct {
	FileID      string   `json:"fileId,omitempty"`
	FileName    string   `json:"fileName,omitempty"`
	Size        int64    `json:"size,omitempty"`
	Width       int      `json:"width,omitempty"`
	Height      int      `json:"height,omitempty"`
	Duration    int      `json:"duration,omitempty"`
	MD5         string   `json:"md5,omitempty"`
	AESKey      []byte   `json:"-"`
	ThumbFileID string   `json:"thumbFileId,omitempty"`
	ThumbMD5    string   `json:"thumbMd5,omitempty"`
	LocalPaths  []string `json:"localPaths,omitempty"`
	WeDriveKey  string   `json:"weDriveKey,omitempty"`
	ExternalURL string   `json:"externalUrl,omitempty"`
	ThumbURL    string   `json:"thumbUrl,omitempty"`
	PresetGroup string   `json:"presetGroup,omitempty"`
}

// ArticleItem represents a single article inside a multi-article enterprise app card (ct=35).
type ArticleItem struct {
	Title    string `json:"title,omitempty"`
	Desc     string `json:"desc,omitempty"`
	URL      string `json:"url,omitempty"`
	CoverURL string `json:"coverUrl,omitempty"`
}

// CardMeta holds structured card data for OA, article, WeDoc, WeDrive, MiniProgram,
// call, announcement, and dynamic cards.
type CardMeta struct {
	Title            string        `json:"title,omitempty"`
	Desc             string        `json:"desc,omitempty"`
	URL              string        `json:"url,omitempty"`
	ActionText       string        `json:"actionText,omitempty"`
	IconURL          string        `json:"iconUrl,omitempty"`
	Source           string        `json:"source,omitempty"`
	Articles         []ArticleItem `json:"articles,omitempty"`
	WeDocID          string        `json:"weDocId,omitempty"`
	WeDriveLink      string        `json:"weDriveLink,omitempty"`
	SpaceID          string        `json:"spaceId,omitempty"`
	FileID           string        `json:"fileId,omitempty"`
	AppID            string        `json:"appId,omitempty"`
	AppUserName      string        `json:"appUserName,omitempty"`
	PagePath         string        `json:"pagePath,omitempty"`
	Creator          string        `json:"creator,omitempty"`
	CreatorUID       int64         `json:"creatorUid,omitempty"`
	PublishTime      int64         `json:"publishTime,omitempty"`
	CallStatus       int           `json:"callStatus,omitempty"`
	CallDuration     int           `json:"callDuration,omitempty"`
	CallRoomKey      string        `json:"callRoomKey,omitempty"`
	CallParticipants []int64       `json:"callParticipants,omitempty"`
	RawJSON          string        `json:"rawJson,omitempty"`
	CardKind         string        `json:"cardKind,omitempty"`
}

// ContactCardMeta holds structured contact business card metadata (ct=41).
type ContactCardMeta struct {
	UID       int64  `json:"uid,omitempty"`
	Name      string `json:"name,omitempty"`
	CorpName  string `json:"corpName,omitempty"`
	Job       string `json:"job,omitempty"`
	AvatarURL string `json:"avatarUrl,omitempty"`
	CorpID    int64  `json:"corpId,omitempty"`
}

// LocationMeta holds geographic location metadata (ct=6).
type LocationMeta struct {
	Longitude float64 `json:"longitude"`
	Latitude  float64 `json:"latitude"`
	Address   string  `json:"address,omitempty"`
	POIName   string  `json:"poiName,omitempty"`
	Zoom      float64 `json:"zoom,omitempty"`
}

// ForwardItem represents one nested message inside a merged forward (ct=4).
type ForwardItem struct {
	SenderUID   int64           `json:"senderUid,omitempty"`
	SenderName  string          `json:"senderName,omitempty"`
	AvatarURL   string          `json:"avatarUrl,omitempty"`
	CorpName    string          `json:"corpName,omitempty"`
	SendTime    int64           `json:"sendTime,omitempty"`
	ContentType int             `json:"contentType"`
	AppInfo     string          `json:"appInfo,omitempty"`
	Message     *DecodedMessage `json:"message,omitempty"`
}

// ForwardMeta holds a merged forward bundle (ct=4).
type ForwardMeta struct {
	Title string        `json:"title,omitempty"`
	Items []ForwardItem `json:"items,omitempty"`
}

// MixedSegment represents one interleaved text or media segment in ct=123.
type MixedSegment struct {
	Type        string        `json:"type"` // "text" | "image" | "file" | "other"
	ContentType int           `json:"contentType,omitempty"`
	Text        string        `json:"text,omitempty"`
	Mentions    []MentionInfo `json:"mentions,omitempty"`
	Media       *MediaMeta    `json:"media,omitempty"`
}

// RoleChangeEntry preserves one per-entry (uid, action) pair from ct=1022 role_changed events.
type RoleChangeEntry struct {
	UID    int64  `json:"uid,omitempty"`
	Action string `json:"action,omitempty"`
}

// SystemEventMeta captures structured fields of system messages (ct=502, ct=1001..1055)
// so callers can render natural sentences with full member names.
type SystemEventMeta struct {
	EventType   string            `json:"eventType"`
	ActorUID    int64             `json:"actorUid,omitempty"`
	TargetUIDs  []int64           `json:"targetUids,omitempty"`
	RawText     string            `json:"rawText,omitempty"`
	SubType     int64             `json:"subType,omitempty"`
	ActionCode  int64             `json:"actionCode,omitempty"`
	RoleEntries []RoleChangeEntry `json:"roleEntries,omitempty"`
}

// DecodedMessage is the unified rich decoded representation of any MESSAGE.content blob.
type DecodedMessage struct {
	ContentType int              `json:"contentType"`
	Kind        string           `json:"kind"`
	Text        string           `json:"text,omitempty"`
	Mentions    []MentionInfo    `json:"mentions,omitempty"`
	Media       *MediaMeta       `json:"media,omitempty"`
	Card        *CardMeta        `json:"card,omitempty"`
	ContactCard *ContactCardMeta `json:"contactCard,omitempty"`
	Location    *LocationMeta    `json:"location,omitempty"`
	Forward     *ForwardMeta     `json:"forward,omitempty"`
	MixedItems  []MixedSegment   `json:"mixedItems,omitempty"`
	SystemEvent *SystemEventMeta `json:"systemEvent,omitempty"`
}

// MessageSnapshot represents an embedded full Message protobuf (used by
// CONVERSATION.last_message_content and Collection.db tb_favorite.data.#6.#1).
type MessageSnapshot struct {
	LID          int64               `json:"lid,omitempty"`
	RID          int64               `json:"rid,omitempty"`
	ConvType     int                 `json:"convType,omitempty"`
	ConvID       int64               `json:"convId,omitempty"`
	Seq          int64               `json:"seq,omitempty"`
	SenderUID    int64               `json:"senderUid,omitempty"`
	ContentType  int                 `json:"contentType"`
	SendTime     int64               `json:"sendTime,omitempty"`
	Flag         int64               `json:"flag,omitempty"`
	AppInfo      string              `json:"appInfo,omitempty"`
	Decoded      *DecodedMessage     `json:"decoded,omitempty"`
	Extras       MessageExtras       `json:"extras,omitempty"`
	ExtraContent MessageExtraContent `json:"extraContent,omitempty"`
}

// DecodeMessage decodes any MESSAGE.content blob for the given content_type.
// users may be nil; when provided, it is used to resolve @mention and system event member names.
func DecodeMessage(contentType int, payload []byte, users map[int64]string) DecodedMessage {
	return decodeMessage(contentType, payload, users, 0)
}

func decodeMessage(contentType int, payload []byte, users map[int64]string, depth int) DecodedMessage {
	msg := DecodedMessage{ContentType: contentType}
	if depth > maxForwardDepth {
		msg.Kind = "合并转发"
		msg.Text = "[嵌套内容]"
		return msg
	}

	switch contentType {
	case MsgTextLegacy, MsgText:
		return decodeRichTextMessage(contentType, payload, users)
	case MsgFile:
		return decodeFileMessage(contentType, payload)
	case MsgImage, MsgImageLegacy:
		return decodeImageMessage(contentType, payload)
	case MsgLocalImage:
		return decodeLocalImageMessage(contentType, payload)
	case MsgLocalFile:
		return decodeLocalFileMessage(contentType, payload)
	case MsgVoice:
		return decodeVoiceMessage(contentType, payload)
	case MsgVideo:
		return decodeVideoMessage(contentType, payload)
	case MsgSticker:
		return decodeStickerMessage(contentType, payload)
	case MsgExternalImage:
		return decodeExternalImageMessage(contentType, payload)
	case MsgExternalFile:
		return decodeExternalFileMessage(contentType, payload)
	case MsgCloudFile:
		return decodeCloudFileMessage(contentType, payload)
	case MsgLink:
		return decodeLinkMessage(contentType, payload)
	case MsgCardRich:
		return decodeOACardMessage(contentType, payload)
	case MsgCardList:
		return decodeArticleListMessage(contentType, payload)
	case MsgWeDriveCard, MsgWeDriveCardLegacy:
		return decodeWeDriveCardMessage(contentType, payload)
	case MsgWeDocPermChange:
		return decodeWeDocPermMessage(contentType, payload)
	case MsgWeDocMention:
		return decodeWeDocMentionMessage(contentType, payload, users)
	case MsgAnnouncement:
		return decodeAnnouncementMessage(contentType, payload)
	case MsgDynamicCard:
		return decodeDynamicCardMessage(contentType, payload)
	case MsgCall:
		return decodeCallMessage(contentType, payload)
	case MsgServiceCall:
		return decodeServiceCallMessage(contentType, payload)
	case MsgContactCard:
		return decodeContactCardMessage(contentType, payload)
	case MsgLocation:
		return decodeLocationMessage(contentType, payload)
	case MsgMiniProgram:
		return decodeMiniProgramMessage(contentType, payload)
	case MsgMergedForward:
		return decodeMergedForwardMessage(contentType, payload, users, depth)
	case MsgGraphicMixed:
		return decodeGraphicMixedMessage(contentType, payload, users, depth)
	case MsgSecurityNotice:
		return decodeSecurityNoticeMessage(contentType, payload)
	case MsgCardLegacy:
		return decodeLegacyCardMessage(contentType, payload)
	case MsgCardV2:
		return decodeOACardMessage(contentType, payload)
	}

	if contentType >= MsgSystemMin {
		return decodeSystemMessage(contentType, payload, users)
	}

	// Fallback for unknown future content types: try extracting readable text.
	msg.Kind = "系统消息"
	if s := StripInvisibles(DecodeUTF8(payload)); s != "" {
		msg.Text = s
	} else {
		m := FieldMap(payload)
		msg.Text = JoinUnique([]string{FirstString(m, 1), FirstString(m, 2), FirstString(m, 3)}, "\n")
	}
	return msg
}

func decodeRichSegmentsWithMentions(payload []byte, users map[int64]string) (string, []MentionInfo, bool) {
	m := FieldMap(payload)
	segs := AllBytes(m, 1)
	if len(segs) == 0 {
		return "", nil, false
	}

	var b strings.Builder
	var mentions []MentionInfo
	for _, segBytes := range segs {
		item := FieldMap(segBytes)
		segType, hasType := FirstVarint(item, 1)
		segRaw := FirstBytes(item, 2)
		segInner := FieldMap(segRaw)
		if !hasType {
			if t := DecodeUTF8(segBytes); t != "" {
				b.WriteString(t)
			}
			continue
		}
		switch segType {
		case 0:
			t := FirstString(segInner, 1)
			if t == "" {
				t = DecodeUTF8(segRaw)
			}
			b.WriteString(t)
		case 3:
			em := FirstString(segInner, 1)
			if em == "" {
				em = DecodeUTF8(segRaw)
			}
			if em == "" {
				em = "[表情]"
			}
			b.WriteString(em)
		case 5:
			uidVal, _ := FirstVarint(segInner, 1)
			uid := int64(uidVal)
			name := strings.TrimPrefix(StripInvisibles(FirstString(segInner, 2)), "@")
			isAll := uid == 0 || name == "所有人"
			if name == "" && uid != 0 && users != nil {
				name = StripInvisibles(users[uid])
			}
			if name == "" {
				if isAll {
					name = "所有人"
				} else {
					name = "成员"
				}
			}
			mentions = append(mentions, MentionInfo{UID: uid, Name: name, IsAll: isAll})
			b.WriteString("@")
			b.WriteString(name)
		default:
			if t := FirstString(segInner, 1); t != "" {
				b.WriteString(t)
			} else if t := DecodeUTF8(segRaw); t != "" {
				b.WriteString(t)
			}
		}
	}
	return StripInvisibles(b.String()), mentions, true
}

func decodeRichTextMessage(ct int, payload []byte, users map[int64]string) DecodedMessage {
	if text, mentions, ok := decodeRichSegmentsWithMentions(payload, users); ok {
		return DecodedMessage{
			ContentType: ct,
			Kind:        "文本",
			Text:        text,
			Mentions:    mentions,
		}
	}
	rawTxt := StripInvisibles(DecodeUTF8(payload))
	if rawTxt != "" {
		return DecodedMessage{ContentType: ct, Kind: "文本", Text: rawTxt}
	}
	return DecodedMessage{ContentType: ct, Kind: "文本"}
}

func dedupeStrings(items ...string) []string {
	seen := make(map[string]struct{}, len(items))
	var out []string
	for _, s := range items {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func decodeFileMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	size, _ := FirstVarint(m, 4)
	meta := &MediaMeta{
		FileID:      FirstString(m, 1),
		FileName:    FirstString(m, 2),
		ThumbFileID: FirstString(m, 3),
		Size:        int64(size),
		AESKey:      FirstBytes(m, 8),
		MD5:         strings.ToLower(FirstString(m, 10)),
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "文件",
		Text:        meta.FileName,
		Media:       meta,
	}
}

func decodeImageMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	size, _ := FirstVarint(m, 4)
	w, _ := FirstVarint(m, 5)
	h, _ := FirstVarint(m, 6)
	thumbID := FirstString(m, 21)
	if thumbID == "" {
		thumbID = FirstString(m, 20)
	}
	fileID := FirstString(m, 1)
	if fileID == "" {
		fileID = FirstString(m, 20)
	}
	meta := &MediaMeta{
		FileID:      fileID,
		FileName:    FirstString(m, 2),
		Size:        int64(size),
		Width:       int(w),
		Height:      int(h),
		AESKey:      FirstBytes(m, 8),
		MD5:         strings.ToLower(FirstString(m, 10)),
		ThumbFileID: thumbID,
		LocalPaths:  dedupeStrings(FirstString(m, 202), FirstString(m, 203), FirstString(m, 3)),
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "图片",
		Text:        meta.FileName,
		Media:       meta,
	}
}

func decodeLocalImageMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	size, _ := FirstVarint(m, 4)
	w, _ := FirstVarint(m, 5)
	h, _ := FirstVarint(m, 6)
	meta := &MediaMeta{
		FileName:   FirstString(m, 2),
		Size:       int64(size),
		Width:      int(w),
		Height:     int(h),
		LocalPaths: dedupeStrings(FirstString(m, 3)),
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "图片",
		Text:        meta.FileName,
		Media:       meta,
	}
}

func isImageExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".heic", ".heif":
		return true
	default:
		return false
	}
}

func decodeLocalFileMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	size, _ := FirstVarint(m, 4)
	name := FirstString(m, 2)
	localPath := FirstString(m, 3)
	kind := "文件"
	if isImageExt(name) || (name == "" && isImageExt(localPath)) {
		kind = "图片"
	}
	meta := &MediaMeta{
		FileName:   name,
		Size:       int64(size),
		LocalPaths: dedupeStrings(localPath),
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        kind,
		Text:        name,
		Media:       meta,
	}
}

func decodeVoiceMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	size, _ := FirstVarint(m, 4)
	dur, _ := FirstVarint(m, 7)
	meta := &MediaMeta{
		FileID:   FirstString(m, 1),
		FileName: FirstString(m, 2),
		Size:     int64(size),
		Duration: int(dur),
		AESKey:   FirstBytes(m, 8),
		MD5:      strings.ToLower(FirstString(m, 10)),
	}
	txt := ""
	if meta.Duration > 0 && meta.Duration < 3600 {
		txt = fmt.Sprintf("%d 秒", meta.Duration)
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "语音",
		Text:        txt,
		Media:       meta,
	}
}

func decodeVideoMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	size, _ := FirstVarint(m, 3)
	dur, _ := FirstVarint(m, 4)
	w, _ := FirstVarint(m, 5)
	h, _ := FirstVarint(m, 6)
	meta := &MediaMeta{
		FileID:      FirstString(m, 2),
		FileName:    FirstString(m, 20),
		Size:        int64(size),
		Duration:    int(dur),
		Width:       int(w),
		Height:      int(h),
		ThumbFileID: FirstString(m, 7),
		AESKey:      FirstBytes(m, 8),
		MD5:         strings.ToLower(FirstString(m, 9)),
		ThumbMD5:    strings.ToLower(FirstString(m, 18)),
		LocalPaths:  dedupeStrings(FirstString(m, 202), FirstString(m, 1)),
	}
	txt := ""
	if meta.Duration > 0 && meta.Duration < 86400 {
		txt = fmt.Sprintf("%d 秒", meta.Duration)
	} else {
		txt = meta.FileName
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "视频",
		Text:        txt,
		Media:       meta,
	}
}

func decodeStickerMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	fileID := FirstString(m, 1)
	if fileID == "" {
		fileID = FirstString(m, 3)
	}
	if fileID == "" {
		fileID = FirstString(m, 12)
	}
	size, _ := FirstVarint(m, 4)
	w, _ := FirstVarint(m, 7)
	h, _ := FirstVarint(m, 8)
	desc := FirstString(m, 9)
	preset := FirstString(m, 10)
	if preset == "" {
		if pv, ok := FirstVarint(m, 10); ok && pv > 0 {
			preset = strconv.FormatUint(pv, 10)
		}
	}
	meta := &MediaMeta{
		FileID:      fileID,
		FileName:    desc,
		Size:        int64(size),
		Width:       int(w),
		Height:      int(h),
		AESKey:      FirstBytes(m, 5),
		MD5:         strings.ToLower(FirstString(m, 6)),
		PresetGroup: preset,
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "表情",
		Text:        desc,
		Media:       meta,
	}
}

func decodeExternalImageMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	size, ok := FirstVarint(m, 4)
	if !ok || size == 0 {
		size, _ = FirstVarint(m, 27)
	}
	w, _ := FirstVarint(m, 5)
	h, _ := FirstVarint(m, 6)
	meta := &MediaMeta{
		Size:        int64(size),
		Width:       int(w),
		Height:      int(h),
		AESKey:      FirstBytes(m, 8),
		MD5:         strings.ToLower(FirstString(m, 10)),
		ExternalURL: FirstString(m, 3),
		ThumbURL:    FirstString(m, 26),
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "图片",
		Media:       meta,
	}
}

func decodeExternalFileMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	size, _ := FirstVarint(m, 4)
	meta := &MediaMeta{
		FileID:      FirstString(m, 25),
		FileName:    FirstString(m, 2),
		Size:        int64(size),
		AESKey:      FirstBytes(m, 8),
		MD5:         strings.ToLower(FirstString(m, 10)),
		ExternalURL: FirstString(m, 3),
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "文件",
		Text:        meta.FileName,
		Media:       meta,
	}
}

func decodeCloudFileMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	size, _ := FirstVarint(m, 4)
	meta := &MediaMeta{
		FileID:     FirstString(m, 1),
		FileName:   FirstString(m, 2),
		Size:       int64(size),
		AESKey:     FirstBytes(m, 8),
		MD5:        strings.ToLower(FirstString(m, 10)),
		WeDriveKey: FirstString(m, 13),
		ThumbURL:   FirstString(m, 33),
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "文件",
		Text:        meta.FileName,
		Media:       meta,
	}
}

func decodeLinkMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	urlStr := FirstString(m, 1)
	iconURL := FirstString(m, 2)
	title := FirstString(m, 3)
	desc := FirstString(m, 4)
	cardKind := "article"
	weDocID := ""
	var creatorUID int64

	if docRaw := FirstBytes(m, 137); len(docRaw) > 0 {
		dm := FieldMap(docRaw)
		cardKind = "wedoc"
		if cid, ok := FirstVarint(dm, 2); ok {
			creatorUID = int64(cid)
		}
		weDocID = FirstString(dm, 4)
		if title == "" {
			title = FirstString(dm, 6)
		}
		if iconURL == "" {
			iconURL = FirstString(dm, 17)
		}
	}

	card := &CardMeta{
		Title:      title,
		Desc:       desc,
		URL:        urlStr,
		IconURL:    iconURL,
		WeDocID:    weDocID,
		CreatorUID: creatorUID,
		CardKind:   cardKind,
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "链接",
		Text:        JoinUnique([]string{title, desc, urlStr}, "\n"),
		Card:        card,
	}
}

func decodeOACardMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	title := FirstString(m, 1)
	desc := FirstString(m, 2)
	urlStr := FirstString(m, 3)
	action := FirstString(m, 4)
	return DecodedMessage{
		ContentType: ct,
		Kind:        "应用卡片",
		Text:        JoinUnique([]string{title, desc}, "\n"),
		Card: &CardMeta{
			Title:      title,
			Desc:       desc,
			URL:        urlStr,
			ActionText: action,
			CardKind:   "oa",
		},
	}
}

func decodeLegacyCardMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	nested := FieldMap(FirstBytes(m, 1))
	title := FirstString(nested, 1)
	desc := FirstString(nested, 2)
	urlStr := FirstString(nested, 3)
	return DecodedMessage{
		ContentType: ct,
		Kind:        "应用卡片",
		Text:        JoinUnique([]string{title, desc}, "\n"),
		Card: &CardMeta{
			Title:    title,
			Desc:     desc,
			URL:      urlStr,
			CardKind: "oa",
		},
	}
}

func decodeArticleListMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	var articles []ArticleItem
	var parts []string
	for _, raw := range AllBytes(m, 1) {
		am := FieldMap(raw)
		art := ArticleItem{
			Title:    FirstString(am, 1),
			Desc:     FirstString(am, 2),
			URL:      FirstString(am, 3),
			CoverURL: FirstString(am, 4),
		}
		articles = append(articles, art)
		parts = append(parts, art.Title, art.Desc)
	}
	card := &CardMeta{
		Articles: articles,
		CardKind: "article",
	}
	if len(articles) > 0 {
		card.Title = articles[0].Title
		card.Desc = articles[0].Desc
		card.URL = articles[0].URL
		card.IconURL = articles[0].CoverURL
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "应用卡片",
		Text:        JoinUnique(parts, "\n"),
		Card:        card,
	}
}

func decodeWeDriveCardMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	var spaceID, fileID string
	if ct == MsgWeDriveCardLegacy {
		fileID = FirstString(m, 2)
		spaceID = FirstString(m, 3)
		if t := FirstString(m, 8); t != "" {
			fileID = t
		}
	} else {
		spaceID = FirstString(m, 2)
		if spaceID == "" {
			spaceID = FirstString(m, 3)
		}
		fileID = FirstString(m, 8)
	}
	headline := FirstString(m, 4)
	itemName := FirstString(m, 5)
	creator := FirstString(m, 6)
	iconURL := FirstString(m, 7)
	weDriveLink := FirstString(m, 14)
	rawJSON := FirstString(m, 16)
	if rawJSON == "" {
		rawJSON = FirstString(m, 17)
	}
	card := &CardMeta{
		Title:       headline,
		Desc:        itemName,
		URL:         weDriveLink,
		IconURL:     iconURL,
		Source:      creator,
		Creator:     creator,
		WeDriveLink: weDriveLink,
		SpaceID:     spaceID,
		FileID:      fileID,
		RawJSON:     rawJSON,
		CardKind:    "wedrive",
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "微盘通知",
		Text:        JoinUnique([]string{headline, itemName}, "\n"),
		Card:        card,
	}
}

func decodeWeDocPermMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	summary := FirstString(m, 1)
	title := FirstString(m, 2)
	creator := FirstString(m, 3)
	docURL := FirstString(m, 4)
	actorUID, ok := FirstVarint(m, 6)
	if !ok || actorUID == 0 {
		actorUID, _ = FirstVarint(m, 5)
	}
	corpName := FirstString(m, 9)
	if corpName == "" {
		corpName = FirstString(m, 10)
	}
	iconURL := FirstString(m, 12)
	card := &CardMeta{
		Title:      title,
		Desc:       summary,
		URL:        docURL,
		IconURL:    iconURL,
		Source:     corpName,
		Creator:    creator,
		CreatorUID: int64(actorUID),
		CardKind:   "wedoc",
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "文档通知",
		Text:        JoinUnique([]string{title, summary}, "\n"),
		Card:        card,
	}
}

func decodeWeDocMentionMessage(ct int, payload []byte, users map[int64]string) DecodedMessage {
	m := FieldMap(payload)
	actorUID, _ := FirstVarint(m, 1)
	docURL := FirstString(m, 2)
	header := FirstString(m, 3)
	summary := FirstString(m, 4)
	var extraText string
	var mentions []MentionInfo
	if segBytes := FirstBytes(m, 6); len(segBytes) > 0 {
		if t, ms, ok := decodeRichSegmentsWithMentions(segBytes, users); ok {
			extraText = t
			mentions = ms
		} else {
			extraText = DecodeUTF8(segBytes)
		}
	}
	card := &CardMeta{
		Title:      header,
		Desc:       summary,
		URL:        docURL,
		CreatorUID: int64(actorUID),
		CardKind:   "wedoc",
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "文档通知",
		Text:        JoinUnique([]string{header, summary, extraText}, "\n"),
		Mentions:    mentions,
		Card:        card,
	}
}

func extractAnnouncementBody(m map[int][]Field) (body string, rawJSON string) {
	var blockTexts []string
	for _, raw := range AllBytes(m, 1) {
		bm := FieldMap(raw)
		if t := FirstString(bm, 2); t != "" {
			blockTexts = append(blockTexts, t)
		} else if t := FirstString(bm, 1); t != "" {
			blockTexts = append(blockTexts, t)
		}
	}
	raw2 := FirstString(m, 2)
	if strings.HasPrefix(strings.TrimSpace(raw2), "{") {
		rawJSON = raw2
	}
	if len(blockTexts) > 0 {
		body = JoinUnique(blockTexts, "\n")
	}
	if body == "" && rawJSON != "" {
		var parsed struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(rawJSON), &parsed); err == nil {
			body = StripInvisibles(parsed.Text)
		}
	}
	if body == "" && raw2 != "" && rawJSON == "" {
		body = StripInvisibles(raw2)
	}
	return body, rawJSON
}

func decodeAnnouncementMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	body, rawJSON := extractAnnouncementBody(m)
	pubTime, _ := FirstVarint(m, 3)
	pubUID, _ := FirstVarint(m, 4)
	return DecodedMessage{
		ContentType: ct,
		Kind:        "群公告",
		Text:        body,
		Card: &CardMeta{
			Title:       "群公告",
			Desc:        body,
			PublishTime: int64(pubTime),
			CreatorUID:  int64(pubUID),
			RawJSON:     rawJSON,
			CardKind:    "announcement",
		},
	}
}

func decodeDynamicCardMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	title := FirstString(m, 1)
	rawJSON := FirstString(m, 2)
	tplURL := FirstString(m, 4)
	desc := ""
	if rawJSON != "" {
		var obj map[string]any
		if err := json.Unmarshal([]byte(rawJSON), &obj); err == nil {
			for _, k := range []string{"desc", "description", "subtitle", "summary", "content", "text"} {
				if v, ok := obj[k].(string); ok && StripInvisibles(v) != "" {
					desc = StripInvisibles(v)
					break
				}
			}
		}
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "应用卡片",
		Text:        JoinUnique([]string{title, desc}, "\n"),
		Card: &CardMeta{
			Title:    title,
			Desc:     desc,
			URL:      tplURL,
			RawJSON:  rawJSON,
			CardKind: "dynamic",
		},
	}
}

func decodeCallMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	status, _ := FirstVarint(m, 2)
	text3 := FirstString(m, 3)
	roomKey := FirstString(m, 5)
	var dur int
	var durText string
	if dv, ok := FirstVarint(m, 4); ok && dv > 0 {
		dur = int(dv)
		durText = fmt.Sprintf("时长 %d 秒", dur)
	} else if ds := FirstString(m, 4); ds != "" {
		durText = ds
	}
	var participants []int64
	for _, u := range AllVarints(m, 21) {
		participants = append(participants, int64(u))
	}
	desc := JoinUnique([]string{text3, durText}, " ")
	if desc == "" {
		desc = "语音/视频通话"
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "通话记录",
		Text:        desc,
		Card: &CardMeta{
			Title:            "语音/视频通话",
			Desc:             desc,
			CallStatus:       int(status),
			CallDuration:     dur,
			CallRoomKey:      roomKey,
			CallParticipants: participants,
			CardKind:         "call",
		},
	}
}

func decodeServiceCallMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	ts, _ := FirstVarint(m, 3)
	var participants []int64
	var state int
	var sessionKey string
	var descParts []string

	if inner := FieldMap(FirstBytes(m, 2)); inner != nil {
		if callMeta := FieldMap(FirstBytes(inner, 1)); callMeta != nil {
			sessionKey = FirstString(callMeta, 2)
		}
		if callee, ok := FirstVarint(inner, 2); ok && callee > 0 {
			participants = append(participants, int64(callee))
		}
		if st, ok := FirstVarint(inner, 3); ok {
			state = int(st)
		}
		if caller, ok := FirstVarint(inner, 4); ok && caller > 0 {
			participants = append([]int64{int64(caller)}, participants...)
		}
	}
	// Legacy service message fallback (#5.#2.#2)
	if l1 := FieldMap(FirstBytes(m, 5)); l1 != nil {
		if l2 := FieldMap(FirstBytes(l1, 2)); l2 != nil {
			if txt := FirstString(l2, 2); txt != "" {
				descParts = append(descParts, txt)
			}
		}
	}
	desc := JoinUnique(descParts, "\n")
	if desc == "" {
		desc = "办公电话记录"
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "通话记录",
		Text:        desc,
		Card: &CardMeta{
			Title:            "办公电话",
			Desc:             desc,
			CallStatus:       state,
			CallRoomKey:      sessionKey,
			CallParticipants: participants,
			PublishTime:      int64(ts),
			CardKind:         "call",
		},
	}
}

func decodeContactCardMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	uid, _ := FirstVarint(m, 1)
	avatar := FirstString(m, 2)
	name := FirstString(m, 3)
	corpName := FirstString(m, 4)
	job := FirstString(m, 5)
	corpID, _ := FirstVarint(m, 6)

	cc := &ContactCardMeta{
		UID:       int64(uid),
		Name:      name,
		CorpName:  corpName,
		Job:       job,
		AvatarURL: avatar,
		CorpID:    int64(corpID),
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "名片",
		Text:        JoinUnique([]string{name, corpName, job}, "\n"),
		ContactCard: cc,
		Card: &CardMeta{
			Title:    name,
			Desc:     JoinUnique([]string{corpName, job}, " · "),
			IconURL:  avatar,
			Source:   corpName,
			CardKind: "contact",
		},
	}
}

func decodeLocationMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	lon, _ := FirstFloat64(m, 1)
	lat, _ := FirstFloat64(m, 2)
	addr := FirstString(m, 3)
	poi := FirstString(m, 4)
	zoom, _ := FirstFloat64(m, 5)

	loc := &LocationMeta{
		Longitude: lon,
		Latitude:  lat,
		Address:   addr,
		POIName:   poi,
		Zoom:      zoom,
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "位置",
		Text:        JoinUnique([]string{poi, addr}, "\n"),
		Location:    loc,
		Card: &CardMeta{
			Title:    poi,
			Desc:     addr,
			CardKind: "location",
		},
	}
}

func decodeMiniProgramMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	fallbackURL := FirstString(m, 1)
	coverURL := FirstString(m, 2)
	title := FirstString(m, 3)

	card := &CardMeta{
		Title:    title,
		URL:      fallbackURL,
		IconURL:  coverURL,
		CardKind: "miniprogram",
	}
	var media *MediaMeta
	if sub := FieldMap(FirstBytes(m, 107)); sub != nil {
		card.AppUserName = FirstString(sub, 1)
		card.AppID = FirstString(sub, 2)
		card.PagePath = FirstString(sub, 3)
		if card.Title == "" {
			card.Title = FirstString(sub, 7)
		}
		if card.Title == "" {
			card.Title = FirstString(sub, 8)
		}
		appName := FirstString(sub, 10)
		card.Source = appName
		card.Desc = appName
		coverFileID := FirstString(sub, 12)
		coverMD5 := strings.ToLower(FirstString(sub, 14))
		w, _ := FirstVarint(sub, 21)
		h, _ := FirstVarint(sub, 22)
		if coverFileID != "" || coverMD5 != "" {
			media = &MediaMeta{
				FileID: coverFileID,
				MD5:    coverMD5,
				Width:  int(w),
				Height: int(h),
			}
		}
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "小程序",
		Text:        JoinUnique([]string{card.Source, card.Title}, "\n"),
		Card:        card,
		Media:       media,
	}
}

var subPayloadFields = []int{101, 102, 103, 104, 105, 106, 107, 108}

func extractSubContent(zm map[int][]Field) (int, []byte) {
	subType, hasType := FirstVarint(zm, 5)
	for _, fn := range subPayloadFields {
		if b := FirstBytes(zm, fn); len(b) > 0 {
			if hasType {
				return int(subType), b
			}
			// Infer content type when #5 is absent.
			switch fn {
			case 101:
				return MsgText, b
			case 102:
				return MsgFile, b
			case 103:
				return MsgImage, b
			case 105:
				return MsgLink, b
			case 106:
				return MsgLocation, b
			case 107:
				return MsgVoice, b
			case 108:
				return MsgVideo, b
			default:
				return MsgText, b
			}
		}
	}
	if hasType {
		return int(subType), nil
	}
	return MsgText, nil
}

func decodeMergedForwardMessage(ct int, payload []byte, users map[int64]string, depth int) DecodedMessage {
	m := FieldMap(payload)
	title := FirstString(m, 2)
	var items []ForwardItem
	var summaryLines []string

	for _, raw := range AllBytes(m, 1) {
		zm := FieldMap(raw)
		senderUID, _ := FirstVarint(zm, 1)
		sendTime, _ := FirstVarint(zm, 2)
		senderName := FirstString(zm, 11)
		if senderName == "" && senderUID != 0 && users != nil {
			senderName = users[int64(senderUID)]
		}
		avatarURL := FirstString(zm, 12)
		corpName := FirstString(zm, 14)
		appInfo := decodeAppInfoField(FirstBytes(zm, 16))

		subCT, subPayload := extractSubContent(zm)
		subDecoded := decodeMessage(subCT, subPayload, users, depth+1)

		items = append(items, ForwardItem{
			SenderUID:   int64(senderUID),
			SenderName:  senderName,
			AvatarURL:   avatarURL,
			CorpName:    corpName,
			SendTime:    int64(sendTime),
			ContentType: subCT,
			AppInfo:     appInfo,
			Message:     &subDecoded,
		})

		preview := subDecoded.Text
		if subDecoded.Kind != "文本" {
			if preview != "" {
				preview = "[" + subDecoded.Kind + "] " + preview
			} else {
				preview = "[" + subDecoded.Kind + "]"
			}
		}
		if senderName != "" {
			summaryLines = append(summaryLines, senderName+": "+preview)
		} else if preview != "" {
			summaryLines = append(summaryLines, preview)
		}
	}

	text := strings.Join(summaryLines, "\n")
	if title != "" && text != "" {
		text = title + "\n" + text
	} else if title != "" {
		text = title
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "合并转发",
		Text:        text,
		Forward: &ForwardMeta{
			Title: title,
			Items: items,
		},
	}
}

func decodeGraphicMixedMessage(ct int, payload []byte, users map[int64]string, depth int) DecodedMessage {
	m := FieldMap(payload)
	var segments []MixedSegment
	var allMentions []MentionInfo
	var textParts []string
	var firstMedia *MediaMeta

	for _, raw := range AllBytes(m, 1) {
		zm := FieldMap(raw)
		subCT, subPayload := extractSubContent(zm)
		subDecoded := decodeMessage(subCT, subPayload, users, depth+1)

		seg := MixedSegment{
			ContentType: subCT,
			Text:        subDecoded.Text,
			Mentions:    subDecoded.Mentions,
			Media:       subDecoded.Media,
		}
		switch subDecoded.Kind {
		case "文本":
			seg.Type = "text"
			if subDecoded.Text != "" {
				textParts = append(textParts, subDecoded.Text)
			}
			allMentions = append(allMentions, subDecoded.Mentions...)
		case "图片", "表情":
			seg.Type = "image"
			textParts = append(textParts, "[图片]")
			if firstMedia == nil && subDecoded.Media != nil {
				firstMedia = subDecoded.Media
			}
		case "文件":
			seg.Type = "file"
			if subDecoded.Text != "" {
				textParts = append(textParts, "[文件] "+subDecoded.Text)
			} else {
				textParts = append(textParts, "[文件]")
			}
			if firstMedia == nil && subDecoded.Media != nil {
				firstMedia = subDecoded.Media
			}
		default:
			seg.Type = "other"
			if subDecoded.Text != "" {
				textParts = append(textParts, subDecoded.Text)
			}
		}
		segments = append(segments, seg)
	}

	return DecodedMessage{
		ContentType: ct,
		Kind:        "图文",
		Text:        strings.Join(textParts, "\n"),
		Mentions:    allMentions,
		Media:       firstMedia,
		MixedItems:  segments,
	}
}

func decodeSecurityNoticeMessage(ct int, payload []byte) DecodedMessage {
	m := FieldMap(payload)
	body2 := FirstString(m, 2)
	body5 := FirstString(m, 5)
	btn := FirstString(m, 3)
	targetUID, _ := FirstVarint(m, 4)
	body := JoinUnique([]string{body2, body5}, "\n")
	var targets []int64
	if targetUID > 0 {
		targets = []int64{int64(targetUID)}
	}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "系统消息",
		Text:        body,
		Card: &CardMeta{
			Title:      "安全通知",
			Desc:       body,
			ActionText: btn,
			CardKind:   "oa",
		},
		SystemEvent: &SystemEventMeta{
			EventType:  "security_notice",
			TargetUIDs: targets,
			RawText:    body,
		},
	}
}

func parseUIDList(raw string) []int64 {
	matches := uidTokenRe.FindAllString(raw, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(matches))
	out := make([]int64, 0, len(matches))
	for _, tok := range matches {
		id, err := strconv.ParseInt(tok, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func formatUIDNames(uids []int64, users map[int64]string) string {
	names := make([]string, 0, len(uids))
	for _, uid := range uids {
		name := ""
		if users != nil {
			name = StripInvisibles(users[uid])
		}
		if name == "" {
			name = strconv.FormatInt(uid, 10)
		}
		names = append(names, name)
	}
	return JoinUnique(names, "、")
}

func decodeSystemMessage(ct int, payload []byte, users map[int64]string) DecodedMessage {
	rawUTF8 := StripInvisibles(DecodeUTF8(payload))
	m := FieldMap(payload)

	switch ct {
	case MsgSystemGroupRenamed: // 1001
		ev := &SystemEventMeta{EventType: "group_renamed", RawText: rawUTF8}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, 0, users),
			SystemEvent: ev,
		}

	case MsgSystemMemberJoined: // 1002
		uids := parseUIDList(rawUTF8)
		ev := &SystemEventMeta{EventType: "member_joined", TargetUIDs: uids, RawText: rawUTF8}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, 0, users),
			SystemEvent: ev,
		}

	case MsgSystemSingleMember: // 1003
		uids := parseUIDList(rawUTF8)
		ev := &SystemEventMeta{EventType: "single_member", TargetUIDs: uids, RawText: rawUTF8}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, 0, users),
			SystemEvent: ev,
		}

	case MsgSystemMemberList: // 1004
		uids := parseUIDList(rawUTF8)
		ev := &SystemEventMeta{EventType: "member_list", TargetUIDs: uids, RawText: rawUTF8}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, 0, users),
			SystemEvent: ev,
		}

	case MsgSystemDismissed: // 1005
		ev := &SystemEventMeta{EventType: "group_dismissed", RawText: rawUTF8}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, 0, users),
			SystemEvent: ev,
		}

	case MsgSystemGroupCreated: // 1006
		uids := parseUIDList(rawUTF8)
		ev := &SystemEventMeta{EventType: "group_created", TargetUIDs: uids, RawText: rawUTF8}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, 0, users),
			SystemEvent: ev,
		}

	case MsgSystemNotice: // 1011
		kind := "系统消息"
		evType := "notice"
		if strings.Contains(rawUTF8, "撤回") {
			kind = "已撤回"
			evType = "revoked"
		}
		ev := &SystemEventMeta{EventType: evType, RawText: rawUTF8}
		return DecodedMessage{
			ContentType: ct,
			Kind:        kind,
			Text:        rawUTF8,
			SystemEvent: ev,
		}

	case MsgSystemCallEnded: // 1018
		text3 := FirstString(m, 3)
		dur, _ := FirstVarint(m, 4)
		callUUID := FirstString(m, 5)
		if text3 == "" {
			text3 = rawUTF8
		}
		ev := &SystemEventMeta{EventType: "call_ended", RawText: text3}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "通话记录",
			Text:        text3,
			Card: &CardMeta{
				Title:        "视频通话",
				Desc:         text3,
				CallDuration: int(dur),
				CallRoomKey:  callUUID,
				CardKind:     "call",
			},
			SystemEvent: ev,
		}

	case MsgSystemRoleChanged: // 1022
		var targetUIDs []int64
		var rawActions []string
		var entries []RoleChangeEntry
		for _, entry := range AllBytes(m, 1) {
			em := FieldMap(entry)
			uid, _ := FirstVarint(em, 1)
			action := StripInvisibles(FirstString(em, 2))
			if uid > 0 {
				targetUIDs = append(targetUIDs, int64(uid))
			}
			if action != "" {
				rawActions = append(rawActions, action)
			}
			if uid > 0 || action != "" {
				entries = append(entries, RoleChangeEntry{UID: int64(uid), Action: action})
			}
		}
		rawJoined := JoinUnique(rawActions, "\n")
		ev := &SystemEventMeta{
			EventType:   "role_changed",
			TargetUIDs:  targetUIDs,
			RawText:     rawJoined,
			RoleEntries: entries,
		}
		txt := RenderSystemEvent(ev, 0, users)
		if txt == "" {
			txt = rawJoined
		}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        txt,
			SystemEvent: ev,
		}

	case MsgSystemMemberLeft: // 1023
		uid, _ := FirstVarint(m, 1)
		var targets []int64
		if uid > 0 {
			targets = []int64{int64(uid)}
		}
		ev := &SystemEventMeta{
			EventType:  "member_left",
			ActorUID:   int64(uid),
			TargetUIDs: targets,
		}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, int64(uid), users),
			SystemEvent: ev,
		}

	case MsgSystemInviteAction: // 1043
		actor, _ := FirstVarint(m, 1)
		var targets []int64
		for _, u := range AllVarints(m, 2) {
			targets = append(targets, int64(u))
		}
		code, _ := FirstVarint(m, 3)
		ev := &SystemEventMeta{
			EventType:  "invite_confirm",
			ActorUID:   int64(actor),
			TargetUIDs: targets,
			ActionCode: int64(code),
		}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, int64(actor), users),
			SystemEvent: ev,
		}

	case MsgSystemBatchMember: // 1051
		subType, _ := FirstVarint(m, 1)
		actor, _ := FirstVarint(m, 2)
		var targets []int64
		for _, u := range AllVarints(m, 3) {
			targets = append(targets, int64(u))
		}
		ev := &SystemEventMeta{
			EventType:  "batch_member",
			SubType:    int64(subType),
			ActorUID:   int64(actor),
			TargetUIDs: targets,
		}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, int64(actor), users),
			SystemEvent: ev,
		}

	case MsgSystemMsgPinned: // 1052
		if rawUTF8 == "" {
			rawUTF8 = "置顶了一条消息"
		}
		ev := &SystemEventMeta{EventType: "msg_pinned", RawText: rawUTF8}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, 0, users),
			SystemEvent: ev,
		}

	case MsgSystemLocalError: // 1054
		txt := FirstString(m, 2)
		if txt == "" {
			txt = rawUTF8
		}
		ev := &SystemEventMeta{EventType: "local_error", RawText: txt}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        txt,
			SystemEvent: ev,
		}

	case MsgSystemMsgUnpinned: // 1055
		if rawUTF8 == "" {
			rawUTF8 = "取消了消息置顶"
		}
		ev := &SystemEventMeta{EventType: "msg_unpinned", RawText: rawUTF8}
		return DecodedMessage{
			ContentType: ct,
			Kind:        "系统消息",
			Text:        RenderSystemEvent(ev, 0, users),
			SystemEvent: ev,
		}
	}

	ev := &SystemEventMeta{EventType: "system", RawText: rawUTF8}
	return DecodedMessage{
		ContentType: ct,
		Kind:        "系统消息",
		Text:        rawUTF8,
		SystemEvent: ev,
	}
}

// RenderSystemEvent renders a natural Chinese description of a SystemEventMeta using
// an optional senderUID (from MESSAGE.sender_id or extracontent.#1031) and user map.
func RenderSystemEvent(ev *SystemEventMeta, senderUID int64, users map[int64]string) string {
	if ev == nil {
		return ""
	}
	actorUID := ev.ActorUID
	if actorUID == 0 {
		actorUID = senderUID
	}
	actorName := ""
	if actorUID != 0 && users != nil {
		actorName = StripInvisibles(users[actorUID])
	}
	targetNames := ""
	if len(ev.TargetUIDs) > 0 {
		targetNames = formatUIDNames(ev.TargetUIDs, users)
	}

	switch ev.EventType {
	case "group_renamed":
		if ev.RawText == "" {
			return "修改了群名称"
		}
		if actorName != "" {
			return actorName + "修改群名为“" + ev.RawText + "”"
		}
		return "修改群名为“" + ev.RawText + "”"
	case "member_joined", "group_created":
		if actorName != "" && targetNames != "" {
			return actorName + "邀请了" + targetNames + "加入群聊"
		}
		if targetNames != "" {
			return targetNames + "加入了群聊"
		}
		return ev.RawText
	case "member_left":
		if actorName != "" {
			return actorName + "退出了群聊"
		}
		if targetNames != "" {
			return targetNames + "退出了群聊"
		}
		return "成员退出了群聊"
	case "group_dismissed":
		if ev.RawText != "" {
			return ev.RawText
		}
		return "群聊已解散"
	case "invite_confirm", "batch_member":
		if actorName != "" && targetNames != "" {
			return actorName + "邀请了" + targetNames + "加入群聊"
		}
		if targetNames != "" {
			return "相关成员：" + targetNames
		}
		return ev.RawText
	case "msg_pinned":
		raw := ev.RawText
		if raw == "" {
			raw = "置顶了一条消息"
		}
		if actorName != "" && !strings.HasPrefix(raw, actorName) {
			return actorName + raw
		}
		return raw
	case "msg_unpinned":
		raw := ev.RawText
		if raw == "" {
			raw = "取消了消息置顶"
		}
		if actorName != "" && !strings.HasPrefix(raw, actorName) {
			return actorName + raw
		}
		return raw
	case "role_changed":
		if len(ev.RoleEntries) > 0 {
			lines := make([]string, 0, len(ev.RoleEntries))
			for _, entry := range ev.RoleEntries {
				action := StripInvisibles(entry.Action)
				if action == "" {
					continue
				}
				if entry.UID > 0 && users != nil {
					if name := StripInvisibles(users[entry.UID]); name != "" && !strings.Contains(action, name) {
						lines = append(lines, name+action)
						continue
					}
				}
				lines = append(lines, action)
			}
			if rendered := JoinUnique(lines, "\n"); rendered != "" {
				return rendered
			}
		}
		if ev.RawText != "" {
			rawLines := strings.Split(ev.RawText, "\n")
			if len(rawLines) > 1 {
				if len(rawLines) == len(ev.TargetUIDs) {
					lines := make([]string, 0, len(rawLines))
					for i, rawLine := range rawLines {
						action := StripInvisibles(rawLine)
						if action == "" {
							continue
						}
						uid := ev.TargetUIDs[i]
						if uid > 0 && users != nil {
							if name := StripInvisibles(users[uid]); name != "" && !strings.Contains(action, name) {
								lines = append(lines, name+action)
								continue
							}
						}
						lines = append(lines, action)
					}
					if rendered := JoinUnique(lines, "\n"); rendered != "" {
						return rendered
					}
				}
				return ev.RawText
			}
			if targetNames != "" && !strings.Contains(ev.RawText, targetNames) {
				return targetNames + ev.RawText
			}
		}
		return ev.RawText
	case "single_member", "member_list":
		if targetNames != "" {
			return targetNames
		}
		return ev.RawText
	case "revoked":
		if actorName != "" {
			return actorName + "撤回了一条消息"
		}
		if ev.RawText != "" {
			return ev.RawText
		}
		return "该消息已被撤回"
	default:
		return ev.RawText
	}
}

// DecodeMessageSnapshot decodes a serialized Message protobuf snapshot
// (CONVERSATION.last_message_content or Collection.db tb_favorite.data.#6.#1).
func DecodeMessageSnapshot(blob []byte, users map[int64]string) *MessageSnapshot {
	if len(blob) == 0 {
		return nil
	}
	m := FieldMap(blob)
	if len(m) == 0 {
		return nil
	}
	lid, _ := FirstVarint(m, 1)
	rid, _ := FirstVarint(m, 2)
	convType, _ := FirstVarint(m, 3)
	convID, _ := FirstVarint(m, 4)
	seq, _ := FirstVarint(m, 5)
	senderUID, _ := FirstVarint(m, 6)
	ct, hasCT := FirstVarint(m, 7)
	sendTime, _ := FirstVarint(m, 8)
	contentBytes := FirstBytes(m, 10)
	flag, _ := FirstVarint(m, 12)
	appInfo := decodeAppInfoField(FirstBytes(m, 13))
	extrasBytes := FirstBytes(m, 15)
	extraContentBytes := FirstBytes(m, 19)

	snap := &MessageSnapshot{
		LID:         int64(lid),
		RID:         int64(rid),
		ConvType:    int(convType),
		ConvID:      int64(convID),
		Seq:         int64(seq),
		SenderUID:   int64(senderUID),
		ContentType: int(ct),
		SendTime:    int64(sendTime),
		Flag:        int64(flag),
		AppInfo:     appInfo,
	}
	if hasCT || len(contentBytes) > 0 {
		dec := DecodeMessage(int(ct), contentBytes, users)
		snap.Decoded = &dec
	}
	if len(extrasBytes) > 0 {
		snap.Extras = DecodeMessageExtras(extrasBytes)
	}
	if len(extraContentBytes) > 0 {
		snap.ExtraContent = DecodeMessageExtraContentWithUsers(extraContentBytes, users)
	}
	return snap
}
