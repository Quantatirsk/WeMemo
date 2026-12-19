package docindex

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	minEmbeddedAssetBytes = 15 * 1024
	maxEmbeddedAssetBytes = 6 * 1024 * 1024
	maxSingleXMLBytes     = 16 * 1024 * 1024
)

// extractOOXMLPureGo extracts structured text and deduplicated embedded raster images
// from .docx, .pptx, and .xlsx files in 100% pure Go (zero CGO, zero Python).
func extractOOXMLPureGo(path string, ext string, maxAssets int) (string, []VisualAsset, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", nil, err
	}
	defer zr.Close()

	var (
		textParts []string
		assets    []VisualAsset
		seenHash  = make(map[string]struct{})
	)

	// Index zip entries for ordered traversal.
	filesByName := make(map[string]*zip.File, len(zr.File))
	var slideNames []string
	var sheetNames []string
	var mediaFiles []*zip.File

	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		lower := strings.ToLower(name)
		filesByName[lower] = f
		switch {
		case strings.HasPrefix(lower, "ppt/slides/slide") && strings.HasSuffix(lower, ".xml"):
			slideNames = append(slideNames, lower)
		case strings.HasPrefix(lower, "xl/worksheets/sheet") && strings.HasSuffix(lower, ".xml"):
			sheetNames = append(sheetNames, lower)
		case strings.Contains(lower, "/media/"):
			if isRasterExt(filepath.Ext(lower)) {
				mediaFiles = append(mediaFiles, f)
			}
		}
	}

	switch ext {
	case ".docx":
		if f := filesByName["word/document.xml"]; f != nil {
			if txt := extractXMLParagraphText(f, "p", "t"); txt != "" {
				textParts = append(textParts, txt)
			}
		}
	case ".pptx":
		sort.Slice(slideNames, func(i, j int) bool {
			return numericTail(slideNames[i]) < numericTail(slideNames[j])
		})
		for idx, name := range slideNames {
			if txt := extractXMLParagraphText(filesByName[name], "p", "t"); txt != "" {
				textParts = append(textParts, "## Slide "+strconv.Itoa(idx+1)+"\n"+txt)
			}
		}
	case ".xlsx":
		var sharedStrings []string
		if ss := filesByName["xl/sharedstrings.xml"]; ss != nil {
			sharedStrings = parseXLSXSharedStrings(ss)
		}
		sort.Slice(sheetNames, func(i, j int) bool {
			return numericTail(sheetNames[i]) < numericTail(sheetNames[j])
		})
		for idx, name := range sheetNames {
			if txt := extractXLSXSheetText(filesByName[name], sharedStrings); txt != "" {
				textParts = append(textParts, "## Sheet "+strconv.Itoa(idx+1)+"\n"+txt)
			}
		}
	}

	// Extract deduplicated embedded raster images (>=15 KB) only when callers request them.
	if maxAssets > 0 && len(mediaFiles) > 0 {
		sort.Slice(mediaFiles, func(i, j int) bool { return mediaFiles[i].Name < mediaFiles[j].Name })
		for _, mf := range mediaFiles {
			if len(assets) >= maxAssets {
				break
			}
			if mf.UncompressedSize64 < uint64(minEmbeddedAssetBytes) || mf.UncompressedSize64 > uint64(maxEmbeddedAssetBytes) {
				continue
			}
			rc, err := mf.Open()
			if err != nil {
				continue
			}
			raw, err := io.ReadAll(io.LimitReader(rc, maxEmbeddedAssetBytes+1))
			_ = rc.Close()
			if err != nil || len(raw) < minEmbeddedAssetBytes || len(raw) > maxEmbeddedAssetBytes {
				continue
			}
			sum := sha256.Sum256(raw)
			hash := hex.EncodeToString(sum[:])
			if _, dup := seenHash[hash]; dup {
				continue
			}
			seenHash[hash] = struct{}{}
			assets = append(assets, VisualAsset{
				ID:        filepath.Base(mf.Name),
				Kind:      "embedded_image",
				MediaType: mimeForRasterExt(filepath.Ext(mf.Name)),
				Data:      raw,
			})
		}
	}

	return strings.TrimSpace(strings.Join(textParts, "\n\n")), assets, nil
}

func extractXMLParagraphText(f *zip.File, paraLocal, textLocal string) string {
	if f == nil {
		return ""
	}
	rc, err := f.Open()
	if err != nil {
		return ""
	}
	defer rc.Close()

	dec := xml.NewDecoder(io.LimitReader(rc, maxSingleXMLBytes))
	var (
		lines   []string
		curLine strings.Builder
		inText  bool
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == textLocal {
				inText = true
			}
		case xml.EndElement:
			if t.Name.Local == textLocal {
				inText = false
			} else if t.Name.Local == paraLocal {
				if s := strings.TrimSpace(curLine.String()); s != "" {
					lines = append(lines, s)
				}
				curLine.Reset()
			}
		case xml.CharData:
			if inText {
				curLine.Write(t)
			}
		}
	}
	if s := strings.TrimSpace(curLine.String()); s != "" {
		lines = append(lines, s)
	}
	return strings.Join(lines, "\n")
}

func parseXLSXSharedStrings(f *zip.File) []string {
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()

	dec := xml.NewDecoder(io.LimitReader(rc, maxSingleXMLBytes))
	var (
		out      []string
		cur      strings.Builder
		inSI     bool
		inTxt    bool
		rPhDepth int
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				rPhDepth = 0
				cur.Reset()
			case "rPh":
				if inSI {
					rPhDepth++
				}
			case "t":
				if inSI && rPhDepth == 0 {
					inTxt = true
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inTxt = false
			case "rPh":
				if rPhDepth > 0 {
					rPhDepth--
				}
			case "si":
				out = append(out, strings.TrimSpace(cur.String()))
				inSI = false
				rPhDepth = 0
			}
		case xml.CharData:
			if inTxt && rPhDepth == 0 {
				cur.Write(t)
			}
		}
	}
	return out
}

func extractXLSXSheetText(f *zip.File, shared []string) string {
	if f == nil {
		return ""
	}
	rc, err := f.Open()
	if err != nil {
		return ""
	}
	defer rc.Close()

	dec := xml.NewDecoder(io.LimitReader(rc, maxSingleXMLBytes))
	var (
		rows     []string
		curRow   []string
		cellType string
		inVal    bool
		inInline bool
		valBuf   strings.Builder
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				curRow = curRow[:0]
			case "c":
				cellType = ""
				for _, a := range t.Attr {
					if a.Name.Local == "t" {
						cellType = a.Value
					}
				}
				valBuf.Reset()
			case "v":
				inVal = true
			case "t":
				inInline = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inVal = false
			case "t":
				inInline = false
			case "c":
				raw := strings.TrimSpace(valBuf.String())
				if raw != "" {
					if cellType == "s" {
						if idx, err := strconv.Atoi(raw); err == nil && idx >= 0 && idx < len(shared) {
							raw = shared[idx]
						} else {
							raw = ""
						}
					}
					if raw != "" {
						curRow = append(curRow, raw)
					}
				}
				valBuf.Reset()
			case "row":
				if len(curRow) > 0 {
					rows = append(rows, strings.Join(curRow, " | "))
				}
				if len(rows) >= 600 {
					return strings.Join(rows, "\n")
				}
			}
		case xml.CharData:
			if inVal || inInline {
				valBuf.Write(t)
			}
		}
	}
	return strings.Join(rows, "\n")
}

func numericTail(name string) int {
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	i := len(base)
	for i > 0 && base[i-1] >= '0' && base[i-1] <= '9' {
		i--
	}
	if i == len(base) {
		return 0
	}
	n, _ := strconv.Atoi(base[i:])
	return n
}

func isRasterExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	default:
		return false
	}
}

func mimeForRasterExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return "image/jpeg"
	}
}
