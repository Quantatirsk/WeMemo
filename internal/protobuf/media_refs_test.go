package protobuf

import "testing"

func TestExtractMediaRefs(t *testing.T) {
	if refs := ExtractMediaRefs(MsgImage, nil); len(refs) != 0 {
		t.Fatalf("expected empty refs for nil message, got %d", len(refs))
	}

	topImg := &MediaMeta{MD5: "aaa111"}
	mixedImg := &MediaMeta{MD5: "bbb222"}
	mixedFile := &MediaMeta{MD5: "ccc333"}
	nestedImg := &MediaMeta{MD5: "ddd444"}

	// Top-level media
	refs := ExtractMediaRefs(MsgImage, &DecodedMessage{
		Kind:  "图片",
		Media: topImg,
	})
	if len(refs) != 1 || !refs[0].IsTopLevel || refs[0].ContentType != MsgImage || refs[0].Meta != topImg {
		t.Fatalf("unexpected top-level refs: %+v", refs)
	}

	// Mixed items + nested forward
	dec := &DecodedMessage{
		ContentType: MsgGraphicMixed,
		MixedItems: []MixedSegment{
			{Type: "text", Text: "hello"},
			{Type: "image", Media: mixedImg},
			{Type: "file", Media: mixedFile},
		},
		Forward: &ForwardMeta{
			Items: []ForwardItem{
				{
					Message: &DecodedMessage{
						ContentType: MsgImage,
						Kind:        "图片",
						Media:       nestedImg,
					},
				},
			},
		},
	}
	refs = ExtractMediaRefs(MsgGraphicMixed, dec)
	if len(refs) != 3 {
		t.Fatalf("expected 3 refs (2 mixed + 1 forward), got %d: %+v", len(refs), refs)
	}
	if !refs[0].IsTopLevel || refs[0].ContentType != MsgImage || refs[0].Kind != "图片" || refs[0].Meta != mixedImg {
		t.Fatalf("unexpected ref[0]: %+v", refs[0])
	}
	if !refs[1].IsTopLevel || refs[1].ContentType != MsgFile || refs[1].Kind != "文件" || refs[1].Meta != mixedFile {
		t.Fatalf("unexpected ref[1]: %+v", refs[1])
	}
	if refs[2].IsTopLevel || refs[2].ContentType != MsgImage || refs[2].Meta != nestedImg {
		t.Fatalf("unexpected ref[2]: %+v", refs[2])
	}
}

func TestDecodeAppInfoKey(t *testing.T) {
	if got := DecodeAppInfoKey(nil); got != "" {
		t.Fatalf("expected empty for nil, got %q", got)
	}
	if got := DecodeAppInfoKey([]byte("app_key_123")); got != "app_key_123" {
		t.Fatalf("expected ascii key, got %q", got)
	}
	if got := DecodeAppInfoKey([]byte("中文Key\u200b")); got != "中文Key" {
		t.Fatalf("expected stripped utf-8 key, got %q", got)
	}
	// Pure invisible bytes fall back to base64
	if got := DecodeAppInfoKey([]byte{0xef, 0xbb, 0xbf}); got == "" {
		t.Fatalf("expected non-empty base64 fallback")
	}
}
