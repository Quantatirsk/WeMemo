package docindex

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"wememo/internal/platform"
)

// PDFRenderer describes an available local PDF-to-JPEG page rasterizer.
type PDFRenderer struct {
	Kind string // "builtin" | "gs" | "pdftoppm" | "mutool"
	Path string
}

// DetectPDFRenderer prefers the bundled zero-dependency `wememo-anydoc` PDF rasterizer (hayro),
// falling back to system Ghostscript, Poppler pdftoppm, or MuPDF mutool only if unavailable.
func DetectPDFRenderer() PDFRenderer {
	return detectPDFRendererWithAnydoc(resolveAnydocBinary())
}

func detectPDFRendererWithAnydoc(anydocBin string) PDFRenderer {
	if strings.TrimSpace(anydocBin) != "" {
		return PDFRenderer{Kind: "builtin", Path: anydocBin}
	}
	candidates := []struct {
		kind string
		bins []string
	}{
		{"gs", []string{"gs", "gswin64c", "gswin32c"}},
		{"pdftoppm", []string{"pdftoppm"}},
		{"mutool", []string{"mutool"}},
	}
	for _, c := range candidates {
		for _, bin := range c.bins {
			if p, err := exec.LookPath(bin); err == nil && p != "" {
				return PDFRenderer{Kind: c.kind, Path: p}
			}
		}
	}
	if runtime.GOOS == "darwin" {
		for _, p := range []string{"/opt/homebrew/bin/gs", "/usr/local/bin/gs", "/opt/homebrew/bin/pdftoppm"} {
			if platform.IsExecutableFile(p) {
				kind := "gs"
				if strings.HasSuffix(p, "pdftoppm") {
					kind = "pdftoppm"
				}
				return PDFRenderer{Kind: kind, Path: p}
			}
		}
	}
	return PDFRenderer{}
}

// RenderPDFPagesJPEG renders specific 1-based PDF pages at 120 DPI JPEG q=82 (optimal WeMM-Omni sweet spot:
// ~89 ms/page, ~133 KB/page, identical visual token ceiling to 150 DPI).
func RenderPDFPagesJPEG(ctx context.Context, renderer PDFRenderer, pdfPath string, pages []int) ([]VisualAsset, error) {
	if renderer.Path == "" || len(pages) == 0 {
		return nil, nil
	}
	tmpDir, err := os.MkdirTemp("", "wememo-pdfpages-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	out := make([]VisualAsset, 0, len(pages))
	if renderer.Kind == "builtin" {
		pageStrs := make([]string, 0, len(pages))
		for _, p := range pages {
			if p > 0 {
				pageStrs = append(pageStrs, strconv.Itoa(p))
			}
		}
		if len(pageStrs) == 0 {
			return nil, nil
		}
		rctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(rctx, renderer.Path,
			"--render-pdf", pdfPath, strings.Join(pageStrs, ","), tmpDir, "120",
		)
		platform.HideCmdWindow(cmd)
		if err := cmd.Run(); err != nil {
			return nil, err
		}
		for _, pageNum := range pages {
			if pageNum <= 0 {
				continue
			}
			jpgPath := filepath.Join(tmpDir, fmt.Sprintf("page_%04d.jpg", pageNum))
			raw, err := os.ReadFile(jpgPath)
			if err != nil || len(raw) < 256 {
				continue
			}
			out = append(out, VisualAsset{
				ID:        fmt.Sprintf("page_%d", pageNum),
				Kind:      "visual_page",
				PageNum:   pageNum,
				MediaType: "image/jpeg",
				Data:      raw,
			})
		}
		return out, nil
	}

	var lastErr error
	for _, pageNum := range pages {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if pageNum <= 0 {
			continue
		}
		jpgPath := filepath.Join(tmpDir, fmt.Sprintf("page_%04d.jpg", pageNum))
		if err := renderSinglePDFPage(ctx, renderer, pdfPath, pageNum, jpgPath); err != nil {
			lastErr = err
			continue
		}
		raw, err := os.ReadFile(jpgPath)
		if err != nil || len(raw) < 1024 {
			if err != nil {
				lastErr = err
			}
			continue
		}
		out = append(out, VisualAsset{
			ID:        fmt.Sprintf("page_%d", pageNum),
			Kind:      "visual_page",
			PageNum:   pageNum,
			MediaType: "image/jpeg",
			Data:      raw,
		})
	}
	if len(out) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return out, nil
}

func renderSinglePDFPage(ctx context.Context, r PDFRenderer, pdfPath string, pageNum int, outJPEG string) error {
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	pStr := strconv.Itoa(pageNum)
	var cmd *exec.Cmd
	switch r.Kind {
	case "gs":
		cmd = exec.CommandContext(rctx, r.Path,
			"-q", "-dNOPAUSE", "-dBATCH", "-dSAFER",
			"-sDEVICE=jpeg", "-dJPEGQ=82", "-r120",
			"-dFirstPage="+pStr, "-dLastPage="+pStr,
			"-sOutputFile="+outJPEG,
			pdfPath,
		)
	case "pdftoppm":
		prefix := strings.TrimSuffix(outJPEG, ".jpg")
		cmd = exec.CommandContext(rctx, r.Path,
			"-jpeg", "-jpegopt", "quality=82", "-r", "120",
			"-f", pStr, "-l", pStr, "-singlefile",
			pdfPath, prefix,
		)
	case "mutool":
		cmd = exec.CommandContext(rctx, r.Path,
			"draw", "-q", "-F", "jpg", "-r", "120",
			"-o", outJPEG, pdfPath, pStr,
		)
	default:
		return fmt.Errorf("unsupported PDF renderer: %s", r.Kind)
	}
	platform.HideCmdWindow(cmd)
	return cmd.Run()
}

// selectVisualPages chooses up to maxPages 1-based page numbers to rasterize:
//   - If ocrPages is non-empty (scanned/mixed PDF), prioritize those exact pages.
//   - Otherwise pick evenly spaced pages across 1..pageCount (always including page 1).
func selectVisualPages(ocrPages []int, pageCount int, maxPages int) []int {
	if maxPages <= 0 {
		maxPages = 8
	}
	if len(ocrPages) > 0 {
		if len(ocrPages) <= maxPages {
			return append([]int(nil), ocrPages...)
		}
		return sampleEvenly(ocrPages, maxPages)
	}
	if pageCount <= 0 {
		pageCount = maxPages
	}
	all := make([]int, pageCount)
	for i := range all {
		all[i] = i + 1
	}
	if len(all) <= maxPages {
		return all
	}
	return sampleEvenly(all, maxPages)
}

func sampleEvenly(items []int, k int) []int {
	if k <= 0 || len(items) == 0 {
		return nil
	}
	if len(items) <= k {
		return append([]int(nil), items...)
	}
	if k == 1 {
		return []int{items[0]}
	}
	out := make([]int, 0, k)
	seen := make(map[int]struct{}, k)
	for i := 0; i < k; i++ {
		idx := i * (len(items) - 1) / (k - 1)
		v := items[idx]
		if _, dup := seen[v]; !dup {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}
