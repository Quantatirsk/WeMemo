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

	"github.com/egoist/mygo"

	"wememo/internal/assistant"
	"wememo/internal/engine"
	"wememo/internal/glimmer"
	"wememo/internal/kg"
	"wememo/internal/mcpgateway"
	"wememo/internal/media"
	"wememo/internal/openexport"
	"wememo/internal/platform"
	"wememo/internal/session"
)

// Type aliases preserve the generated TypeScript payload names for events & status.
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
	LiveUpdated            = mygo.NewEvent[LiveUpdatePayload]("live:updated")
	JumpRequested          = mygo.NewEvent[JumpTarget]("nav:jump")
	OpenExportProgress     = mygo.NewEvent[openexport.OpenExportProgress]("openexport:progress")
	PermissionsChanged     = mygo.NewEvent[MacPermissionsStatus]("permissions:changed")
	KGSyncProgress         = mygo.NewEvent[kg.SyncProgress]("kg:progress")
	KGLocalInstallProgress = mygo.NewEvent[kg.LocalAIInstallProgress]("kg:local-install")
	GlimmerEnriched        = mygo.NewEvent[glimmer.Archive]("glimmer:enriched")
	AssistantStream        = mygo.NewEvent[assistant.StreamEvent]("assistant:stream")
	AssistantModelInstall  = mygo.NewEvent[assistant.ModelInstallProgress]("assistant:model-install")
)

// Narrow domain RPC interfaces embedded directly into bound service structs so MyGo exposes
// only frontend-safe JSON methods without 59 shallow pass-through wrappers or internal Go lifecycle hooks.

type sessionRPC interface {
	GetAppStatus() session.AppStatus
	RefreshLive(ctx context.Context) (session.RefreshResult, error)
	LaunchXingyun() error
	GetGlimmerArchive(ctx context.Context, scope string, forceRefresh bool) glimmer.Archive
	InspectZip(localPath string) (media.ZipListing, error)
	OpenLocalFile(localPath string) error
	RevealLocalFile(localPath string) error
	OpenWeComContainerDir() error
	DefaultOpenExportDir() string
	StartOpenExport(ctx context.Context, req openexport.OpenExportRequest) error
	CancelOpenExport() error
	OpenExportState() openexport.OpenExportProgress
	OpenExportedPath(dir string, openViewerHTML bool) error
}

type archiveRPC interface {
	ListConversations(req engine.ConvFilter) engine.ConvPage
	GetMessageWindow(req engine.MessageWindowReq) engine.MessageWindowResp
	GetConvFilterMeta(convLID string) engine.FilterMeta
	GetGlobalFilterMeta() engine.FilterMeta
	SearchMessages(req engine.GlobalSearchReq) []engine.SearchHit
	GetReadReceipts(msgLID string) engine.ReadReceiptDetail
	GetForwardDetail(msgLID string) (engine.ForwardDetail, error)
	GetFavoriteForwardDetail(localID string) (engine.ForwardDetail, error)
	GetConversationSidecar(convLID string) engine.ConvSidecar
	GetConversationInspector(convLID string) (engine.ConvInspector, error)
	GetHotContacts(limit int) []engine.ContactItem
	GetOrgChildren(parentDeptID string) engine.OrgChildrenResp
	SearchContacts(query string, limit int) engine.ContactSearchResp
	ListCachedDocuments(query string, limit int) []engine.CachedDocumentItem
	GetUserProfile(uid string) (engine.UserProfile, error)
	ListFavorites(filterType, query string) []engine.FavoriteItem
}

type knowledgeQueryRPC interface {
	StartSync(ctx context.Context, fullRebuild bool) error
	CancelSync()
	Search(ctx context.Context, req kg.SearchReq) (kg.SearchResult, error)
	FindExperts(ctx context.Context, topic, year string, limit int) (kg.ExpertResp, error)
	Intelligence(ctx context.Context, year, scope string, forceRefresh bool) (kg.IntelligenceResp, error)
	QueryTopicDossier(ctx context.Context, req kg.TopicDossierReq) (kg.TopicDossierResp, error)
	PersonCollab(ctx context.Context, uid, year string) (kg.PersonCollabResp, error)
	GraphExplorer(ctx context.Context, req kg.GraphExplorerReq) (kg.GraphExplorerResp, error)
	GraphEdgeDetail(ctx context.Context, req kg.GraphEdgeDetailReq) (kg.GraphEdgeDetailResp, error)
	StartLocalAIInstall(ctx context.Context) error
	CancelLocalAIInstall() error
}

type assistantRPC interface {
	Status(ctx context.Context) assistant.Status
	SaveConfig(ctx context.Context, next assistant.Config) (assistant.Status, error)
	ProbeConfig(ctx context.Context, cfg assistant.Config) assistant.ProbeResp
	StartModelInstall(ctx context.Context, tier string) error
	CancelModelInstall() error
	DeleteLocalModel(ctx context.Context, tier string) (assistant.Status, error)
	ListThreads() []assistant.ThreadSummary
	GetThread(threadID string) (assistant.Thread, error)
	DeleteThread(threadID string) error
	UpdateThreadBindings(threadID string, bindings []assistant.ContextBinding) (assistant.Thread, error)
	SendMessage(ctx context.Context, req assistant.SendMessageReq) (assistant.SendMessageResp, error)
	AbortTurn(turnID string) error
}

// SessionService binds WeMemo's session lifecycle, Glimmer archive, and open-data export directly.
type SessionService struct{ sessionRPC }

// ArchiveService binds WeMemo's read-only WeCom SQLite archive read-model directly.
type ArchiveService struct{ archiveRPC }

// AssistantService binds WeMemo's built-in Pi Agent assistant directly.
type AssistantService struct{ assistantRPC }

// KnowledgeService binds WeMemo's knowledge graph queries directly while enriching Status with live MCP state.
type KnowledgeService struct {
	knowledgeQueryRPC
	ctrl *session.Controller
}

func (k *KnowledgeService) Status(ctx context.Context, probeEndpoint bool) kg.Status {
	return k.ctrl.EnrichKGStatus(k.ctrl.KG().Status(ctx, probeEndpoint))
}

func (k *KnowledgeService) SaveConfig(ctx context.Context, cfg kg.Config) (kg.Status, error) {
	st, err := k.ctrl.KG().SaveConfig(ctx, cfg)
	return k.ctrl.EnrichKGStatus(st), err
}

func (k *KnowledgeService) ClearStore(ctx context.Context) (kg.Status, error) {
	err := k.ctrl.KG().ClearStore(ctx)
	return k.ctrl.EnrichKGStatus(k.ctrl.KG().Status(ctx, false)), err
}

func (k *KnowledgeService) TestMCP(ctx context.Context) mcpgateway.ProbeResp {
	return k.ctrl.MCP().ProbeExternal(ctx)
}

func (k *KnowledgeService) RotateMCPToken(ctx context.Context) (kg.Status, error) {
	st, err := k.ctrl.KG().RotateMCPToken(ctx)
	return k.ctrl.EnrichKGStatus(st), err
}

func (k *KnowledgeService) ImportLocalModelDir(ctx context.Context, dir string) (kg.Status, error) {
	st, err := k.ctrl.KG().ImportLocalModelDir(ctx, dir)
	return k.ctrl.EnrichKGStatus(st), err
}

func (k *KnowledgeService) ClearLocalAI(ctx context.Context, deleteModel bool) (kg.Status, error) {
	err := k.ctrl.KG().ClearLocalAI(deleteModel)
	return k.ctrl.EnrichKGStatus(k.ctrl.KG().Status(ctx, false)), err
}

// DesktopShell owns ONLY native OS windowing, dialogs, clipboard, and permission-guide actions.
type DesktopShell struct {
	mu           sync.Mutex
	shutdownOnce sync.Once
	ctrl         *session.Controller
	mainWin      *mygo.Window
	guideCancel  func()
	guideActive  bool
}

func newDesktopShell(opts session.Options) *DesktopShell {
	opts.OnLiveUpdate = func(payload session.LiveUpdate) {
		_ = LiveUpdated.Broadcast(payload)
	}
	opts.OnOpenExportProgress = func(p openexport.OpenExportProgress) {
		_ = OpenExportProgress.Broadcast(p)
	}
	opts.OnKGSyncProgress = func(p kg.SyncProgress) {
		_ = KGSyncProgress.Broadcast(p)
	}
	opts.OnKGLocalInstallProgress = func(p kg.LocalAIInstallProgress) {
		_ = KGLocalInstallProgress.Broadcast(p)
	}
	opts.OnGlimmerEnriched = func(arc glimmer.Archive) {
		_ = GlimmerEnriched.Broadcast(arc)
	}
	opts.OnAssistantStream = func(ev assistant.StreamEvent) {
		_ = AssistantStream.Broadcast(ev)
	}
	opts.OnAssistantModelInstall = func(p assistant.ModelInstallProgress) {
		_ = AssistantModelInstall.Broadcast(p)
	}
	return &DesktopShell{ctrl: session.New(opts)}
}

func (s *DesktopShell) bindAll() {
	mygo.Bind(s)
	mygo.BindAs("SessionService", SessionService{sessionRPC: s.ctrl})
	mygo.BindAs("ArchiveService", ArchiveService{archiveRPC: s.ctrl.Engine()})
	mygo.BindAs("KnowledgeService", &KnowledgeService{knowledgeQueryRPC: s.ctrl.KG(), ctrl: s.ctrl})
	mygo.BindAs("AssistantService", AssistantService{assistantRPC: s.ctrl.Assistant()})
}

func (s *DesktopShell) setMainWindow(w *mygo.Window) {
	s.mu.Lock()
	s.mainWin = w
	s.mu.Unlock()
}

func (s *DesktopShell) mainWindow() *mygo.Window {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mainWin
}

func (s *DesktopShell) initRuntime(ctx context.Context) error {
	return s.ctrl.Init(ctx)
}

func (s *DesktopShell) shutdown() {
	s.shutdownOnce.Do(func() {
		_ = s.ClosePermissionGuide()
		s.ctrl.Shutdown()
	})
}

// OpenForwardWindow opens a native desktop child window displaying a merged-forward record.
func (s *DesktopShell) OpenForwardWindow(_ context.Context, msgLID string) error {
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
func (s *DesktopShell) OpenFavoriteForwardWindow(_ context.Context, localID string) error {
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
func (s *DesktopShell) OpenGlimmer(_ context.Context) error {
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
func (s *DesktopShell) JumpToChatWindow(convLID, msgLID string) error {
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

// GetMacPermissions reports macOS Full Disk Access status, floating drag guide state, SIP status, and elevation capability.
func (s *DesktopShell) GetMacPermissions() MacPermissionsStatus {
	s.mu.Lock()
	active := s.guideActive
	s.mu.Unlock()
	return probeMacPermissions(s.ctrl, active)
}

// GuideFullDiskAccess opens macOS System Settings -> Full Disk Access and displays a floating draggable companion panel.
func (s *DesktopShell) GuideFullDiskAccess() error {
	_ = s.ClosePermissionGuide()

	cancel, err := startFullDiskAccessGuide(
		s.ctrl,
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
		_ = PermissionsChanged.Broadcast(probeMacPermissions(s.ctrl, true))
	}
	return nil
}

// ClosePermissionGuide dismisses any active macOS floating permission guide panel.
func (s *DesktopShell) ClosePermissionGuide() error {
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
		_ = PermissionsChanged.Broadcast(probeMacPermissions(s.ctrl, false))
	}
	return nil
}

// RevealCurrentApp reveals the running application bundle in Finder.
func (s *DesktopShell) RevealCurrentApp() error {
	return revealCurrentApp()
}

// RelaunchApp relaunches the desktop application cleanly.
func (s *DesktopShell) RelaunchApp() error {
	_ = s.ClosePermissionGuide()
	return relaunchCurrentApp()
}

// ExtractKeysInApp performs read-only database key extraction directly inside the app and refreshes live mirrors on success.
func (s *DesktopShell) ExtractKeysInApp(ctx context.Context) (KeyExtractActionResult, error) {
	res, err := extractKeysPrivileged(ctx, s.ctrl)
	if err != nil {
		return res, err
	}
	if res.OK {
		_, _ = s.ctrl.RefreshLive(ctx)
	}
	return res, nil
}

// PickKGLocalModelDir opens a native OS folder picker for selecting an offline WeMM-0.9B-GGUF model directory.
func (s *DesktopShell) PickKGLocalModelDir(_ context.Context) (string, error) {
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

// PickOpenExportDirectory opens a native OS folder picker for choosing an open data export output directory.
func (s *DesktopShell) PickOpenExportDirectory(_ context.Context) (string, error) {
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

// CopyImageToClipboard decodes a base64 PNG data URL and writes the PNG image directly to the native OS clipboard.
func (s *DesktopShell) CopyImageToClipboard(_ context.Context, pngDataURL string) error {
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
