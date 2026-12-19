package session

import (
	"testing"

	"wememo/internal/glimmer"
	"wememo/internal/kg"
)

func TestNormalizeGlimmerScopeAndEnrichCancellation(t *testing.T) {
	cases := []struct {
		in        string
		wantScope string
		wantYear  string
	}{
		{"", "all", ""},
		{"all", "all", ""},
		{"ALL", "all", ""},
		{" All ", "all", ""},
		{"2026", "2026", "2026"},
	}
	for _, tc := range cases {
		gotScope, gotYear := normalizeGlimmerScope(tc.in)
		if gotScope != tc.wantScope || gotYear != tc.wantYear {
			t.Fatalf("normalizeGlimmerScope(%q) = (%q, %q), want (%q, %q)", tc.in, gotScope, gotYear, tc.wantScope, tc.wantYear)
		}
	}

	// Starting a second background enrichment must cancel the first one.
	ctrl := &Controller{}
	ctx1, _ := ctrl.startGlimmerEnrich()
	ctx2, cancel2 := ctrl.startGlimmerEnrich()
	defer cancel2()
	if ctx1.Err() == nil {
		t.Fatal("expected first glimmer enrichment context to be cancelled when superseded")
	}
	if ctx2.Err() != nil {
		t.Fatalf("expected active glimmer enrichment context to stay open, got %v", ctx2.Err())
	}
	ctrl.cancelGlimmerEnrich()
	if ctx2.Err() == nil {
		t.Fatal("expected cancelGlimmerEnrich to cancel active context")
	}
}

func TestAdaptKGIntelligenceLevels(t *testing.T) {
	intel := kg.IntelligenceResp{
		Ready:               true,
		TotalEpisodes:       320,
		AnalyzedEpisodes:    300,
		Months:              []string{"2026-01", "2026-02"},
		ArchetypesAvailable: true,
		Archetypes: []kg.ArchetypeScore{
			{Key: "investigation", Score: 0.9},
			{Key: "decision", Score: 0.7},
			{Key: "delivery", Score: 0.6},
			{Key: "liaison", Score: 0.5},
			{Key: "knowledge", Score: 0.4},
			{Key: "urgent", Score: 0.3},
		},
		Assets: kg.AssetIntelligence{
			VisualAvailable:  true,
			TotalImages:      12,
			ClassifiedImages: 10,
			VisualTaxonomy:   []kg.VisualCategoryBucket{{Key: "table_chart", Label: "报表", Count: 6, Share: 0.6}},
		},
	}

	l2 := glimmer.EnrichmentFromKG(intel, "ready", false)
	if l2.Capability.Level != glimmer.SourceGraph || l2.Capability.EmbeddingOnline {
		t.Fatalf("expected L2 graph capability when offline, got %+v", l2.Capability)
	}
	if !l2.ArchetypesReady || !l2.VisualReady {
		t.Fatalf("expected offline persisted anchors to keep archetypes & visuals ready")
	}

	l3 := glimmer.EnrichmentFromKG(intel, "ready", true)
	if l3.Capability.Level != glimmer.SourceSemantic || !l3.Capability.EmbeddingOnline {
		t.Fatalf("expected L3 semantic capability when online, got %+v", l3.Capability)
	}
}
