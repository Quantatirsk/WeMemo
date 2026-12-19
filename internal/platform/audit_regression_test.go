package platform

import "testing"

func TestIsBetterProfileCandidateStrictWeakOrdering(t *testing.T) {
	// Previously pairwise |a-b| <= 600 created a cycle B < A < C < B.
	a := ProfileCandidate{Hash: "a", ModTimeUnix: 1000, SizeBytes: 100}
	b := ProfileCandidate{Hash: "b", ModTimeUnix: 600, SizeBytes: 200}
	c := ProfileCandidate{Hash: "c", ModTimeUnix: 200, SizeBytes: 300}

	items := []ProfileCandidate{a, b, c}
	for i := range items {
		for j := range items {
			if isBetterProfileCandidate(items[i], items[j]) && isBetterProfileCandidate(items[j], items[i]) {
				t.Fatalf("asymmetry violated for %s and %s", items[i].Hash, items[j].Hash)
			}
			for k := range items {
				if isBetterProfileCandidate(items[i], items[j]) && isBetterProfileCandidate(items[j], items[k]) {
					if !isBetterProfileCandidate(items[i], items[k]) {
						t.Fatalf("transitivity violated for %s > %s > %s", items[i].Hash, items[j].Hash, items[k].Hash)
					}
				}
			}
		}
	}
}

func TestNormalizeKGConfigPreservesEmptyEndpoint(t *testing.T) {
	cfg := NormalizeKGConfig(KGConfig{Endpoint: "   "})
	if cfg.Endpoint != "" {
		t.Fatalf("expected empty endpoint to stay empty (no silent external host), got %q", cfg.Endpoint)
	}
	if cfg.EmbedMode != KGEmbedModeLocal {
		t.Fatalf("expected default empty EmbedMode to resolve to local, got %q", cfg.EmbedMode)
	}
	explicitRemote := NormalizeKGConfig(KGConfig{EmbedMode: KGEmbedModeRemote, Endpoint: "http://127.0.0.1:18004"})
	if explicitRemote.EmbedMode != KGEmbedModeRemote {
		t.Fatalf("expected explicit remote EmbedMode to stay remote, got %q", explicitRemote.EmbedMode)
	}
}
