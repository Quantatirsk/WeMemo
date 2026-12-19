package protobuf

import "encoding/base64"

// MediaContentTypesSQL is the canonical comma-separated SQL IN-list of WeCom MESSAGE.content_type
// values that can carry media attachments, stickers, voice/video, mixed segments, or forwarded media.
const MediaContentTypesSQL = `4, 7, 8, 14, 15, 16, 17, 29, 48, 78, 101, 102, 123, 221`

// AttachableMediaContentTypesSQL is the canonical SQL IN-list of WeCom MESSAGE.content_type values
// that can carry direct downloadable media assets (images, files, voice, video, mixed, WeDrive).
const AttachableMediaContentTypesSQL = `7, 8, 14, 15, 16, 17, 48, 101, 102, 123, 221`

// DocumentContentTypesSQL is the canonical SQL IN-list of WeCom MESSAGE.content_type values
// that can carry readable document file attachments (file, local/external/cloud file, mixed graphic+file).
const DocumentContentTypesSQL = `8, 15, 102, 123, 221`

// ExtractedMediaRef represents a single media attachment discovered inside a decoded message,
// either at the top level (IsTopLevel=true) or nested inside a merged-forward record.
type ExtractedMediaRef struct {
	ContentType int
	Kind        string
	Meta        *MediaMeta
	IsTopLevel  bool
}

// MixedSegmentTypeAndKind normalizes content_type and Chinese kind label for a mixed-message segment.
func MixedSegmentTypeAndKind(seg MixedSegment) (int, string) {
	ct := seg.ContentType
	kind := ""
	switch seg.Type {
	case "image":
		if ct == 0 {
			ct = MsgImage
		}
		kind = "图片"
	case "file":
		if ct == 0 {
			ct = MsgFile
		}
		kind = "文件"
	}
	return ct, kind
}

// ExtractMediaRefs returns every media reference embedded in dec (top-level media or mixed segments,
// plus recursively nested merged-forward items up to depth 6).
func ExtractMediaRefs(ct int, dec *DecodedMessage) []ExtractedMediaRef {
	if dec == nil {
		return nil
	}
	var out []ExtractedMediaRef
	if len(dec.MixedItems) > 0 {
		for _, seg := range dec.MixedItems {
			if seg.Media == nil {
				continue
			}
			segCT, segKind := MixedSegmentTypeAndKind(seg)
			out = append(out, ExtractedMediaRef{
				ContentType: segCT,
				Kind:        segKind,
				Meta:        seg.Media,
				IsTopLevel:  true,
			})
		}
	} else if dec.Media != nil {
		topCT := ct
		if topCT == 0 {
			topCT = dec.ContentType
		}
		out = append(out, ExtractedMediaRef{
			ContentType: topCT,
			Kind:        dec.Kind,
			Meta:        dec.Media,
			IsTopLevel:  true,
		})
	}
	if dec.Forward != nil {
		collectForwardMediaRefs(dec.Forward, 0, &out)
	}
	return out
}

func collectForwardMediaRefs(fwd *ForwardMeta, depth int, out *[]ExtractedMediaRef) {
	if fwd == nil || depth > 6 {
		return
	}
	for _, item := range fwd.Items {
		if item.Message == nil {
			continue
		}
		m := item.Message
		if m.Media != nil {
			*out = append(*out, ExtractedMediaRef{
				ContentType: m.ContentType,
				Kind:        m.Kind,
				Meta:        m.Media,
				IsTopLevel:  false,
			})
		}
		for _, seg := range m.MixedItems {
			if seg.Media == nil {
				continue
			}
			segCT, segKind := MixedSegmentTypeAndKind(seg)
			*out = append(*out, ExtractedMediaRef{
				ContentType: segCT,
				Kind:        segKind,
				Meta:        seg.Media,
				IsTopLevel:  false,
			})
		}
		if m.Forward != nil {
			collectForwardMediaRefs(m.Forward, depth+1, out)
		}
	}
}

// DecodeAppInfoKey converts a raw MSG_APPINFO.appinfo blob into a stable lookup key.
func DecodeAppInfoKey(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	asciiPrintable := true
	for _, b := range raw {
		if b < 0x21 || b > 0x7e {
			asciiPrintable = false
			break
		}
	}
	if asciiPrintable {
		return string(raw)
	}
	if s := StripInvisibles(DecodeUTF8(raw)); s != "" {
		return s
	}
	return base64.StdEncoding.EncodeToString(raw)
}
