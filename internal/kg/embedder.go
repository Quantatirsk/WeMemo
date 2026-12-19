package kg

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	maxEmbedImageEdge   = 768
	embedJPEGQuality    = 80
	maxImageEmbedBytes  = 25 << 20 // 25 MiB file size safety cap
	maxImageEmbedPixels = 64_000_000
	maxAudioEmbedBytes  = 20 << 20 // 20 MiB
	maxVideoEmbedBytes  = 15 << 20 // 15 MiB (desktop indexing safety cap)

	localTextBatchSize    = 8
	cloudTextBatchSize    = 16
	localMediaConcurrency = 2
	cloudMediaConcurrency = 4
)

var errModalityUnsupported = errors.New("当前本地向量引擎暂不支持该媒体模态")

// probeResult reports embedding runtime reachability, auth validity, model identifier, and latency.
type probeResult struct {
	Healthy   bool
	ModelName string
	LatencyMs int64
	Error     string
}

type textBatchItem struct {
	ID   string
	Text string
}

type encodedTextItem struct {
	ID  string
	Vec []float64
}

// embedderPort is the internal multimodal embedding seam inside package kg.
// Callers cross this deep interface without knowing whether vectors come from the managed local
// llama-server subprocess, a cloud/on-prem HTTP endpoint, or an in-memory test stand-in.
type embedderPort interface {
	Probe(ctx context.Context) probeResult
	ProbeWithAuthCheck(ctx context.Context) probeResult
	FilterAssetModalities(ctx context.Context, requested []string) []string
	MediaConcurrency() int
	EmbedText(ctx context.Context, text string) ([]float64, error)
	EmbedTexts(ctx context.Context, texts []string) ([][]float64, error)
	EmbedTextBatchStream(
		ctx context.Context,
		items []textBatchItem,
		onBatch func(encoded []encodedTextItem, batchLen int) error,
	) (warnNote string, err error)
	EmbedImageFile(ctx context.Context, imgPath, fusedText string) ([]float64, error)
	EmbedAssetImage(ctx context.Context, imgPath, contextHint string) ([]float64, error)
	EmbedImageBytes(ctx context.Context, raw []byte, fusedText string) ([]float64, error)
	EmbedAudioWAV(ctx context.Context, wavPath string) ([]float64, error)
	EmbedVideoMP4(ctx context.Context, mp4Path string) ([]float64, error)
}

// runTextBatchStream executes batched text embedding with automatic item-by-item recovery
// when a batch fails due to a single malformed/overlong prompt, failing fast if the runtime itself is unreachable.
func runTextBatchStream(
	ctx context.Context,
	batchSize int,
	items []textBatchItem,
	embedBatch func(context.Context, []string) ([][]float64, error),
	embedSingle func(context.Context, string) ([]float64, error),
	onBatch func(encoded []encodedTextItem, batchLen int) error,
) (string, error) {
	if batchSize <= 0 {
		batchSize = cloudTextBatchSize
	}
	var warnNote string
	for start := 0; start < len(items); start += batchSize {
		if ctx.Err() != nil {
			return warnNote, ctx.Err()
		}
		end := min(start+batchSize, len(items))
		batch := items[start:end]
		texts := make([]string, len(batch))
		for i, b := range batch {
			texts[i] = b.Text
		}
		vecs, eerr := embedBatch(ctx, texts)
		if eerr != nil {
			if ctx.Err() != nil {
				return warnNote, ctx.Err()
			}
			recovered := make([]encodedTextItem, 0, len(batch))
			for _, b := range batch {
				if singleVec, serr := embedSingle(ctx, b.Text); serr == nil && len(singleVec) > 0 {
					recovered = append(recovered, encodedTextItem{ID: b.ID, Vec: singleVec})
				} else if serr != nil {
					warnNote = "部分文本向量编码失败: " + serr.Error()
				}
			}
			if len(recovered) == 0 {
				return warnNote, fmt.Errorf("向量编码调用失败: %w", eerr)
			}
			if onBatch != nil {
				if ferr := onBatch(recovered, len(batch)); ferr != nil {
					return warnNote, ferr
				}
			}
			continue
		}
		encoded := make([]encodedTextItem, len(batch))
		for i, b := range batch {
			encoded[i] = encodedTextItem{ID: b.ID, Vec: vecs[i]}
		}
		if onBatch != nil {
			if ferr := onBatch(encoded, len(batch)); ferr != nil {
				return warnNote, ferr
			}
		}
	}
	return warnNote, nil
}

func filterLlamaModalities(requested []string, keepImage, keepAudio bool) []string {
	out := make([]string, 0, len(requested))
	for _, m := range requested {
		if m == "video" || (m == "audio" && !keepAudio) || (m == "image" && !keepImage) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// --- Adapter 1: Managed Local llama-server Adapter (Remote but owned) ---

type localLlamaEmbedAdapter struct {
	runner      *localEmbedRunner
	model       string
	dimensions  int
	http        *http.Client
	installSnap func() LocalAIInstallProgress
}

func newLocalLlamaEmbedder(
	runner *localEmbedRunner,
	dimensions int,
	installSnap func() LocalAIInstallProgress,
) *localLlamaEmbedAdapter {
	if dimensions <= 0 || dimensions > 1024 {
		dimensions = 512
	}
	return &localLlamaEmbedAdapter{
		runner:      runner,
		model:       "WeMM-Embedding-Omni-0.9B-GGUF",
		dimensions:  dimensions,
		http:        &http.Client{Timeout: 90 * time.Second},
		installSnap: installSnap,
	}
}

func (l *localLlamaEmbedAdapter) currentInstallProgress() LocalAIInstallProgress {
	if l.installSnap != nil {
		return l.installSnap()
	}
	return LocalAIInstallProgress{}
}

func (l *localLlamaEmbedAdapter) Probe(_ context.Context) probeResult {
	if l == nil || l.runner == nil {
		return probeResult{Error: "本地模型服务未初始化"}
	}
	st := l.runner.Status(l.currentInstallProgress())
	if !st.Supported {
		return probeResult{Error: st.UnsupportedNote}
	}
	if !st.Ready {
		return probeResult{Error: "尚未下载本地模型，请先点击一键下载并启用"}
	}
	return probeResult{
		Healthy:   true,
		ModelName: fmt.Sprintf("WeMM-0.9B-Q4_K_M (%s)", st.AccelMode),
		LatencyMs: 0,
	}
}

func (l *localLlamaEmbedAdapter) ProbeWithAuthCheck(ctx context.Context) probeResult {
	fast := l.Probe(ctx)
	if !fast.Healthy {
		return fast
	}
	t0 := time.Now()
	if _, _, err := l.runner.EnsureRunning(ctx); err != nil {
		return probeResult{LatencyMs: time.Since(t0).Milliseconds(), Error: err.Error()}
	}
	if _, err := l.EmbedText(ctx, "ping"); err != nil {
		return probeResult{LatencyMs: time.Since(t0).Milliseconds(), Error: err.Error()}
	}
	after := l.runner.Status(l.currentInstallProgress())
	return probeResult{
		Healthy:   true,
		ModelName: fmt.Sprintf("WeMM-0.9B-Q4_K_M (%s)", after.AccelMode),
		LatencyMs: time.Since(t0).Milliseconds(),
	}
}

func (l *localLlamaEmbedAdapter) FilterAssetModalities(_ context.Context, requested []string) []string {
	keepImage := true
	if l != nil && l.runner != nil {
		st := l.runner.Status(l.currentInstallProgress())
		if st.ModelInstalled && !st.VisionInstalled {
			keepImage = false
		}
	}
	return filterLlamaModalities(requested, keepImage, false)
}

func (l *localLlamaEmbedAdapter) MediaConcurrency() int {
	return localMediaConcurrency
}

func (l *localLlamaEmbedAdapter) EmbedTexts(ctx context.Context, texts []string) ([][]float64, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if l == nil || l.runner == nil {
		return nil, errors.New("本地向量运行器未初始化")
	}
	l.runner.AcquireOp()
	defer l.runner.ReleaseOp()
	endpoint, apiKey, err := l.runner.EnsureRunning(ctx)
	if err != nil {
		return nil, err
	}
	return doLlamaTextEmbed(ctx, l.http, endpoint, apiKey, l.model, l.dimensions, texts)
}

func (l *localLlamaEmbedAdapter) EmbedText(ctx context.Context, text string) ([]float64, error) {
	vecs, err := l.EmbedTexts(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	return vecs[0], nil
}

func (l *localLlamaEmbedAdapter) EmbedTextBatchStream(
	ctx context.Context,
	items []textBatchItem,
	onBatch func(encoded []encodedTextItem, batchLen int) error,
) (string, error) {
	return runTextBatchStream(ctx, localTextBatchSize, items, l.EmbedTexts, l.EmbedText, onBatch)
}

func (l *localLlamaEmbedAdapter) EmbedImageFile(ctx context.Context, imgPath, fusedText string) ([]float64, error) {
	raw, err := readValidatedImageFile(imgPath)
	if err != nil {
		return nil, err
	}
	return l.EmbedImageBytes(ctx, raw, fusedText)
}

func (l *localLlamaEmbedAdapter) EmbedAssetImage(ctx context.Context, imgPath, contextHint string) ([]float64, error) {
	return l.EmbedImageFile(ctx, imgPath, truncateRunes(strings.TrimSpace(contextHint), 160))
}

func (l *localLlamaEmbedAdapter) EmbedImageBytes(ctx context.Context, raw []byte, fusedText string) ([]float64, error) {
	if l == nil || l.runner == nil {
		return nil, errors.New("本地向量运行器未初始化")
	}
	if !l.runner.VisionSupportedCached() {
		return nil, errModalityUnsupported
	}
	jpegBytes, mimeType, err := prepareImageForEmbed(raw)
	if err != nil {
		return nil, err
	}
	l.runner.AcquireOp()
	defer l.runner.ReleaseOp()
	endpoint, apiKey, err := l.runner.EnsureRunning(ctx)
	if err != nil {
		return nil, err
	}
	return doLlamaOpenAIImageEmbed(ctx, l.http, endpoint, apiKey, l.model, l.dimensions, mimeType, jpegBytes, fusedText)
}

func (l *localLlamaEmbedAdapter) EmbedAudioWAV(_ context.Context, _ string) ([]float64, error) {
	return nil, errModalityUnsupported
}

func (l *localLlamaEmbedAdapter) EmbedVideoMP4(_ context.Context, _ string) ([]float64, error) {
	return nil, errModalityUnsupported
}

// --- Adapter 2: Cloud / External OpenAI & llama.cpp HTTP Adapter (True external) ---

type cloudEmbedAdapter struct {
	endpoint   string
	model      string
	dimensions int
	apiKey     string
	http       *http.Client

	protoMu       sync.Mutex
	protoEndpoint string
	protoChecked  bool
	llamaProto    bool
	mediaMarker   string
	visionOK      bool
	audioOK       bool
}

// newCloudEmbedder constructs an external HTTP multimodal embedding adapter from Config.
func newCloudEmbedder(cfg Config) *cloudEmbedAdapter {
	endpoint := normalizeEmbedEndpoint(cfg.Endpoint)
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = "wemm-embedding-omni"
	}
	dim := cfg.Dimensions
	if dim <= 0 || dim > 2048 {
		dim = 512
	}
	return &cloudEmbedAdapter{
		endpoint:   endpoint,
		model:      model,
		dimensions: dim,
		apiKey:     strings.TrimSpace(cfg.APIKey),
		http:       &http.Client{Timeout: 90 * time.Second},
	}
}

func (e *cloudEmbedAdapter) apiURL(resource string) string {
	return apiURLFor(e.endpoint, resource)
}

func (e *cloudEmbedAdapter) detectProtocol(ctx context.Context) (isLlama bool, marker string, visionOK, audioOK bool) {
	if e == nil || e.endpoint == "" {
		return false, "<__media__>", true, true
	}
	e.protoMu.Lock()
	if e.protoChecked && e.protoEndpoint == e.endpoint {
		isLlama, marker, visionOK, audioOK = e.llamaProto, e.mediaMarker, e.visionOK, e.audioOK
		e.protoMu.Unlock()
		return
	}
	e.protoMu.Unlock()

	pctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	var (
		detectedLlama  = false
		detectedMarker = "<__media__>"
		detectedVision = true
		detectedAudio  = false
		gotHTTPResp    = false
	)
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, propsURLFor(e.endpoint), nil)
	if err == nil {
		if e.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+e.apiKey)
		}
		if resp, derr := e.http.Do(req); derr == nil {
			gotHTTPResp = true
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var pr struct {
					MediaMarker string `json:"media_marker"`
					BuildInfo   string `json:"build_info"`
					Modalities  *struct {
						Vision bool `json:"vision"`
						Audio  bool `json:"audio"`
					} `json:"modalities"`
				}
				if json.Unmarshal(raw, &pr) == nil {
					if pr.MediaMarker != "" || pr.Modalities != nil ||
						strings.Contains(strings.ToLower(pr.BuildInfo), "unsloth") ||
						strings.Contains(strings.ToLower(pr.BuildInfo), "llama") {
						detectedLlama = true
					}
					if pr.MediaMarker != "" {
						detectedMarker = pr.MediaMarker
					}
					if pr.Modalities != nil {
						detectedVision = pr.Modalities.Vision
						detectedAudio = pr.Modalities.Audio
					}
				}
			}
		}
	}

	if gotHTTPResp {
		e.protoMu.Lock()
		e.protoEndpoint = e.endpoint
		e.protoChecked = true
		e.llamaProto = detectedLlama
		e.mediaMarker = detectedMarker
		e.visionOK = detectedVision
		e.audioOK = detectedAudio
		e.protoMu.Unlock()
	}
	return detectedLlama, detectedMarker, detectedVision, detectedAudio
}

func (e *cloudEmbedAdapter) Probe(ctx context.Context) probeResult {
	return e.probe(ctx, false)
}

func (e *cloudEmbedAdapter) ProbeWithAuthCheck(ctx context.Context) probeResult {
	return e.probe(ctx, e != nil && e.apiKey != "")
}

func (e *cloudEmbedAdapter) probe(ctx context.Context, verifyEmbedAuth bool) probeResult {
	if e == nil || e.endpoint == "" {
		return probeResult{Error: "未配置云端模型地址"}
	}
	pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(pctx, http.MethodGet, e.apiURL("models"), nil)
	if err != nil {
		return probeResult{Error: err.Error()}
	}
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	t0 := time.Now()
	resp, err := e.http.Do(req)
	lat := time.Since(t0).Milliseconds()
	if err != nil {
		return probeResult{LatencyMs: lat, Error: err.Error()}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return probeResult{
			LatencyMs: lat,
			Error:     fmt.Sprintf("API Key 鉴权失败 (HTTP %d)，请检查 API Key 是否正确", resp.StatusCode),
		}
	}

	modelID := e.model
	modelsOK := resp.StatusCode < 400
	if modelsOK {
		var parsed struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		_ = json.Unmarshal(raw, &parsed)
		if len(parsed.Data) > 0 && parsed.Data[0].ID != "" {
			modelID = parsed.Data[0].ID
		}
	}

	if (!modelsOK && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed)) || (modelsOK && verifyEmbedAuth) {
		t1 := time.Now()
		_, status, eerr := doHTTPEmbed(pctx, e.http, e.endpoint, e.apiKey, e.dimensions, map[string]any{
			"model": e.model,
			"input": []string{"ping"},
		})
		pingLat := time.Since(t1).Milliseconds()
		if eerr != nil {
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				return probeResult{
					LatencyMs: pingLat,
					Error:     fmt.Sprintf("API Key 鉴权失败 (HTTP %d)，请检查 API Key 是否正确", status),
				}
			}
			return probeResult{LatencyMs: pingLat, Error: eerr.Error()}
		}
		if !modelsOK {
			lat = pingLat
		}
		return probeResult{
			Healthy:   true,
			ModelName: modelID,
			LatencyMs: lat,
		}
	}

	if !modelsOK {
		return probeResult{LatencyMs: lat, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	return probeResult{
		Healthy:   true,
		ModelName: modelID,
		LatencyMs: lat,
	}
}

func (e *cloudEmbedAdapter) FilterAssetModalities(ctx context.Context, requested []string) []string {
	isLlama, _, visionOK, audioOK := e.detectProtocol(ctx)
	if !isLlama {
		return requested
	}
	return filterLlamaModalities(requested, visionOK, audioOK)
}

func (e *cloudEmbedAdapter) MediaConcurrency() int {
	return cloudMediaConcurrency
}

func (e *cloudEmbedAdapter) EmbedTexts(ctx context.Context, texts []string) ([][]float64, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if e == nil || e.endpoint == "" {
		return nil, errors.New("未配置云端模型地址")
	}
	isLlama, _, _, _ := e.detectProtocol(ctx)
	if isLlama {
		return doLlamaTextEmbed(ctx, e.http, e.endpoint, e.apiKey, e.model, e.dimensions, texts)
	}
	payload := map[string]any{
		"model":      e.model,
		"dimensions": e.dimensions,
		"input":      texts,
	}
	vecs, status, err := doHTTPEmbed(ctx, e.http, e.endpoint, e.apiKey, e.dimensions, payload)
	if err != nil && status == http.StatusBadRequest {
		delete(payload, "dimensions")
		vecs, _, err = doHTTPEmbed(ctx, e.http, e.endpoint, e.apiKey, e.dimensions, payload)
	}
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(texts) {
		return nil, fmt.Errorf("向量数量不匹配: got %d want %d", len(vecs), len(texts))
	}
	return vecs, nil
}

func (e *cloudEmbedAdapter) EmbedText(ctx context.Context, text string) ([]float64, error) {
	vecs, err := e.EmbedTexts(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	return vecs[0], nil
}

func (e *cloudEmbedAdapter) EmbedTextBatchStream(
	ctx context.Context,
	items []textBatchItem,
	onBatch func(encoded []encodedTextItem, batchLen int) error,
) (string, error) {
	return runTextBatchStream(ctx, cloudTextBatchSize, items, e.EmbedTexts, e.EmbedText, onBatch)
}

func (e *cloudEmbedAdapter) EmbedImageFile(ctx context.Context, imgPath, fusedText string) ([]float64, error) {
	raw, err := readValidatedImageFile(imgPath)
	if err != nil {
		return nil, err
	}
	return e.EmbedImageBytes(ctx, raw, fusedText)
}

func (e *cloudEmbedAdapter) EmbedAssetImage(ctx context.Context, imgPath, contextHint string) ([]float64, error) {
	isLlama, _, _, _ := e.detectProtocol(ctx)
	fused := ""
	if isLlama {
		fused = truncateRunes(strings.TrimSpace(contextHint), 160)
	}
	return e.EmbedImageFile(ctx, imgPath, fused)
}

func (e *cloudEmbedAdapter) EmbedImageBytes(ctx context.Context, raw []byte, fusedText string) ([]float64, error) {
	if e == nil || e.endpoint == "" {
		return nil, errors.New("未配置云端模型地址")
	}
	jpegBytes, mimeType, err := prepareImageForEmbed(raw)
	if err != nil {
		return nil, err
	}
	isLlama, marker, visionOK, _ := e.detectProtocol(ctx)
	if isLlama {
		if !visionOK {
			return nil, errModalityUnsupported
		}
		vec, ierr := doLlamaImageEmbed(ctx, e.http, e.endpoint, e.apiKey, e.model, e.dimensions, marker, jpegBytes, fusedText)
		if ierr != nil && strings.Contains(strings.ToLower(ierr.Error()), "tokenize") {
			// Remote llama-server randomizes media_marker on restart; refresh /props once and retry.
			e.protoMu.Lock()
			e.protoChecked = false
			e.protoMu.Unlock()
			if retryLlama, retryMarker, retryVision, _ := e.detectProtocol(ctx); retryLlama && retryVision && retryMarker != marker {
				return doLlamaImageEmbed(ctx, e.http, e.endpoint, e.apiKey, e.model, e.dimensions, retryMarker, jpegBytes, fusedText)
			}
		}
		return vec, ierr
	}
	dataURI := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(jpegBytes)
	content := []map[string]any{
		{"type": "image_url", "image_url": map[string]any{"url": dataURI}},
	}
	if trimmed := strings.TrimSpace(fusedText); trimmed != "" {
		content = append(content, map[string]any{"type": "text", "text": trimmed})
	}
	return e.embedMessages(ctx, content)
}

func (e *cloudEmbedAdapter) EmbedAudioWAV(ctx context.Context, wavPath string) ([]float64, error) {
	isLlama, _, _, audioOK := e.detectProtocol(ctx)
	if isLlama && !audioOK {
		return nil, errModalityUnsupported
	}
	st, err := os.Stat(wavPath)
	if err != nil {
		return nil, err
	}
	if st.Size() <= 44 || st.Size() > maxAudioEmbedBytes {
		return nil, fmt.Errorf("音频文件体积超出支持范围 (%d bytes)", st.Size())
	}
	raw, err := os.ReadFile(wavPath)
	if err != nil {
		return nil, err
	}
	if len(raw) < 12 || string(raw[:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return nil, errors.New("非标准 WAV 音频文件")
	}
	dataURI := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(raw)
	content := []map[string]any{
		{"type": "audio_url", "audio_url": map[string]any{"url": dataURI}},
	}
	return e.embedMessages(ctx, content)
}

func (e *cloudEmbedAdapter) EmbedVideoMP4(ctx context.Context, mp4Path string) ([]float64, error) {
	if isLlama, _, _, _ := e.detectProtocol(ctx); isLlama {
		return nil, errModalityUnsupported
	}
	st, err := os.Stat(mp4Path)
	if err != nil {
		return nil, err
	}
	if st.Size() < 128 || st.Size() > maxVideoEmbedBytes {
		return nil, fmt.Errorf("视频文件体积超出索引阈值 (%d bytes)", st.Size())
	}
	raw, err := os.ReadFile(mp4Path)
	if err != nil {
		return nil, err
	}
	if !isValidMP4Bytes(raw) {
		return nil, errors.New("非有效 MP4 视频（可能是缩略图）")
	}
	dataURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(raw)
	hasAudio := mp4HasAudioTrack(raw)

	send := func(useAudio bool) ([]float64, int, error) {
		videoObj := map[string]any{"url": dataURI}
		if useAudio {
			videoObj["use_audio"] = true
		}
		payload := map[string]any{
			"model":      e.model,
			"dimensions": e.dimensions,
			"messages": []map[string]any{
				{"role": "user", "content": []map[string]any{
					{"type": "video_url", "video_url": videoObj},
				}},
			},
		}
		vecs, status, err := doHTTPEmbed(ctx, e.http, e.endpoint, e.apiKey, e.dimensions, payload)
		if err != nil && status == http.StatusBadRequest {
			if !strings.Contains(strings.ToLower(err.Error()), "audio") && !strings.Contains(strings.ToLower(err.Error()), "decoder") {
				delete(payload, "dimensions")
				vecs, status, err = doHTTPEmbed(ctx, e.http, e.endpoint, e.apiKey, e.dimensions, payload)
			}
		}
		if err != nil {
			return nil, status, err
		}
		if len(vecs) == 0 {
			return nil, status, errors.New("视频向量返回为空")
		}
		return vecs[0], status, nil
	}

	vec, status, err := send(hasAudio)
	if err != nil && hasAudio && status == http.StatusBadRequest {
		vec, _, err = send(false)
	}
	return vec, err
}

func (e *cloudEmbedAdapter) embedMessages(ctx context.Context, content []map[string]any) ([]float64, error) {
	payload := map[string]any{
		"model":      e.model,
		"dimensions": e.dimensions,
		"messages": []map[string]any{
			{"role": "user", "content": content},
		},
	}
	vecs, status, err := doHTTPEmbed(ctx, e.http, e.endpoint, e.apiKey, e.dimensions, payload)
	if err != nil && status == http.StatusBadRequest {
		delete(payload, "dimensions")
		vecs, _, err = doHTTPEmbed(ctx, e.http, e.endpoint, e.apiKey, e.dimensions, payload)
	}
	if err != nil {
		return nil, err
	}
	if len(vecs) == 0 {
		return nil, errors.New("多模态向量返回为空")
	}
	return vecs[0], nil
}

// --- Shared Internal Wire & Media Preparation Helpers ---

func normalizeEmbedEndpoint(raw string) string {
	ep := strings.TrimRight(strings.TrimSpace(raw), "/")
	if ep == "" {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(ep), "/embeddings") {
		ep = strings.TrimRight(ep[:len(ep)-len("/embeddings")], "/")
	}
	return ep
}

func apiURLFor(endpoint, resource string) string {
	base := strings.TrimRight(endpoint, "/")
	if parsed, err := url.Parse(base); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		if strings.Trim(parsed.Path, "/") != "" {
			return base + "/" + resource
		}
	} else if strings.HasSuffix(strings.ToLower(base), "/v1") {
		return base + "/" + resource
	}
	return base + "/v1/" + resource
}

func propsURLFor(endpoint string) string {
	base := strings.TrimRight(endpoint, "/")
	if strings.HasSuffix(strings.ToLower(base), "/v1") {
		base = base[:len(base)-3]
	}
	return strings.TrimRight(base, "/") + "/props"
}

func wrapWeMMTextPrompt(text string) string {
	trimmed := strings.TrimSpace(text)
	trimmed = truncateRunes(trimmed, 1000)
	if len(trimmed) > 2800 {
		trimmed = strings.ToValidUTF8(trimmed[:2800], "")
	}
	if strings.HasPrefix(trimmed, "<|im_start|>") {
		return trimmed
	}
	return "<|im_start|>user\n" + trimmed + "<|im_end|>"
}

type embedResponse struct {
	Data []struct {
		Index     *int      `json:"index"`
		Embedding []float64 `json:"embedding"`
	} `json:"data"`
}

func doLlamaTextEmbed(
	ctx context.Context,
	httpClient *http.Client,
	endpoint, apiKey, model string,
	dimensions int,
	texts []string,
) ([][]float64, error) {
	wrapped := make([]string, len(texts))
	for i, t := range texts {
		wrapped[i] = wrapWeMMTextPrompt(t)
	}
	vecs, _, err := doHTTPEmbed(ctx, httpClient, endpoint, apiKey, dimensions, map[string]any{
		"model": model,
		"input": wrapped,
	})
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(texts) {
		return nil, fmt.Errorf("向量数量不匹配: got %d want %d", len(vecs), len(texts))
	}
	return vecs, nil
}

// doLlamaOpenAIImageEmbed encodes an image (with optional fused context text) via llama-server's
// OpenAI multimodal content array on /v1/embeddings, avoiding per-process randomized media_marker
// coupling while letting llama-server apply the model's exact vision prompt template.
func doLlamaOpenAIImageEmbed(
	ctx context.Context,
	httpClient *http.Client,
	endpoint, apiKey, model string,
	dimensions int,
	mimeType string,
	imgBytes []byte,
	fusedText string,
) ([]float64, error) {
	if mimeType == "" {
		mimeType = "image/jpeg"
	}
	dataURI := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(imgBytes)
	content := []map[string]any{
		{"type": "image_url", "image_url": map[string]any{"url": dataURI}},
	}
	if trimmed := strings.TrimSpace(fusedText); trimmed != "" {
		content = append(content, map[string]any{"type": "text", "text": trimmed})
	}
	vecs, _, err := doHTTPEmbed(ctx, httpClient, endpoint, apiKey, dimensions, map[string]any{
		"model": model,
		"input": []map[string]any{{"content": content}},
	})
	if err != nil {
		return nil, err
	}
	if len(vecs) == 0 {
		return nil, errors.New("图片向量返回为空")
	}
	return vecs[0], nil
}

func doLlamaImageEmbed(
	ctx context.Context,
	httpClient *http.Client,
	endpoint, apiKey, model string,
	dimensions int,
	marker string,
	jpegBytes []byte,
	fusedText string,
) ([]float64, error) {
	prompt := "<|im_start|>user\n<|vision_start|>" + marker + "<|vision_end|>"
	if trimmed := strings.TrimSpace(fusedText); trimmed != "" {
		prompt += "\n" + trimmed
	}
	prompt += "<|im_end|>"
	vecs, _, err := doHTTPEmbed(ctx, httpClient, endpoint, apiKey, dimensions, map[string]any{
		"model": model,
		"input": []map[string]any{{
			"prompt_string":   prompt,
			"multimodal_data": []string{base64.StdEncoding.EncodeToString(jpegBytes)},
		}},
	})
	if err != nil {
		return nil, err
	}
	if len(vecs) == 0 {
		return nil, errors.New("图片向量返回为空")
	}
	return vecs[0], nil
}

func doHTTPEmbed(
	ctx context.Context,
	httpClient *http.Client,
	endpoint, apiKey string,
	dimensions int,
	payload map[string]any,
) ([][]float64, int, error) {
	if endpoint == "" {
		return nil, 0, errors.New("未配置向量推理地址")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURLFor(endpoint, "embeddings"), bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if resp.StatusCode >= 400 {
		return nil, resp.StatusCode, fmt.Errorf("embedding HTTP %d: %s", resp.StatusCode, truncateRunes(strings.TrimSpace(string(raw)), 220))
	}
	var er embedResponse
	if err := json.Unmarshal(raw, &er); err != nil {
		return nil, resp.StatusCode, err
	}
	out := make([][]float64, len(er.Data))
	seen := make([]bool, len(er.Data))
	for i, item := range er.Data {
		idx := i
		if item.Index != nil {
			idx = *item.Index
			if idx < 0 || idx >= len(out) {
				return nil, resp.StatusCode, fmt.Errorf("向量响应 index 越界: got %d (batch=%d)", idx, len(out))
			}
		}
		if seen[idx] {
			return nil, resp.StatusCode, fmt.Errorf("向量响应包含重复 index: %d", idx)
		}
		if len(item.Embedding) < dimensions {
			return nil, resp.StatusCode, fmt.Errorf("向量维度不足: got %d, want >= %d", len(item.Embedding), dimensions)
		}
		seen[idx] = true
		out[idx] = normalizeVec(item.Embedding, dimensions)
	}
	for i, v := range out {
		if len(v) == 0 {
			return nil, resp.StatusCode, fmt.Errorf("向量响应缺少 index=%d", i)
		}
	}
	return out, resp.StatusCode, nil
}

func readValidatedImageFile(imgPath string) ([]byte, error) {
	st, err := os.Stat(imgPath)
	if err != nil {
		return nil, err
	}
	if st.IsDir() || st.Size() <= 0 || st.Size() > maxImageEmbedBytes {
		return nil, fmt.Errorf("图片文件体积超出索引阈值 (%d bytes)", st.Size())
	}
	return os.ReadFile(imgPath)
}

func isValidMP4Bytes(raw []byte) bool {
	if len(raw) < 12 {
		return false
	}
	return string(raw[4:8]) == "ftyp"
}

func mp4HasAudioTrack(raw []byte) bool {
	return bytes.Contains(raw, []byte("soun")) || bytes.Contains(raw, []byte("mp4a"))
}

func prepareImageForEmbed(raw []byte) ([]byte, string, error) {
	if len(raw) == 0 {
		return nil, "", errors.New("图片数据为空")
	}
	if cfg, _, cerr := image.DecodeConfig(bytes.NewReader(raw)); cerr == nil {
		if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxImageEmbedPixels {
			return nil, "", fmt.Errorf("图片像素尺寸超出安全上限 (%dx%d)", cfg.Width, cfg.Height)
		}
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		if len(raw) <= 1<<20 {
			if len(raw) >= 3 && raw[0] == 0xff && raw[1] == 0xd8 && raw[2] == 0xff {
				return raw, "image/jpeg", nil
			}
			if len(raw) >= 8 && string(raw[:4]) == "\x89PNG" {
				return raw, "image/png", nil
			}
		}
		return nil, "", fmt.Errorf("图片解码失败: %w", err)
	}

	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, "", errors.New("无效图片尺寸")
	}

	target := src
	if w > maxEmbedImageEdge || h > maxEmbedImageEdge {
		var nw, nh int
		if w >= h {
			nw = maxEmbedImageEdge
			nh = max(1, h*maxEmbedImageEdge/w)
		} else {
			nh = maxEmbedImageEdge
			nw = max(1, w*maxEmbedImageEdge/h)
		}
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		draw.BiLinear.Scale(dst, dst.Bounds(), src, bounds, draw.Over, nil)
		target = dst
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, target, &jpeg.Options{Quality: embedJPEGQuality}); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/jpeg", nil
}

func normalizeVec(v []float64, targetDim int) []float64 {
	if targetDim > 0 && len(v) > targetDim {
		v = v[:targetDim]
	}
	out := make([]float64, len(v))
	var sumSq float64
	for i, x := range v {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			x = 0
		}
		out[i] = x
		sumSq += x * x
	}
	if sumSq > 0 {
		inv := 1.0 / math.Sqrt(sumSq)
		for i := range out {
			out[i] *= inv
		}
	}
	return out
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "…"
}
