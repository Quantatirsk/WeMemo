package localai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDownloadWithResumeAndRefCountedRuntimeCleanup(t *testing.T) {
	payload := []byte("0123456789abcdef-wememo-localai-payload")
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rng := r.Header.Get("Range"); rng == "bytes=10-" {
			w.Header().Set("Content-Range", "bytes 10-38/39")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[10:])
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	root := t.TempDir()
	t.Setenv("HF_HUB_CACHE", filepath.Join(root, "hf"))
	t.Setenv("MODELSCOPE_CACHE", filepath.Join(root, "ms"))

	dest := filepath.Join(root, "local-ai", "models", "tier-a", "model.gguf")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	// Seed first 10 bytes as an interrupted partial download.
	if err := os.WriteFile(dest+".wememo.part", payload[:10], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := DownloadFileWithResume(context.Background(), []string{srv.URL + "/model.gguf"}, dest, wantHex, nil); err != nil {
		t.Fatalf("DownloadFileWithResume: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("downloaded content mismatch: got=%q err=%v", string(got), err)
	}

	// Shared runtime must stay while a sibling model exists, and get removed once the last model is deleted.
	localRoot := filepath.Join(root, "local-ai")
	rtBin := filepath.Join(localRoot, "runtime", PinnedLlamaVersion, llamaServerExeName())
	if err := os.MkdirAll(filepath.Dir(rtBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rtBin, make([]byte, 2048), 0o755); err != nil {
		t.Fatal(err)
	}
	otherModel := filepath.Join(localRoot, "models", "tier-b", "other.gguf")
	if err := os.MkdirAll(filepath.Dir(otherModel), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherModel, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}

	specA := GGUFSpec{Subdir: "tier-a", FileName: "model.gguf", MinBytes: 1}
	specB := GGUFSpec{Subdir: "tier-b", FileName: "other.gguf", MinBytes: 1}

	if err := DeleteModelFiles(localRoot, "", specA); err != nil {
		t.Fatalf("DeleteModelFiles(A): %v", err)
	}
	if ResolveRuntimeBinary(localRoot) == "" {
		t.Fatalf("expected runtime to stay while tier-b GGUF exists")
	}

	if err := DeleteModelFiles(localRoot, "", specB); err != nil {
		t.Fatalf("DeleteModelFiles(B): %v", err)
	}
	if ResolveRuntimeBinary(localRoot) != "" {
		t.Fatalf("expected runtime to be cleaned up after last GGUF is deleted")
	}
}

func TestRuntimeSpecsAndFilter(t *testing.T) {
	for _, pair := range [][2]string{
		{"darwin", "arm64"},
		{"windows", "amd64"},
		{"windows", "arm64"},
		{"linux", "amd64"},
		{"linux", "arm64"},
	} {
		spec, ok := runtimeSpecFor(pair[0], pair[1])
		if !ok || spec.ArchiveName == "" || len(spec.SHA256) != 64 {
			t.Fatalf("invalid runtime spec for %v: ok=%v spec=%+v", pair, ok, spec)
		}
	}
	if !shouldKeepLlamaRuntimeFile("llama-server.exe") || !shouldKeepLlamaRuntimeFile("ggml-vulkan.dll") || shouldKeepLlamaRuntimeFile("llama-cli.exe") {
		t.Fatal("shouldKeepLlamaRuntimeFile filter mismatch")
	}
}
