package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"wememo/internal/session"
)

func TestIsDesktopGUIUnsupportedErr(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("GTK 4.6.2 is too old: MyGo needs GTK 4.14 or later"), true},
		{errors.New("dlopen libgtk-4.so.1: cannot open shared object file"), true},
		{errors.New("dlopen libwebkitgtk-6.0.so.4: not found"), true},
		{errors.New("mygo: cannot open display (is DISPLAY or WAYLAND_DISPLAY set?)"), true},
		{errors.New("some unrelated io error"), false},
	}
	for _, tc := range cases {
		if got := isDesktopGUIUnsupportedErr(tc.err); got != tc.want {
			t.Fatalf("isDesktopGUIUnsupportedErr(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestFallbackWebServerEndpointsAndTokenAuth(t *testing.T) {
	targetDir := t.TempDir()
	srv, err := newFallbackWebServer("GTK 4.6 is too old", session.HeadlessExportRequest{
		TargetDir: targetDir,
	})
	if err != nil {
		t.Fatalf("newFallbackWebServer: %v", err)
	}
	h := srv.handler()

	// 1. Missing token must be rejected on / and /api/status.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET / without token = %d, want 403", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET /api/status without token = %d, want 403", rec.Code)
	}

	// 2. Valid query token exchanges for an HttpOnly SameSite=Strict cookie and redirects to /.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?token="+srv.token, nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("GET /?token= expected 303 -> /, got code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != fallbackTokenCookie || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly SameSite=Strict token cookie, got %+v", cookies)
	}

	// 2b. Following redirect with cookie serves HTML guide.
	reqRoot := httptest.NewRequest(http.MethodGet, "/", nil)
	reqRoot.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqRoot)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "viewer.html") {
		t.Fatalf("GET / with cookie failed: code=%d", rec.Code)
	}

	// 2c. /api/open-dir and /api/open-viewer reject .app bundle paths and unvalidated directories.
	badReq := httptest.NewRequest(http.MethodPost, "/api/open-dir", strings.NewReader(`{"dir":"/Applications/Calculator.app"}`))
	badReq.Header.Set("X-WeMemo-Token", srv.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, badReq)
	var badResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &badResp); err != nil || badResp["ok"] != false {
		t.Fatalf("expected /api/open-dir to reject .app path, got %s", rec.Body.String())
	}

	otherDir := t.TempDir()
	unvalReq := httptest.NewRequest(http.MethodPost, "/api/open-dir", strings.NewReader(`{"dir":`+strconv.Quote(otherDir)+`}`))
	unvalReq.Header.Set("X-WeMemo-Token", srv.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, unvalReq)
	badResp = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &badResp); err != nil || badResp["ok"] != false {
		t.Fatalf("expected /api/open-dir to reject unvalidated dir, got %s", rec.Body.String())
	}

	// 2d. Unexported initialTarget without manifest.json must be rejected; once manifest + regular viewer.html exist it is allowed.
	if _, err := srv.exporter.ValidateExportDir(targetDir); err == nil {
		t.Fatal("expected ValidateExportDir to reject unexported initialTarget without manifest.json")
	}
	if err := os.WriteFile(filepath.Join(targetDir, "manifest.json"), []byte(`{"schema":"wememo.open_export.v1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.exporter.ValidateExportViewer(targetDir); err == nil {
		t.Fatal("expected ValidateExportViewer to fail when viewer.html does not exist")
	}
	viewerFile := filepath.Join(targetDir, "viewer.html")
	if err := os.WriteFile(viewerFile, []byte("<!doctype html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	gotViewer, err := srv.exporter.ValidateExportViewer(targetDir)
	if err != nil || !strings.HasSuffix(gotViewer, "viewer.html") {
		t.Fatalf("ValidateExportViewer valid dir failed: got=%q err=%v", gotViewer, err)
	}

	// 2e. Symlink viewer.html must be rejected even inside a valid export directory.
	linkDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(linkDir, "manifest.json"), []byte(`{"schema":"wememo.open_export.v1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(viewerFile, filepath.Join(linkDir, "viewer.html")); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.exporter.ValidateExportViewer(linkDir); err == nil {
		t.Fatal("expected ValidateExportViewer to reject symlink viewer.html")
	}

	// 3. /icon.png serves embedded PNG icon.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/icon.png", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Body.Len() < 100 {
		t.Fatalf("GET /icon.png failed: code=%d ct=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	// 4. /api/status with header token returns JSON including fallbackReason & --export-html command.
	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req.Header.Set("X-WeMemo-Token", srv.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/status = %d, want 200", rec.Code)
	}
	var st fallbackStatusResp
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("unmarshal /api/status: %v", err)
	}
	if st.AppName != "企微拾光" || st.AppNameEn != "WeMemo" || st.FallbackReason != "GTK 4.6 is too old" || !strings.Contains(st.SudoExportCmd, "--export-html") {
		t.Fatalf("unexpected /api/status payload: %+v", st)
	}

	// 5. /api/shutdown closes shutdownCh cleanly.
	req = httptest.NewRequest(http.MethodPost, "/api/shutdown", nil)
	req.Header.Set("X-WeMemo-Token", srv.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/shutdown = %d, want 200", rec.Code)
	}
	select {
	case <-srv.shutdownCh:
	case <-time.After(1 * time.Second):
		t.Fatal("expected shutdownCh to close after POST /api/shutdown")
	}
}
