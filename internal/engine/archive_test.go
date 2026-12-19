package engine

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

func TestArchiveReadContextCachedDocumentsAndResolveAttachment(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	eng := fx.eng

	convs := eng.ListConversations(ConvFilter{Tab: "all", Limit: 50})
	var targetConvID string
	for _, c := range convs.Items {
		if c.MessageCount >= 3 {
			targetConvID = c.LID
			break
		}
	}
	if targetConvID == "" {
		t.Fatalf("synthetic fixture has no conversation with >=3 messages")
	}

	// 1. Omitting HasOffset returns the latest tail window; HasOffset=true with Offset=0 reads from the earliest start.
	latest := eng.ReadChatContext(ChatContextReq{
		ConvLID:   targetConvID,
		Limit:     2,
		HasOffset: false,
	})
	earliest := eng.ReadChatContext(ChatContextReq{
		ConvLID:   targetConvID,
		Offset:    0,
		HasOffset: true,
		Limit:     2,
	})
	if len(latest.Items) != 2 || len(earliest.Items) != 2 {
		t.Fatalf("expected 2 items in both windows, got latest=%d earliest=%d", len(latest.Items), len(earliest.Items))
	}
	if earliest.Items[0].MsgLID == latest.Items[0].MsgLID {
		t.Fatalf("expected HasOffset=true Offset=0 to return earlier messages than latest window: earliest=%+v latest=%+v", earliest.Items, latest.Items)
	}
	if earliest.Total < 3 {
		t.Fatalf("expected total >= 3, got %d", earliest.Total)
	}

	// 2. ListCachedDocuments returns only cached supported documents and ResolveMessageAttachment finds them by msgLID without convLID.
	docs := eng.ListCachedDocuments("", 20)
	if len(docs) == 0 {
		t.Fatalf("expected synthetic fixture to expose cached PDF document")
	}
	var pdfDoc *CachedDocumentItem
	for i := range docs {
		if strings.HasSuffix(strings.ToLower(docs[i].FileName), ".pdf") {
			pdfDoc = &docs[i]
			break
		}
	}
	if pdfDoc == nil {
		t.Fatalf("expected cached PDF in ListCachedDocuments, got %+v", docs)
	}

	msgID, err := strconv.ParseInt(pdfDoc.MsgLID, 10, 64)
	if err != nil || msgID <= 0 {
		t.Fatalf("invalid pdfDoc.MsgLID %q: %v", pdfDoc.MsgLID, err)
	}
	resolved, ok := eng.ResolveMessageAttachment(msgID, 0, "")
	if !ok || resolved.LocalPath == "" || resolved.ConvLID == "" {
		t.Fatalf("expected ResolveMessageAttachment to resolve cached PDF by msgLID alone, got ok=%v info=%+v", ok, resolved)
	}

	// 3. Unsupported non-document attachments (e.g. .zip) must not resolve as readable documents.
	if _, ok := eng.ResolveMessageAttachment(0, 0, "材料归档.zip"); ok {
		t.Fatalf("expected .zip archive not to resolve as a readable document")
	}

	// 4. Precomputed O(1) deptResolved matches ExportOrgMetadata hierarchy.
	st := eng.snapshot()
	if len(st.deptByRID) > 0 && len(st.deptResolved) != len(st.deptByRID) {
		t.Fatalf("expected deptResolved to precompute all %d depts, got %d", len(st.deptByRID), len(st.deptResolved))
	}
	meta, err := eng.ExportOrgMetadata(context.Background())
	if err != nil || len(meta.Persons) == 0 || len(meta.Conversations) == 0 {
		t.Fatalf("ExportOrgMetadata failed: err=%v persons=%d convs=%d", err, len(meta.Persons), len(meta.Conversations))
	}
}

func TestEngineStreamExportSQLFilterAndDecode(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	eng := fx.eng

	roots := eng.ProtectedRoots()
	if len(roots) == 0 {
		t.Fatalf("expected non-empty ProtectedRoots")
	}

	var (
		allCount int
		allEst   int
		allConvs []ExportConversation
	)
	err := eng.StreamExport(context.Background(), ExportFilter{},
		func(_ []ExportUser, convs []ExportConversation, est int) {
			allEst = est
			allConvs = convs
		},
		func(m ExportMessage) error {
			allCount++
			return nil
		},
	)
	if err != nil {
		t.Fatalf("unfiltered StreamExport failed: %v", err)
	}
	if allCount == 0 || len(allConvs) < 2 {
		t.Fatalf("expected multiple conversations and messages, got %d convs / %d msgs", len(allConvs), allCount)
	}

	targetConvID, err := strconv.ParseInt(allConvs[0].ConvID, 10, 64)
	if err != nil {
		t.Fatalf("parse conv id %q: %v", allConvs[0].ConvID, err)
	}
	var (
		scopedEst   int
		scopedMsgs  []ExportMessage
		scopedConvs []ExportConversation
	)
	err = eng.StreamExport(context.Background(), ExportFilter{ConvLIDs: []int64{targetConvID}},
		func(_ []ExportUser, convs []ExportConversation, est int) {
			scopedConvs = convs
			scopedEst = est
		},
		func(m ExportMessage) error {
			scopedMsgs = append(scopedMsgs, m)
			return nil
		},
	)
	if err != nil {
		t.Fatalf("scoped StreamExport failed: %v", err)
	}
	if len(scopedConvs) != 1 {
		t.Fatalf("expected 1 scoped conversation, got %d", len(scopedConvs))
	}
	if scopedEst >= allEst {
		t.Fatalf("expected SQL-filtered estimate (%d) < unfiltered estimate (%d)", scopedEst, allEst)
	}
	if scopedEst != len(scopedMsgs) {
		t.Fatalf("expected SQL-filtered estimate (%d) == streamed msgs (%d)", scopedEst, len(scopedMsgs))
	}
	for _, m := range scopedMsgs {
		if m.ConvID != allConvs[0].ConvID {
			t.Fatalf("leaked message from conv %s when filtered to %s", m.ConvID, allConvs[0].ConvID)
		}
	}

	var unknownCount, unknownEst int
	err = eng.StreamExport(context.Background(), ExportFilter{ConvLIDs: []int64{999999999}},
		func(_ []ExportUser, _ []ExportConversation, est int) {
			unknownEst = est
		},
		func(ExportMessage) error {
			unknownCount++
			return nil
		},
	)
	if err != nil || unknownCount != 0 || unknownEst != 0 {
		t.Fatalf("expected empty result for unknown ConvLID, got err=%v count=%d est=%d", err, unknownCount, unknownEst)
	}
}
