package kg

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDeleteLocalAIPreservesSharedRuntimeForAssistantModels(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HF_HUB_CACHE", filepath.Join(root, "hf-isolated"))
	t.Setenv("MODELSCOPE_CACHE", filepath.Join(root, "ms-isolated"))

	localAI := filepath.Join(root, "local-ai")
	runtimeDir := filepath.Join(localAI, "runtime")
	embedDir := filepath.Join(localAI, "models", "wemm-embedding-omni-0.9b")
	chatDir := filepath.Join(localAI, "models", "lfm3-1.7b")
	for _, d := range []string{runtimeDir, embedDir, chatDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runtimeBin := filepath.Join(runtimeDir, "llama-server")
	if err := os.WriteFile(runtimeBin, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	embedModel := filepath.Join(embedDir, localWeMMLangFile)
	chatModel := filepath.Join(chatDir, "LFM3-1.7B-Q6_K.gguf")
	if err := os.WriteFile(embedModel, []byte("embed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chatModel, []byte("chat"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := DeleteLocalAI(localAI, embedDir, true); err != nil {
		t.Fatalf("DeleteLocalAI failed: %v", err)
	}
	if _, err := os.Stat(embedModel); !os.IsNotExist(err) {
		t.Fatalf("expected KG embed model to be deleted, stat err=%v", err)
	}
	if _, err := os.Stat(runtimeBin); err != nil {
		t.Fatalf("expected shared llama-server runtime to be preserved while Assistant GGUF exists: %v", err)
	}
	if _, err := os.Stat(chatModel); err != nil {
		t.Fatalf("expected Assistant GGUF to remain untouched: %v", err)
	}
}

func TestIsPermanentAssetEmbedErrDoesNotTreatGeneric400AsPermanent(t *testing.T) {
	if isPermanentAssetEmbedErr(errors.New("embedding http 400: model not loaded")) {
		t.Fatalf("transient embedding http 400 must NOT be classified as permanent")
	}
	if isPermanentAssetEmbedErr(errors.New("embedding http 422: gateway mismatch")) {
		t.Fatalf("transient embedding http 422 must NOT be classified as permanent")
	}
	if !isPermanentAssetEmbedErr(errors.New("图片解码失败: invalid jpeg header")) {
		t.Fatalf("corrupted image error should be classified as permanent")
	}
	if !isPermanentAssetEmbedErr(os.ErrNotExist) {
		t.Fatalf("missing file error should be classified as permanent")
	}
}

func TestNormalizeConfigPreservesEmptyEndpoint(t *testing.T) {
	cfg := NormalizeConfig(Config{Endpoint: "   "})
	if cfg.Endpoint != "" {
		t.Fatalf("expected empty endpoint to stay empty (no silent external host), got %q", cfg.Endpoint)
	}
	if cfg.EmbedMode != EmbedModeLocal {
		t.Fatalf("expected default empty EmbedMode to resolve to local, got %q", cfg.EmbedMode)
	}
	explicitRemote := NormalizeConfig(Config{EmbedMode: EmbedModeRemote, Endpoint: "http://127.0.0.1:18004"})
	if explicitRemote.EmbedMode != EmbedModeRemote {
		t.Fatalf("expected explicit remote EmbedMode to stay remote, got %q", explicitRemote.EmbedMode)
	}
}
