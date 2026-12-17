package media

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

const (
	tokenPrefix        = "tok_"
	maxRemoteAvatarLen = 2 << 20 // 2 MiB
	remoteFailTTL      = 2 * time.Minute
	maxRemoteURLs      = 200_000
	maxRemoteFailMap   = 50_000
	maxZipEntries      = 5000
)

type avatarFlight struct {
	done chan struct{}
	data []byte
	mime string
	err  error
}

// MediaServer is a loopback HTTP/1.1 file server providing zero-copy Range-capable
// media and avatar delivery strictly confined to the WeCom container, plus a
// persistent disk-backed remote avatar proxy.
type MediaServer struct {
	resolver    *Resolver
	ln          net.Listener
	srv         *http.Server
	baseURL     string
	routePrefix string
	secret      [32]byte
	ctx         context.Context
	cancel      context.CancelFunc

	mu          sync.RWMutex
	tokenToPath map[string]string
	pathToToken map[string]string

	avatarCacheDir   string
	offlineMode      bool
	offlineAvatarDir string
	remoteMu         sync.RWMutex
	remoteURLs       map[string]string
	remoteFail       map[string]time.Time
	inflightMu       sync.Mutex
	inflight         map[string]*avatarFlight
	fetchSem         chan struct{}
	httpClient       *http.Client

	videoMu       sync.RWMutex
	videoCacheDir string
	videoFlightMu sync.Mutex
	videoFlights  map[string]*videoFlight
	videoSem      chan struct{}
}

func isDisallowedRemoteIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	if addr.Is4() {
		b := addr.As4()
		// 0.0.0.0/8 ("this network"), 100.64.0.0/10 (CGNAT/shared), 255.255.255.255 (broadcast).
		if b[0] == 0 || (b[0] == 100 && (b[1]&0xc0) == 64) || (b[0] == 255 && b[1] == 255 && b[2] == 255 && b[3] == 255) {
			return true
		}
	}
	return false
}

func validateRemoteAvatarURL(u *url.URL) error {
	if u == nil {
		return errors.New("missing remote avatar URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("blocked remote avatar scheme %q", u.Scheme)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return errors.New("missing remote avatar host")
	}
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") {
		return fmt.Errorf("blocked remote avatar host %q", host)
	}
	if ip := net.ParseIP(host); ip != nil && isDisallowedRemoteIP(ip) {
		return fmt.Errorf("blocked remote avatar IP %s", ip.String())
	}
	return nil
}

type cachedDNSAddrs struct {
	addrs     []net.IPAddr
	expiresAt time.Time
}

const remoteDNSCacheTTL = 60 * time.Second

var (
	remoteDNSMu    sync.RWMutex
	remoteDNSCache = make(map[string]cachedDNSAddrs)
)

func lookupSafeRemoteIPs(ctx context.Context, host string) ([]net.IPAddr, error) {
	now := time.Now()
	remoteDNSMu.RLock()
	cached, ok := remoteDNSCache[host]
	remoteDNSMu.RUnlock()
	if ok && now.Before(cached.expiresAt) && len(cached.addrs) > 0 {
		return cached.addrs, nil
	}

	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no IP addresses for host %q", host)
	}
	allowed := make([]net.IPAddr, 0, len(ips))
	for _, ipAddr := range ips {
		if isDisallowedRemoteIP(ipAddr.IP) {
			return nil, fmt.Errorf("blocked remote avatar IP %s for host %q", ipAddr.IP.String(), host)
		}
		allowed = append(allowed, ipAddr)
	}

	remoteDNSMu.Lock()
	if len(remoteDNSCache) >= 256 {
		clear(remoteDNSCache)
	}
	remoteDNSCache[host] = cachedDNSAddrs{
		addrs:     allowed,
		expiresAt: now.Add(remoteDNSCacheTTL),
	}
	remoteDNSMu.Unlock()
	return allowed, nil
}

func safeRemoteDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{
		Timeout:   3 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			h, _, serr := net.SplitHostPort(address)
			if serr != nil {
				return serr
			}
			ip := net.ParseIP(h)
			if ip == nil || isDisallowedRemoteIP(ip) {
				return fmt.Errorf("blocked remote avatar IP %q", h)
			}
			return nil
		},
	}
	if ip := net.ParseIP(host); ip != nil {
		if isDisallowedRemoteIP(ip) {
			return nil, fmt.Errorf("blocked remote avatar IP %s", ip.String())
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	allowed, err := lookupSafeRemoteIPs(ctx, host)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, ipAddr := range allowed {
		ipStr := ipAddr.IP.String()
		if ipAddr.Zone != "" {
			ipStr += "%" + ipAddr.Zone
		}
		conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ipStr, port))
		if derr == nil {
			return conn, nil
		}
		lastErr = derr
	}
	return nil, lastErr
}

func defaultAvatarHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return errors.New("too many redirects")
			}
			return validateRemoteAvatarURL(req.URL)
		},
		Transport: &http.Transport{
			Proxy: func(req *http.Request) (*url.URL, error) {
				if err := validateRemoteAvatarURL(req.URL); err != nil {
					return nil, err
				}
				return http.ProxyFromEnvironment(req)
			},
			DialContext:           safeRemoteDialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          64,
			MaxIdleConnsPerHost:   48,
			MaxConnsPerHost:       48,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   3 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
	}
}

// NewMediaServer starts a loopback HTTP/1.1 server bound to 127.0.0.1:0.
func NewMediaServer(resolver *Resolver) (*MediaServer, error) {
	if resolver == nil {
		return nil, errors.New("resolver is required")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen loopback media server: %w", err)
	}
	var prefixBytes [16]byte
	if _, err := rand.Read(prefixBytes[:]); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("init media server route prefix: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &MediaServer{
		resolver:     resolver,
		ln:           ln,
		baseURL:      "http://" + ln.Addr().String(),
		routePrefix:  "/" + hex.EncodeToString(prefixBytes[:]),
		ctx:          ctx,
		cancel:       cancel,
		tokenToPath:  make(map[string]string),
		pathToToken:  make(map[string]string),
		remoteURLs:   make(map[string]string),
		remoteFail:   make(map[string]time.Time),
		inflight:     make(map[string]*avatarFlight),
		fetchSem:     make(chan struct{}, 40),
		httpClient:   defaultAvatarHTTPClient(),
		videoFlights: make(map[string]*videoFlight),
		videoSem:     make(chan struct{}, 2),
	}
	if _, err := rand.Read(s.secret[:]); err != nil {
		cancel()
		_ = ln.Close()
		return nil, fmt.Errorf("init media server secret: %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc(s.routePrefix+"/media", s.handleMedia)
	mux.HandleFunc(s.routePrefix+"/avatar", s.handleAvatar)
	mux.HandleFunc(s.routePrefix+"/remote-avatar", s.handleRemoteAvatar)

	s.srv = &http.Server{
		Handler:           s.withCORS(mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		_ = s.srv.Serve(ln)
	}()
	return s, nil
}

// SetAvatarCacheDir configures the local disk directory for persistent remote avatar caching.
func (s *MediaServer) SetAvatarCacheDir(dir string) {
	s.remoteMu.Lock()
	s.avatarCacheDir = cleanAbs(dir)
	s.remoteMu.Unlock()
}

// SetOfflineMode toggles air-gapped offline avatar delivery. When enabled, /remote-avatar
// resolves strictly from the active offline bundle (Resolver.ResolveOfflineAvatar or offlineAvatarDir)
// with zero upstream HTTP requests.
func (s *MediaServer) SetOfflineMode(enabled bool, offlineAvatarDir string) {
	nextDir := ""
	if enabled {
		nextDir = cleanAbs(offlineAvatarDir)
	}
	s.remoteMu.Lock()
	changed := s.offlineMode != enabled || (enabled && s.offlineAvatarDir != nextDir)
	s.offlineMode = enabled
	s.offlineAvatarDir = nextDir
	s.remoteMu.Unlock()

	if changed {
		s.mu.Lock()
		clear(s.tokenToPath)
		clear(s.pathToToken)
		s.mu.Unlock()
	}
}

func (s *MediaServer) resolveOfflineAvatarPath(key string) string {
	if !isSafeAvatarKey(key) {
		return ""
	}
	if s.resolver != nil {
		if p := s.resolver.ResolveOfflineAvatar(key); p != "" {
			return p
		}
	}
	s.remoteMu.RLock()
	dir := s.offlineAvatarDir
	s.remoteMu.RUnlock()
	if dir != "" {
		realDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return ""
		}
		realDir = filepath.Clean(realDir)
		for _, ext := range []string{".img", ".png"} {
			p := filepath.Join(dir, key+ext)
			realPath, err := filepath.EvalSymlinks(p)
			if err != nil {
				continue
			}
			realPath = filepath.Clean(realPath)
			if !isWithinDir(realDir, realPath) {
				continue
			}
			if st, err := os.Stat(realPath); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
				return realPath
			}
		}
	}
	return ""
}

// OfflineAvatarURL returns the local /remote-avatar URL for key if the avatar exists in
// the active offline bundle, or "" when absent so callers avoid broken image requests.
func (s *MediaServer) OfflineAvatarURL(key string) string {
	if !isSafeAvatarKey(key) {
		return ""
	}
	if s.resolveOfflineAvatarPath(key) == "" {
		return ""
	}
	return s.baseURL + s.routePrefix + "/remote-avatar?k=" + url.QueryEscape(key)
}

// SetHTTPClient overrides the HTTP client used by the remote avatar proxy (primarily for testing).
func (s *MediaServer) SetHTTPClient(c *http.Client) {
	if c == nil {
		return
	}
	s.remoteMu.Lock()
	s.httpClient = c
	s.remoteMu.Unlock()
}

// BaseURL returns the loopback server origin (e.g. "http://127.0.0.1:54321").
func (s *MediaServer) BaseURL() string {
	return s.baseURL
}

// Close gracefully shuts down the loopback media server.
func (s *MediaServer) Close() error {
	if s.cancel != nil {
		s.cancel()
	}
	s.remoteMu.RLock()
	hc := s.httpClient
	s.remoteMu.RUnlock()
	if hc != nil {
		hc.CloseIdleConnections()
	}
	s.srv.SetKeepAlivesEnabled(false)
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	if err := s.srv.Shutdown(ctx); err != nil {
		return s.srv.Close()
	}
	return nil
}

// RegisterPath validates absPath inside ContainerRoot and returns an opaque session token.
func (s *MediaServer) RegisterPath(absPath string) (string, error) {
	valid, err := s.resolver.ValidateAllowedPath(absPath)
	if err != nil {
		return "", err
	}

	s.mu.RLock()
	if tok, ok := s.pathToToken[valid]; ok {
		s.mu.RUnlock()
		return tok, nil
	}
	s.mu.RUnlock()

	mac := hmac.New(sha256.New, s.secret[:])
	_, _ = mac.Write([]byte(valid))
	tok := tokenPrefix + hex.EncodeToString(mac.Sum(nil)[:16])

	s.mu.Lock()
	if len(s.tokenToPath) > 200_000 {
		clear(s.tokenToPath)
		clear(s.pathToToken)
	}
	s.tokenToPath[tok] = valid
	s.pathToToken[valid] = tok
	s.mu.Unlock()
	return tok, nil
}

// MediaTokenURL returns a /<prefix>/media?p=<opaque-token> URL for a validated path inside ContainerRoot.
func (s *MediaServer) MediaTokenURL(absPath string) (string, error) {
	tok, err := s.RegisterPath(absPath)
	if err != nil {
		return "", err
	}
	return s.baseURL + s.routePrefix + "/media?p=" + url.QueryEscape(tok), nil
}

// AvatarURL returns an /<prefix>/avatar?file=<basename> URL for a validated file inside <CacheDir>/temp/.
func (s *MediaServer) AvatarURL(absPath string) (string, error) {
	base := filepath.Base(absPath)
	valid, err := s.resolver.ValidateTempAvatarFile(base)
	if err != nil {
		return "", err
	}
	// Ensure caller actually pointed to this temp avatar file.
	expected, err := s.resolver.ValidateAllowedPath(absPath)
	if err != nil || expected != valid {
		return "", ErrPathOutsideRoot
	}
	return s.baseURL + s.routePrefix + "/avatar?file=" + url.QueryEscape(base), nil
}

func isSafeAvatarKey(k string) bool {
	if len(k) == 0 || len(k) > 64 {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// RegisterRemoteAvatar validates key and rawURL, normalizes the URL via NormalizeAvatarURL,
// registers it for local proxying + persistent disk caching, and returns the loopback URL.
// When offline mode is enabled, no remote URL is registered and the local URL is returned only
// if the avatar exists inside the offline bundle.
func (s *MediaServer) RegisterRemoteAvatar(key, rawURL string) string {
	if !isSafeAvatarKey(key) {
		return ""
	}
	s.remoteMu.RLock()
	offline := s.offlineMode
	s.remoteMu.RUnlock()
	if offline {
		return s.OfflineAvatarURL(key)
	}
	norm := parseRemoteAvatarURL(rawURL)
	if norm == "" {
		return ""
	}

	var staleCachePath string
	s.remoteMu.Lock()
	if prev, ok := s.remoteURLs[key]; !ok {
		if len(s.remoteURLs) >= maxRemoteURLs {
			clear(s.remoteURLs)
		}
		s.remoteURLs[key] = norm
	} else if prev != norm {
		s.remoteURLs[key] = norm
		delete(s.remoteFail, key)
		if s.avatarCacheDir != "" {
			staleCachePath = filepath.Join(s.avatarCacheDir, key+".img")
		}
	}
	s.remoteMu.Unlock()
	if staleCachePath != "" {
		_ = os.Remove(staleCachePath)
	}

	return s.baseURL + s.routePrefix + "/remote-avatar?k=" + url.QueryEscape(key)
}

func isValidPort(s string) bool {
	if len(s) == 0 || len(s) > 5 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isAllowedOrigin(origin string) bool {
	switch origin {
	case "mygo://localhost",
		"http://mygo.localhost",
		"http://localhost:5179",
		"http://127.0.0.1:5179":
		return true
	}
	if os.Getenv("MYGO_DEV") != "" {
		if port, ok := strings.CutPrefix(origin, "http://localhost:"); ok {
			return isValidPort(port)
		}
		if port, ok := strings.CutPrefix(origin, "http://127.0.0.1:"); ok {
			return isValidPort(port)
		}
	}
	return false
}

func refererOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func (s *MediaServer) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		allowOrigin := "mygo://localhost"
		if origin != "" {
			if !isAllowedOrigin(origin) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			allowOrigin = origin
		}
		// Reject requests carrying an untrusted Referer origin (e.g. cross-site <img>/<video> from an external page).
		// Note: Do NOT blindly reject Sec-Fetch-Site: cross-site because mygo://localhost, http://mygo.localhost,
		// and http://localhost:5179 -> http://127.0.0.1:<port> are all legitimately cross-site in WebKit/Chromium;
		// the 128-bit random routePrefix + strict Origin/Referer checks guard against cross-site access.
		if refOrig := refererOrigin(r.Header.Get("Referer")); refOrig != "" && !isAllowedOrigin(refOrig) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", allowOrigin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Range, Content-Type")
		w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *MediaServer) handleMedia(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("p")
	if raw == "" {
		http.Error(w, "missing parameter p", http.StatusBadRequest)
		return
	}
	if !strings.HasPrefix(raw, tokenPrefix) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	s.mu.RLock()
	mapped, ok := s.tokenToPath[raw]
	s.mu.RUnlock()
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	target, err := s.resolver.ValidateAllowedPath(mapped)
	if err != nil {
		writePathError(w, err)
		return
	}
	if r.URL.Query().Get("compat") == "1" {
		s.handleMediaCompat(w, r, target)
		return
	}
	serveSniffedFile(w, r, target, "private, max-age=3600")
}

func (s *MediaServer) handleAvatar(w http.ResponseWriter, r *http.Request) {
	fileParam := r.URL.Query().Get("file")
	if fileParam == "" {
		http.Error(w, "missing parameter file", http.StatusBadRequest)
		return
	}
	target, err := s.resolver.ValidateTempAvatarFile(fileParam)
	if err != nil {
		writePathError(w, err)
		return
	}
	serveSniffedFile(w, r, target, "public, max-age=86400")
}

func (s *MediaServer) handleRemoteAvatar(w http.ResponseWriter, r *http.Request) {
	k := r.URL.Query().Get("k")
	if !isSafeAvatarKey(k) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	s.remoteMu.RLock()
	offline := s.offlineMode
	cacheDir := s.avatarCacheDir
	normURL, hasURL := s.remoteURLs[k]
	failAt, hasFail := s.remoteFail[k]
	client := s.httpClient
	s.remoteMu.RUnlock()

	if offline {
		if p := s.resolveOfflineAvatarPath(k); p != "" {
			serveSniffedFile(w, r, p, "public, max-age=86400")
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	// Step 1: Instant disk cache hit (works offline after first fetch).
	if cacheDir != "" {
		cachePath := filepath.Join(cacheDir, k+".img")
		if st, err := os.Stat(cachePath); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			serveSniffedFile(w, r, cachePath, "public, max-age=86400")
			return
		}
	}

	// Step 2: Registered URL lookup + short negative cache.
	if !hasURL || normURL == "" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if hasFail && time.Since(failAt) < remoteFailTTL {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	// Step 3: Per-key singleflight deduplication + bounded semaphore fetch.
	s.inflightMu.Lock()
	fl, joined := s.inflight[k]
	if !joined {
		fl = &avatarFlight{done: make(chan struct{})}
		s.inflight[k] = fl
	}
	s.inflightMu.Unlock()

	if !joined {
		go s.runAvatarFlight(r.Context(), k, normURL, cacheDir, client, fl)
	}

	select {
	case <-fl.done:
	case <-r.Context().Done():
		return
	case <-s.ctx.Done():
		return
	}

	if fl.err != nil || len(fl.data) == 0 {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", fl.mime)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeContent(w, r, k+".img", time.Time{}, bytes.NewReader(fl.data))
}

func parseRemoteAvatarURL(rawURL string) string {
	norm := NormalizeAvatarURL(rawURL)
	if norm == "" {
		return ""
	}
	parsed, err := url.Parse(norm)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	return norm
}

// FetchRemoteAvatar fetches a remote avatar directly in-process (reusing disk cache,
// per-key singleflight deduplication, and bounded fetch concurrency) without loopback HTTP.
func (s *MediaServer) FetchRemoteAvatar(ctx context.Context, key, rawURL string) ([]byte, string, bool) {
	if s == nil || !isSafeAvatarKey(key) {
		return nil, "", false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, "", false
	}
	normURL := parseRemoteAvatarURL(rawURL)
	if normURL == "" {
		return nil, "", false
	}

	s.remoteMu.Lock()
	offline := s.offlineMode
	cacheDir := s.avatarCacheDir
	failAt, hasFail := s.remoteFail[key]
	client := s.httpClient
	if !offline {
		s.remoteURLs[key] = normURL
	}
	s.remoteMu.Unlock()

	if offline {
		return nil, "", false
	}
	if cacheDir != "" {
		cachePath := filepath.Join(cacheDir, key+".img")
		if st, err := os.Stat(cachePath); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			return nil, cachePath, true
		}
	}
	if hasFail && time.Since(failAt) < remoteFailTTL {
		return nil, "", false
	}

	s.inflightMu.Lock()
	fl, joined := s.inflight[key]
	if !joined {
		fl = &avatarFlight{done: make(chan struct{})}
		s.inflight[key] = fl
	}
	s.inflightMu.Unlock()

	if !joined {
		go s.runAvatarFlight(ctx, key, normURL, cacheDir, client, fl)
	}

	select {
	case <-fl.done:
	case <-ctx.Done():
		return nil, "", false
	case <-s.ctx.Done():
		return nil, "", false
	}

	if fl.err != nil || len(fl.data) == 0 {
		return nil, "", false
	}
	cachePath := ""
	if cacheDir != "" {
		p := filepath.Join(cacheDir, key+".img")
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			cachePath = p
		}
	}
	return fl.data, cachePath, true
}

func (s *MediaServer) runAvatarFlight(reqCtx context.Context, k, normURL, cacheDir string, client *http.Client, fl *avatarFlight) {
	defer func() {
		s.inflightMu.Lock()
		delete(s.inflight, k)
		s.inflightMu.Unlock()
		close(fl.done)
	}()

	// Re-check disk cache in case another flight completed just before we entered inflight.
	if cacheDir != "" {
		cachePath := filepath.Join(cacheDir, k+".img")
		if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 && len(data) <= maxRemoteAvatarLen {
			if mt := SniffBytesMime(data, ""); strings.HasPrefix(mt, "image/") {
				fl.data = data
				fl.mime = mt
				return
			}
		}
	}

	select {
	case s.fetchSem <- struct{}{}:
		defer func() { <-s.fetchSem }()
	case <-reqCtx.Done():
		fl.err = reqCtx.Err()
		return
	case <-s.ctx.Done():
		fl.err = s.ctx.Err()
		return
	}

	s.remoteMu.RLock()
	offlineNow := s.offlineMode
	s.remoteMu.RUnlock()
	if offlineNow {
		fl.err = errors.New("offline mode enabled")
		return
	}

	if client == nil {
		client = defaultAvatarHTTPClient()
	}

	timeout := 8 * time.Second
	if reqCtx != nil {
		if dl, ok := reqCtx.Deadline(); ok {
			if rem := time.Until(dl); rem <= 0 {
				fl.err = context.DeadlineExceeded
				return
			} else if rem < timeout {
				timeout = rem
			}
		}
	}
	fetchCtx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()

	data, mimeType, retryable, err := fetchRemoteAvatarBytes(fetchCtx, client, normURL)
	if err != nil && retryable && strings.HasSuffix(normURL, "/100") && fetchCtx.Err() == nil {
		fallbackURL := strings.TrimSuffix(normURL, "/100") + "/0"
		data, mimeType, _, err = fetchRemoteAvatarBytes(fetchCtx, client, fallbackURL)
	}
	if err != nil {
		if s.ctx.Err() == nil {
			s.remoteMu.Lock()
			if len(s.remoteFail) >= maxRemoteFailMap {
				clear(s.remoteFail)
			}
			s.remoteFail[k] = time.Now()
			s.remoteMu.Unlock()
		}
		fl.err = err
		return
	}

	if cacheDir != "" {
		_ = writeAvatarCacheAtomic(cacheDir, k, data)
	}

	s.remoteMu.Lock()
	delete(s.remoteFail, k)
	s.remoteMu.Unlock()

	fl.data = data
	fl.mime = mimeType
}

func fetchRemoteAvatarBytes(ctx context.Context, client *http.Client, targetURL string) (data []byte, mimeType string, retryable bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, "", true, fmt.Errorf("remote avatar status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteAvatarLen+1))
	if err != nil {
		return nil, "", false, err
	}
	if len(body) == 0 || len(body) > maxRemoteAvatarLen {
		return nil, "", true, errors.New("remote avatar invalid length")
	}

	mt := SniffBytesMime(body, "")
	if !strings.HasPrefix(mt, "image/") {
		return nil, "", true, fmt.Errorf("remote avatar non-image mime %q", mt)
	}
	return body, mt, false, nil
}

func writeAvatarCacheAtomic(cacheDir, key string, data []byte) error {
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(cacheDir, ".tmp-"+key+"-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	dst := filepath.Join(cacheDir, key+".img")
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

func writePathError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrPathOutsideRoot):
		http.Error(w, "forbidden", http.StatusForbidden)
	case errors.Is(err, ErrInvalidPath):
		http.Error(w, "bad request", http.StatusBadRequest)
	case errors.Is(err, ErrIsDirectory), errors.Is(err, ErrNotRegular):
		http.Error(w, "forbidden", http.StatusForbidden)
	case os.IsNotExist(err):
		http.Error(w, "not found", http.StatusNotFound)
	default:
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func serveSniffedFile(w http.ResponseWriter, r *http.Request, absPath string, cacheControl string) {
	// Stat before open so FIFOs / device nodes never block on os.Open.
	preSt, err := os.Stat(absPath)
	if err != nil {
		writePathError(w, err)
		return
	}
	if !preSt.Mode().IsRegular() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	f, err := os.Open(absPath)
	if err != nil {
		writePathError(w, err)
		return
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	var head [512]byte
	n, _ := f.Read(head[:])
	if _, err := f.Seek(0, 0); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	mimeType := SniffBytesMime(head[:n], ext)
	baseMime := strings.ToLower(strings.TrimSpace(strings.SplitN(mimeType, ";", 2)[0]))
	switch {
	case baseMime == "text/html",
		baseMime == "application/xhtml+xml",
		baseMime == "image/svg+xml",
		ext == ".html",
		ext == ".htm",
		ext == ".svg":
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.Header().Set("Content-Disposition", "attachment")
	}

	w.Header().Set("Content-Type", mimeType)
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	// http.ServeContent handles Accept-Ranges, Range (206 Partial Content),
	// If-Modified-Since, Content-Length, and HEAD automatically.
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}

// ZipEntry represents one item in a ZIP archive's Central Directory.
type ZipEntry struct {
	Name           string `json:"name"`
	Size           uint64 `json:"size"`
	CompressedSize uint64 `json:"compressedSize,omitempty"`
	IsDir          bool   `json:"isDir"`
	ModTime        int64  `json:"modTime,omitempty"`
}

// ZipListing holds the Central Directory listing of a ZIP archive.
type ZipListing struct {
	Entries         []ZipEntry `json:"entries"`
	TotalFiles      int        `json:"totalFiles"`
	TotalSize       uint64     `json:"totalSize"`
	HiddenMetaCount int        `json:"hiddenMetaCount"`
}

// InspectZip reads a ZIP file's Central Directory directly from disk without
// decompressing any entry payload, decoding UTF-8, GB18030, and Big5 filenames
// and filtering macOS __MACOSX / ._* / .DS_Store metadata noise.
func InspectZip(absPath string) (ZipListing, error) {
	zr, err := zip.OpenReader(absPath)
	if err != nil {
		return ZipListing{}, fmt.Errorf("read zip central directory: %w", err)
	}
	defer zr.Close()

	initCap := len(zr.File)
	if initCap > maxZipEntries {
		initCap = maxZipEntries
	}
	listing := ZipListing{Entries: make([]ZipEntry, 0, initCap)}
	for _, f := range zr.File {
		name := decodeZipEntryName(f)
		if isMacOSMetaZipEntry(name) {
			if !f.FileInfo().IsDir() && !strings.HasSuffix(name, "/") {
				listing.HiddenMetaCount++
			}
			continue
		}
		isDir := f.FileInfo().IsDir() || strings.HasSuffix(name, "/")
		if !isDir {
			listing.TotalFiles++
			listing.TotalSize += f.UncompressedSize64
		}
		if len(listing.Entries) < maxZipEntries {
			var modUnix int64
			if !f.Modified.IsZero() {
				modUnix = f.Modified.Unix()
			}
			listing.Entries = append(listing.Entries, ZipEntry{
				Name:           name,
				Size:           f.UncompressedSize64,
				CompressedSize: f.CompressedSize64,
				IsDir:          isDir,
				ModTime:        modUnix,
			})
		}
	}
	sort.Slice(listing.Entries, func(i, j int) bool {
		return listing.Entries[i].Name < listing.Entries[j].Name
	})
	return listing, nil
}

func decodeZipEntryName(f *zip.File) string {
	raw := []byte(f.Name)
	// Honor valid UTF-8 first — macOS Finder and some tools emit UTF-8 without ZIP bit 11.
	if !f.NonUTF8 || utf8.Valid(raw) {
		return normalizeZipPath(f.Name)
	}
	if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil && utf8.Valid(decoded) {
		s := string(decoded)
		if !strings.ContainsRune(s, utf8.RuneError) {
			return normalizeZipPath(s)
		}
	}
	if decoded, err := traditionalchinese.Big5.NewDecoder().Bytes(raw); err == nil && utf8.Valid(decoded) {
		s := string(decoded)
		if !strings.ContainsRune(s, utf8.RuneError) {
			return normalizeZipPath(s)
		}
	}
	return normalizeZipPath(f.Name)
}

func normalizeZipPath(name string) string {
	return strings.ReplaceAll(name, "\\", "/")
}

func isMacOSMetaZipEntry(name string) bool {
	norm := strings.TrimPrefix(normalizeZipPath(name), "./")
	if norm == "" {
		return true
	}
	parts := strings.Split(strings.TrimSuffix(norm, "/"), "/")
	for _, part := range parts {
		if part == "__MACOSX" || part == ".DS_Store" {
			return true
		}
	}
	last := parts[len(parts)-1]
	return strings.HasPrefix(last, "._")
}
