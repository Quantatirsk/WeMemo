package engine

import (
	"context"
	"database/sql"
	"strings"

	"wememo/internal/protobuf"
)

// resolveDeptHierarchy returns O(1) precomputed department level, L2 business unit, and full path.
func (e *Engine) resolveDeptHierarchy(st *engineState, deptRID int64) (level int, l2Name, path string) {
	h := st.resolveDept(deptRID)
	return h.Level, h.L2, h.FullPath
}

// ArchiveDirectoryConv summarizes one conversation's identity and participant UIDs for downstream analyzers.
type ArchiveDirectoryConv struct {
	LID        int64
	RID        int64
	ConvType   int
	Title      string
	MemberUIDs []int64
}

// ArchiveDirectory is a consumer-agnostic snapshot of resolved users, departments, and conversations.
type ArchiveDirectory struct {
	SelfUID       int64
	UserNames     map[int64]string
	UserDepts     map[int64]string
	UserL2Depts   map[int64]string
	Conversations []ArchiveDirectoryConv
}

// ArchiveDirectory returns a snapshot of the warm org directory and conversation list without
// exposing any downstream analyzer types.
func (e *Engine) ArchiveDirectory() ArchiveDirectory {
	st := e.snapshot()
	if st == nil {
		return ArchiveDirectory{}
	}
	userDepts := make(map[int64]string, len(st.userPrimaryDept))
	userL2 := make(map[int64]string, len(st.userPrimaryDept))
	for uid, did := range st.userPrimaryDept {
		if did <= 0 {
			continue
		}
		h := st.resolveDept(did)
		if h.Leaf != "" {
			userDepts[uid] = h.Leaf
		}
		if h.L2 != "" {
			userL2[uid] = h.L2
		}
	}
	convs := make([]ArchiveDirectoryConv, 0, len(st.convList))
	for _, c := range st.convList {
		if c == nil {
			continue
		}
		var memberUIDs []int64
		if len(c.members) > 0 {
			limit := min(64, len(c.members))
			memberUIDs = make([]int64, 0, limit)
			for _, m := range c.members {
				if m.UID > 0 {
					memberUIDs = append(memberUIDs, m.UID)
					if len(memberUIDs) >= 64 {
						break
					}
				}
			}
		}
		convs = append(convs, ArchiveDirectoryConv{
			LID:        c.lid,
			RID:        c.rid,
			ConvType:   c.summary.ConvType,
			Title:      c.summary.Title,
			MemberUIDs: memberUIDs,
		})
	}
	return ArchiveDirectory{
		SelfUID:       st.selfUID,
		UserNames:     st.userNames,
		UserDepts:     userDepts,
		UserL2Depts:   userL2,
		Conversations: convs,
	}
}

type messageStreamOpts struct {
	WhereSQL          string
	Args              []any
	OrderDesc         bool
	IncludeVMFallback bool
	SkipRevoked       bool
}

type decodedMessageRow struct {
	LID          int64
	SenderUID    int64
	SenderName   string
	ContentType  int
	SendTime     int64
	Revoked      bool
	Conv         *convIndex
	Decoded      protobuf.DecodedMessage
	Extras       protobuf.MessageExtras
	ExtraContent protobuf.MessageExtraContent
	BaseText     string
}

// streamDecodedMessages provides the single canonical Info.db MESSAGE + VMCONTENT_content streaming
// cursor and wire-decoding pass shared across knowledge graph indexing and open-data export.
func (e *Engine) streamDecodedMessages(
	ctx context.Context,
	infoDB *sql.DB,
	st *engineState,
	opts messageStreamOpts,
	visit func(decodedMessageRow) error,
) error {
	vmJoin := ""
	vmCol := "''"
	if opts.IncludeVMFallback && st != nil && st.hasVMContent {
		vmJoin = "LEFT JOIN VMCONTENT_content v ON v.docid = m.LID"
		vmCol = "COALESCE(v.c0content, '')"
	}
	orderSQL := "ORDER BY m.send_time ASC, m.LID ASC"
	if opts.OrderDesc {
		orderSQL = "ORDER BY m.send_time DESC, m.LID DESC"
	}
	whereSQL := strings.TrimSpace(opts.WhereSQL)
	if whereSQL != "" && !strings.HasPrefix(strings.ToUpper(whereSQL), "WHERE ") {
		whereSQL = "WHERE " + whereSQL
	}

	query := `SELECT m.LID, m.conv_id, m.message_type, m.sender_id, m.content_type, m.send_time,
	                 m.flag, m.content, m.extras, m.extracontent, ` + vmCol + `
	          FROM MESSAGE m ` + vmJoin + ` ` + whereSQL + ` ` + orderSQL

	rows, err := infoDB.QueryContext(ctx, query, opts.Args...)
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
		revoked := protobuf.IsRevoked(flag)
		if revoked && opts.SkipRevoked {
			continue
		}
		idx := st.convByKey[convKey{rid: convRID, convType: msgType}]
		if idx == nil {
			continue
		}
		me := protobuf.DecodeMessageExtras(extras)
		senderName := st.resolveUserName(senderUID, me.SenderName)
		row := decodedMessageRow{
			LID:         lid,
			SenderUID:   senderUID,
			SenderName:  senderName,
			ContentType: contentType,
			SendTime:    sendTime,
			Revoked:     revoked,
			Conv:        idx,
			Extras:      me,
		}
		if !revoked {
			dec := protobuf.DecodeMessage(contentType, content, st.userNames)
			ec := protobuf.DecodeMessageExtraContentWithUsers(extraCont, st.userNames)
			txt := strings.TrimSpace(dec.Text)
			if txt == "" && dec.Kind == "文本" && vmContent != "" {
				txt = strings.TrimSpace(protobuf.StripInvisibles(vmContent))
			}
			row.Decoded = dec
			row.ExtraContent = ec
			row.BaseText = txt
		}
		if err := visit(row); err != nil {
			return err
		}
	}
	return rows.Err()
}
