package docindex

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildMinimalTestDOCX(t *testing.T, bodyText string, includeLargePNG bool) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sample_report.docx")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)

	add := func(name string, data []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}

	add("[Content_Types].xml", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Default Extension="png" ContentType="image/png"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>`))
	add("_rels/.rels", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`))
	add("word/document.xml", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:r><w:t>`+bodyText+`</w:t></w:r></w:p>
  </w:body>
</w:document>`))

	if includeLargePNG {
		// Create a noisy PNG > 15 KB so the embedded asset filter retains it.
		img := image.NewRGBA(image.Rect(0, 0, 200, 200))
		for y := 0; y < 200; y++ {
			for x := 0; x < 200; x++ {
				img.Set(x, y, color.RGBA{R: uint8((x*37 + y*17) & 255), G: uint8((x*13 + y*53) & 255), B: uint8((x*7 ^ y*29) & 255), A: 255})
			}
		}
		var pngBuf bytes.Buffer
		_ = png.Encode(&pngBuf, img)
		add("word/media/chart1.png", pngBuf.Bytes())
	}

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExtractPureGoOOXMLFallback(t *testing.T) {
	docx := buildMinimalTestDOCX(t, "数智化审计平台二期架构设计与数据治理方案", true)
	out, err := Extract(context.Background(), docx, Options{AnydocBin: ""})
	if err != nil {
		t.Fatalf("Extract(ooxml_go) failed: %v", err)
	}
	if out.Route != "ooxml_go" {
		t.Fatalf("Route = %q, want ooxml_go", out.Route)
	}
	if len(out.TextChunks) == 0 || !strings.Contains(out.TextChunks[0].Text, "数智化审计平台") {
		t.Fatalf("unexpected text chunks: %+v", out.TextChunks)
	}
	if len(out.EmbeddedImages) != 1 {
		t.Fatalf("expected 1 embedded PNG >= 15KB, got %d", len(out.EmbeddedImages))
	}
}

func TestExtractWithBundledAnydocCLI(t *testing.T) {
	bin := resolveAnydocBinary()
	if bin == "" {
		t.Skip("bundled wememo-anydoc binary not present")
	}
	docx := buildMinimalTestDOCX(t, "中国三峡集团穿透式监督平台建设汇报材料", true)
	out, err := Extract(context.Background(), docx, Options{AnydocBin: bin})
	if err != nil {
		t.Fatalf("Extract(anydoc) failed: %v", err)
	}
	if out.Route != "anydoc" {
		t.Fatalf("Route = %q, want anydoc", out.Route)
	}
	if len(out.TextChunks) == 0 || !strings.Contains(out.TextChunks[0].Text, "穿透式监督平台") {
		t.Fatalf("unexpected chunks: %+v", out.TextChunks)
	}
}

func TestChunkMarkdownOverlapAndCaps(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 40; i++ {
		b.WriteString("这是第段落内容，用于验证按段落和字符窗口切分文档以及重叠保留功能。\n\n")
	}
	chunks := ChunkMarkdown(b.String(), 200, 40, 6)
	if len(chunks) != 6 {
		t.Fatalf("got %d chunks, want cap 6", len(chunks))
	}
	if chunks[0].Snippet == "" {
		t.Fatal("expected non-empty snippet")
	}
}

func TestSelectVisualPages(t *testing.T) {
	pages := selectVisualPages([]int{3, 7, 21, 25}, 28, 8)
	if len(pages) != 4 || pages[2] != 21 {
		t.Fatalf("unexpected ocr pages selection: %v", pages)
	}
	even := selectVisualPages(nil, 20, 5)
	if len(even) != 5 || even[0] != 1 || even[len(even)-1] != 20 {
		t.Fatalf("unexpected evenly spaced pages: %v", even)
	}
}

func TestTrimTrailingIncompleteUTF8PreventsGB18030Mojibake(t *testing.T) {
	// "中文" is 6 UTF-8 bytes; slicing at byte 5 splits '文' mid-character.
	raw := []byte("中文测试数据")
	cut := trimTrailingIncompleteUTF8(raw[:5])
	decoded := decodeTextBytes(cut)
	if decoded != "中" {
		t.Fatalf("expected clean UTF-8 truncation '中', got %q", decoded)
	}
}

func buildMinimalTestPDF(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, 5)
	addObj := func(body string) {
		offsets = append(offsets, buf.Len())
		buf.WriteString(body)
	}
	addObj("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	addObj("2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n")
	addObj("3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 120] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>\nendobj\n")
	stream := "0.1 0.4 0.9 rg 10 10 180 100 re f BT /F1 18 Tf 1 1 1 rg 24 55 Td (WeMemo PDF) Tj ET\n"
	addObj(fmt.Sprintf("4 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(stream), stream))
	addObj("5 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n")
	xrefPos := buf.Len()
	buf.WriteString(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1))
	for _, off := range offsets {
		buf.WriteString(fmt.Sprintf("%010d 00000 n \n", off))
	}
	buf.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefPos))
	p := filepath.Join(t.TempDir(), "sample_visual.pdf")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBuiltinPDFVisualRenderer(t *testing.T) {
	rend := DetectPDFRenderer()
	if rend.Kind != "builtin" {
		t.Skipf("bundled wememo-anydoc builtin PDF renderer not present (got %+v)", rend)
	}
	pdfPath := buildMinimalTestPDF(t)
	pages, err := RenderPDFPagesJPEG(context.Background(), rend, pdfPath, []int{1})
	if err != nil {
		t.Fatalf("RenderPDFPagesJPEG(builtin) failed: %v", err)
	}
	if len(pages) != 1 || pages[0].PageNum != 1 || pages[0].MediaType != "image/jpeg" {
		t.Fatalf("unexpected rendered pages: %+v", pages)
	}
	img, format, err := image.Decode(bytes.NewReader(pages[0].Data))
	if err != nil || format != "jpeg" {
		t.Fatalf("rendered page is not a valid JPEG: format=%q err=%v", format, err)
	}
	if img.Bounds().Dx() < 100 || img.Bounds().Dy() < 60 {
		t.Fatalf("unexpected rendered dimensions: %v", img.Bounds())
	}
}

func TestExtractExtensionlessWithFileNameHintAndOOXMLXLSXPPTX(t *testing.T) {
	// 1. Extensionless cached Markdown file resolved via Options.FileName
	noExtMD := filepath.Join(t.TempDir(), "abc1234567890")
	if err := os.WriteFile(noExtMD, []byte("# 方案说明\n\n这是无扩展名缓存的 Markdown 文件。"), 0o600); err != nil {
		t.Fatal(err)
	}
	mdOut, err := Extract(context.Background(), noExtMD, Options{FileName: "方案说明.md"})
	if err != nil || mdOut.Route != "plain" || len(mdOut.TextChunks) == 0 || !strings.Contains(mdOut.TextChunks[0].Text, "无扩展名缓存") {
		t.Fatalf("extensionless md extract failed: out=%+v err=%v", mdOut, err)
	}

	// 2. .xlsx with lowercase xl/sharedstrings.xml, <rPh> phonetic runs, and out-of-range shared string index
	xlsxPath := filepath.Join(t.TempDir(), "budget.xlsx")
	zf, err := os.Create(xlsxPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	writeEntry := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	writeEntry("xl/sharedstrings.xml", `<?xml version="1.0" encoding="UTF-8"?>
<sst><si><t>三峡工程</t><rPh sb="0" eb="2"><t>sanxia</t></rPh></si><si><t>预算汇总</t></si></sst>`)
	writeEntry("xl/worksheets/sheet1.xml", `<?xml version="1.0" encoding="UTF-8"?>
<worksheet><sheetData><row><c t="s"><v>0</v></c><c t="s"><v>1</v></c><c t="s"><v>99</v></c><c><v>1234</v></c></row></sheetData></worksheet>`)
	_ = zw.Close()
	_ = zf.Close()

	xOut, err := Extract(context.Background(), xlsxPath, Options{AnydocBin: ""})
	if err != nil || len(xOut.TextChunks) == 0 {
		t.Fatalf("xlsx extract failed: out=%+v err=%v", xOut, err)
	}
	gotX := xOut.TextChunks[0].Text
	if !strings.Contains(gotX, "三峡工程") || !strings.Contains(gotX, "预算汇总") || !strings.Contains(gotX, "1234") {
		t.Fatalf("unexpected xlsx text: %q", gotX)
	}
	if strings.Contains(gotX, "sanxia") || strings.Contains(gotX, "99") {
		t.Fatalf("xlsx text leaked <rPh> phonetic run or raw missing index: %q", gotX)
	}

	// 3. .pptx numeric slide ordering (slide2 before slide10)
	pptxPath := filepath.Join(t.TempDir(), "slides.pptx")
	pf, err := os.Create(pptxPath)
	if err != nil {
		t.Fatal(err)
	}
	pw := zip.NewWriter(pf)
	addSlide := func(name, text string) {
		w, _ := pw.Create(name)
		_, _ = w.Write([]byte(`<p:sld><p:txBody><a:p><a:r><a:t>` + text + `</a:t></a:r></a:p></p:txBody></p:sld>`))
	}
	addSlide("ppt/slides/slide10.xml", "第十页总结")
	addSlide("ppt/slides/slide2.xml", "第二页背景")
	_ = pw.Close()
	_ = pf.Close()

	pOut, err := Extract(context.Background(), pptxPath, Options{AnydocBin: ""})
	if err != nil || len(pOut.TextChunks) == 0 {
		t.Fatalf("pptx extract failed: out=%+v err=%v", pOut, err)
	}
	gotP := pOut.TextChunks[0].Text
	if strings.Index(gotP, "第二页背景") < 0 || strings.Index(gotP, "第二页背景") > strings.Index(gotP, "第十页总结") {
		t.Fatalf("pptx slide order wrong: %q", gotP)
	}

	// 4. ChunkMarkdown handles negative or oversized overlap safely.
	long := strings.Repeat("甲乙丙丁", 40)
	if chunks := ChunkMarkdown(long, 50, -10, 10); len(chunks) < 3 {
		t.Fatalf("expected clean chunking with negative overlap, got %d chunks", len(chunks))
	}
	if chunks := ChunkMarkdown(long, 50, 999, 10); len(chunks) < 3 {
		t.Fatalf("expected clean chunking with oversized overlap, got %d chunks", len(chunks))
	}
}

func TestExtractMarkdownValidationAndZeroAssetOOXML(t *testing.T) {
	dir := t.TempDir()

	// 1. ExtractMarkdown succeeds on plain text / markdown files.
	txtPath := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(txtPath, []byte("# 审计会议纪要\n\n周三完成灰度发布。"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := ExtractMarkdown(context.Background(), txtPath, Options{FileName: "notes.md"})
	if err != nil {
		t.Fatalf("ExtractMarkdown plain md failed: %v", err)
	}
	if res.Route != "plain" || !strings.Contains(res.Markdown, "周三完成灰度发布") {
		t.Fatalf("unexpected ExtractMarkdown result: %+v", res)
	}

	// 2. ExtractMarkdown rejects unsupported file extensions (images/binaries).
	pngPath := filepath.Join(dir, "photo.png")
	if err := os.WriteFile(pngPath, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractMarkdown(context.Background(), pngPath, Options{FileName: "photo.png"}); err == nil {
		t.Fatalf("expected ExtractMarkdown to reject .png file")
	}

	// 3. OOXML .docx with an embedded image extracts text via pure-Go fallback and skips image decoding when MaxAssets <= 0.
	docxPath := filepath.Join(dir, "report.docx")
	df, err := os.Create(docxPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(df)
	addEntry := func(name string, body []byte) {
		w, werr := zw.Create(name)
		if werr != nil {
			t.Fatal(werr)
		}
		if _, werr = w.Write(body); werr != nil {
			t.Fatal(werr)
		}
	}
	addEntry("word/document.xml", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<w:document><w:body><w:p><w:r><w:t>数智化审计一期总结</w:t></w:r></w:p></w:body></w:document>`))
	// Oversized fake image entry that would otherwise be unpacked if maxAssets were ignored.
	addEntry("word/media/image1.png", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4})
	_ = zw.Close()
	_ = df.Close()

	mdRes, err := ExtractMarkdown(context.Background(), docxPath, Options{AnydocBin: "", FileName: "report.docx"})
	if err != nil {
		t.Fatalf("ExtractMarkdown pure-Go docx failed: %v", err)
	}
	if !strings.Contains(mdRes.Markdown, "数智化审计一期总结") {
		t.Fatalf("expected docx text in markdown, got %+v", mdRes)
	}

	text, imgs, err := extractOOXMLPureGo(docxPath, ".docx", 0)
	if err != nil {
		t.Fatalf("extractOOXMLPureGo failed: %v", err)
	}
	if !strings.Contains(text, "数智化审计一期总结") || len(imgs) != 0 {
		t.Fatalf("expected text and 0 images when maxAssets=0, got text=%q imgs=%d", text, len(imgs))
	}

	// 4. Stateful Extractor falls back to OOXML when anydoc returns OK with empty markdown,
	// and ReadMarkdownPage paginates runes while redacting host directory paths.
	ex := &Extractor{
		anydocBin: "/fake/anydoc",
		RunAnydoc: func(context.Context, string, string) ([]byte, error) {
			return []byte(`{"ok":true,"format":"docx","markdown":""}`), nil
		},
	}
	ex.probeOnce.Do(func() {}) // skip host binary probing
	extDoc, err := ex.Extract(context.Background(), docxPath, Options{FileName: "report.docx"})
	if err != nil || extDoc.Route != "ooxml_go" || len(extDoc.TextChunks) == 0 {
		t.Fatalf("expected OOXML fallback on empty anydoc markdown, got doc=%+v err=%v", extDoc, err)
	}
	page, err := ex.ReadMarkdownPage(context.Background(), txtPath, "notes.md", 0, 5)
	if err != nil || page.Returned != 5 || !page.HasMore || page.NextOffset != 5 {
		t.Fatalf("unexpected ReadMarkdownPage result: page=%+v err=%v", page, err)
	}
}
