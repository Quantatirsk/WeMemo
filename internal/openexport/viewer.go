package openexport

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

//go:embed viewer_template.html
var viewerTemplateHTML []byte

const viewerDataPlaceholder = "__WEMEMO_DATA__"

// viewerMessage is a deduplicated, compact message record embedded inside single-file viewer.html.
// Repeated conversation titles/types and sender names/departments are looked up from `conversations`
// and `senders` dictionaries instead of being duplicated on every message (~55% smaller HTML).
type viewerMessage struct {
	ID           string        `json:"id"`
	ConvID       string        `json:"c"`
	Time         string        `json:"tm"`
	SenderID     string        `json:"s,omitempty"`
	SenderName   string        `json:"sn,omitempty"` // populated only when SenderID is empty so sender name is never lost
	IsSelf       bool          `json:"me,omitempty"`
	Type         string        `json:"tp,omitempty"` // omitted for "text" (most common)
	Text         string        `json:"tx,omitempty"`
	Quote        *Quote        `json:"q,omitempty"`
	Link         *LinkCard     `json:"l,omitempty"`
	ForwardTitle string        `json:"ft,omitempty"`
	ForwardItems []ForwardItem `json:"fi,omitempty"`
	Attachments  []Attachment  `json:"a,omitempty"`
}

func toViewerMessage(m Message) viewerMessage {
	tp := m.Type
	if tp == "text" {
		tp = ""
	}
	sn := ""
	if m.SenderID == "" && m.SenderName != "" {
		sn = m.SenderName
	}
	return viewerMessage{
		ID:           m.ID,
		ConvID:       m.ConvID,
		Time:         m.Time,
		SenderID:     m.SenderID,
		SenderName:   sn,
		IsSelf:       m.IsSelf,
		Type:         tp,
		Text:         m.Text,
		Quote:        m.Quote,
		Link:         m.Link,
		ForwardTitle: m.ForwardTitle,
		ForwardItems: m.ForwardItems,
		Attachments:  m.Attachments,
	}
}

// escapeHTMLScriptJSON escapes HTML-sensitive characters (`<`, `>`, `&`) and JS line separators
// (U+2028, U+2029) inside JSON bytes so they can be embedded safely inside a
// `<script type="application/json">` tag without any possibility of `</script>` breakout.
func escapeHTMLScriptJSON(b []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(b) + 16)
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch c {
		case '<':
			out.WriteString(`\u003c`)
		case '>':
			out.WriteString(`\u003e`)
		case '&':
			out.WriteString(`\u0026`)
		case 0xe2:
			if i+2 < len(b) && b[i+1] == 0x80 && (b[i+2] == 0xa8 || b[i+2] == 0xa9) {
				if b[i+2] == 0xa8 {
					out.WriteString(`\u2028`)
				} else {
					out.WriteString(`\u2029`)
				}
				i += 2
				continue
			}
			out.WriteByte(c)
		default:
			out.WriteByte(c)
		}
	}
	return out.Bytes()
}

// writeStandaloneViewerHTML streams manifest, active senders dictionary, conversations, and
// pre-escaped compact message JSON directly into a self-contained single-file viewer.html
// that works offline via file:// with full history intact.
func writeStandaloneViewerHTML(
	dstPath string,
	manifest OpenExportManifest,
	senders map[string][2]string,
	convs []Conversation,
	msgStream io.Reader,
) error {
	marker := []byte(viewerDataPlaceholder)
	idx := bytes.Index(viewerTemplateHTML, marker)
	if idx < 0 {
		return errors.New("viewer_template.html 缺少数据占位符")
	}
	prefix := viewerTemplateHTML[:idx]
	suffix := viewerTemplateHTML[idx+len(marker):]

	if senders == nil {
		senders = map[string][2]string{}
	}
	if convs == nil {
		convs = []Conversation{}
	}

	// Strip bulky member UID lists from viewer.html conversations (keep member_count & timestamps).
	compactConvs := make([]Conversation, len(convs))
	for i, c := range convs {
		c.Members = nil
		compactConvs[i] = c
	}

	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	sendersJSON, err := json.Marshal(senders)
	if err != nil {
		return err
	}
	convsJSON, err := json.Marshal(compactConvs)
	if err != nil {
		return err
	}

	dir := filepath.Dir(dstPath)
	tmp, err := os.CreateTemp(dir, ".viewer-html-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	w := bufio.NewWriterSize(tmp, 256<<10)
	writeChunk := func(p []byte) error {
		_, werr := w.Write(p)
		return werr
	}

	if err := writeChunk(prefix); err != nil {
		cleanup()
		return err
	}
	if err := writeChunk([]byte(`{"manifest":`)); err != nil {
		cleanup()
		return err
	}
	if err := writeChunk(escapeHTMLScriptJSON(manifestJSON)); err != nil {
		cleanup()
		return err
	}
	if err := writeChunk([]byte(`,"senders":`)); err != nil {
		cleanup()
		return err
	}
	if err := writeChunk(escapeHTMLScriptJSON(sendersJSON)); err != nil {
		cleanup()
		return err
	}
	if err := writeChunk([]byte(`,"conversations":`)); err != nil {
		cleanup()
		return err
	}
	if err := writeChunk(escapeHTMLScriptJSON(convsJSON)); err != nil {
		cleanup()
		return err
	}
	if err := writeChunk([]byte(`,"messages":[`)); err != nil {
		cleanup()
		return err
	}
	if msgStream != nil {
		if _, err := io.Copy(w, msgStream); err != nil {
			cleanup()
			return err
		}
	}
	if err := writeChunk([]byte(`]}`)); err != nil {
		cleanup()
		return err
	}
	if err := writeChunk(suffix); err != nil {
		cleanup()
		return err
	}
	if err := w.Flush(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
