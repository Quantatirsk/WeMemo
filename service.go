package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"wememo/internal/engine"
	"wememo/internal/glimmer"
	"wememo/internal/kg"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/openexport"
	"wememo/internal/platform"
	"wememo/internal/session"
)

// Type aliases preserve the exact MyGo RPC & event schema while delegating all runtime state to internal/session.
type (
	LiveUpdatePayload = session.LiveUpdate
	AppStatus         = session.AppStatus
	RefreshResult     = session.RefreshResult
)

// JumpTarget identifies a conversation LID and optional message LID to focus in the main window.
type JumpTarget struct {
	ConvLID string `json:"convLid"`
	MsgLID  string `json:"msgLid"`
}

// Typed MyGo events broadcast from Go to all open desktop windows.
var (
	LiveUpdated        = mygo.NewEvent[LiveUpdatePayload]("live:updated")
	JumpRequested      = mygo.NewEvent[JumpTarget]("nav:jump")
	OpenExportProgress = mygo.NewEvent[openexport.OpenExportProgress]("openexport:progress")
	PermissionsChanged = mygo.NewEvent[MacPermissionsStatus]("permissions:changed")
	KGSyncProgress         = mygo.NewEvent[kg.SyncProgress]("kg:progress")
	KGLocalInstallProgress = mygo.NewEvent[kg.LocalAIInstallProgress]("kg:local-install")
	GlimmerEnriched        = mygo.NewEvent[glimmer.Archive]("glimmer:enriched")
)

type nativeServiceConfig struct {
	mirrorOpts        mirror.Options
	insightsCachePath string
	avatarCacheDir    string
	configPath        string
	disableWatch      bool
	watchInterval     time.Duration
	clientProbe       func() platform.ClientStatus
	openPathFn        func(string) error
	revealPathFn      func(string) error
}

// NativeService is the MyGo RPC and native-window adapter backed by session.Controller.
type NativeService struct {
	mu          sync.Mutex
	ctrl        *session.Controller
	mainWin     *mygo.Window
	guideCancel func()
	guideActive bool
}

func newNativeService(cfg nativeServiceConfig) *NativeService {
	ctrl := session.New(session.Options{
		MirrorOpts:         cfg.mirrorOpts,
		InsightsCachePath:  cfg.insightsCachePath,
		AvatarCacheDir:    cfg.avatarCacheDir,
		ConfigPath:        cfg.configPath,
		DisableWatch:      cfg.disableWatch,
		WatchInterval:      cfg.watchInterval,
		ClientProbe:        cfg.clientProbe,
		OpenPath:           cfg.openPathFn,
		RevealPath:         cfg.revealPathFn,
		OnLiveUpdate: func(payload session.LiveUpdate) {
			_ = LiveUpdated.Broadcast(payload)
		},
		OnOpenExportProgress: func(p openexport.OpenExportProgress) {
			_ = OpenExportProgress.Broadcast(p)
		},
		OnKGSyncProgress: func(p kg.SyncProgress) {
			_ = KGSyncProgress.Broadcast(p)
		},
		OnKGLocalInstallProgress: func(p kg.LocalAIInstallProgress) {
			_ = KGLocalInstallProgress.Broadcast(p)
		},
		OnGlimmerEnriched: func(arc glimmer.Archive) {
			_ = GlimmerEnriched.Broadcast(arc)
		},
	})
	return &NativeService{ctrl: ctrl}
}

func (s *NativeService) setMainWindow(w *mygo.Window) {
	s.mu.Lock()
	s.mainWin = w
	s.mu.Unlock()
}

func (s *NativeService) mainWindow() *mygo.Window {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mainWin
}

func (s *NativeService) initRuntime(ctx context.Context) error {
	return s.ctrl.Init(ctx)
}

func (s *NativeService) shutdown() {
	_ = s.ClosePermissionGuide()
	s.ctrl.Shutdown()
}

// GetAppStatus returns live Xingyun client status, mirror readiness, key guidance, media origin URL, and counts.
func (s *NativeService) GetAppStatus() AppStatus {
	return s.ctrl.GetAppStatus()
}

// RefreshLive triggers an immediate read-only WAL/mirror refresh, reloads warm indexes, and broadcasts LiveUpdated.
func (s *NativeService) RefreshLive(ctx context.Context) (RefreshResult, error) {
	return s.ctrl.RefreshLive(ctx)
}

// LaunchXingyun opens the local Xingyun desktop client (or brings it to foreground).
func (s *NativeService) LaunchXingyun() error {
	return s.ctrl.LaunchXingyun()
}

// ListConversations returns filtered and paginated conversations plus per-tab counts.
func (s *NativeService) ListConversations(req engine.ConvFilter) engine.ConvPage {
	return s.ctrl.Engine().ListConversations(req)
}

// GetMessageWindow returns a contiguous virtual-scroll slice of decoded, media-resolved messages.
func (s *NativeService) GetMessageWindow(req engine.MessageWindowReq) engine.MessageWindowResp {
	return s.ctrl.Engine().GetMessageWindow(req)
}

// GetConvFilterMeta returns available Beijing years and top senders inside convLID.
func (s *NativeService) GetConvFilterMeta(convLID string) engine.FilterMeta {
	return s.ctrl.Engine().GetConvFilterMeta(convLID)
}

// GetGlobalFilterMeta returns available Beijing years and top senders across Info.db.
func (s *NativeService) GetGlobalFilterMeta() engine.FilterMeta {
	return s.ctrl.Engine().GetGlobalFilterMeta()
}

// SearchMessages performs fast archive-wide message search across VMCONTENT_content and MESSAGE.
func (s *NativeService) SearchMessages(req engine.GlobalSearchReq) []engine.SearchHit {
	return s.ctrl.Engine().SearchMessages(req)
}

// GetReadReceipts returns resolved read and unread user lists for msgLID.
func (s *NativeService) GetReadReceipts(msgLID string) engine.ReadReceiptDetail {
	return s.ctrl.Engine().GetReadReceipts(msgLID)
}

// GetForwardDetail decodes a merged-forward message (ct=4) with nested sender names and media URLs.
func (s *NativeService) GetForwardDetail(msgLID string) (engine.ForwardDetail, error) {
	return s.ctrl.Engine().GetForwardDetail(msgLID)
}

// GetFavoriteForwardDetail decodes a merged-forward chat record directly from Collection.db tb_favorite.
func (s *NativeService) GetFavoriteForwardDetail(localID string) (engine.ForwardDetail, error) {
	return s.ctrl.Engine().GetFavoriteForwardDetail(localID)
}

// GetConversationSidecar returns lightweight in-memory group members and announcement banner
// without querying SQLite or resolving shared media files.
func (s *NativeService) GetConversationSidecar(convLID string) engine.ConvSidecar {
	return s.ctrl.Engine().GetConversationSidecar(convLID)
}

// GetConversationInspector returns announcement, pinned messages, members, shared media, and DM peer details.
func (s *NativeService) GetConversationInspector(convLID string) (engine.ConvInspector, error) {
	return s.ctrl.Engine().GetConversationInspector(convLID)
}

// GetHotContacts returns frequent colleagues from SessionFTS.db (or most active DM peers).
func (s *NativeService) GetHotContacts(limit int) []engine.ContactItem {
	return s.ctrl.Engine().GetHotContacts(limit)
}

// GetOrgChildren lazy-loads child departments and direct members under parentDeptID.
func (s *NativeService) GetOrgChildren(parentDeptID string) engine.OrgChildrenResp {
	return s.ctrl.Engine().GetOrgChildren(parentDeptID)
}

// SearchContacts searches colleagues and departments in Session.db.
func (s *NativeService) SearchContacts(query string, limit int) engine.ContactSearchResp {
	return s.ctrl.Engine().SearchContacts(query, limit)
}

// GetUserProfile returns the full colleague card with department chains, custom fields, shared groups, and stats.
func (s *NativeService) GetUserProfile(uid string) (engine.UserProfile, error) {
	return s.ctrl.Engine().GetUserProfile(uid)
}

// ListFavorites returns saved favorites from Collection.db with resolved jump targets and media.
func (s *NativeService) ListFavorites(filterType, query string) []engine.FavoriteItem {
	return s.ctrl.Engine().ListFavorites(filterType, query)
}

// GetGlimmerArchive returns the unified 拾光 v5 archive for scope ("all" or "YYYY"),
// combining full-history SQLite analytics with optional RelateDB semantic/graph enrichment.
func (s *NativeService) GetGlimmerArchive(ctx context.Context, scope string, forceRefresh bool) glimmer.Archive {
	return s.ctrl.GetGlimmerArchive(ctx, scope, forceRefresh)
}

// InspectZip inspects a ZIP archive's Central Directory after validating localPath strictly inside the WeCom container.
func (s *NativeService) InspectZip(localPath string) (media.ZipListing, error) {
	return s.ctrl.InspectZip(localPath)
}

// OpenLocalFile validates localPath strictly inside the WeCom container and opens it with the OS default application.
func (s *NativeService) OpenLocalFile(localPath string) error {
	return s.ctrl.OpenLocalFile(localPath)
}

// RevealLocalFile validates localPath strictly inside the WeCom container and reveals it in Finder / File Explorer.
func (s *NativeService) RevealLocalFile(localPath string) error {
	return s.ctrl.RevealLocalFile(localPath)
}

// OpenForwardWindow opens a native desktop child window displaying a merged-forward record.
func (s *NativeService) OpenForwardWindow(_ context.Context, msgLID string) error {
	parsedMsg := engine.ParseID(msgLID)
	if parsedMsg <= 0 {
		return errors.New("无效的消息 ID")
	}
	canonicalMsg := engine.FormatID(parsedMsg)
	detail, err := s.ctrl.Engine().GetForwardDetail(canonicalMsg)
	if err != nil {
		return err
	}
	mygo.NewWindow(mygo.WindowOptions{
		Title:             detail.Title,
		Width:             560,
		Height:            680,
		MinWidth:          400,
		MinHeight:         380,
		TitleBarStyle:     mygo.TitleBarHidden,
		TitleBarHeight:    44,
		HideWindowButtons: true,
		BackgroundColor:   "#ffffff",
		URL:               fmt.Sprintf("/?view=forward&msg=%s", url.QueryEscape(canonicalMsg)),
	})
	return nil
}

// OpenFavoriteForwardWindow opens a native desktop child window displaying a merged-forward record saved in Collection.db.
func (s *NativeService) OpenFavoriteForwardWindow(_ context.Context, localID string) error {
	parsedID := engine.ParseID(localID)
	if parsedID <= 0 {
		return errors.New("无效的收藏记录 ID")
	}
	canonicalID := engine.FormatID(parsedID)
	detail, err := s.ctrl.Engine().GetFavoriteForwardDetail(canonicalID)
	if err != nil {
		return err
	}
	mygo.NewWindow(mygo.WindowOptions{
		Title:             detail.Title,
		Width:             560,
		Height:            680,
		MinWidth:          400,
		MinHeight:         380,
		TitleBarStyle:     mygo.TitleBarHidden,
		TitleBarHeight:    44,
		HideWindowButtons: true,
		BackgroundColor:   "#ffffff",
		URL:               fmt.Sprintf("/?view=forward&fav=%s", url.QueryEscape(canonicalID)),
	})
	return nil
}

// OpenGlimmer opens the interactive Glimmer (拾光) desktop window.
func (s *NativeService) OpenGlimmer(_ context.Context) error {
	mygo.NewWindow(mygo.WindowOptions{
		Title:             platform.AppName + " · 拾光",
		Width:             1240,
		Height:            820,
		MinWidth:          880,
		MinHeight:         600,
		TitleBarStyle:     mygo.TitleBarHidden,
		TitleBarHeight:    48,
		HideWindowButtons: true,
		BackgroundColor:   "#F5EFE3",
		URL:               "/?view=glimmer",
	})
	return nil
}

// JumpToChatWindow broadcasts a nav:jump event and focuses the main desktop window.
func (s *NativeService) JumpToChatWindow(convLID, msgLID string) error {
	parsedConv := engine.ParseID(convLID)
	if parsedConv <= 0 {
		return errors.New("无效的会话 ID")
	}
	parsedMsg := engine.ParseID(msgLID)
	_ = JumpRequested.Broadcast(JumpTarget{
		ConvLID: engine.FormatID(parsedConv),
		MsgLID:  engine.FormatID(parsedMsg),
	})
	if mw := s.mainWindow(); mw != nil && !mw.IsDestroyed() {
		mw.Focus()
	}
	return nil
}

// OpenWeComContainerDir reveals the read-only WeCom container root directory in Finder / File Explorer.
func (s *NativeService) OpenWeComContainerDir() error {
	return s.ctrl.OpenWeComContainerDir()
}

// GetMacPermissions reports macOS Full Disk Access status, floating drag guide state, SIP status, and in-app elevation capability.
func (s *NativeService) GetMacPermissions() MacPermissionsStatus {
	s.mu.Lock()
	active := s.guideActive
	s.mu.Unlock()
	return probeMacPermissions(active)
}

// GuideFullDiskAccess opens macOS System Settings -> Full Disk Access and displays a floating
// draggable app companion panel beside System Settings so users can drag 企微拾光.app directly into the list.
func (s *NativeService) GuideFullDiskAccess() error {
	_ = s.ClosePermissionGuide()

	cancel, err := startFullDiskAccessGuide(
		func(st MacPermissionsStatus) {
			s.mu.Lock()
			s.guideActive = false
			s.guideCancel = nil
			s.mu.Unlock()
			_ = PermissionsChanged.Broadcast(st)
		},
		func() {
			_, _ = s.ctrl.RefreshLive(context.Background())
		},
	)
	if err != nil {
		return err
	}
	if cancel != nil {
		s.mu.Lock()
		s.guideCancel = cancel
		s.guideActive = true
		s.mu.Unlock()
		_ = PermissionsChanged.Broadcast(probeMacPermissions(true))
	}
	return nil
}

// ClosePermissionGuide dismisses any active macOS floating permission guide panel.
func (s *NativeService) ClosePermissionGuide() error {
	s.mu.Lock()
	cancel := s.guideCancel
	wasActive := s.guideActive
	s.guideCancel = nil
	s.guideActive = false
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if wasActive {
		_ = PermissionsChanged.Broadcast(probeMacPermissions(false))
	}
	return nil
}

// RevealCurrentApp reveals the running application bundle (e.g. 企微拾光.app) in Finder so users
// can drag it manually or pick it via the "+" button in macOS System Settings -> Full Disk Access.
func (s *NativeService) RevealCurrentApp() error {
	return revealCurrentApp()
}

// RelaunchApp relaunches the desktop application cleanly (useful after toggling macOS Full Disk Access).
func (s *NativeService) RelaunchApp() error {
	_ = s.ClosePermissionGuide()
	return relaunchCurrentApp()
}

// ExtractKeysInApp performs read-only database key extraction directly inside the app
// (triggering macOS native Touch ID / administrator password dialog when needed) and refreshes live mirrors on success.
func (s *NativeService) ExtractKeysInApp(ctx context.Context) (KeyExtractActionResult, error) {
	res, err := extractKeysPrivileged(ctx, s.ctrl.CustomSourceRoot())
	if err != nil {
		return res, err
	}
	if res.OK {
		_, _ = s.ctrl.RefreshLive(ctx)
	}
	return res, nil
}

// GetKGStatus returns the current RelateDB knowledge graph & WeMM-Embedding-Omni-3B status snapshot.
func (s *NativeService) GetKGStatus(ctx context.Context, probeEndpoint bool) kg.Status {
	return s.ctrl.KG().Status(ctx, probeEndpoint)
}

// SaveKGConfig persists KG & multimodal vector configuration and applies it immediately to the runtime engine.
func (s *NativeService) SaveKGConfig(ctx context.Context, cfg kg.Config) (kg.Status, error) {
	return s.ctrl.KG().SaveConfig(ctx, cfg)
}

// StartKGSync begins an incremental (or full rebuild) graph & 5-modality vector synchronization job.
func (s *NativeService) StartKGSync(ctx context.Context, fullRebuild bool) error {
	return s.ctrl.KG().StartSync(ctx, fullRebuild)
}

// ClearKGStore wipes the active profile's RelateDB graph, vector indexes, and derived caches without auto-rebuilding.
func (s *NativeService) ClearKGStore(ctx context.Context) (kg.Status, error) {
	err := s.ctrl.KG().ClearStore(ctx)
	return s.ctrl.KG().Status(ctx, false), err
}

// CancelKGSync cancels an active background KG sync job if running.
func (s *NativeService) CancelKGSync() error {
	s.ctrl.KG().CancelSync()
	return nil
}

// SearchKG executes unified 5-modality (text/image/audio/video/file) and graph-constrained hybrid WRRF search.
func (s *NativeService) SearchKG(ctx context.Context, req kg.SearchReq) (kg.SearchResult, error) {
	return s.ctrl.KG().Search(ctx, req)
}

// FindKGExperts locates domain experts for a topic using 3-modality fusion (Episode + DocUnit + Asset).
func (s *NativeService) FindKGExperts(ctx context.Context, topic, year string, limit int) (kg.ExpertResp, error) {
	return s.ctrl.KG().FindExperts(ctx, topic, year, limit)
}

// GetKGIntelligence returns the unified v2 knowledge intelligence snapshot (Louvain cross-modal Topic Dossiers,
// 6-axis Work Archetypes + monthly evolution, Zero-OCR Visual Taxonomy, DocUnit Resonance & Semantic Lineages,
// Multi-Sender File Cascades, and Ego/L2-Dept SNA), backed by sync-versioned precompute caching.
func (s *NativeService) GetKGIntelligence(ctx context.Context, year, scope string, forceRefresh bool) (kg.IntelligenceResp, error) {
	return s.ctrl.KG().Intelligence(ctx, year, scope, forceRefresh)
}

// QueryKGTopicDossier builds an on-demand cross-modal dossier (timeline, docs, images, media, experts) for any topic.
func (s *NativeService) QueryKGTopicDossier(ctx context.Context, req kg.TopicDossierReq) (kg.TopicDossierResp, error) {
	return s.ctrl.KG().QueryTopicDossier(ctx, req)
}

// GetKGPersonCollab builds a real-time colleague relationship intelligence card with shared semantic workstreams.
func (s *NativeService) GetKGPersonCollab(ctx context.Context, uid, year string) (kg.PersonCollabResp, error) {
	return s.ctrl.KG().PersonCollab(ctx, uid, year)
}

// GetKGGraphExplorer returns an interactive collaboration ecosystem ("ego") or storage schema ("schema") graph,
// or expands 1-hop real neighbors around req.FocusNodeId.
func (s *NativeService) GetKGGraphExplorer(ctx context.Context, req kg.GraphExplorerReq) (kg.GraphExplorerResp, error) {
	return s.ctrl.KG().GraphExplorer(ctx, req)
}

// TestKGMCP probes the running local read-only RelateDB Streamable HTTP MCP server (`initialize` + `tools/list`).
func (s *NativeService) TestKGMCP(ctx context.Context) kg.MCPProbeResp {
	return s.ctrl.KG().TestMCP(ctx)
}

// RotateKGMCPToken mints a fresh 256-bit persistent MCP Bearer token, saves it to config.json, and restarts the MCP gateway.
func (s *NativeService) RotateKGMCPToken(ctx context.Context) (kg.Status, error) {
	return s.ctrl.KG().RotateMCPToken(ctx)
}

// StartKGLocalInstall downloads the pinned llama-server runtime (Cloudflare R2) and WeMM-0.9B-GGUF model (ModelScope).
func (s *NativeService) StartKGLocalInstall(ctx context.Context) error {
	return s.ctrl.KG().StartLocalAIInstall(ctx)
}

// CancelKGLocalInstall cancels an in-progress local AI download while preserving resumable `.part` files.
func (s *NativeService) CancelKGLocalInstall() error {
	return s.ctrl.KG().CancelLocalAIInstall()
}

// PickKGLocalModelDir opens a native OS folder picker for selecting an offline WeMM-0.9B-GGUF model directory.
func (s *NativeService) PickKGLocalModelDir(_ context.Context) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      s.mainWindow(),
		Title:       "选择离线本地模型目录",
		DefaultPath: platform.LocalAIDir(),
		Directory:   true,
	})
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", nil
	}
	return strings.TrimSpace(paths[0]), nil
}

// ImportKGLocalModelDir validates and activates an offline local WeMM-0.9B-GGUF model directory.
func (s *NativeService) ImportKGLocalModelDir(ctx context.Context, dir string) (kg.Status, error) {
	return s.ctrl.KG().ImportLocalModelDir(ctx, dir)
}

// ClearKGLocalAI stops llama-server, deletes WeMemo's private runtime, and optionally deletes the shared WeMM-0.9B-GGUF weights.
func (s *NativeService) ClearKGLocalAI(ctx context.Context, deleteModel bool) (kg.Status, error) {
	err := s.ctrl.KG().ClearLocalAI(deleteModel)
	return s.ctrl.KG().Status(ctx, false), err
}

// GetOpenExportDefaultDir returns a fresh timestamped default output directory for open data export.
func (s *NativeService) GetOpenExportDefaultDir() string {
	return s.ctrl.DefaultOpenExportDir()
}

// PickOpenExportDirectory opens a native OS folder picker for choosing an open data export output directory.
func (s *NativeService) PickOpenExportDirectory(_ context.Context) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:            s.mainWindow(),
		Title:             "选择开放数据导出目录",
		DefaultPath:       s.ctrl.ResolveOpenExportPickerDir(),
		Directory:         true,
		CreateDirectories: true,
	})
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", nil
	}
	return strings.TrimSpace(paths[0]), nil
}

// StartOpenExport launches an asynchronous, cancellable open data export (JSONL / CSV / SQLite / viewer.html / media).
func (s *NativeService) StartOpenExport(ctx context.Context, req openexport.OpenExportRequest) error {
	return s.ctrl.StartOpenExport(ctx, req)
}

// CancelOpenExport cancels an active background open data export if running.
func (s *NativeService) CancelOpenExport() error {
	return s.ctrl.CancelOpenExport()
}

// GetOpenExportState returns the latest snapshot of the background open data export task.
func (s *NativeService) GetOpenExportState() openexport.OpenExportProgress {
	return s.ctrl.OpenExportState()
}

// OpenExportedPath opens a validated open data export directory or its standalone viewer.html.
func (s *NativeService) OpenExportedPath(dir string, openViewerHTML bool) error {
	return s.ctrl.OpenExportedPath(dir, openViewerHTML)
}

// CopyImageToClipboard decodes a base64 PNG data URL and writes the PNG image directly to the native OS clipboard.
func (s *NativeService) CopyImageToClipboard(_ context.Context, pngDataURL string) error {
	payload := strings.TrimSpace(pngDataURL)
	if idx := strings.Index(payload, ","); idx >= 0 && strings.HasPrefix(payload[:idx], "data:image/png;base64") {
		payload = payload[idx+1:]
	}
	if payload == "" {
		return errors.New("空图片数据")
	}
	if len(payload) > 45*1024*1024 {
		return errors.New("图片体积过大")
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return fmt.Errorf("解析 PNG 数据失败: %w", err)
	}
	if !bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		return errors.New("仅支持 PNG 格式图片写入剪贴板")
	}
	return mygo.Clipboard.WriteImage(raw)
}
