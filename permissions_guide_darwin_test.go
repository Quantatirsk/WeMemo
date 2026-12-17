//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ebitengine/purego/objc"
)

func TestFDANativeFileURLPasteboardAndDraggingItem(t *testing.T) {
	if err := fdaLoadCore(); err != nil {
		t.Fatalf("fdaLoadCore: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "企微拾光.app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	fdaWithPool(func() {
		u := fdaNativeFileURL(dir)
		if u == 0 {
			t.Fatal("fdaNativeFileURL returned nil NSURL")
		}
		abs := fdaGoString(u.Send(fdaSel("absoluteString")))
		if !strings.HasPrefix(abs, "file:///") || !strings.HasSuffix(abs, "/") {
			t.Fatalf("unexpected NSURL absoluteString: %q", abs)
		}

		pb := fdaClass("NSPasteboard").Send(fdaSel("pasteboardWithUniqueName"))
		arr := fdaClass("NSArray").Send(fdaSel("arrayWithObject:"), u)
		ok := objc.Send[bool](pb, fdaSel("writeObjects:"), arr)
		if !ok {
			t.Fatal("NSPasteboard writeObjects failed for native NSURL")
		}
		types := pb.Send(fdaSel("types"))
		n := fdaSendUint(types, fdaSel("count"))
		hasFileURL := false
		for i := range n {
			typ := fdaGoString(types.Send(fdaSel("objectAtIndex:"), i))
			if typ == "public.file-url" {
				hasFileURL = true
			}
			if typ == "com.apple.pasteboard.promised-file-url" {
				t.Fatalf("unexpected promised-file-url pasteboard type")
			}
		}
		if !hasFileURL {
			t.Fatal("expected public.file-url pasteboard type")
		}

		item := fdaClass("NSDraggingItem").Send(fdaSel("alloc")).Send(fdaSel("initWithPasteboardWriter:"), u)
		if item == 0 {
			t.Fatal("NSDraggingItem initWithPasteboardWriter returned nil")
		}
		item.Send(fdaSel("release"))
	})
}

func TestFDAChinesePanelCopyAndSettingsURLs(t *testing.T) {
	joinRuns := func(runs []fdaTextRun) string {
		var b strings.Builder
		for _, r := range runs {
			b.WriteString(r.text)
		}
		return b.String()
	}

	v27 := joinRuns(fdaPanelTextRuns("企微拾光", 27))
	if !strings.Contains(v27, "完全磁盘访问权限") || !strings.Contains(v27, "访达选框") || !strings.Contains(v27, "+") {
		t.Fatalf("macOS 27 Chinese guide text missing '+' Finder sheet instructions: %q", v27)
	}
	if hint := fdaDragHintText(27); !strings.Contains(hint, "+") {
		t.Fatalf("unexpected macOS 27 drag hint: %q", hint)
	}

	v15 := joinRuns(fdaPanelTextRuns("企微拾光", 15))
	if !strings.Contains(v15, "企微拾光") || !strings.Contains(v15, "完全磁盘访问权限") {
		t.Fatalf("macOS 15 Chinese guide text invalid: %q", v15)
	}

	primary, fallback := fdaSettingsURLs(27)
	if !strings.Contains(primary, "com.apple.settings.PrivacySecurity.extension?Privacy_AllFiles") {
		t.Fatalf("unexpected primary URL: %q", primary)
	}
	if !strings.Contains(fallback, "com.apple.preference.security?Privacy_AllFiles") {
		t.Fatalf("unexpected fallback URL: %q", fallback)
	}
}
