package kg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"wememo/internal/localai"
	"wememo/internal/platform"
)

const (
	modelScopeWeMMBaseURL = "https://modelscope.cn/models/WeChat-Vision/WeMM-Embedding-Omni-0.9B-GGUF/resolve/master/"
	hfWeMMBaseURL         = "https://huggingface.co/tencent/WeMM-Embedding-Omni-0.9B-GGUF/resolve/main/"

	hfWeMMRepoDirName = "models--tencent--WeMM-Embedding-Omni-0.9B-GGUF"
	hfWeMMCommitRev   = "2dad52f2b1d0f64e177fddc65dd1067a11582fed"

	localWeMMLangFile   = "language-Q4_K_M.gguf"
	localWeMMLangSize   = int64(1147750752)
	localWeMMLangSHA256 = "fd9e4d29948abc739c7ed04c0aa5fc4c30ca44d6a619108852f133e44819699b"

	localWeMMVisionFile   = "mmproj.gguf"
	localWeMMVisionSize   = int64(204986688)
	localWeMMVisionSHA256 = "849e9e10dc96d2a71e71efcc0a54fc63d6926e9a11dde028e6dff126b5eda925"
)

var (
	wemmLangSpec = localai.GGUFSpec{
		Subdir:      "wemm-embedding-omni-0.9b",
		FileName:    localWeMMLangFile,
		HFRepoDir:   hfWeMMRepoDirName,
		HFCommitRev: hfWeMMCommitRev,
		MSRepoPaths: []string{filepath.Join("WeChat-Vision", "WeMM-Embedding-Omni-0.9B-GGUF")},
		MinBytes:    500 << 20,
	}
	wemmVisionSpec = localai.GGUFSpec{
		Subdir:      "wemm-embedding-omni-0.9b",
		FileName:    localWeMMVisionFile,
		HFRepoDir:   hfWeMMRepoDirName,
		HFCommitRev: hfWeMMCommitRev,
		MSRepoPaths: []string{filepath.Join("WeChat-Vision", "WeMM-Embedding-Omni-0.9B-GGUF")},
		MinBytes:    50 << 20,
	}
)

func init() {
	localai.RegisterKnownModelRepo(
		hfWeMMRepoDirName,
		filepath.Join("WeChat-Vision", "WeMM-Embedding-Omni-0.9B-GGUF"),
	)
}

func resolveLocalModelFiles(localRoot, customDir string) (modelDir, langPath, mmprojPath string, totalBytes int64) {
	langPath = localai.FindGGUF(localRoot, customDir, wemmLangSpec)
	if langPath == "" {
		return "", "", "", 0
	}
	modelDir = filepath.Dir(langPath)
	if st, err := os.Stat(langPath); err == nil {
		totalBytes += st.Size()
	}
	// Prefer mmproj in the exact same directory as the active language GGUF, falling back to cache search.
	sameDirMM := filepath.Join(modelDir, localWeMMVisionFile)
	if st, err := os.Stat(sameDirMM); err == nil && !st.IsDir() && st.Size() > wemmVisionSpec.MinBytes {
		mmprojPath = sameDirMM
		totalBytes += st.Size()
	} else if mp := localai.FindGGUF(localRoot, customDir, wemmVisionSpec); mp != "" {
		mmprojPath = mp
		if st, err := os.Stat(mp); err == nil {
			totalBytes += st.Size()
		}
	}
	return modelDir, langPath, mmprojPath, totalBytes
}

// DeleteLocalAI removes ONLY the WeMM-Embedding-Omni-0.9B-GGUF weight files from the active/custom directory
// and reclaims the shared llama-server runtime only when no Assistant local chat models remain installed.
func DeleteLocalAI(localRoot, customModelDir string, deleteModel bool) error {
	if localRoot == "" {
		localRoot = platform.LocalAIDir()
	}
	if !deleteModel {
		localai.RemoveRuntimeIfUnused(localRoot)
		return nil
	}
	return localai.DeleteModelFiles(localRoot, customModelDir, wemmLangSpec, wemmVisionSpec)
}

// ValidateLocalModelDir verifies a user-selected offline directory contains a valid WeMM-0.9B GGUF model.
func ValidateLocalModelDir(dir string) (langPath, mmprojPath string, totalBytes int64, err error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", "", 0, errors.New("请选择模型所在文件夹")
	}
	st, statErr := os.Stat(dir)
	if statErr != nil || !st.IsDir() {
		return "", "", 0, errors.New("指定路径不是有效文件夹")
	}
	p := filepath.Join(dir, localWeMMLangFile)
	if fst, ferr := os.Stat(p); ferr == nil && !fst.IsDir() && fst.Size() > wemmLangSpec.MinBytes {
		langPath = p
		totalBytes += fst.Size()
	}
	if langPath == "" {
		return "", "", 0, fmt.Errorf("未在该目录找到 %s", localWeMMLangFile)
	}
	mp := filepath.Join(dir, localWeMMVisionFile)
	if fst, ferr := os.Stat(mp); ferr == nil && !fst.IsDir() && fst.Size() > wemmVisionSpec.MinBytes {
		mmprojPath = mp
		totalBytes += fst.Size()
	}
	return langPath, mmprojPath, totalBytes, nil
}

func installLocalAI(
	ctx context.Context,
	localRoot string,
	customModelDir string,
	report func(LocalAIInstallProgress),
) error {
	if localRoot == "" {
		localRoot = platform.LocalAIDir()
	}
	_, langPath, mmprojPath, _ := resolveLocalModelFiles(localRoot, customModelDir)

	modelDir := strings.TrimSpace(customModelDir)
	if modelDir == "" {
		modelDir = filepath.Dir(localai.DefaultDestPath(localRoot, wemmLangSpec))
	}

	var jobs []localai.DownloadJob
	if langPath == "" {
		jobs = append(jobs, localai.DownloadJob{
			Stage:       "model",
			Label:       "下载 WeMM-0.9B 主模型 (1.07 GB)",
			FileName:    localWeMMLangFile,
			DestPath:    filepath.Join(modelDir, localWeMMLangFile),
			HFRepoDir:   hfWeMMRepoDirName,
			URLs:        []string{modelScopeWeMMBaseURL + localWeMMLangFile, hfWeMMBaseURL + localWeMMLangFile},
			SHA256:      localWeMMLangSHA256,
			ApproxBytes: localWeMMLangSize,
			Detail:      fmt.Sprintf("支持断点续传 · ModelScope 国内直连 (%s)", localWeMMLangFile),
		})
	}
	if mmprojPath == "" {
		jobs = append(jobs, localai.DownloadJob{
			Stage:       "mmproj",
			Label:       "下载视觉投影模块 (195 MB)",
			FileName:    localWeMMVisionFile,
			DestPath:    filepath.Join(modelDir, localWeMMVisionFile),
			HFRepoDir:   hfWeMMRepoDirName,
			URLs:        []string{modelScopeWeMMBaseURL + localWeMMVisionFile, hfWeMMBaseURL + localWeMMVisionFile},
			SHA256:      localWeMMVisionSHA256,
			ApproxBytes: localWeMMVisionSize,
			Detail:      fmt.Sprintf("支持断点续传 · ModelScope 国内直连 (%s)", localWeMMVisionFile),
		})
	}

	return localai.InstallBundle(ctx, localRoot, jobs, "本地模型安装完成（已支持离线使用）", func(p localai.InstallProgress) {
		if report != nil {
			report(LocalAIInstallProgress{
				Running:    p.Running,
				Stage:      p.Stage,
				StageLabel: p.StageLabel,
				FileName:   p.FileName,
				Percent:    p.Percent,
				BytesDone:  p.BytesDone,
				BytesTotal: p.BytesTotal,
				SpeedBps:   p.SpeedBps,
				Detail:     p.Detail,
				Error:      p.Error,
			})
		}
	})
}
