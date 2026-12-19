package engine

import (
	"context"
	"database/sql"
	"strings"

	"wememo/internal/glimmer"
	"wememo/internal/protobuf"
	"wememo/internal/wecom"
)

func toWecomDepts(st *engineState) map[int64]wecom.DeptNode {
	if st == nil || len(st.deptByRID) == 0 {
		return nil
	}
	out := make(map[int64]wecom.DeptNode, len(st.deptByRID))
	for rid, rec := range st.deptByRID {
		out[rid] = wecom.DeptNode{
			RID:       rec.RID,
			ParentRID: rec.ParentRID,
			Name:      rec.Name,
		}
	}
	return out
}

// resolveDeptHierarchy delegates department ancestor traversal and L2 roll-up to internal/wecom.
func (e *Engine) resolveDeptHierarchy(st *engineState, deptRID int64) (level int, l2Name, path string) {
	if st == nil || deptRID <= 0 {
		return 0, "", ""
	}
	lvl, _, l2, fullPath := wecom.ResolveDeptHierarchy(toWecomDepts(st), deptRID)
	return lvl, l2, fullPath
}

func (e *Engine) buildGlimmerDirectory(st *engineState) glimmer.CorpusDirectory {
	if st == nil {
		return glimmer.CorpusDirectory{}
	}
	depts := toWecomDepts(st)
	userDepts := make(map[int64]string, len(st.userPrimaryDept))
	userL2 := make(map[int64]string, len(st.userPrimaryDept))
	for uid, did := range st.userPrimaryDept {
		if did <= 0 {
			continue
		}
		_, leaf, l2, _ := wecom.ResolveDeptHierarchy(depts, did)
		if leaf != "" {
			userDepts[uid] = leaf
		}
		if l2 != "" {
			userL2[uid] = l2
		}
	}
	convs := make([]glimmer.CorpusConversation, 0, len(st.convList))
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
		convs = append(convs, glimmer.CorpusConversation{
			LID:        c.lid,
			RID:        c.rid,
			ConvType:   c.summary.ConvType,
			Title:      c.summary.Title,
			MemberUIDs: memberUIDs,
		})
	}
	return glimmer.CorpusDirectory{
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
