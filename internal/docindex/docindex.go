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
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"wememo/internal/platform"
)

const (
	maxPlainTextBytes = 2 << 20  // 2 MiB
	maxDocFileBytes   = 32 << 20 // 32 MiB indexing safety cap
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

// IsSupportedDocument reports whether a filename extension is eligible for Route 1C document indexing.
func IsSupportedDocument(fileName string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(fileName))) {
	case ".docx", ".doc", ".pdf", ".pptx", ".ppt", ".xlsx", ".xls", ".odt", ".rtf", ".epub",
		".txt", ".md", ".csv", ".json", ".yml", ".yaml", ".html", ".htm":
		return true
	default:
		return false
	}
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

// Extract executes Route 1C (Smart Hybrid Document Router):
//   - Plain text formats: direct UTF-8/GBK read + chunking.
//   - Office & PDF formats: `wememo-anydoc` fast path (pure Rust MIT crate) with pure-Go OOXML fallback
//     for `.docx`/`.pptx`/`.xlsx`, PLUS selective 120 DPI JPEG visual page rendering for scanned,
//     mixed-OCR, or low-text-density visual PDFs (zero OCR needed with WeMM-Embedding-Omni-3B).
func Extract(ctx context.Context, path string, opts Options) (*ExtractedDoc, error) {
	opts = opts.normalized()
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.IsDir() || st.Size() == 0 {
		return nil, errors.New("空文件或目录")
	}
	if st.Size() > maxDocFileBytes {
		return nil, fmt.Errorf("文档超过索引上限 (%d MiB)", st.Size()>>20)
	}

	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" || !IsSupportedDocument("f"+ext) {
		if hintExt := strings.ToLower(filepath.Ext(strings.TrimSpace(opts.FileName))); hintExt != "" && IsSupportedDocument("f"+hintExt) {
			ext = hintExt
		}
	}

	// 1. Plain-text formats (bounded read so large text files never load 32 MiB just to keep 2 MiB)
	switch ext {
	case ".txt", ".md", ".csv", ".json", ".yml", ".yaml", ".html", ".htm":
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(f, maxPlainTextBytes+1))
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		if len(raw) > maxPlainTextBytes {
			raw = trimTrailingIncompleteUTF8(raw[:maxPlainTextBytes])
		}
		text := decodeTextBytes(raw)
		return &ExtractedDoc{
			Format:     strings.TrimPrefix(ext, "."),
			Route:      "plain",
			TextChunks: ChunkMarkdown(text, opts.ChunkRunes, opts.ChunkOverlap, opts.MaxChunks),
		}, nil
	}

	out := &ExtractedDoc{
		Format: strings.TrimPrefix(ext, "."),
	}

	var markdown string
	usedAnydoc := false

	// 2. Try bundled `wememo-anydoc` CLI (covers .docx/.doc/.pdf/.pptx/.ppt/.xlsx/.odt/.rtf/.epub + mixed PDF slicing)
	if opts.AnydocBin != "" {
		if res, aerr := runAnydocCLI(ctx, opts.AnydocBin, path); aerr == nil && res.OK {
			usedAnydoc = true
			if res.Format != "" {
				out.Format = res.Format
			}
			out.PageCount = res.PageCount
			out.OCRPages = res.OCRPages
			markdown = strings.TrimSpace(res.Markdown)
			for _, a := range res.Assets {
				if len(out.EmbeddedImages) >= opts.MaxEmbeddedImages {
					break
				}
				rawImg, derr := base64.StdEncoding.DecodeString(a.Data)
				if derr != nil || len(rawImg) == 0 {
					continue
				}
				out.EmbeddedImages = append(out.EmbeddedImages, VisualAsset{
					ID:        a.ID,
					Kind:      "embedded_image",
					MediaType: a.MediaType,
					Data:      rawImg,
				})
			}
			out.Route = "anydoc"
		} else if aerr != nil {
			out.Warnings = append(out.Warnings, "anydoc: "+aerr.Error())
		}
	}

	// 3. Pure-Go OOXML fallback when wememo-anydoc is absent or failed on .docx/.pptx/.xlsx
	if !usedAnydoc && (ext == ".docx" || ext == ".pptx" || ext == ".xlsx") {
		txt, imgs, oerr := extractOOXMLPureGo(path, ext, opts.MaxEmbeddedImages)
		if oerr == nil {
			markdown = txt
			out.EmbeddedImages = imgs
			out.Route = "ooxml_go"
		} else {
			out.Warnings = append(out.Warnings, "ooxml: "+oerr.Error())
		}
	}

	if markdown != "" {
		out.TextChunks = ChunkMarkdown(markdown, opts.ChunkRunes, opts.ChunkOverlap, opts.MaxChunks)
	}

	// 4. Smart Hybrid Visual PDF Routing (Route 1C):
	//    Render 120 DPI JPEG pages ONLY when:
	//    (a) mixed/pure scanned PDF has ocrPages,
	//    (b) PDF has low text density (<400 chars/page — e.g. visual brochure / slide deck), or
	//    (c) no text was extracted from the PDF.
	if (ext == ".pdf" || strings.EqualFold(out.Format, "pdf")) && opts.PDFRenderer.Path != "" {
		needVisual := false
		var targetPages []int
		mdRunes := len([]rune(markdown))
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
			vPages, rerr := RenderPDFPagesJPEG(ctx, opts.PDFRenderer, path, targetPages)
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

func runAnydocCLI(ctx context.Context, binPath string, docPath string) (*anydocJSONOutput, error) {
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, binPath, docPath)
	platform.HideCmdWindow(cmd)
	raw, err := cmd.Output()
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
		// Split oversized single paragraph/table cleanly by rune windows.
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

// trimTrailingIncompleteUTF8 strips up to 3 trailing bytes of a split multi-byte UTF-8 rune
// so byte-capped UTF-8 Chinese files never fail utf8.Valid and get mis-decoded as GB18030.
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
