package session

import (
	"context"

	"wememo/internal/engine"
	"wememo/internal/kg"
	"wememo/internal/mcpgateway"
	"wememo/internal/openexport"
)

// engineKGAdapter adapts the consumer-agnostic *engine.Engine archive read-model to kg.DataSource.
type engineKGAdapter struct {
	eng *engine.Engine
}

// NewKGDataSource returns a kg.DataSource backed by eng.
func NewKGDataSource(eng *engine.Engine) kg.DataSource {
	return &engineKGAdapter{eng: eng}
}

func (a *engineKGAdapter) SelfUID() int64 {
	return a.eng.SelfUID()
}

func (a *engineKGAdapter) ExportKGMetadata(ctx context.Context) (kg.SourceMetadata, error) {
	raw, err := a.eng.ExportOrgMetadata(ctx)
	if err != nil {
		return kg.SourceMetadata{}, err
	}
	meta := kg.SourceMetadata{
		SelfUID:          raw.SelfUID,
		Departments:      make([]kg.SourceDepartment, len(raw.Departments)),
		Persons:          make([]kg.SourcePerson, len(raw.Persons)),
		Conversations:    make([]kg.SourceConversation, len(raw.Conversations)),
		FavoritedMsgLIDs: raw.FavoritedMsgLIDs,
	}
	for i, d := range raw.Departments {
		meta.Departments[i] = kg.SourceDepartment{
			DeptID:   d.DeptID,
			ParentID: d.ParentID,
			Name:     d.Name,
			Level:    d.Level,
			L2Name:   d.L2Name,
			Path:     d.Path,
		}
	}
	for i, p := range raw.Persons {
		meta.Persons[i] = kg.SourcePerson{
			UID:    p.UID,
			Name:   p.Name,
			DeptID: p.DeptID,
			Dept:   p.Dept,
			L2Dept: p.L2Dept,
			Job:    p.Job,
		}
	}
	for i, c := range raw.Conversations {
		meta.Conversations[i] = kg.SourceConversation{
			ConvLID:      c.ConvLID,
			Title:        c.Title,
			Category:     c.Category,
			IsBot:        c.IsBot,
			IsBroadcast:  c.IsBroadcast,
			IsSticky:     c.IsSticky,
			IsExited:     c.IsExited,
			MemberCount:  c.MemberCount,
			SelfMsgRatio: c.SelfMsgRatio,
		}
	}
	return meta, nil
}

func (a *engineKGAdapter) ExportKGDelta(ctx context.Context, afterLID int64) ([]kg.SourceMessage, []kg.SourceConvMember, error) {
	rawMsgs, rawMembers, err := a.eng.ExportArchiveDelta(ctx, afterLID)
	if err != nil {
		return nil, nil, err
	}
	msgs := make([]kg.SourceMessage, len(rawMsgs))
	for i, m := range rawMsgs {
		msgs[i] = projectArchiveMessageToKG(m)
	}
	members := make([]kg.SourceConvMember, len(rawMembers))
	for i, m := range rawMembers {
		members[i] = kg.SourceConvMember{
			ConvLID: m.ConvLID,
			UID:     m.UID,
			Name:    m.Name,
			DeptID:  m.DeptID,
			Dept:    m.Dept,
			L2Dept:  m.L2Dept,
			Job:     m.Job,
		}
	}
	return msgs, members, nil
}

func (a *engineKGAdapter) MediaCacheFingerprint() string {
	return a.eng.MediaCacheFingerprint()
}

func (a *engineKGAdapter) ExportCachedMediaAssets(ctx context.Context, upToLID int64, knownCachedLIDs map[int64]struct{}) ([]kg.SourceMessage, error) {
	rawMsgs, err := a.eng.ExportCachedMedia(ctx, upToLID, knownCachedLIDs)
	if err != nil {
		return nil, err
	}
	msgs := make([]kg.SourceMessage, len(rawMsgs))
	for i, m := range rawMsgs {
		msgs[i] = projectArchiveMessageToKG(m)
	}
	return msgs, nil
}

func projectArchiveMessageToKG(m engine.ArchiveMessage) kg.SourceMessage {
	return kg.SourceMessage{
		LID:          m.LID,
		ConvLID:      m.ConvLID,
		ConvTitle:    m.ConvTitle,
		ConvCategory: m.ConvCategory,
		SenderUID:    m.SenderUID,
		SenderName:   m.SenderName,
		SenderDeptID: m.SenderDeptID,
		SenderDept:   m.SenderDept,
		SenderL2Dept: m.SenderL2Dept,
		SenderJob:    m.SenderJob,
		Kind:         m.Kind,
		SendTime:     m.SendTime,
		Text:         m.Text,
		MediaPath:    m.MediaPath,
		AudioWavPath: m.AudioWavPath,
		IsPosterOnly: m.IsPosterOnly,
		MediaMD5:     m.MediaMD5,
		MediaName:    m.MediaName,
		MediaSize:    m.MediaSize,
		MentionUIDs:  m.MentionUIDs,
		ReplyToUID:   m.ReplyToUID,
		HasForward:   m.HasForward,
	}
}

func (a *engineKGAdapter) ResolveMediaURL(localPath string) string {
	return a.eng.ResolveMediaURL(localPath)
}

func (a *engineKGAdapter) LookupSnippet(convLID, msgLID int64) (convTitle, senderName, snippet, timeText string) {
	return a.eng.LookupSnippet(convLID, msgLID)
}

func (a *engineKGAdapter) LookupReplyLatency(peerUID, minTS, maxTS int64) (selfMedSec, peerMedSec, turns int) {
	return a.eng.LookupReplyLatency(peerUID, minTS, maxTS)
}

// mcpKGAdapter adapts *kg.Manager to mcpgateway.KGReader.
type mcpKGAdapter struct {
	mgr *kg.Manager
}

func newMCPKGAdapter(mgr *kg.Manager) mcpgateway.KGReader {
	return &mcpKGAdapter{mgr: mgr}
}

func (a *mcpKGAdapter) IsReady() bool {
	return a.mgr != nil && a.mgr.IsReady()
}

func (a *mcpKGAdapter) HasIndexedEpisodes(ctx context.Context) bool {
	return a.mgr != nil && a.mgr.HasIndexedEpisodes(ctx)
}

func (a *mcpKGAdapter) Search(ctx context.Context, req kg.SearchReq) (kg.SearchResult, error) {
	return a.mgr.Search(ctx, req)
}

func (a *mcpKGAdapter) QueryTopicDossier(ctx context.Context, req kg.TopicDossierReq) (kg.TopicDossierResp, error) {
	return a.mgr.QueryTopicDossier(ctx, req)
}

func (a *mcpKGAdapter) PersonCollab(ctx context.Context, uidOrName, year string) (kg.PersonCollabResp, error) {
	return a.mgr.PersonCollab(ctx, uidOrName, year)
}

func (a *mcpKGAdapter) StartReadOnlyFollower(ctx context.Context) (mcpgateway.Upstream, error) {
	u, user, pass, stop, err := a.mgr.StartReadOnlyFollower(ctx)
	if err != nil {
		return mcpgateway.Upstream{}, err
	}
	return mcpgateway.Upstream{URL: u, User: user, Pass: pass, Stop: stop}, nil
}

// engineOpenExportAdapter adapts *engine.Engine to openexport.Source.
type engineOpenExportAdapter struct {
	eng *engine.Engine
}

// NewOpenExportSource returns an openexport.Source backed by eng.
func NewOpenExportSource(eng *engine.Engine) openexport.Source {
	return &engineOpenExportAdapter{eng: eng}
}

func (a *engineOpenExportAdapter) ProtectedRoots() []string {
	return a.eng.ProtectedRoots()
}

func (a *engineOpenExportAdapter) StreamOpenExport(
	ctx context.Context,
	filter openexport.Filter,
	onMeta func(users []openexport.User, convs []openexport.Conversation, totalEstimate int),
	onMsg func(openexport.Message) error,
) error {
	return a.eng.StreamExport(
		ctx,
		engine.ExportFilter{
			ConvLIDs:  filter.ConvLIDs,
			StartUnix: filter.StartUnix,
			EndUnix:   filter.EndUnix,
		},
		func(users []engine.ExportUser, convs []engine.ExportConversation, totalEstimate int) {
			if onMeta == nil {
				return
			}
			outUsers := make([]openexport.User, len(users))
			for i, u := range users {
				outUsers[i] = openexport.User{UID: u.UID, Name: u.Name, Dept: u.Dept}
			}
			outConvs := make([]openexport.Conversation, len(convs))
			for i, c := range convs {
				outConvs[i] = openexport.Conversation{
					ConvID:      c.ConvID,
					Title:       c.Title,
					Type:        c.Type,
					MemberCount: c.MemberCount,
					Members:     c.Members,
				}
			}
			onMeta(outUsers, outConvs, totalEstimate)
		},
		func(m engine.ExportMessage) error {
			if onMsg == nil {
				return nil
			}
			out := openexport.Message{
				ID:           m.ID,
				ConvID:       m.ConvID,
				ConvTitle:    m.ConvTitle,
				ConvType:     m.ConvType,
				TS:           m.TS,
				Time:         m.Time,
				SenderID:     m.SenderID,
				SenderName:   m.SenderName,
				SenderDept:   m.SenderDept,
				IsSelf:       m.IsSelf,
				Type:         m.Type,
				Text:         m.Text,
				ForwardTitle: m.ForwardTitle,
			}
			if len(m.Mentions) > 0 {
				out.Mentions = make([]openexport.Mention, len(m.Mentions))
				for i, mn := range m.Mentions {
					out.Mentions[i] = openexport.Mention{UID: mn.UID, Name: mn.Name}
				}
			}
			if m.Quote != nil {
				out.Quote = &openexport.Quote{
					MsgID:      m.Quote.MsgID,
					SenderName: m.Quote.SenderName,
					Text:       m.Quote.Text,
				}
			}
			if m.Link != nil {
				out.Link = &openexport.LinkCard{
					Title: m.Link.Title,
					Desc:  m.Link.Desc,
					URL:   m.Link.URL,
				}
			}
			if len(m.ForwardItems) > 0 {
				out.ForwardItems = make([]openexport.ForwardItem, len(m.ForwardItems))
				for i, fi := range m.ForwardItems {
					out.ForwardItems[i] = openexport.ForwardItem{
						SenderName: fi.SenderName,
						Time:       fi.Time,
						Type:       fi.Type,
						Text:       fi.Text,
					}
				}
			}
			if len(m.Attachments) > 0 {
				out.Attachments = make([]openexport.Attachment, len(m.Attachments))
				for i, att := range m.Attachments {
					out.Attachments[i] = openexport.Attachment{
						Kind:       att.Kind,
						Name:       att.Name,
						Size:       att.Size,
						MD5:        att.MD5,
						Mime:       att.Mime,
						SourcePath: att.SourcePath,
						IsPoster:   att.IsPoster,
					}
				}
			}
			return onMsg(out)
		},
	)
}
