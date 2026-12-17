package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"wememo/internal/analytics"
	"wememo/internal/engine"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/offline"
	"wememo/internal/platform"
	"wememo/internal/session"
)

// Type aliases preserve the exact MyGo RPC & event schema while delegating all runtime state to internal/session.
type (
	LiveUpdatePayload = session.LiveUpdate
	OfflineExportReq  = session.OfflineExportReq
	AppStatus         = session.AppStatus
	RefreshResult     = session.RefreshResult
)

// JumpTarget identifies a conversation LID and optional message LID to focus in the main window.
type JumpTarget struct {
	ConvLID string `json:"convLid"`
	MsgLID  string `json:"msgLid"`
}

// GlimmerPayload supplies real direct-DB analytics to the Glimmer (拾光) UI.
type GlimmerPayload struct {
	HasRealData bool             `json:"hasRealData"`
	Stats       *analytics.Stats `json:"stats,omitempty"`
}

// Typed MyGo events broadcast from Go to all open desktop windows.
var (
	LiveUpdated           = mygo.NewEvent[LiveUpdatePayload]("live:updated")
	JumpRequested         = mygo.NewEvent[JumpTarget]("nav:jump")
	OfflineExportProgress = mygo.NewEvent[offline.ExportProgress]("offline:progress")
	PermissionsChanged    = mygo.NewEvent[MacPermissionsStatus]("permissions:changed")
)

type nativeServiceConfig struct {
	mirrorOpts         mirror.Options
	insightsCachePath  string
	avatarCacheDir     string
	configPath         string
	initialOfflineDir  string
	defaultOfflineDir  string
	skipNetworkAvatars bool
	disableWatch       bool
	watchInterval      time.Duration
	clientProbe        func() platform.ClientStatus
	openPathFn         func(string) error
	revealPathFn       func(string) error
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
		AvatarCacheDir:     cfg.avatarCacheDir,
		ConfigPath:         cfg.configPath,
		InitialOfflineDir:  cfg.initialOfflineDir,
		DefaultOfflineDir:  cfg.defaultOfflineDir,
		SkipNetworkAvatars: cfg.skipNetworkAvatars,
		DisableWatch:       cfg.disableWatch,
		WatchInterval:      cfg.watchInterval,
		ClientProbe:        cfg.clientProbe,
		OpenPath:           cfg.openPathFn,
		RevealPath:         cfg.revealPathFn,
		OnLiveUpdate: func(payload session.LiveUpdate) {
			_ = LiveUpdated.Broadcast(payload)
		},
		OnExportProgress: func(p offline.ExportProgress) {
			_ = OfflineExportProgress.Broadcast(p)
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

func (s *NativeService) isOffline() bool {
	return s.ctrl.IsOffline()
}

// GetAppStatus returns live Xingyun client status, mirror readiness, offline bundle status, key guidance, media origin URL, and counts.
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

// GetGlimmerData loads cached or freshly computed Glimmer (拾光) analytics directly from mirrored SQLite databases.
func (s *NativeService) GetGlimmerData() GlimmerPayload {
	stats, err := s.ctrl.Engine().GetGlimmerStats()
	if err != nil || stats == nil {
		return GlimmerPayload{HasRealData: false}
	}
	return GlimmerPayload{HasRealData: true, Stats: stats}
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
		BackgroundColor:   "#faf6ef",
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

// PickOfflineDirectory opens a native OS folder picker for selecting an offline bundle destination ("export")
// or an existing offline bundle directory ("open"). Returns "" if the user cancels.
func (s *NativeService) PickOfflineDirectory(_ context.Context, purpose string) (string, error) {
	isExport := strings.EqualFold(strings.TrimSpace(purpose), "export")
	title := "选择离线副本目录"
	if isExport {
		title = "选择离线副本导出位置"
	}

	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:            s.mainWindow(),
		Title:             title,
		DefaultPath:       s.ctrl.ResolvePickerDefaultDir(isExport),
		Directory:         true,
		CreateDirectories: isExport,
	})
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", nil
	}
	return strings.TrimSpace(paths[0]), nil
}

// InspectOfflineBundle validates dir as a portable offline bundle and returns its manifest metadata.
func (s *NativeService) InspectOfflineBundle(dir string) (*offline.Manifest, error) {
	return offline.ValidateBundleDir(dir)
}

// StartOfflineExport launches an asynchronous, cancellable portable offline bundle export from
// the active live mirrors, streaming throttled progress via the offline:progress event.
func (s *NativeService) StartOfflineExport(ctx context.Context, req OfflineExportReq) error {
	return s.ctrl.StartOfflineExport(ctx, req)
}

// CancelOfflineExport cancels an active background offline bundle export if one is running.
func (s *NativeService) CancelOfflineExport() error {
	return s.ctrl.CancelOfflineExport()
}

// SwitchDataSource switches cleanly between "live" WeCom mirrors and "offline" portable bundle mode,
// persisting the user's choice in config.json and broadcasting LiveUpdated.
func (s *NativeService) SwitchDataSource(ctx context.Context, mode string, bundleDir string) (AppStatus, error) {
	return s.ctrl.SwitchDataSource(ctx, mode, bundleDir)
}

// OpenOfflineBundleDir opens the specified (or active/default) offline bundle directory in the OS file manager.
// Only validated offline bundle directories or known configured bundle paths are allowed (never macOS .app bundles).
func (s *NativeService) OpenOfflineBundleDir(dir string) error {
	return s.ctrl.OpenOfflineBundleDir(dir)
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
