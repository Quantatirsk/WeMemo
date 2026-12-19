package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/egoist/mygo"

	"wememo/internal/crypto"
	"wememo/internal/mirror"
	"wememo/internal/platform"
	"wememo/internal/session"
)

//go:embed all:dist
var distFS embed.FS

//go:embed resources/icon.png
var dockIconPNG []byte

//go:embed resources/icon-taskbar.png
var taskbarIconPNG []byte

//go:embed resources/icon-tray-template.png
var trayTemplateIconPNG []byte

func main() {
	var (
		flagVersion       = flag.Bool("version", false, "打印版本信息")
		flagSource        = flag.String("source", "", "指定三峡行云数据根目录（默认自动检测）")
		flagPID           = flag.Int("pid", 0, "手动指定运行中的三峡行云进程 PID（可选，默认自动发现）")
		flagDoctor        = flag.Bool("doctor", false, "运行环境、签名与数据库密钥诊断")
		flagKeyExtract    = flag.Bool("key-extract", false, "只读提取并缓存当前运行的三峡行云数据库密钥")
		flagKeysOut       = flag.String("keys-out", "", "额外将校验后的 keys.json 导出一份到指定路径（便于跨机拷贝）")
		flagKeyStatus     = flag.Bool("key-status", false, "查看本机密钥缓存命中状态")
		flagKeyClear      = flag.Bool("key-clear", false, "清空本机主密钥缓存文件")
		flagGlimmer       = flag.Bool("glimmer", false, "直接打开拾光窗口")
		flagExportHTML    = flag.String("export-html", "", "无界面一键导出离线 HTML 查看器与 JSONL 开放数据到指定目录（支持旧版统信 Linux 直接在浏览器打开）")
		flagMediaMode     = flag.String("media-mode", "light", "离线 HTML 导出的媒体策略：light（默认，图片、语音与文档，跳过视频）/ full（全部媒体含视频）/ none（仅文本）")
		flagIncludeCSV    = flag.Bool("include-csv", false, "离线 HTML 导出时同时生成 CSV 文件")
		flagIncludeSQLite = flag.Bool("include-sqlite", false, "离线 HTML 导出时同时生成扁平 SQLite 分析库")
		flagNoKeyExtract  = flag.Bool("no-key-extract", false, "导出时不扫描进程内存，仅使用明文库或已有 keys.json")
		flagFallbackWeb   = flag.Bool("fallback-web", false, "以本地浏览器离线 HTML 导出引导页模式启动")
		flagFallbackCLI   = flag.Bool("fallback-cli", false, "以终端交互式离线 HTML 导出向导模式启动")
	)
	flag.Parse()

	if *flagVersion {
		fmt.Printf("%s (%s) %s (MyGo · %s)\n", platform.AppName, platform.AppNameEn, platform.AppVersion, platform.PlatformLabel())
		fmt.Printf("Author: %s <%s> | %s | %s\n", platform.AppAuthor, platform.AppAuthorEmail, platform.AppRepoURL, platform.AppDisclaimer)
		return
	}
	if *flagDoctor {
		os.Exit(runCLIDoctor(*flagSource, *flagPID))
	}
	if *flagKeyStatus {
		os.Exit(runCLIKeyStatus(*flagSource, *flagPID))
	}
	if *flagKeyExtract {
		os.Exit(runCLIKeyExtract(*flagSource, *flagKeysOut, *flagPID))
	}
	if *flagKeyClear {
		if crypto.ClearKeyStore() {
			fmt.Printf("已清空主密钥缓存：%s\n", platform.PrimaryKeyStorePath())
		} else {
			fmt.Printf("主密钥缓存本就不存在或已为空：%s\n", platform.PrimaryKeyStorePath())
		}
		return
	}

	exportReq := session.HeadlessExportRequest{
		SourceRoot:    *flagSource,
		TargetDir:     *flagExportHTML,
		TargetPID:     *flagPID,
		KeysOut:       *flagKeysOut,
		MediaMode:     *flagMediaMode,
		IncludeCSV:    *flagIncludeCSV,
		IncludeSQLite: *flagIncludeSQLite,
		NoKeyExtract:  *flagNoKeyExtract,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if strings.TrimSpace(*flagExportHTML) != "" {
		os.Exit(runCLIExportHTML(ctx, exportReq))
	}
	if *flagFallbackWeb {
		os.Exit(runFallbackWebGuide(ctx, "手动启用本地浏览器离线 HTML 导出模式", exportReq))
	}
	if *flagFallbackCLI {
		os.Exit(runInteractiveCLIFallback(ctx, "手动启用终端离线 HTML 导出向导", exportReq))
	}

	// Preserve `MYGO_GENERATE=src/mygo.ts go run .` code generation path unconditionally.
	if os.Getenv("MYGO_GENERATE") != "" {
		if err := runDesktopApp(ctx, *flagSource, *flagPID, *flagGlimmer); err != nil {
			log.Fatal(err)
		}
		return
	}

	// On Linux, pre-flight check graphical session & WebKitGTK 6.0 before initializing GTK.
	if reason := preflightDesktopGUISupport(); reason != "" {
		os.Exit(runUnsupportedGUIFallback(ctx, reason, exportReq))
	}

	if err := runDesktopApp(ctx, *flagSource, *flagPID, *flagGlimmer); err != nil {
		if runtime.GOOS == "linux" && isDesktopGUIUnsupportedErr(err) {
			os.Exit(runUnsupportedGUIFallback(ctx, err.Error(), exportReq))
		}
		log.Fatal(err)
	}
}

func preflightDesktopGUISupport() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if !hasGraphicalSession() {
		return "未检测到图形显示会话（DISPLAY / WAYLAND_DISPLAY 未设置）"
	}
	if !mygo.WebViewAvailable() {
		return "当前 Linux 缺少 WebKitGTK 6.0 / libsoup 3.0，不支持原生桌面窗口"
	}
	return ""
}

func runDesktopApp(ctx context.Context, sourceRoot string, targetPID int, openGlimmerOnly bool) error {
	_ = mime.AddExtensionType(".mjs", "text/javascript; charset=utf-8")
	_ = mime.AddExtensionType(".wasm", "application/wasm")
	if web, err := fs.Sub(distFS, "dist"); err == nil {
		mygo.SetFrontend(web)
	}

	app := mygo.App
	app.SetName(platform.AppName)

	svc := newDesktopShell(session.Options{
		MirrorOpts: mirror.Options{
			CustomRoot: sourceRoot,
			TargetPID:  targetPID,
		},
	})
	svc.bindAll()

	openMain := func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:             platform.AppName,
			Width:             1280,
			Height:            820,
			MinWidth:          960,
			MinHeight:         620,
			TitleBarStyle:     mygo.TitleBarHidden,
			TitleBarHeight:    44,
			HideWindowButtons: true,
			BackgroundColor:   "#ffffff",
			StateKey:          "main",
			URL:               "/",
		})
		svc.setMainWindow(win)
	}

	var (
		trayMu sync.Mutex
		tray   *mygo.Tray
	)

	showOrOpenMain := func() {
		if mw := svc.mainWindow(); mw != nil && !mw.IsDestroyed() {
			mw.Restore()
			mw.Show()
			mw.Focus()
			app.Focus()
			return
		}
		openMain()
		app.Focus()
	}

	app.WhenReady(func() {
		if iconData := runtimeAppIconPNG(); len(iconData) > 0 {
			_ = app.Dock.SetIcon(iconData)
		}
		_ = svc.initRuntime(context.Background())

		app.Dock.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{Label: "显示主窗口", Click: func(*mygo.MenuItem, *mygo.Window) {
				showOrOpenMain()
			}},
			{Label: "打开拾光", Click: func(*mygo.MenuItem, *mygo.Window) {
				_ = svc.OpenGlimmer(context.Background())
				app.Focus()
			}},
			{Label: "立即刷新实时数据", Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() {
					_, _ = svc.ctrl.RefreshLive(context.Background())
				}()
			}},
		}))

		trayMenu := mygo.NewMenu([]*mygo.MenuItem{
			{Label: "显示主窗口", Click: func(*mygo.MenuItem, *mygo.Window) {
				showOrOpenMain()
			}},
			{Label: "打开拾光", Click: func(*mygo.MenuItem, *mygo.Window) {
				_ = svc.OpenGlimmer(context.Background())
				app.Focus()
			}},
			{Label: "立即刷新实时数据", Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() {
					_, _ = svc.ctrl.RefreshLive(context.Background())
				}()
			}},
			mygo.Separator(),
			{Label: revealDataDirMenuLabel(), Click: func(*mygo.MenuItem, *mygo.Window) {
				_ = svc.ctrl.OpenWeComContainerDir()
			}},
			mygo.Separator(),
			{Label: "退出" + platform.AppName, Click: func(*mygo.MenuItem, *mygo.Window) {
				app.Quit()
			}},
		})
		if len(trayTemplateIconPNG) > 0 {
			if tr, err := mygo.NewTray(mygo.TrayOptions{
				ID:             "com.wememo.desktop.tray",
				Icon:           trayTemplateIconPNG,
				IconIsTemplate: true,
				ToolTip:        platform.AppName,
				Removable:      true,
				Menu:           trayMenu,
			}); err == nil {
				trayMu.Lock()
				tray = tr
				trayMu.Unlock()
			}
		}

		app.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{Role: mygo.RoleAppMenu},
			{Label: "文件", Submenu: []*mygo.MenuItem{
				{Label: "立即刷新实时数据", Accelerator: "CmdOrCtrl+R", Click: func(*mygo.MenuItem, *mygo.Window) {
					go func() {
						_, _ = svc.ctrl.RefreshLive(context.Background())
					}()
				}},
				{Label: "打开拾光", Accelerator: "CmdOrCtrl+Y", Click: func(*mygo.MenuItem, *mygo.Window) {
					_ = svc.OpenGlimmer(context.Background())
				}},
				mygo.Separator(),
				{Label: revealDataDirMenuLabel(), Click: func(*mygo.MenuItem, *mygo.Window) {
					_ = svc.ctrl.OpenWeComContainerDir()
				}},
				mygo.Separator(),
				{Role: mygo.RoleClose},
			}},
			{Role: mygo.RoleEditMenu},
			{Role: mygo.RoleWindowMenu},
		}))

		if openGlimmerOnly {
			_ = svc.OpenGlimmer(context.Background())
		} else {
			openMain()
		}
	})

	var quitConfirmed atomic.Bool
	var quitPromptOpen atomic.Bool

	app.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			showOrOpenMain()
		}
	})
	app.OnWindowAllClosed(func() {
		// On macOS, Cmd+W / closing the last window keeps the app alive in Dock & tray;
		// only Cmd+Q / explicit Quit exits the application.
		if runtime.GOOS != "darwin" {
			app.Quit()
		}
	})
	app.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if e.SessionEnding || quitConfirmed.Load() {
			return
		}
		e.PreventDefault()
		if !quitPromptOpen.CompareAndSwap(false, true) {
			return
		}
		go func() {
			defer quitPromptOpen.Store(false)
			parent := mygo.FocusedWindow()
			if parent == nil || parent.IsDestroyed() || !parent.IsVisible() {
				parent = svc.mainWindow()
				if parent != nil && (parent.IsDestroyed() || !parent.IsVisible()) {
					parent = nil
				}
			}
			detail := "退出后将停止本地只读镜像后台同步。"
			if runtime.GOOS == "darwin" {
				detail = "退出后将停止本地只读镜像后台同步；如仅需隐藏界面，可使用 ⌘W 关闭窗口。"
			}
			res, err := mygo.Dialog.Message(mygo.MessageOptions{
				Parent:        parent,
				Type:          mygo.MessageQuestion,
				Title:         "退出" + platform.AppName,
				Message:       "确定要退出" + platform.AppName + "吗？",
				Detail:        detail,
				Buttons:       []string{"退出", "取消"},
				DefaultButton: 0,
				CancelButton:  1,
			})
			if err == nil && res.Button == 0 {
				quitConfirmed.Store(true)
				app.Quit()
			}
		}()
	})
	app.OnQuitCanceled(func() {
		quitConfirmed.Store(false)
	})
	destroyTray := func() {
		trayMu.Lock()
		tr := tray
		tray = nil
		trayMu.Unlock()
		if tr != nil {
			tr.Destroy()
		}
	}

	// Handle SIGINT/SIGTERM (e.g. `mygo dev` hot-restart or Ctrl+C) cleanly so relate serve,
	// llama-server, and wememo-agent children are terminated and `.relate.writer` is released
	// immediately instead of being orphaned when the dev runner sends SIGKILL.
	if ctx != nil {
		go func() {
			<-ctx.Done()
			quitConfirmed.Store(true)
			svc.shutdown()
			destroyTray()
			app.Quit()
			time.Sleep(1500 * time.Millisecond)
			os.Exit(0)
		}()
	}

	app.OnQuit(func() {
		destroyTray()
		svc.shutdown()
	})

	return app.Run()
}

func runtimeAppIconPNG() []byte {
	if runtime.GOOS == "darwin" {
		return dockIconPNG
	}
	if len(taskbarIconPNG) > 0 {
		return taskbarIconPNG
	}
	return dockIconPNG
}

func revealDataDirMenuLabel() string {
	switch runtime.GOOS {
	case "darwin":
		return "在访达中查看行云数据目录"
	case "windows":
		return "在资源管理器中查看行云数据目录"
	default:
		return "查看行云数据目录"
	}
}
