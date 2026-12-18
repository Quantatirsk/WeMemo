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
)

// embedClient talks to WeMM-Embedding-Omni-3B's OpenAI-compatible `/v1/embeddings` endpoint
// with native server-side Matryoshka `dimensions` (default 512) and full 5-modality support.
type embedClient struct {
	endpoint   string
	model      string
	dimensions int
	apiKey     string
	http       *http.Client
}

// newEmbedClient constructs an OpenAI-compatible multimodal embedding client from Config.
func newEmbedClient(cfg Config) *embedClient {
	endpoint := normalizeEmbedEndpoint(cfg.Endpoint)
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = "wemm-embedding-omni"
	}
	dim := cfg.Dimensions
	if dim <= 0 || dim > 2048 {
		dim = 512
	}
	return &embedClient{
		endpoint:   endpoint,
		model:      model,
		dimensions: dim,
		apiKey:     strings.TrimSpace(cfg.APIKey),
		http: &http.Client{
			Timeout: 90 * time.Second,
		},
	}
}

// normalizeEmbedEndpoint trims trailing slashes and strips a trailing `/embeddings` suffix
// so users can enter `http://host:18004`, `https://api.example.com/v1`,
// `https://api.example.com/v1/embeddings`, or non-/v1 provider paths such as
// `https://ark.cn-beijing.volces.com/api/v3/embeddings`.
func normalizeEmbedEndpoint(raw string) string {
	ep := strings.TrimRight(strings.TrimSpace(raw), "/")
	if ep == "" {
		return ""
	}
	lower := strings.ToLower(ep)
	if strings.HasSuffix(lower, "/embeddings") {
		ep = strings.TrimRight(ep[:len(ep)-len("/embeddings")], "/")
	}
	return ep
}

func (e *embedClient) apiURL(resource string) string {
	base := strings.TrimRight(e.endpoint, "/")
	if parsed, err := url.Parse(base); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		// Preserve explicit non-root API path prefixes (e.g. /v1, /api/v3, /api/paas/v4);
		// only auto-append /v1 when the user provided a bare host/origin.
		if strings.Trim(parsed.Path, "/") != "" {
			return base + "/" + resource
		}
	} else if strings.HasSuffix(strings.ToLower(base), "/v1") {
		return base + "/" + resource
	}
	return base + "/v1/" + resource
}

// probeResult reports OpenAI-compatible endpoint reachability, auth validity, and latency.
type probeResult struct {
	Healthy   bool
	ModelName string
	LatencyMs int64
	Error     string
}

// Probe checks reachability and Bearer API Key authentication against the configured
// OpenAI-compatible embedding endpoint (`/v1/models` with automatic `/v1/embeddings` fallback
// when `/models` is unsupported or when an API Key must be verified on `/embeddings`).
func (e *embedClient) Probe(ctx context.Context) probeResult {
	return e.probe(ctx, false)
}

// ProbeWithAuthCheck checks connectivity and actively verifies the Bearer API Key against
// `/v1/embeddings` when an API Key is configured (catching proxies that skip auth on `/models`).
func (e *embedClient) ProbeWithAuthCheck(ctx context.Context) probeResult {
	return e.probe(ctx, e != nil && e.apiKey != "")
}

func (e *embedClient) probe(ctx context.Context, verifyEmbedAuth bool) probeResult {
	if e == nil || e.endpoint == "" {
		return probeResult{Error: "未配置多模态向量服务地址"}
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

	// Fallback to a lightweight `/v1/embeddings` ping when `/models` is not implemented (404/405),
	// or when explicitly verifying API Key auth during "保存并测试连接".
	if (!modelsOK && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed)) || (modelsOK && verifyEmbedAuth) {
		t1 := time.Now()
		_, status, eerr := e.doEmbed(pctx, map[string]any{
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

type embedResponse struct {
	Data []struct {
		Index     *int      `json:"index"`
		Embedding []float64 `json:"embedding"`
	} `json:"data"`
}

func (e *embedClient) doEmbed(ctx context.Context, payload map[string]any) ([][]float64, int, error) {
	if e == nil || e.endpoint == "" {
		return nil, 0, errors.New("未配置向量服务地址")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.apiURL("embeddings"), bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	resp, err := e.http.Do(req)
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
			if seen[idx] {
				return nil, resp.StatusCode, fmt.Errorf("向量响应存在重复 index: %d", idx)
			}
		}
		if len(item.Embedding) < e.dimensions {
			return nil, resp.StatusCode, fmt.Errorf("向量维度不足: 模型返回 %d 维，但当前配置要求 %d 维", len(item.Embedding), e.dimensions)
		}
		norm := normalizeVec(item.Embedding, e.dimensions)
		if len(norm) != e.dimensions {
			return nil, resp.StatusCode, fmt.Errorf("向量维度不匹配: got %d want %d", len(norm), e.dimensions)
		}
		seen[idx] = true
		out[idx] = norm
	}
	return out, resp.StatusCode, nil
}

// EmbedTexts encodes one or more texts into L2-normalized vectors of length e.dimensions.
// WeMM-Embedding-Omni-3B has cos(input, messages) == 1.000000 and supports native MRL `dimensions`.
// If a third-party server rejects `dimensions` with HTTP 400 (e.g. Qwen3-VL without MRL flag),
// it automatically retries without `dimensions` and slices+normalizes client-side.
func (e *embedClient) EmbedTexts(ctx context.Context, texts []string) ([][]float64, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	payload := map[string]any{
		"model":      e.model,
		"dimensions": e.dimensions,
		"input":      texts,
	}
	vecs, status, err := e.doEmbed(ctx, payload)
	if err != nil && status == http.StatusBadRequest {
		delete(payload, "dimensions")
		vecs, _, err = e.doEmbed(ctx, payload)
	}
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(texts) {
		return nil, fmt.Errorf("向量数量不匹配: got %d want %d", len(vecs), len(texts))
	}
	return vecs, nil
}

// EmbedText encodes a single text query or passage.
func (e *embedClient) EmbedText(ctx context.Context, text string) ([]float64, error) {
	vecs, err := e.EmbedTexts(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	return vecs[0], nil
}

// EmbedImageFile loads, validates size/pixel limits, resizes (<=768px JPEG q=80), and encodes an image file with optional fused text.
func (e *embedClient) EmbedImageFile(ctx context.Context, imgPath string, fusedText string) ([]float64, error) {
	st, err := os.Stat(imgPath)
	if err != nil {
		return nil, err
	}
	if st.IsDir() || st.Size() <= 0 || st.Size() > maxImageEmbedBytes {
		return nil, fmt.Errorf("图片文件体积超出索引阈值 (%d bytes)", st.Size())
	}
	raw, err := os.ReadFile(imgPath)
	if err != nil {
		return nil, err
	}
	return e.EmbedImageBytes(ctx, raw, fusedText)
}

// EmbedImageBytes resizes raw image bytes in pure Go and encodes them via multimodal `messages`.
func (e *embedClient) EmbedImageBytes(ctx context.Context, raw []byte, fusedText string) ([]float64, error) {
	jpegBytes, mimeType, err := prepareImageForEmbed(raw)
	if err != nil {
		return nil, err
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

// EmbedAudioWAV encodes a WeCom `.silk.wav` (8 kHz or 16 kHz) voice file directly without ASR or resampling.
func (e *embedClient) EmbedAudioWAV(ctx context.Context, wavPath string) ([]float64, error) {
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

// EmbedVideoMP4 validates `ftyp` magic bytes (filtering JPEG posters) and encodes a video clip,
// automatically enabling `use_audio: true` when an MP4 `soun` audio track is detected and falling back
// cleanly to `use_audio: false` if the decoder reports no audio track.
func (e *embedClient) EmbedVideoMP4(ctx context.Context, mp4Path string) ([]float64, error) {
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
		vecs, status, err := e.doEmbed(ctx, payload)
		if err != nil && status == http.StatusBadRequest {
			// Retry once without dimensions only if not an audio decoder error.
			if !strings.Contains(strings.ToLower(err.Error()), "audio") && !strings.Contains(strings.ToLower(err.Error()), "decoder") {
				delete(payload, "dimensions")
				vecs, status, err = e.doEmbed(ctx, payload)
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

func (e *embedClient) embedMessages(ctx context.Context, content []map[string]any) ([]float64, error) {
	payload := map[string]any{
		"model":      e.model,
		"dimensions": e.dimensions,
		"messages": []map[string]any{
			{"role": "user", "content": content},
		},
	}
	vecs, status, err := e.doEmbed(ctx, payload)
	if err != nil && status == http.StatusBadRequest {
		delete(payload, "dimensions")
		vecs, _, err = e.doEmbed(ctx, payload)
	}
	if err != nil {
		return nil, err
	}
	if len(vecs) == 0 {
		return nil, errors.New("多模态向量返回为空")
	}
	return vecs[0], nil
}

// isValidMP4Bytes verifies ISO BMFF `ftyp` magic bytes at offset 4..8 (rejecting JPEG posters).
func isValidMP4Bytes(raw []byte) bool {
	if len(raw) < 12 {
		return false
	}
	return string(raw[4:8]) == "ftyp"
}

// mp4HasAudioTrack performs a fast zero-dependency check for an MP4 audio handler atom (`soun` / `mp4a`).
func mp4HasAudioTrack(raw []byte) bool {
	return bytes.Contains(raw, []byte("soun")) || bytes.Contains(raw, []byte("mp4a"))
}

// prepareImageForEmbed decodes PNG/JPEG/GIF/WebP in pure Go with decompression-bomb bounds, shrinks long edge to <=768px, and encodes JPEG q=80.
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
		// If it's already a small JPEG/PNG that stdlib didn't decode (rare progressive/CMYK), pass through if <= 1 MiB.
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
