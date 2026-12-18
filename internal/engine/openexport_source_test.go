package engine

import (
	"context"
	"strconv"
	"testing"

	"wememo/internal/openexport"
)

func TestEngineStreamOpenExportSQLFilterAndDecode(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	eng := fx.eng

	// 1. ProtectedRoots must include WeComRoot.
	roots := eng.ProtectedRoots()
	if len(roots) == 0 {
		t.Fatalf("expected non-empty ProtectedRoots")
	}

	// 2. Unfiltered stream returns messages across all conversations.
	var (
		allCount int
		allEst   int
		allConvs []openexport.Conversation
	)
	err := eng.StreamOpenExport(context.Background(), openexport.Filter{},
		func(users []openexport.User, convs []openexport.Conversation, est int) {
			allEst = est
			allConvs = convs
		},
		func(m openexport.Message) error {
			allCount++
			return nil
		},
	)
	if err != nil {
		t.Fatalf("unfiltered StreamOpenExport failed: %v", err)
	}
	if allCount == 0 || len(allConvs) < 2 {
		t.Fatalf("expected multiple conversations and messages, got %d convs / %d msgs", len(allConvs), allCount)
	}

	// 3. Filtering to one conversation pushes WHERE into SQL so totalEstimate matches only that conversation!
	targetConvID, err := strconv.ParseInt(allConvs[0].ConvID, 10, 64)
	if err != nil {
		t.Fatalf("parse conv id %q: %v", allConvs[0].ConvID, err)
	}
	var (
		scopedEst   int
		scopedMsgs  []openexport.Message
		scopedConvs []openexport.Conversation
	)
	err = eng.StreamOpenExport(context.Background(), openexport.Filter{ConvLIDs: []int64{targetConvID}},
		func(_ []openexport.User, convs []openexport.Conversation, est int) {
			scopedConvs = convs
			scopedEst = est
		},
		func(m openexport.Message) error {
			scopedMsgs = append(scopedMsgs, m)
			return nil
		},
	)
	if err != nil {
		t.Fatalf("scoped StreamOpenExport failed: %v", err)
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

	// 4. Unknown ConvLID returns immediately with 0 messages and 0 estimate.
	var unknownCount, unknownEst int
	err = eng.StreamOpenExport(context.Background(), openexport.Filter{ConvLIDs: []int64{999999999}},
		func(_ []openexport.User, _ []openexport.Conversation, est int) {
			unknownEst = est
		},
		func(openexport.Message) error {
			unknownCount++
			return nil
		},
	)
	if err != nil || unknownCount != 0 || unknownEst != 0 {
		t.Fatalf("expected empty result for unknown ConvLID, got err=%v count=%d est=%d", err, unknownCount, unknownEst)
	}
}
