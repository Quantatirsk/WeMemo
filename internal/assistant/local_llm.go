package assistant

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"wememo/internal/localai"
	"wememo/internal/platform"
)

const (
	localChatDefaultCtxSize = 131072 // 128K full native context
	localChatCtx64K         = 65536
	localChatCtx32K         = 32768
	localChatCtx16K         = 16384

	// Lightweight default model: LiquidAI/LFM3-1.7B-GGUF Q6_K (~1.42 GB).
	modelScopeLFM3BaseURL = "https://modelscope.cn/models/LiquidAI/LFM3-1.7B-GGUF/resolve/master/"
	hfLFM3BaseURL         = "https://huggingface.co/LiquidAI/LFM3-1.7B-GGUF/resolve/main/"
	hfLFM3RepoDirName     = "models--LiquidAI--LFM3-1.7B-GGUF"
	hfLFM3CommitRev       = "main"
	localLFM3Q6File       = "LFM3-1.7B-Q6_K.gguf"
	localLFM3Q6Size       = int64(1424200928)
	localLFM3Q6SHA256     = "bc586d42989e8c584e90441c13ac090077a477607b29d5e662b1448f31a75976"

	// High-accuracy reasoning model: Nanbeige4.3-3B-2604-Q4_K_M + DFlash2 draft (~3.08 GB total).
	modelScopeNanbeigeBaseURL = "https://modelscope.cn/models/nanbeige/Nanbeige4.3-3B-GGUF/resolve/master/"
	hfNanbeigeBaseURL         = "https://huggingface.co/Nanbeige/Nanbeige4.3-3B-GGUF/resolve/main/"
	hfNanbeigeRepoDirName     = "models--Nanbeige--Nanbeige4.3-3B-GGUF"
	hfNanbeigeCommitRev       = "122014c99a08a1969a6a126e45e1cc63f2a00656"
	localNanbeigeQ4File       = "Nanbeige4.3-3B-2604-Q4_K_M.gguf"
	localNanbeigeQ4Size       = int64(2788592832)
	localNanbeigeQ4SHA256     = "99a0f1244d38a027d7798a9df7c8ef4f346f07e48b136c1317a49502eb66c717"

	modelScopeNanbeigeDraftBaseURL     = "https://modelscope.cn/models/nanbeige/Nanbeige4.3-3B-Dflash2-GGUF/resolve/master/"
	hfNanbeigeDraftBaseURL             = "https://huggingface.co/Nanbeige/Nanbeige4.3-3B-Dflash2-GGUF/resolve/main/"
	hfNanbeigeDraftRepoDirName         = "models--Nanbeige--Nanbeige4.3-3B-Dflash2-GGUF"
	hfNanbeigeDraftCommunityRepoDirName = "models--ggml-org--Nanbeige4.3-3B-Dflash2-GGUF"
	hfNanbeigeDraftCommitRev           = "a97ff7e817b6851672b6b332ccbd30ec77934866"
	localNanbeigeDraftFile             = "Nanbeige4.3-3B-Dflash2-Q8_0.gguf"
	localNanbeigeDraftSize             = int64(516955328)
	localNanbeigeDraftSHA256           = "dd0659a32225368b001c794c4c3fd8b3143cf9a0161309fa50a03a622a39e5f0"
	localNanbeigeDraftType             = "draft-dflash2"
	localNanbeigeDraftNMax             = 7
)

type localChatModelSpec struct {
	Tier             string
	Label            string
	Description      string
	IsLight          bool
	FileName         string
	MatchHint        string
	SizeBytes        int64
	SHA256           string
	HFRepoDir        string
	HFCommitRev      string
	MSRepoPaths      []string
	MSURL            string
	HFURL            string
	DraftFileName    string
	DraftSizeBytes   int64
	DraftSHA256      string
	DraftHFRepoDir   string
	DraftHFAltRepos  []string
	DraftHFCommitRev string
	DraftMSRepoPaths []string
	DraftMSURL       string
	DraftHFURL       string
	DraftSpecType    string
	DraftNMax        int
	ReasoningFormat  string
	Temp             string
	TopP             string
	TopK             string
	RepeatPenalty    string
}

func (s localChatModelSpec) hasDraft() bool {
	return s.DraftFileName != ""
}

func (s localChatModelSpec) totalSizeBytes() int64 {
	return s.SizeBytes + s.DraftSizeBytes
}

func (s localChatModelSpec) supportsReasoning() bool {
	return s.ReasoningFormat != ""
}

func (s localChatModelSpec) mainGGUFSpec() localai.GGUFSpec {
	return localai.GGUFSpec{
		Subdir:      s.Tier,
		FileName:    s.FileName,
		MatchHint:   s.MatchHint,
		HFRepoDir:   s.HFRepoDir,
		HFCommitRev: s.HFCommitRev,
		MSRepoPaths: s.MSRepoPaths,
		MinBytes:    500 << 20,
	}
}

func (s localChatModelSpec) draftGGUFSpec() localai.GGUFSpec {
	return localai.GGUFSpec{
		Subdir:      s.Tier,
		FileName:    s.DraftFileName,
		HFRepoDir:   s.DraftHFRepoDir,
		HFAltRepos:  s.DraftHFAltRepos,
		HFCommitRev: s.DraftHFCommitRev,
		MSRepoPaths: s.DraftMSRepoPaths,
		MinBytes:    100 << 20,
	}
}

var localChatModelCatalog = []localChatModelSpec{
	{
		Tier:          LocalTierDefault,
		Label:         "LFM3-1.7B（轻快默认 · 8GB 内存轻松跑）",
		Description:   "约 1.33 GB · LiquidAI 轻量三混合架构，中文工具调用稳定、低内存高吞吐，支持 128K 长上下文",
		IsLight:       true,
		FileName:      localLFM3Q6File,
		MatchHint:     "lfm3-1.7b",
		SizeBytes:     localLFM3Q6Size,
		SHA256:        localLFM3Q6SHA256,
		HFRepoDir:     hfLFM3RepoDirName,
		HFCommitRev:   hfLFM3CommitRev,
		MSRepoPaths:   []string{filepath.Join("LiquidAI", "LFM3-1.7B-GGUF")},
		MSURL:         modelScopeLFM3BaseURL + localLFM3Q6File,
		HFURL:         hfLFM3BaseURL + localLFM3Q6File,
		Temp:          "0.1",
		TopK:          "50",
		RepeatPenalty: "1.1",
	},
	{
		Tier:        LocalTierNanbeige,
		Label:       "Nanbeige4.3-3B（深度推理 · 推荐 16GB+ 内存）",
		Description: "约 3.08 GB（含 DFlash2 加速模型）· 支持中文深度思考推理、多轮工具调用与精准溯源",
		FileName:    localNanbeigeQ4File,
		MatchHint:   "nanbeige4.3-3b",
		SizeBytes:   localNanbeigeQ4Size,
		SHA256:      localNanbeigeQ4SHA256,
		HFRepoDir:   hfNanbeigeRepoDirName,
		HFCommitRev: hfNanbeigeCommitRev,
		MSRepoPaths: []string{
			filepath.Join("nanbeige", "Nanbeige4.3-3B-GGUF"),
			filepath.Join("Nanbeige", "Nanbeige4.3-3B-GGUF"),
		},
		MSURL:            modelScopeNanbeigeBaseURL + localNanbeigeQ4File,
		HFURL:            hfNanbeigeBaseURL + localNanbeigeQ4File,
		DraftFileName:    localNanbeigeDraftFile,
		DraftSizeBytes:   localNanbeigeDraftSize,
		DraftSHA256:      localNanbeigeDraftSHA256,
		DraftHFRepoDir:   hfNanbeigeDraftRepoDirName,
		DraftHFAltRepos:  []string{hfNanbeigeDraftCommunityRepoDirName},
		DraftHFCommitRev: hfNanbeigeDraftCommitRev,
		DraftMSRepoPaths: []string{
			filepath.Join("nanbeige", "Nanbeige4.3-3B-Dflash2-GGUF"),
			filepath.Join("Nanbeige", "Nanbeige4.3-3B-Dflash2-GGUF"),
		},
		DraftMSURL:      modelScopeNanbeigeDraftBaseURL + localNanbeigeDraftFile,
		DraftHFURL:      hfNanbeigeDraftBaseURL + localNanbeigeDraftFile,
		DraftSpecType:   localNanbeigeDraftType,
		DraftNMax:       localNanbeigeDraftNMax,
		ReasoningFormat: "deepseek",
		Temp:            "0.6",
		TopP:            "0.95",
		TopK:            "20",
	},
}

func init() {
	for _, spec := range localChatModelCatalog {
		localai.RegisterKnownModelRepo(spec.HFRepoDir, spec.MSRepoPaths...)
		if spec.hasDraft() {
			localai.RegisterKnownModelRepo(spec.DraftHFRepoDir, spec.DraftMSRepoPaths...)
			for _, alt := range spec.DraftHFAltRepos {
				localai.RegisterKnownModelRepo(alt)
			}
		}
	}
}

func specForTier(tier string) localChatModelSpec {
	t := strings.ToLower(strings.TrimSpace(tier))
	for _, s := range localChatModelCatalog {
		if s.Tier == t {
			return s
		}
	}
	return localChatModelCatalog[0]
}

func resolveLocalChatModelPath(localRoot, customDir string, spec localChatModelSpec) string {
	return localai.FindGGUF(localRoot, customDir, spec.mainGGUFSpec())
}

func resolveLocalChatDraftPath(localRoot, customDir string, spec localChatModelSpec) string {
	if !spec.hasDraft() {
		return ""
	}
	return localai.FindGGUF(localRoot, customDir, spec.draftGGUFSpec())
}

func deleteLocalChatModel(localRoot, customDir string, spec localChatModelSpec) error {
	specs := []localai.GGUFSpec{spec.mainGGUFSpec()}
	if spec.hasDraft() {
		specs = append(specs, spec.draftGGUFSpec())
	}
	return localai.DeleteModelFiles(localRoot, customDir, specs...)
}

// localChatRunner manages the Assistant chat model profile on top of localai.LlamaSupervisor.
type localChatRunner struct {
	mu            sync.Mutex
	localRoot     string
	customDir     string
	activeTier    string
	cpuFallback   bool
	draftFallback bool
	sup           *localai.LlamaSupervisor
}

func newLocalChatRunner(localRoot, customDir, tier string) *localChatRunner {
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	return &localChatRunner{
		localRoot:  localRoot,
		customDir:  strings.TrimSpace(customDir),
		activeTier: specForTier(tier).Tier,
		sup:        localai.NewLlamaSupervisor(localai.DefaultIdleTimeout),
	}
}

func (r *localChatRunner) Configure(customDir, tier string) {
	if r == nil {
		return
	}
	nextDir := strings.TrimSpace(customDir)
	nextTier := specForTier(tier).Tier
	r.mu.Lock()
	changed := r.customDir != nextDir || r.activeTier != nextTier
	r.customDir = nextDir
	r.activeTier = nextTier
	if changed {
		r.cpuFallback = false
		r.draftFallback = false
	}
	r.mu.Unlock()
	if changed {
		r.Stop()
	}
}

func (r *localChatRunner) AcquireTurn() {
	if r != nil && r.sup != nil {
		r.sup.AcquireOp()
	}
}

func (r *localChatRunner) Touch() {
	if r != nil && r.sup != nil {
		r.sup.Touch()
	}
}

func (r *localChatRunner) ReleaseTurn() {
	if r != nil && r.sup != nil {
		r.sup.ReleaseOp()
	}
}

func (r *localChatRunner) Models(activeTier string) []LocalModelOption {
	r.mu.Lock()
	customDir := r.customDir
	r.mu.Unlock()

	curTier := specForTier(activeTier).Tier
	out := make([]LocalModelOption, 0, len(localChatModelCatalog))
	for _, spec := range localChatModelCatalog {
		p := resolveLocalChatModelPath(r.localRoot, customDir, spec)
		dp := resolveLocalChatDraftPath(r.localRoot, customDir, spec)
		out = append(out, LocalModelOption{
			Tier:           spec.Tier,
			Label:          spec.Label,
			Description:    spec.Description,
			FileName:       spec.FileName,
			SizeBytes:      spec.totalSizeBytes(),
			Installed:      p != "",
			HasDraft:       spec.hasDraft(),
			DraftInstalled: dp != "",
			Active:         spec.Tier == curTier,
			ModelPath:      p,
		})
	}
	return out
}

func (r *localChatRunner) RunningState() (running bool, accel string) {
	if r == nil || r.sup == nil {
		return false, "sleeping"
	}
	return r.sup.RunningState()
}

// EnsureRunning wakes local llama-server lazily with `--jinja` tool calling, adaptive RAM context
// ladder (128K -> 64K -> 32K -> 16K), and optional DFlash2 speculative decoding.
func (r *localChatRunner) EnsureRunning(ctx context.Context) (baseURL, apiKey, modelID string, ctxSize int, err error) {
	if r == nil || r.sup == nil {
		return "", "", "", 0, errors.New("本地对话模型服务未初始化")
	}
	if r.sup.IsClosed() {
		return "", "", "", 0, errors.New("本地对话模型服务已关闭")
	}
	r.mu.Lock()
	spec := specForTier(r.activeTier)
	customDir := r.customDir
	draftFallback := r.draftFallback
	r.mu.Unlock()

	modelPath := resolveLocalChatModelPath(r.localRoot, customDir, spec)
	draftPath := resolveLocalChatDraftPath(r.localRoot, customDir, spec)
	wantDraft := draftPath
	if draftFallback {
		wantDraft = ""
	}
	wantKey := modelPath + "|" + wantDraft
	if modelPath != "" {
		if ep, key, meta, ok := r.sup.RunningEndpoint(wantKey); ok {
			activeCtx, _ := meta.(int)
			if activeCtx <= 0 {
				activeCtx = localChatDefaultCtxSize
			}
			return ep + "/v1", key, spec.Tier, activeCtx, nil
		}
	}

	var outBase, outKey, outModel string
	var outCtx int
	serr := r.sup.SerializeStart(func() error {
		if r.sup.IsClosed() {
			return errors.New("本地对话模型服务已关闭")
		}
		r.mu.Lock()
		spec = specForTier(r.activeTier)
		customDir = r.customDir
		draftFallback = r.draftFallback
		forceCPU := r.cpuFallback
		r.mu.Unlock()

		modelPath = resolveLocalChatModelPath(r.localRoot, customDir, spec)
		draftPath = resolveLocalChatDraftPath(r.localRoot, customDir, spec)
		wantDraft = draftPath
		if draftFallback {
			wantDraft = ""
		}
		wantKey = modelPath + "|" + wantDraft
		if modelPath != "" {
			if ep, key, meta, ok := r.sup.RunningEndpoint(wantKey); ok {
				activeCtx, _ := meta.(int)
				if activeCtx <= 0 {
					activeCtx = localChatDefaultCtxSize
				}
				outBase, outKey, outModel, outCtx = ep+"/v1", key, spec.Tier, activeCtx
				return nil
			}
		}

		rtBin := localai.ResolveRuntimeBinary(r.localRoot)
		if rtBin == "" {
			return errors.New("尚未安装本地推理组件，请先在「对话模型设置」中下载本地模型")
		}
		if modelPath == "" {
			return fmt.Errorf("尚未下载本地对话模型（%s），请先点击下载或切换至云端模型", spec.Label)
		}

		startGen, err := r.sup.PrepareFreshStart()
		if err != nil {
			return err
		}

		ctxCandidates := selectLocalChatCtxCandidates(spec, platform.TotalPhysicalMemoryBytes())
		launch := func(draft string, targetCtx int, useGPU bool) (string, string, error) {
			return r.sup.StartOnce(
				ctx,
				startGen,
				rtBin,
				modelPath+"|"+draft,
				targetCtx,
				45*time.Second,
				180*time.Millisecond,
				func(port int) ([]string, string) {
					return buildLocalChatLlamaArgs(modelPath, draft, spec, port, targetCtx, useGPU)
				},
			)
		}

		tryGPU := !forceCPU && (runtime.GOOS == "darwin" || runtime.GOOS == "windows")
		if tryGPU {
		gpuLoop:
			for _, targetCtx := range ctxCandidates {
				if wantDraft != "" {
					ep, key, lerr := launch(wantDraft, targetCtx, true)
					if lerr == nil {
						outBase, outKey, outModel, outCtx = ep+"/v1", key, spec.Tier, targetCtx
						return nil
					}
					if ctx.Err() != nil || errors.Is(lerr, context.Canceled) {
						return context.Canceled
					}
					if errors.Is(lerr, localai.ErrStartTimeout) {
						break gpuLoop
					}
					ep, key, lerr2 := launch("", targetCtx, true)
					if lerr2 == nil {
						r.mu.Lock()
						r.draftFallback = true
						r.mu.Unlock()
						outBase, outKey, outModel, outCtx = ep+"/v1", key, spec.Tier, targetCtx
						return nil
					}
					if ctx.Err() != nil || errors.Is(lerr2, context.Canceled) {
						return context.Canceled
					}
					if errors.Is(lerr2, localai.ErrStartTimeout) {
						break gpuLoop
					}
				} else {
					ep, key, lerr := launch("", targetCtx, true)
					if lerr == nil {
						outBase, outKey, outModel, outCtx = ep+"/v1", key, spec.Tier, targetCtx
						return nil
					}
					if ctx.Err() != nil || errors.Is(lerr, context.Canceled) {
						return context.Canceled
					}
					if errors.Is(lerr, localai.ErrStartTimeout) {
						break gpuLoop
					}
				}
			}
			r.mu.Lock()
			r.cpuFallback = true
			r.mu.Unlock()
		}

		var lastErr error
		for _, targetCtx := range ctxCandidates {
			if wantDraft != "" {
				ep, key, lerr := launch(wantDraft, targetCtx, false)
				if lerr == nil {
					outBase, outKey, outModel, outCtx = ep+"/v1", key, spec.Tier, targetCtx
					return nil
				}
				if ctx.Err() != nil || errors.Is(lerr, context.Canceled) {
					return context.Canceled
				}
				lastErr = lerr
			}
			ep, key, lerr := launch("", targetCtx, false)
			if lerr == nil {
				if wantDraft != "" {
					r.mu.Lock()
					r.draftFallback = true
					r.mu.Unlock()
				}
				outBase, outKey, outModel, outCtx = ep+"/v1", key, spec.Tier, targetCtx
				return nil
			}
			if ctx.Err() != nil || errors.Is(lerr, context.Canceled) {
				return context.Canceled
			}
			lastErr = lerr
		}
		return lastErr
	})
	return outBase, outKey, outModel, outCtx, serr
}

func (r *localChatRunner) Stop() {
	if r != nil && r.sup != nil {
		r.sup.Stop()
	}
}

func (r *localChatRunner) Close() {
	if r != nil && r.sup != nil {
		r.sup.Close()
	}
}

func isLowMemoryHost(totalMemBytes uint64) bool {
	const GiB = uint64(1) << 30
	return totalMemBytes > 0 && totalMemBytes < 7*GiB
}

func selectLocalChatCtxCandidates(spec localChatModelSpec, totalMemBytes uint64) []int {
	const GiB = uint64(1) << 30
	if spec.IsLight {
		switch {
		case totalMemBytes >= 14*GiB:
			return []int{localChatDefaultCtxSize, localChatCtx64K, localChatCtx32K}
		case totalMemBytes >= 7*GiB:
			return []int{localChatCtx64K, localChatCtx32K}
		case totalMemBytes > 0:
			return []int{localChatCtx32K, localChatCtx16K}
		default:
			return []int{localChatCtx64K, localChatCtx32K}
		}
	}
	switch {
	case totalMemBytes >= 22*GiB:
		return []int{localChatDefaultCtxSize, localChatCtx64K, localChatCtx32K}
	case totalMemBytes >= 14*GiB:
		return []int{localChatCtx64K, localChatCtx32K}
	case totalMemBytes > 0:
		return []int{localChatCtx32K, localChatCtx16K}
	default:
		return []int{localChatCtx64K, localChatCtx32K}
	}
}

func buildLocalChatLlamaArgs(modelPath, draftPath string, spec localChatModelSpec, port, ctxSize int, useGPU bool) ([]string, string) {
	if ctxSize <= 0 {
		ctxSize = localChatDefaultCtxSize
	}
	threads := localai.DefaultCPUThreads()
	args := []string{
		"--model", modelPath,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--jinja",
	}
	if spec.ReasoningFormat != "" {
		args = append(args, "--reasoning-format", spec.ReasoningFormat, "--reasoning", "auto")
	}
	args = append(args,
		"--flash-attn", "on",
		"--cache-type-k", "q8_0",
		"--cache-type-v", "q4_0",
		"--ctx-size", strconv.Itoa(ctxSize),
		"--parallel", "1",
	)
	if spec.Temp != "" {
		args = append(args, "--temp", spec.Temp)
	}
	if spec.TopP != "" {
		args = append(args, "--top-p", spec.TopP)
	}
	if spec.TopK != "" {
		args = append(args, "--top-k", spec.TopK)
	}
	if spec.RepeatPenalty != "" {
		args = append(args, "--repeat-penalty", spec.RepeatPenalty)
	}
	args = append(args,
		"--threads", strconv.Itoa(threads),
		"--no-webui",
	)

	hasDraft := strings.TrimSpace(draftPath) != ""
	if hasDraft {
		specType := spec.DraftSpecType
		if specType == "" {
			specType = localNanbeigeDraftType
		}
		nMax := spec.DraftNMax
		if nMax <= 0 {
			nMax = localNanbeigeDraftNMax
		}
		args = append(args,
			"--spec-draft-model", draftPath,
			"--spec-type", specType,
			"--spec-draft-n-max", strconv.Itoa(nMax),
			"--cache-type-k-draft", "q8_0",
			"--cache-type-v-draft", "q4_0",
		)
	}

	accelMode := "cpu"
	if useGPU && runtime.GOOS == "darwin" {
		accelMode = "metal"
		args = append(args, "--n-gpu-layers", "99")
		if hasDraft {
			args = append(args, "--n-gpu-layers-draft", "99")
		}
	} else if useGPU && runtime.GOOS == "windows" {
		accelMode = "vulkan"
		args = append(args, "--n-gpu-layers", "99")
		if hasDraft {
			args = append(args, "--n-gpu-layers-draft", "99")
		}
	} else {
		accelMode = "cpu"
		args = append(args, "--device", "none", "--n-gpu-layers", "0")
		if hasDraft {
			args = append(args, "--device-draft", "none", "--n-gpu-layers-draft", "0")
		}
	}
	return args, accelMode
}
