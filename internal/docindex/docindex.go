package docindex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"wememo/internal/platform"
	"wememo/internal/wecom"
)

const (
	maxPlainTextBytes = 2 << 20  // 2 MiB
	maxDocFileBytes   = 32 << 20 // 32 MiB indexing/reading safety cap

	DefaultReadMaxChars = 5500
	MaxReadChars        = 30000
)

// TextChunk is one semantic/fulltext chunk extracted from a document.
type TextChunk struct {
	Index   int
	Text    string
	Snippet string
}

// VisualAsset is a rendered PDF page JPEG or an extracted embedded Office raster image.
type VisualAsset struct {
	ID        string
	Kind      string // "visual_page" | "embedded_image"
	PageNum   int
	MediaType string
	Data      []byte
}

// ExtractedDoc is the normalized multi-representation output of Route 1C Smart Hybrid Routing.
type ExtractedDoc struct {
	Format         string
	Route          string // "anydoc" | "ooxml_go" | "hybrid_pdf" | "visual_pdf" | "plain"
	PageCount      int
	OCRPages       []int
	TextChunks     []TextChunk
	VisualPages    []VisualAsset
	EmbeddedImages []VisualAsset
	Warnings       []string
}

// ExtractedMarkdown holds complete raw Markdown text extracted on demand for reading/Q&A.
type ExtractedMarkdown struct {
	Format    string
	Route     string // "anydoc" | "ooxml_go" | "plain"
	PageCount int
	OCRPages  []int
	Markdown  string
	Warnings  []string
}

// MarkdownPage is a bounded, path-redacted rune slice of extracted document Markdown.
type MarkdownPage struct {
	Format      string
	Route       string
	PageCount   int
	TotalChars  int
	OffsetChars int
	Returned    int
	HasMore     bool
	NextOffset  int
	Content     string
	Warnings    []string
}

// Options tunes Smart Hybrid Router thresholds and safety caps.
type Options struct {
	AnydocBin              string
	PDFRenderer            PDFRenderer
	FileName               string // optional original filename hint when cached disk path has no extension
	MaxVisualPages         int    // default 8
	MaxEmbeddedImages      int    // default 6
	MaxChunks              int    // default 24
	ChunkRunes             int    // default 900
	ChunkOverlap           int    // default 120
	LowDensityCharsPerPage int    // default 400
}

func (o Options) normalized() Options {
	if o.MaxVisualPages <= 0 {
		o.MaxVisualPages = 8
	}
	if o.MaxEmbeddedImages <= 0 {
		o.MaxEmbeddedImages = 6
	}
	if o.MaxChunks <= 0 {
		o.MaxChunks = 24
	}
	if o.ChunkRunes <= 0 {
		o.ChunkRunes = 900
	}
	if o.ChunkOverlap < 0 || o.ChunkOverlap >= o.ChunkRunes {
		o.ChunkOverlap = 120
	}
	if o.LowDensityCharsPerPage <= 0 {
		o.LowDensityCharsPerPage = 400
	}
	return o
}

// IsSupportedDocument reports whether a filename extension is eligible for document extraction.
func IsSupportedDocument(fileName string) bool {
	return wecom.IsSupportedDocument(fileName)
}

type anydocJSONOutput struct {
	OK        bool   `json:"ok"`
	Format    string `json:"format"`
	Markdown  string `json:"markdown"`
	PageCount int    `json:"pageCount"`
	OCRPages  []int  `json:"ocrPages"`
	Assets    []struct {
		ID        string `json:"id"`
		MediaType string `json:"mediaType"`
		Data      string `json:"data"`
	} `json:"assets"`
	Error string `json:"error"`
}

// Extractor is a stateful deep document-extraction module that lazily probes bundled
// wememo-anydoc and PDF rasterizers once and shares one extraction core across both
// multimodal indexing and paginated Markdown reading.
type Extractor struct {
	probeOnce     sync.Once
	anydocBin     string
	anydocVersion string
	pdfRenderer   PDFRenderer

	// Optional test seam overriding subprocess execution for deterministic CLI tests.
	RunAnydoc func(ctx context.Context, binPath, docPath string) ([]byte, error)
	// Optional override disabling anydoc resolution (used in pure-Go fallback tests).
	DisableAnydoc bool
}

// NewExtractor returns a lazy-probing document Extractor.
func NewExtractor() *Extractor {
	return &Extractor{}
}

func resolveAnydocBinary() string {
	return platform.ResolveBundledBinary("wememo-anydoc", "WEMEMO_ANYDOC_BIN")
}

func (e *Extractor) ensureProbed(ctx context.Context) {
	if e == nil {
		return
	}
	e.probeOnce.Do(func() {
		if !e.DisableAnydoc {
			e.anydocBin = resolveAnydocBinary()
			if e.anydocBin != "" {
				e.anydocVersion = platform.ProbeBinaryVersion(ctx, e.anydocBin, "--version")
			}
		}
		e.pdfRenderer = detectPDFRendererWithAnydoc(e.anydocBin)
	})
}

// Status returns the lazily probed wememo-anydoc path, version, and active PDF renderer.
func (e *Extractor) Status(ctx context.Context) (anydocBin, anydocVersion string, pdfRenderer PDFRenderer) {
	if e == nil {
		return "", "", PDFRenderer{}
	}
	e.ensureProbed(ctx)
	return e.anydocBin, e.anydocVersion, e.pdfRenderer
}

type coreExtraction struct {
	format         string
	route          string
	pageCount      int
	ocrPages       []int
	markdown       string
	embeddedImages []VisualAsset
	warnings       []string
}

func (e *Extractor) extractCore(
	ctx context.Context,
	path string,
	fileNameHint string,
	anydocBin string,
	maxEmbeddedImages int,
	sizeLabel string,
) (*coreExtraction, string, error) {
	ext, isPlain, err := prepareDocumentFile(path, fileNameHint, sizeLabel)
	if err != nil {
		return nil, "", err
	}
	if ext == "" || !IsSupportedDocument("f"+ext) {
		return nil, ext, fmt.Errorf("暂不支持直接解析该文件格式 (%s)", ext)
	}
	if isPlain {
		text, rerr := readBoundedPlainText(path)
		if rerr != nil {
			return nil, ext, rerr
		}
		return &coreExtraction{
			format:   strings.TrimPrefix(ext, "."),
			route:    "plain",
			markdown: strings.TrimSpace(text),
		}, ext, nil
	}

	out := &coreExtraction{
		format: strings.TrimPrefix(ext, "."),
	}

	if strings.TrimSpace(anydocBin) != "" {
		res, aerr := e.execAnydoc(ctx, anydocBin, path)
		if aerr == nil && res != nil && res.OK {
			if res.Format != "" {
				out.format = res.Format
			}
			out.pageCount = res.PageCount
			out.ocrPages = res.OCRPages
			out.markdown = strings.TrimSpace(res.Markdown)
			out.route = "anydoc"
			if maxEmbeddedImages > 0 {
				for _, a := range res.Assets {
					if len(out.embeddedImages) >= maxEmbeddedImages {
						break
					}
					rawImg, derr := base64.StdEncoding.DecodeString(a.Data)
					if derr != nil || len(rawImg) == 0 {
						continue
					}
					out.embeddedImages = append(out.embeddedImages, VisualAsset{
						ID:        a.ID,
						Kind:      "embedded_image",
						MediaType: a.MediaType,
						Data:      rawImg,
					})
				}
			}
		} else if aerr != nil {
			out.warnings = append(out.warnings, "anydoc: "+aerr.Error())
		}
	}

	// Unified pure-Go OOXML fallback whenever anydoc is absent, failed, or returned empty Markdown.
	if out.markdown == "" && (ext == ".docx" || ext == ".pptx" || ext == ".xlsx") {
		txt, imgs, oerr := extractOOXMLPureGo(path, ext, maxEmbeddedImages)
		if oerr == nil {
			trimmed := strings.TrimSpace(txt)
			if trimmed != "" || len(imgs) > 0 {
				out.markdown = trimmed
				if len(out.embeddedImages) == 0 {
					out.embeddedImages = imgs
				}
				out.route = "ooxml_go"
			}
		} else {
			out.warnings = append(out.warnings, "ooxml: "+oerr.Error())
		}
	}

	return out, ext, nil
}

func (e *Extractor) execAnydoc(ctx context.Context, binPath, docPath string) (*anydocJSONOutput, error) {
	var (
		raw []byte
		err error
	)
	if e != nil && e.RunAnydoc != nil {
		raw, err = e.RunAnydoc(ctx, binPath, docPath)
	} else {
		cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, binPath, docPath)
		platform.HideCmdWindow(cmd)
		raw, err = cmd.Output()
	}
	if len(raw) > 0 {
		var parsed anydocJSONOutput
		if jerr := json.Unmarshal(raw, &parsed); jerr == nil {
			if !parsed.OK && parsed.Error != "" {
				return &parsed, errors.New(parsed.Error)
			}
			return &parsed, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.New("wememo-anydoc 输出为空")
}

// Extract executes Route 1C (Smart Hybrid Document Router) using cached probed binaries.
func (e *Extractor) Extract(ctx context.Context, path string, opts Options) (*ExtractedDoc, error) {
	if e == nil {
		e = NewExtractor()
	}
	e.ensureProbed(ctx)
	opts = opts.normalized()
	anydocBin := strings.TrimSpace(opts.AnydocBin)
	if anydocBin == "" && !e.DisableAnydoc {
		anydocBin = e.anydocBin
	}
	pdfRenderer := opts.PDFRenderer
	if pdfRenderer.Path == "" {
		pdfRenderer = e.pdfRenderer
	}
	return e.extractWithBinaries(ctx, path, opts, anydocBin, pdfRenderer)
}

func (e *Extractor) extractWithBinaries(
	ctx context.Context,
	path string,
	opts Options,
	anydocBin string,
	pdfRenderer PDFRenderer,
) (*ExtractedDoc, error) {
	core, ext, err := e.extractCore(ctx, path, opts.FileName, anydocBin, opts.MaxEmbeddedImages, "索引上限")
	if err != nil {
		return nil, err
	}
	out := &ExtractedDoc{
		Format:         core.format,
		Route:          core.route,
		PageCount:      core.pageCount,
		OCRPages:       core.ocrPages,
		EmbeddedImages: core.embeddedImages,
		Warnings:       core.warnings,
	}
	if core.markdown != "" {
		out.TextChunks = ChunkMarkdown(core.markdown, opts.ChunkRunes, opts.ChunkOverlap, opts.MaxChunks)
	}
	if core.route == "plain" {
		return out, nil
	}

	// Smart Hybrid Visual PDF Routing (Route 1C).
	if (ext == ".pdf" || strings.EqualFold(out.Format, "pdf")) && pdfRenderer.Path != "" {
		needVisual := false
		var targetPages []int
		mdRunes := len([]rune(core.markdown))
		if len(out.OCRPages) > 0 {
			needVisual = true
			targetPages = selectVisualPages(out.OCRPages, out.PageCount, opts.MaxVisualPages)
		} else if mdRunes == 0 {
			needVisual = true
			targetPages = selectVisualPages(nil, out.PageCount, opts.MaxVisualPages)
		} else if out.PageCount > 0 && mdRunes/out.PageCount < opts.LowDensityCharsPerPage {
			needVisual = true
			targetPages = selectVisualPages(nil, out.PageCount, min(opts.MaxVisualPages, 6))
		}
		if needVisual && len(targetPages) > 0 {
			vPages, rerr := RenderPDFPagesJPEG(ctx, pdfRenderer, path, targetPages)
			if rerr == nil && len(vPages) > 0 {
				out.VisualPages = vPages
				if len(out.TextChunks) > 0 {
					out.Route = "hybrid_pdf"
				} else {
					out.Route = "visual_pdf"
				}
			} else if rerr != nil {
				out.Warnings = append(out.Warnings, "pdf-render: "+rerr.Error())
			}
		}
	}

	if len(out.TextChunks) == 0 && len(out.VisualPages) == 0 && len(out.EmbeddedImages) == 0 {
		if len(out.Warnings) > 0 {
			return nil, errors.New(strings.Join(out.Warnings, "; "))
		}
		return nil, errors.New("未提取到可索引文本或视觉内容")
	}
	return out, nil
}

// ReadMarkdownPage extracts complete readable Markdown via the shared extraction core,
// redacts host directory paths from all errors/warnings, and returns a rune-bounded page.
func (e *Extractor) ReadMarkdownPage(
	ctx context.Context,
	path string,
	fileName string,
	offsetChars int,
	maxChars int,
) (*MarkdownPage, error) {
	if e == nil {
		e = NewExtractor()
	}
	e.ensureProbed(ctx)
	displayName := strings.TrimSpace(fileName)
	if displayName == "" {
		displayName = filepath.Base(path)
	}
	sanitize := func(raw string) string {
		if path == "" {
			return raw
		}
		s := strings.ReplaceAll(raw, path, displayName)
		if dir := filepath.Dir(path); dir != "" && dir != "." && dir != string(os.PathSeparator) {
			s = strings.ReplaceAll(s, dir, "<archive>")
		}
		return s
	}

	core, _, err := e.extractCore(ctx, path, displayName, e.anydocBin, 0, "读取上限")
	if err != nil {
		return nil, fmt.Errorf("解析文档《%s》失败: %s", displayName, sanitize(err.Error()))
	}
	if core.markdown == "" {
		if len(core.warnings) > 0 {
			return nil, fmt.Errorf("解析文档《%s》失败: %s", displayName, sanitize(strings.Join(core.warnings, "; ")))
		}
		return nil, fmt.Errorf("解析文档《%s》失败: 未提取到可读文本内容（可能是纯扫描图片或加密文档）", displayName)
	}

	runes := []rune(core.markdown)
	total := len(runes)
	if offsetChars < 0 {
		offsetChars = 0
	}
	if offsetChars > total {
		offsetChars = total
	}
	if maxChars <= 0 {
		maxChars = DefaultReadMaxChars
	}
	if maxChars > MaxReadChars {
		maxChars = MaxReadChars
	}
	end := min(offsetChars+maxChars, total)
	hasMore := end < total
	nextOffset := 0
	if hasMore {
		nextOffset = end
	}
	var safeWarnings []string
	if len(core.warnings) > 0 {
		safeWarnings = make([]string, len(core.warnings))
		for i, w := range core.warnings {
			safeWarnings[i] = sanitize(w)
		}
	}
	return &MarkdownPage{
		Format:      core.format,
		Route:       core.route,
		PageCount:   core.pageCount,
		TotalChars:  total,
		OffsetChars: offsetChars,
		Returned:    end - offsetChars,
		HasMore:     hasMore,
		NextOffset:  nextOffset,
		Content:     string(runes[offsetChars:end]),
		Warnings:    safeWarnings,
	}, nil
}

// Extract is a stateless convenience entry point using explicit opts.AnydocBin / opts.PDFRenderer.
func Extract(ctx context.Context, path string, opts Options) (*ExtractedDoc, error) {
	ex := &Extractor{DisableAnydoc: strings.TrimSpace(opts.AnydocBin) == ""}
	return ex.extractWithBinaries(ctx, path, opts.normalized(), strings.TrimSpace(opts.AnydocBin), opts.PDFRenderer)
}

// ExtractMarkdown is a stateless convenience entry point extracting complete readable Markdown.
func ExtractMarkdown(ctx context.Context, path string, opts Options) (*ExtractedMarkdown, error) {
	anydocBin := strings.TrimSpace(opts.AnydocBin)
	ex := &Extractor{DisableAnydoc: anydocBin == ""}
	core, _, err := ex.extractCore(ctx, path, opts.FileName, anydocBin, 0, "读取上限")
	if err != nil {
		return nil, err
	}
	if core.markdown == "" {
		if len(core.warnings) > 0 {
			return nil, errors.New(strings.Join(core.warnings, "; "))
		}
		return nil, errors.New("未提取到可读文本内容（可能是纯扫描图片或加密文档）")
	}
	return &ExtractedMarkdown{
		Format:    core.format,
		Route:     core.route,
		PageCount: core.pageCount,
		OCRPages:  core.ocrPages,
		Markdown:  core.markdown,
		Warnings:  core.warnings,
	}, nil
}

func prepareDocumentFile(path, fileNameHint, sizeLabel string) (ext string, isPlain bool, err error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", false, err
	}
	if st.IsDir() || st.Size() == 0 {
		return "", false, errors.New("空文件或目录")
	}
	if st.Size() > maxDocFileBytes {
		return "", false, fmt.Errorf("文档超过%s (%d MiB)", sizeLabel, st.Size()>>20)
	}
	ext = strings.ToLower(filepath.Ext(path))
	if ext == "" || !IsSupportedDocument("f"+ext) {
		if hintExt := strings.ToLower(filepath.Ext(strings.TrimSpace(fileNameHint))); hintExt != "" && IsSupportedDocument("f"+hintExt) {
			ext = hintExt
		}
	}
	switch ext {
	case ".txt", ".md", ".csv", ".json", ".yml", ".yaml", ".html", ".htm":
		return ext, true, nil
	}
	return ext, false, nil
}

func readBoundedPlainText(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxPlainTextBytes+1))
	_ = f.Close()
	if err != nil {
		return "", err
	}
	if len(raw) > maxPlainTextBytes {
		raw = trimTrailingIncompleteUTF8(raw[:maxPlainTextBytes])
	}
	return decodeTextBytes(raw), nil
}

// ChunkMarkdown splits extracted Markdown along paragraph boundaries with overlap, capped at maxChunks.
func ChunkMarkdown(md string, chunkRunes, overlapRunes, maxChunks int) []TextChunk {
	md = strings.TrimSpace(strings.ReplaceAll(md, "\r\n", "\n"))
	if md == "" {
		return nil
	}
	if chunkRunes <= 0 {
		chunkRunes = 900
	}
	if overlapRunes < 0 {
		overlapRunes = 0
	}
	if overlapRunes >= chunkRunes {
		overlapRunes = chunkRunes / 4
	}
	if maxChunks <= 0 {
		maxChunks = 24
	}

	paras := strings.Split(md, "\n\n")
	var (
		chunks []TextChunk
		cur    strings.Builder
	)

	flush := func() {
		txt := strings.TrimSpace(cur.String())
		if txt == "" {
			return
		}
		r := []rune(txt)
		snip := txt
		if len(r) > 180 {
			snip = string(r[:180]) + "…"
		}
		chunks = append(chunks, TextChunk{
			Index:   len(chunks),
			Text:    txt,
			Snippet: strings.ReplaceAll(snip, "\n", " "),
		})
	}

	for _, rawP := range paras {
		if len(chunks) >= maxChunks {
			break
		}
		p := strings.TrimSpace(rawP)
		if p == "" {
			continue
		}
		pRunes := []rune(p)
		if len(pRunes) > chunkRunes {
			if cur.Len() > 0 {
				flush()
				cur.Reset()
			}
			step := max(1, chunkRunes-overlapRunes)
			for start := 0; start < len(pRunes) && len(chunks) < maxChunks; start += step {
				end := min(start+chunkRunes, len(pRunes))
				seg := strings.TrimSpace(string(pRunes[start:end]))
				if seg == "" {
					continue
				}
				snip := seg
				if sr := []rune(seg); len(sr) > 180 {
					snip = string(sr[:180]) + "…"
				}
				chunks = append(chunks, TextChunk{
					Index:   len(chunks),
					Text:    seg,
					Snippet: strings.ReplaceAll(snip, "\n", " "),
				})
				if end == len(pRunes) {
					break
				}
			}
			continue
		}

		curRunes := len([]rune(cur.String()))
		if curRunes > 0 && curRunes+len(pRunes)+2 > chunkRunes {
			prevText := cur.String()
			flush()
			cur.Reset()
			if overlapRunes > 0 {
				pr := []rune(prevText)
				if len(pr) > overlapRunes {
					cur.WriteString(strings.TrimSpace(string(pr[len(pr)-overlapRunes:])))
				}
			}
		}
		if cur.Len() > 0 {
			cur.WriteString("\n\n")
		}
		cur.WriteString(p)
	}
	if len(chunks) < maxChunks && cur.Len() > 0 {
		flush()
	}
	return chunks
}

func trimTrailingIncompleteUTF8(b []byte) []byte {
	n := len(b)
	for drop := 0; drop < 4 && n-drop > 0; drop++ {
		if utf8.Valid(b[:n-drop]) {
			return b[:n-drop]
		}
	}
	return b
}

func decodeTextBytes(raw []byte) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	if dec, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil {
		return string(dec)
	}
	return string(raw)
}
