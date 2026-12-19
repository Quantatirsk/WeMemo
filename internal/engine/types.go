package engine

import (
	"strconv"
	"strings"

	"wememo/internal/protobuf"
)

// FormatID converts a 64-bit integer ID into a lossless base-10 string for JSON/JS transport,
// returning "" when id == 0 so omitempty fields omit empty IDs cleanly.
func FormatID(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

func formatID(id int64) string {
	return FormatID(id)
}

// ParseID parses a base-10 64-bit ID string from JSON/RPC input into native int64.
// Returns 0 for "", "0", "-1", or any invalid string.
func ParseID(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" || s == "-1" {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func parseID(s string) int64 {
	return ParseID(s)
}

// EngineCounts summarizes high-level record totals across mirrored WeCom databases.
type EngineCounts struct {
	Conversations int `json:"conversations"`
	Messages      int `json:"messages"`
	Users         int `json:"users"`
	Departments   int `json:"departments"`
	Favorites     int `json:"favorites"`
}

// ConvSummary represents one conversation item in the chat list sidebar.
type ConvSummary struct {
	LID             string `json:"lid"`
	RID             string `json:"rid"`
	ConvType        int    `json:"convType"`
	Category        string `json:"category"` // "dm" | "group" | "app" | "wedoc" | "filehelper" | "system"
	Title            string   `json:"title"`
	AvatarURL        string   `json:"avatarUrl,omitempty"`
	MemberAvatarURLs []string `json:"memberAvatarUrls,omitempty"`
	MemberNames      []string `json:"memberNames,omitempty"`
	MemberCount      int      `json:"memberCount"`
	MessageCount    int    `json:"messageCount"`
	IsSticky        bool   `json:"isSticky"`
	IsMuted         bool   `json:"isMuted"`
	IsExited        bool   `json:"isExited"`
	IsHidden        bool   `json:"isHidden"`
	SortTime        int64  `json:"sortTime"`
	LastTimeText    string `json:"lastTimeText,omitempty"`
	LastPreview     string `json:"lastPreview,omitempty"`
	LastSenderName  string `json:"lastSenderName,omitempty"`
	Draft           string `json:"draft,omitempty"`
	MentionCount    int    `json:"mentionCount,omitempty"`
	HasAnnouncement bool   `json:"hasAnnouncement,omitempty"`
	PinnedCount     int    `json:"pinnedCount,omitempty"`
	PeerUID        string `json:"peerUid,omitempty"`
	PeerJob        string `json:"peerJob,omitempty"`
	PeerRemark     string `json:"peerRemark,omitempty"`
	PeerWorkStatus string `json:"peerWorkStatus,omitempty"`
	PeerDeptShort  string `json:"peerDeptShort,omitempty"`
	PeerMobile     string `json:"peerMobile,omitempty"`
	PeerPhone      string `json:"peerPhone,omitempty"`
	WeDocURL       string `json:"weDocUrl,omitempty"`
	WeDocTitle     string `json:"weDocTitle,omitempty"`
}

// ConvFilter controls conversation list tab filtering, search, and pagination.
type ConvFilter struct {
	Tab           string `json:"tab"` // "all" | "dm" | "group" | "app" | "wedoc" | "pinned" | "muted" | "archived"
	Query         string `json:"query"`
	IncludeHidden bool   `json:"includeHidden,omitempty"`
	Offset        int    `json:"offset"`
	Limit         int    `json:"limit"`
}

// ConvTabCounts reports conversation totals per navigation tab.
type ConvTabCounts struct {
	All      int `json:"all"`
	DM       int `json:"dm"`
	Group    int `json:"group"`
	App      int `json:"app"`
	WeDoc    int `json:"weDoc"`
	Pinned   int `json:"pinned"`
	Muted    int `json:"muted"`
	Archived int `json:"archived"`
}

// ConvPage is a paginated slice of conversation summaries plus tab counts.
type ConvPage struct {
	Items   []ConvSummary `json:"items"`
	Total   int           `json:"total"`
	Offset  int           `json:"offset"`
	HasMore bool          `json:"hasMore"`
	Counts  ConvTabCounts `json:"counts"`
}

// MessageWindowReq requests a virtual-scroll slice of messages inside one conversation.
type MessageWindowReq struct {
	ConvLID   string `json:"convLid"`
	Kind      string `json:"kind,omitempty"`   // "" | "图片" | "文件" | "语音" | "视频" | "链接" | "合并转发" | "群公告" | "@我"
	Query     string `json:"query,omitempty"`
	Sender    string `json:"sender,omitempty"` // sender name substring or numeric UID
	Year      int    `json:"year,omitempty"`
	Month     int    `json:"month,omitempty"`
	Day       int    `json:"day,omitempty"`
	AnchorLID string `json:"anchorLid,omitempty"`
	Offset    int    `json:"offset"`
	Limit     int    `json:"limit"`
}

// QuoteInfo represents a resolved quote/reply header with jump target metadata.
type QuoteInfo struct {
	SenderUID     string `json:"senderUid,omitempty"`
	SenderName    string `json:"senderName,omitempty"`
	SendTime      int64  `json:"sendTime,omitempty"`
	TimeText      string `json:"timeText,omitempty"`
	Preview       string `json:"preview,omitempty"`
	PreviewKind   string `json:"previewKind,omitempty"`
	TargetLID     string `json:"targetLid,omitempty"`
	TargetConvLID string `json:"targetConvLid,omitempty"`
}

// MentionItem represents a resolved @mention inside a rich text message with lossless string UID.
type MentionItem struct {
	UID   string `json:"uid"`
	Name  string `json:"name"`
	IsAll bool   `json:"isAll,omitempty"`
}

// ContactCardItem holds structured contact business card metadata (ct=41) with lossless string IDs.
type ContactCardItem struct {
	UID       string `json:"uid,omitempty"`
	Name      string `json:"name,omitempty"`
	CorpName  string `json:"corpName,omitempty"`
	Job       string `json:"job,omitempty"`
	AvatarURL string `json:"avatarUrl,omitempty"`
	CorpID    string `json:"corpId,omitempty"`
}

// CardItem holds structured card data for OA, article, WeDoc, WeDrive, MiniProgram,
// call, announcement, and dynamic cards with lossless string IDs.
type CardItem struct {
	Title            string                 `json:"title,omitempty"`
	Desc             string                 `json:"desc,omitempty"`
	URL              string                 `json:"url,omitempty"`
	ActionText       string                 `json:"actionText,omitempty"`
	IconURL          string                 `json:"iconUrl,omitempty"`
	Source           string                 `json:"source,omitempty"`
	Articles         []protobuf.ArticleItem `json:"articles,omitempty"`
	WeDocID          string                 `json:"weDocId,omitempty"`
	WeDriveLink      string                 `json:"weDriveLink,omitempty"`
	SpaceID          string                 `json:"spaceId,omitempty"`
	FileID           string                 `json:"fileId,omitempty"`
	AppID            string                 `json:"appId,omitempty"`
	AppUserName      string                 `json:"appUserName,omitempty"`
	PagePath         string                 `json:"pagePath,omitempty"`
	Creator          string                 `json:"creator,omitempty"`
	CreatorUID       string                 `json:"creatorUid,omitempty"`
	PublishTime      int64                  `json:"publishTime,omitempty"`
	CallStatus       int                    `json:"callStatus,omitempty"`
	CallDuration     int                    `json:"callDuration,omitempty"`
	CallRoomKey      string                 `json:"callRoomKey,omitempty"`
	CallParticipants []string               `json:"callParticipants,omitempty"`
	RawJSON          string                 `json:"rawJson,omitempty"`
	CardKind         string                 `json:"cardKind,omitempty"`
}

// WeDocPreviewItem holds inline WeDoc preview metadata with lossless string IDs.
type WeDocPreviewItem struct {
	URL        string `json:"url,omitempty"`
	Title      string `json:"title,omitempty"`
	DocID      string `json:"docId,omitempty"`
	CreatorUID string `json:"creatorUid,omitempty"`
	CorpID     string `json:"corpId,omitempty"`
	ThumbURL   string `json:"thumbUrl,omitempty"`
	SCode      string `json:"scode,omitempty"`
}

func mentionItemsFromProto(ms []protobuf.MentionInfo) []MentionItem {
	if len(ms) == 0 {
		return nil
	}
	out := make([]MentionItem, len(ms))
	for i, m := range ms {
		out[i] = MentionItem{
			UID:   formatID(m.UID),
			Name:  m.Name,
			IsAll: m.IsAll,
		}
	}
	return out
}

func contactCardItemFromProto(cc *protobuf.ContactCardMeta) *ContactCardItem {
	if cc == nil {
		return nil
	}
	return &ContactCardItem{
		UID:       formatID(cc.UID),
		Name:      cc.Name,
		CorpName:  cc.CorpName,
		Job:       cc.Job,
		AvatarURL: cc.AvatarURL,
		CorpID:    formatID(cc.CorpID),
	}
}

func cardItemFromProto(c *protobuf.CardMeta) *CardItem {
	if c == nil {
		return nil
	}
	var participants []string
	if len(c.CallParticipants) > 0 {
		participants = make([]string, 0, len(c.CallParticipants))
		for _, uid := range c.CallParticipants {
			if s := formatID(uid); s != "" {
				participants = append(participants, s)
			}
		}
	}
	var articles []protobuf.ArticleItem
	if len(c.Articles) > 0 {
		articles = append([]protobuf.ArticleItem(nil), c.Articles...)
	}
	return &CardItem{
		Title:            c.Title,
		Desc:             c.Desc,
		URL:              c.URL,
		ActionText:       c.ActionText,
		IconURL:          c.IconURL,
		Source:           c.Source,
		Articles:         articles,
		WeDocID:          c.WeDocID,
		WeDriveLink:      c.WeDriveLink,
		SpaceID:          c.SpaceID,
		FileID:           c.FileID,
		AppID:            c.AppID,
		AppUserName:      c.AppUserName,
		PagePath:         c.PagePath,
		Creator:          c.Creator,
		CreatorUID:       formatID(c.CreatorUID),
		PublishTime:      c.PublishTime,
		CallStatus:       c.CallStatus,
		CallDuration:     c.CallDuration,
		CallRoomKey:      c.CallRoomKey,
		CallParticipants: participants,
		RawJSON:          c.RawJSON,
		CardKind:         c.CardKind,
	}
}

func weDocPreviewItemFromProto(wp *protobuf.WeDocPreview) *WeDocPreviewItem {
	if wp == nil {
		return nil
	}
	return &WeDocPreviewItem{
		URL:        wp.URL,
		Title:      wp.Title,
		DocID:      wp.DocID,
		CreatorUID: formatID(wp.CreatorUID),
		CorpID:     formatID(wp.CorpID),
		ThumbURL:   wp.ThumbURL,
		SCode:      wp.SCode,
	}
}

// MessageMedia holds flattened resolved local media URLs and metadata for one attachment.
type MessageMedia struct {
	MediaURL     string `json:"mediaUrl,omitempty"`
	AudioWavURL  string `json:"audioWavUrl,omitempty"`
	MediaExists  bool   `json:"mediaExists"`
	MediaMime    string `json:"mediaMime,omitempty"`
	LocalPath    string `json:"localPath,omitempty"`
	FileName     string `json:"fileName,omitempty"`
	FileSize     int64  `json:"fileSize,omitempty"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	Duration     int    `json:"duration,omitempty"`
	IsPosterOnly bool   `json:"isPosterOnly,omitempty"`
	ExternalURL  string `json:"externalUrl,omitempty"`
	ThumbURL     string `json:"thumbUrl,omitempty"`
	WeDriveKey   string `json:"weDriveKey,omitempty"`
}

// MixedItem represents one segment in a ct=123 graphic-mixed message with resolved media URL.
type MixedItem struct {
	Type        string        `json:"type"` // "text" | "image" | "file" | "other"
	ContentType int           `json:"contentType,omitempty"`
	Text        string        `json:"text,omitempty"`
	Mentions    []MentionItem `json:"mentions,omitempty"`
	Media       *MessageMedia `json:"media,omitempty"`
}

// MessageItem is the fully decoded, media-resolved message DTO rendered in the chat timeline.
type MessageItem struct {
	LID              string                 `json:"lid"`
	RID              string                 `json:"rid"`
	ConvLID          string                 `json:"convLid"`
	SendTime         int64                  `json:"sendTime"`
	TimeText         string                 `json:"timeText"`
	DateKey          string                 `json:"dateKey"`
	SenderUID        string                 `json:"senderUid"`
	SenderName       string                 `json:"senderName"`
	SenderAvatarURL  string                 `json:"senderAvatarUrl,omitempty"`
	SenderJob        string                 `json:"senderJob,omitempty"`
	SenderRemark     string                 `json:"senderRemark,omitempty"`
	SenderWorkStatus string                 `json:"senderWorkStatus,omitempty"`
	IsSelf           bool                   `json:"isSelf"`
	ContentType      int                    `json:"contentType"`
	Kind             string                 `json:"kind"`
	Text             string                 `json:"text,omitempty"`
	Mentions         []MentionItem          `json:"mentions,omitempty"`
	Media            *MessageMedia          `json:"media,omitempty"`
	Card             *CardItem              `json:"card,omitempty"`
	ContactCard      *ContactCardItem       `json:"contactCard,omitempty"`
	Location         *protobuf.LocationMeta `json:"location,omitempty"`
	ForwardCount     int                    `json:"forwardCount,omitempty"`
	ForwardTitle     string                 `json:"forwardTitle,omitempty"`
	MixedItems       []MixedItem            `json:"mixedItems,omitempty"`
	SystemText       string                 `json:"systemText,omitempty"`
	AIMarkdown       string                 `json:"aiMarkdown,omitempty"`
	WeDocPreview     *WeDocPreviewItem      `json:"weDocPreview,omitempty"`
	VoiceTranscript  string                 `json:"voiceTranscript,omitempty"`
	Quote            *QuoteInfo             `json:"quote,omitempty"`
	ReadCount        int                    `json:"readCount,omitempty"`
	UnreadCount      int                    `json:"unreadCount,omitempty"`
	HasMentionMe     bool                   `json:"hasMentionMe,omitempty"`
	IsRevoked        bool                   `json:"isRevoked,omitempty"`
	IsScheduled      bool                   `json:"isScheduled,omitempty"`
	IsAnnouncement   bool                   `json:"isAnnouncement,omitempty"`
}

// MessageWindowResp returns one contiguous window of messages and scroll bounds.
type MessageWindowResp struct {
	Conv        ConvSummary   `json:"conv"`
	Items       []MessageItem `json:"items"`
	Total       int           `json:"total"`
	Offset      int           `json:"offset"`
	AnchorIndex int           `json:"anchorIndex"`
	HasBefore   bool          `json:"hasBefore"`
	HasAfter    bool          `json:"hasAfter"`
}

// MiniUser is a compact colleague identity used in read receipts and lists.
type MiniUser struct {
	UID        string `json:"uid"`
	Name       string `json:"name"`
	AvatarURL  string `json:"avatarUrl,omitempty"`
	Job        string `json:"job,omitempty"`
	Remark     string `json:"remark,omitempty"`
	WorkStatus string `json:"workStatus,omitempty"`
	DeptShort  string `json:"deptShort,omitempty"`
}

// ReadReceiptDetail lists resolved read and unread recipients for a group/DM message.
type ReadReceiptDetail struct {
	MsgLID      string     `json:"msgLid"`
	ReadCount   int        `json:"readCount"`
	UnreadCount int        `json:"unreadCount"`
	ReadUsers   []MiniUser `json:"readUsers"`
	UnreadUsers []MiniUser `json:"unreadUsers"`
}

// SenderOption describes a participant option for sender dropdown filters.
type SenderOption struct {
	UID   string `json:"uid"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// FilterMeta supplies available Beijing-time years and active senders for filter pickers.
type FilterMeta struct {
	Years   []int          `json:"years"`
	Senders []SenderOption `json:"senders"`
}

// GlobalSearchReq describes an archive-wide message search query.
type GlobalSearchReq struct {
	Tab    string `json:"tab,omitempty"`
	Query  string `json:"query"`
	Sender string `json:"sender,omitempty"`
	Year   int    `json:"year,omitempty"`
	Month  int    `json:"month,omitempty"`
	Day    int    `json:"day,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// SearchHit represents one matching message from GlobalSearchReq.
type SearchHit struct {
	ConvLID   string `json:"convLid"`
	MsgLID    string `json:"msgLid"`
	Title     string `json:"title"`
	Category  string `json:"category"`
	SenderUID string `json:"senderUid"`
	Sender    string `json:"sender"`
	Kind      string `json:"kind"`
	Text      string `json:"text"`
	SendTime  int64  `json:"sendTime"`
	TimeText  string `json:"timeText"`
}

// ForwardEntryItem is one message inside a merged-forward record.
type ForwardEntryItem struct {
	SenderUID       string                 `json:"senderUid,omitempty"`
	SenderName      string                 `json:"senderName"`
	SenderAvatarURL string                 `json:"senderAvatarUrl,omitempty"`
	CorpName        string                 `json:"corpName,omitempty"`
	SendTime     int64                  `json:"sendTime,omitempty"`
	TimeLabel    string                 `json:"timeLabel,omitempty"`
	DateHeader   string                 `json:"dateHeader,omitempty"`
	ContentType  int                    `json:"contentType"`
	Kind         string                 `json:"kind"`
	Text         string                 `json:"text,omitempty"`
	Media        *MessageMedia          `json:"media,omitempty"`
	Card         *CardItem              `json:"card,omitempty"`
	ContactCard  *ContactCardItem       `json:"contactCard,omitempty"`
	Location     *protobuf.LocationMeta `json:"location,omitempty"`
	ForwardCount int                    `json:"forwardCount,omitempty"`
	ForwardTitle string                 `json:"forwardTitle,omitempty"`
	SubItems     []ForwardEntryItem     `json:"subItems,omitempty"`
}

// ForwardDateGroup groups forwarded entries by Beijing calendar day.
type ForwardDateGroup struct {
	DateHeader string             `json:"dateHeader"`
	Items      []ForwardEntryItem `json:"items"`
}

// ForwardDetail is the structured view of a ct=4 merged-forward message.
type ForwardDetail struct {
	MsgLID     string             `json:"msgLid"`
	ConvLID    string             `json:"convLid"`
	Title      string             `json:"title"`
	TotalCount int                `json:"totalCount"`
	Groups     []ForwardDateGroup `json:"groups"`
}

// MemberItem describes a participant in the conversation inspector drawer.
type MemberItem struct {
	UID          string `json:"uid"`
	Name         string `json:"name"`
	AvatarURL    string `json:"avatarUrl,omitempty"`
	Job          string `json:"job,omitempty"`
	Remark       string `json:"remark,omitempty"`
	WorkStatus   string `json:"workStatus,omitempty"`
	DeptShort    string `json:"deptShort,omitempty"`
	IsAdmin      bool   `json:"isAdmin,omitempty"`
	IsCreator    bool   `json:"isCreator,omitempty"`
	JoinTime     int64  `json:"joinTime,omitempty"`
	JoinTimeText string `json:"joinTimeText,omitempty"`
	InviterUID   string `json:"inviterUid,omitempty"`
	InviterName  string `json:"inviterName,omitempty"`
}

// AnnouncementInfo describes a group's current announcement.
type AnnouncementInfo struct {
	Text          string `json:"text"`
	PublishTime   int64  `json:"publishTime,omitempty"`
	TimeText      string `json:"timeText,omitempty"`
	PublisherUID  string `json:"publisherUid,omitempty"`
	PublisherName string `json:"publisherName,omitempty"`
}

// PinnedMessageItem describes one pinned message resolved via MSG_APPINFO.
type PinnedMessageItem struct {
	PinnerUID     string `json:"pinnerUid,omitempty"`
	PinnerName    string `json:"pinnerName,omitempty"`
	PinTime       int64  `json:"pinTime,omitempty"`
	PinTimeText   string `json:"pinTimeText,omitempty"`
	AppInfo       string `json:"appInfo,omitempty"`
	TargetLID     string `json:"targetLid,omitempty"`
	TargetConvLID string `json:"targetConvLid,omitempty"`
	SenderUID     string `json:"senderUid,omitempty"`
	SenderName    string `json:"senderName,omitempty"`
	Kind          string `json:"kind,omitempty"`
	Preview       string `json:"preview,omitempty"`
	SendTimeText  string `json:"sendTimeText,omitempty"`
}

// SharedMediaItem describes a shared file, image, or link inside a conversation inspector.
type SharedMediaItem struct {
	MsgLID     string `json:"msgLid"`
	ConvLID    string `json:"convLid"`
	SenderUID  string `json:"senderUid"`
	SenderName string `json:"senderName"`
	SendTime   int64  `json:"sendTime"`
	TimeText   string `json:"timeText"`
	Kind       string `json:"kind"`
	Title      string `json:"title,omitempty"`
	Desc       string `json:"desc,omitempty"`
	URL        string `json:"url,omitempty"`
	FileName   string `json:"fileName,omitempty"`
	FileSize   int64  `json:"fileSize,omitempty"`
	Ext        string `json:"ext,omitempty"`
	MediaURL   string `json:"mediaUrl,omitempty"`
	LocalPath  string `json:"localPath,omitempty"`
	Exists     bool   `json:"exists"`
	MediaMime  string `json:"mediaMime,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
}

// CachedDocumentItem describes a locally cached, assistant-readable document attachment from chat history.
type CachedDocumentItem struct {
	MsgLID     string `json:"msgLid"`
	ConvLID    string `json:"convLid"`
	ConvTitle  string `json:"convTitle"`
	SenderName string `json:"senderName,omitempty"`
	FileName   string `json:"fileName"`
	FileExt    string `json:"fileExt,omitempty"`
	FileSize   int64  `json:"fileSize,omitempty"`
	SendTime   int64  `json:"sendTime"`
	TimeText   string `json:"timeText"`
}

// ConvSidecar returns lightweight in-memory group members and announcement banner
// without touching SQLite or disk media, for fast conversation switching.
type ConvSidecar struct {
	Announcement *AnnouncementInfo `json:"announcement,omitempty"`
	Members      []MemberItem      `json:"members"`
}

// ConvInspector aggregates right-side drawer details for a conversation.
type ConvInspector struct {
	Conv           ConvSummary         `json:"conv"`
	Announcement   *AnnouncementInfo   `json:"announcement,omitempty"`
	PinnedMessages []PinnedMessageItem `json:"pinnedMessages"`
	Members        []MemberItem        `json:"members"`
	SharedFiles    []SharedMediaItem   `json:"sharedFiles"`
	SharedImages   []SharedMediaItem   `json:"sharedImages"`
	SharedLinks    []SharedMediaItem   `json:"sharedLinks"`
	PeerProfile    *UserProfile        `json:"peerProfile,omitempty"`
	SharedGroups   []ConvSummary       `json:"sharedGroups,omitempty"`
}

// ContactItem represents one colleague entry in Hot Contacts, Org Tree, or Contact Search.
type ContactItem struct {
	UID        string `json:"uid"`
	Name       string `json:"name"`
	AvatarURL  string `json:"avatarUrl,omitempty"`
	Alias      string `json:"alias,omitempty"`
	AcctID     string `json:"acctId,omitempty"`
	Job        string `json:"job,omitempty"`
	Remark     string `json:"remark,omitempty"`
	WorkStatus string `json:"workStatus,omitempty"`
	DeptShort  string `json:"deptShort,omitempty"`
	DeptPath   string `json:"deptPath,omitempty"`
	Email      string `json:"email,omitempty"`
	Mobile     string `json:"mobile,omitempty"`
	DMConvLID  string `json:"dmConvLid,omitempty"`
}

// DeptNode represents one enterprise department in the organization tree.
type DeptNode struct {
	RID       string `json:"rid"`
	ParentRID string `json:"parentRid"`
	Name      string `json:"name"`
	FullPath  string `json:"fullPath"`
	UserCount int    `json:"userCount"`
	HasChild  bool   `json:"hasChild"`
	DispOrder int    `json:"dispOrder"`
}

// OrgChildrenResp returns child departments and direct members for a department node.
type OrgChildrenResp struct {
	ParentDept  *DeptNode     `json:"parentDept,omitempty"`
	Breadcrumbs []DeptNode    `json:"breadcrumbs"`
	Departments []DeptNode    `json:"departments"`
	Members     []ContactItem `json:"members"`
}

// ContactSearchResp combines matching users and departments.
type ContactSearchResp struct {
	Users       []ContactItem `json:"users"`
	Departments []DeptNode    `json:"departments"`
}

// UserMessageStats summarizes message activity with a specific colleague.
type UserMessageStats struct {
	Total          int    `json:"total"`
	Sent           int    `json:"sent"`
	Received       int    `json:"received"`
	LastActive     int64  `json:"lastActive,omitempty"`
	LastActiveText string `json:"lastActiveText,omitempty"`
}

// UserProfile is the full colleague profile card loaded from Session.db and Info.db.
type UserProfile struct {
	UID          string                     `json:"uid"`
	Name         string                     `json:"name"`
	AvatarURL    string                     `json:"avatarUrl,omitempty"`
	Alias        string                     `json:"alias,omitempty"`
	AcctID       string                     `json:"acctId,omitempty"`
	Gender       int                        `json:"gender,omitempty"`
	Email        string                     `json:"email,omitempty"`
	Mobile       string                     `json:"mobile,omitempty"`
	Phone        string                     `json:"phone,omitempty"`
	Job          string                     `json:"job,omitempty"`
	Remark       string                     `json:"remark,omitempty"`
	WorkStatus   *protobuf.UserWorkStatus   `json:"workStatus,omitempty"`
	CustomFields []protobuf.UserCustomField `json:"customFields,omitempty"`
	DeptPaths    []string                   `json:"deptPaths"`
	DeptShort    string                     `json:"deptShort,omitempty"`
	DMConvLID    string                     `json:"dmConvLid,omitempty"`
	SharedGroups []ConvSummary              `json:"sharedGroups"`
	MessageStats UserMessageStats           `json:"messageStats"`
}

// FavoriteItem represents one saved collection entry from Collection.db.
type FavoriteItem struct {
	LocalID       string                 `json:"localId"`
	FilterType    int64                  `json:"filterType"`
	Category      string                 `json:"category"` // "text"|"image"|"file"|"link"|"voice"|"video"|"forward"|"location"|"other"
	FavTime       int64                  `json:"favTime"`
	FavTimeText   string                 `json:"favTimeText"`
	SenderUID     string                 `json:"senderUid,omitempty"`
	SenderName    string                 `json:"senderName,omitempty"`
	ConvID        string                 `json:"convId,omitempty"`
	ConvName      string                 `json:"convName,omitempty"`
	Kind          string                 `json:"kind"`
	Title         string                 `json:"title,omitempty"`
	Text          string                 `json:"text,omitempty"`
	ForwardCount  int                    `json:"forwardCount,omitempty"`
	Media         *MessageMedia          `json:"media,omitempty"`
	Card          *CardItem              `json:"card,omitempty"`
	Location      *protobuf.LocationMeta `json:"location,omitempty"`
	TargetConvLID string                 `json:"targetConvLid,omitempty"`
	TargetMsgLID  string                 `json:"targetMsgLid,omitempty"`
	Size          int64                  `json:"size,omitempty"`
}
