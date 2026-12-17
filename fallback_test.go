package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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
	srv, err := newFallbackWebServer("GTK 4.6 is too old", session.ExportRequest{
		TargetDir: t.TempDir(),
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

	// 2. Valid token serves HTML guide.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?token="+srv.token, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "企微拾光") {
		t.Fatalf("GET / with token failed: code=%d", rec.Code)
	}

	// 3. /icon.png serves embedded PNG icon.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/icon.png", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Body.Len() < 100 {
		t.Fatalf("GET /icon.png failed: code=%d ct=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	// 4. /api/status with header token returns JSON including fallbackReason.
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
	if st.AppName != "企微拾光" || st.AppNameEn != "WeMemo" || st.FallbackReason != "GTK 4.6 is too old" {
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
