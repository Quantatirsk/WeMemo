//go:build darwin

package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/permissionflow"
)

type fdaPoint struct{ X, Y float64 }
type fdaSize struct{ Width, Height float64 }
type fdaRect struct {
	Origin fdaPoint
	Size   fdaSize
}

type fdaBox struct{ X, Y, W, H float64 }

func (r fdaBox) ns() fdaRect       { return fdaRect{fdaPoint{r.X, r.Y}, fdaSize{r.W, r.H}} }
func (r fdaBox) maxX() float64     { return r.X + r.W }
func (r fdaBox) maxY() float64     { return r.Y + r.H }
func fromFDARect(r fdaRect) fdaBox { return fdaBox{r.Origin.X, r.Origin.Y, r.Size.Width, r.Size.Height} }

func (r fdaBox) intersects(o fdaBox) bool {
	return r.X < o.maxX() && o.X < r.maxX() && r.Y < o.maxY() && o.Y < r.maxY()
}

type fdaTextRun struct {
	text string
	bold bool
}

const (
	fdaAppKitPath         = "/System/Library/Frameworks/AppKit.framework/AppKit"
	fdaCoreGraphicsPath   = "/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics"
	fdaCoreFoundationPath = "/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"
	fdaLibObjCPath        = "/usr/lib/libobjc.A.dylib"

	fdaSettingsBundleID  = "com.apple.systempreferences"
	fdaOpenPanelBundleID = "com.apple.appkit.xpc.openAndSavePanelService"

	fdaStyleMaskBorderless         = 0
	fdaStyleMaskNonactivatingPanel = 1 << 7
	fdaBackingStoreBuffered        = 2
	// NSModalPanelWindowLevel (8) keeps the non-activating companion panel visible
	// alongside both System Settings and the "+" Finder open-panel sheet.
	fdaModalPanelWindowLevel        = 8
	fdaCollectionCanJoinAllSpaces   = 1 << 0
	fdaCollectionFullScreenAux      = 1 << 8
	fdaVisualEffectMaterialPopover  = 6
	fdaVisualEffectBlendingBehind   = 0
	fdaVisualEffectStateActive      = 1
	fdaBoxCustom                    = 4
	fdaNoTitle                      = 0
	fdaDragOperationCopy            = 1
	fdaDragOperationLink            = 2
	fdaDragOperationGeneric         = 4
	fdaDragOperationMask            = fdaDragOperationCopy | fdaDragOperationLink | fdaDragOperationGeneric
	fdaDraggingFormationNone        = 1
	fdaImageOnly                    = 1
	fdaImageResizingModeStretch     = 1
	fdaTextAlignmentCenter          = 2
	fdaCGWindowListOnScreenOnly     = 1 << 0
	fdaCGWindowListExcludeDesktop   = 1 << 4
	fdaCGEventSourceCombined        = 0
	fdaCGMouseButtonLeft            = 0
	fdaSettingsSidebarWidth         = 230.0
	fdaPanelMinWidth                = 280.0
	fdaScreenInset                  = 12.0
	fdaPanelPadding                 = 12.0
	fdaPanelRadius                  = 16.0
	fdaCardHeight                   = 48.0
	fdaIconSize                     = 32.0
	fdaCloseSize                    = 18.0
	fdaDragIconSize                 = 56.0
	fdaTrackInterval                = time.Second / 30
	fdaPollInterval                 = 250 * time.Millisecond
	fdaSettingsMisses               = 15
	fdaSettingsWait                 = 10 * time.Second
)

var (
	fdaCoreOnce sync.Once
	fdaCoreErr  error

	fdaCGWindowListCopyWindowInfo func(option, relativeTo uint32) objc.ID
	fdaCGEventSourceButtonState   func(state int32, button uint32) bool
	fdaCFRelease                  func(obj objc.ID)
	fdaSendUint                   func(obj objc.ID, s objc.SEL) uint
	fdaSendInt                    func(obj objc.ID, s objc.SEL) int
	fdaSendFloat                  func(obj objc.ID, s objc.SEL) float64
	fdaPoolPush, fdaPoolPop       uintptr
	fdaMacMajor                   int

	fdaClassesOnce sync.Once
	fdaClassesErr  error

	fdaActive   *fdaGuideFlow
	fdaDragging atomic.Bool

	fdaFlowMu   sync.Mutex
	fdaLastFlow *fdaGuideFlow
)

func fdaSel(name string) objc.SEL { return objc.RegisterName(name) }
func fdaClass(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

func fdaCStr(s string) *byte {
	b := append([]byte(s), 0)
	return &b[0]
}

func fdaNSString(s string) objc.ID {
	return fdaClass("NSString").Send(fdaSel("stringWithUTF8String:"), fdaCStr(s))
}

func fdaGoString(s objc.ID) string {
	if s == 0 {
		return ""
	}
	p := objc.Send[unsafe.Pointer](s, fdaSel("UTF8String"))
	if p == nil {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(p, n)) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(p), n))
}

func fdaWithPool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p, _, _ := purego.SyscallN(fdaPoolPush)
	defer purego.SyscallN(fdaPoolPop, p)
	fn()
}

func fdaLoadCore() error {
	fdaCoreOnce.Do(func() {
		libs := map[string]uintptr{}
		for _, path := range []string{fdaAppKitPath, fdaCoreGraphicsPath, fdaCoreFoundationPath, fdaLibObjCPath} {
			h, err := purego.Dlopen(path, purego.RTLD_LAZY|purego.RTLD_GLOBAL)
			if err != nil {
				fdaCoreErr = fmt.Errorf("fda guide: %w", err)
				return
			}
			libs[path] = h
		}
		for _, fn := range []struct {
			ptr       any
			lib, name string
		}{
			{&fdaCGWindowListCopyWindowInfo, fdaCoreGraphicsPath, "CGWindowListCopyWindowInfo"},
			{&fdaCGEventSourceButtonState, fdaCoreGraphicsPath, "CGEventSourceButtonState"},
			{&fdaCFRelease, fdaCoreFoundationPath, "CFRelease"},
		} {
			p, err := purego.Dlsym(libs[fn.lib], fn.name)
			if err != nil {
				fdaCoreErr = fmt.Errorf("fda guide: missing %s: %w", fn.name, err)
				return
			}
			purego.RegisterFunc(fn.ptr, p)
		}
		msgSend, err := purego.Dlsym(libs[fdaLibObjCPath], "objc_msgSend")
		if err != nil {
			fdaCoreErr = fmt.Errorf("fda guide: %w", err)
			return
		}
		purego.RegisterFunc(&fdaSendUint, msgSend)
		purego.RegisterFunc(&fdaSendInt, msgSend)
		purego.RegisterFunc(&fdaSendFloat, msgSend)
		fdaPoolPush, _ = purego.Dlsym(libs[fdaLibObjCPath], "objc_autoreleasePoolPush")
		fdaPoolPop, _ = purego.Dlsym(libs[fdaLibObjCPath], "objc_autoreleasePoolPop")
		fdaWithPool(func() {
			type osVersion struct{ Major, Minor, Patch int }
			info := fdaClass("NSProcessInfo").Send(fdaSel("processInfo"))
			fdaMacMajor = objc.Send[osVersion](info, fdaSel("operatingSystemVersion")).Major
		})
	})
	return fdaCoreErr
}

type fdaGuideFlow struct {
	app, name  string
	stop       chan struct{}
	stopOnce   sync.Once
	panel      objc.ID
	views      fdaPanelViews
	labelH     float64
	shown      bool
	dragOrigin fdaPoint
	dragBegan  bool
}

type fdaPanelViews struct {
	border, label, close, cardBox, icon, name, hint, hand, card objc.ID
}

func (f *fdaGuideFlow) close() { f.stopOnce.Do(func() { close(f.stop) }) }

func fdaRegisterClasses() error {
	fdaClassesOnce.Do(func() {
		source := objc.GetProtocol("NSDraggingSource")
		var protocols []*objc.Protocol
		if source != nil {
			protocols = append(protocols, source)
		}
		_, fdaClassesErr = objc.RegisterClass("WeMemoFDADragView", objc.GetClass("NSView"), protocols, nil, []objc.MethodDef{
			{Cmd: fdaSel("mouseDown:"), Fn: fdaCardMouseDown},
			{Cmd: fdaSel("mouseDragged:"), Fn: fdaCardMouseDragged},
			{Cmd: fdaSel("mouseUp:"), Fn: fdaCardMouseUp},
			{Cmd: fdaSel("acceptsFirstMouse:"), Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
			{Cmd: fdaSel("mouseDownCanMoveWindow"), Fn: func(objc.ID, objc.SEL) bool { return false }},
			{Cmd: fdaSel("resetCursorRects"), Fn: fdaCardResetCursorRects},
			{Cmd: fdaSel("draggingSession:sourceOperationMaskForDraggingContext:"), Fn: func(objc.ID, objc.SEL, objc.ID, int) uint { return fdaDragOperationMask }},
			{Cmd: fdaSel("ignoreModifierKeysForDraggingSession:"), Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
		})
		if fdaClassesErr != nil {
			return
		}
		_, fdaClassesErr = objc.RegisterClass("WeMemoFDACloseTarget", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: fdaSel("close:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
				if fdaActive != nil {
					fdaActive.close()
				}
			}},
		})
	})
	return fdaClassesErr
}

// fdaNativeFileURL creates an authentic NSURL implementing NSPasteboardWriting
// identically to Finder and Electron startDrag so macOS "+" NSOpenPanel sheets
// (macOS 27+) and System Settings lists (macOS 13–26) accept drops cleanly.
func fdaNativeFileURL(path string) objc.ID {
	isDir := false
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		isDir = true
	}
	return fdaClass("NSURL").Send(fdaSel("fileURLWithPath:isDirectory:"), fdaNSString(path), isDir)
}

func fdaPanelTextRuns(appName string, macMajor int) []fdaTextRun {
	if macMajor >= 27 {
		return []fdaTextRun{
			{text: "① 在系统设置点进「"},
			{text: "完全磁盘访问权限", bold: true},
			{text: "」→ ② 点左下角「"},
			{text: "+", bold: true},
			{text: "」展开访达选框 → ③ 将下方 "},
			{text: appName, bold: true},
			{text: " 拖进访达选框并点「打开」"},
		}
	}
	return []fdaTextRun{
		{text: "将下方 "},
		{text: appName, bold: true},
		{text: " 拖入上方「"},
		{text: "完全磁盘访问权限", bold: true},
		{text: "」列表（或点左下角「"},
		{text: "+", bold: true},
		{text: "」后拖进访达选框）"},
	}
}

func fdaDragHintText(macMajor int) string {
	if macMajor >= 27 {
		return "拖进「+」选框"
	}
	return "按住拖入"
}

func fdaSettingsURLs(macMajor int) (primary, fallback string) {
	legacy := "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles"
	if macMajor >= 13 {
		return "x-apple.systempreferences:com.apple.settings.PrivacySecurity.extension?Privacy_AllFiles", legacy
	}
	return legacy, ""
}

func openFullDiskAccessSettings() error {
	if err := fdaLoadCore(); err != nil {
		return err
	}
	primary, fallback := fdaSettingsURLs(fdaMacMajor)
	ok := false
	mygo.RunOnMain(func() {
		fdaWithPool(func() {
			ws := fdaClass("NSWorkspace").Send(fdaSel("sharedWorkspace"))
			u := fdaClass("NSURL").Send(fdaSel("URLWithString:"), fdaNSString(primary))
			ok = objc.Send[bool](ws, fdaSel("openURL:"), u)
			if !ok && fallback != "" {
				u2 := fdaClass("NSURL").Send(fdaSel("URLWithString:"), fdaNSString(fallback))
				ok = objc.Send[bool](ws, fdaSel("openURL:"), u2)
			}
		})
	})
	if !ok {
		return fmt.Errorf("无法打开系统设置：%s", primary)
	}
	return nil
}

func fdaCardResetCursorRects(self objc.ID, _ objc.SEL) {
	bounds := objc.Send[fdaRect](self, fdaSel("bounds"))
	self.Send(fdaSel("addCursorRect:cursor:"), bounds, fdaClass("NSCursor").Send(fdaSel("openHandCursor")))
}

func fdaCardMouseDown(_ objc.ID, _ objc.SEL, event objc.ID) {
	if fdaActive == nil {
		return
	}
	fdaActive.dragOrigin = objc.Send[fdaPoint](event, fdaSel("locationInWindow"))
	fdaActive.dragBegan = false
}

func fdaCardMouseUp(objc.ID, objc.SEL, objc.ID) {
	if fdaActive != nil {
		fdaActive.dragBegan = false
	}
}

func fdaCardMouseDragged(self objc.ID, _ objc.SEL, event objc.ID) {
	f := fdaActive
	if f == nil || f.dragBegan {
		return
	}
	at := objc.Send[fdaPoint](event, fdaSel("locationInWindow"))
	if math.Hypot(at.X-f.dragOrigin.X, at.Y-f.dragOrigin.Y) <= 4 {
		return
	}
	f.dragBegan = true
	fileURL := fdaNativeFileURL(f.app)
	item := fdaClass("NSDraggingItem").Send(fdaSel("alloc")).Send(fdaSel("initWithPasteboardWriter:"), fileURL)
	icon := fdaClass("NSWorkspace").Send(fdaSel("sharedWorkspace")).Send(fdaSel("iconForFile:"), fdaNSString(f.app))
	icon.Send(fdaSel("setSize:"), fdaSize{fdaDragIconSize, fdaDragIconSize})
	p := objc.Send[fdaPoint](self, fdaSel("convertPoint:fromView:"), at, objc.ID(0))
	item.Send(fdaSel("setDraggingFrame:contents:"), fdaRect{
		Origin: fdaPoint{p.X - fdaDragIconSize/2, p.Y - fdaDragIconSize/2},
		Size:   fdaSize{fdaDragIconSize, fdaDragIconSize},
	}, icon)
	session := self.Send(fdaSel("beginDraggingSessionWithItems:event:source:"), fdaClass("NSArray").Send(fdaSel("arrayWithObject:"), item), event, self)
	session.Send(fdaSel("setAnimatesToStartingPositionsOnCancelOrFail:"), true)
	session.Send(fdaSel("setDraggingFormation:"), fdaDraggingFormationNone)
	item.Send(fdaSel("release"))

	fdaDragging.Store(true)
	f.panel.Send(fdaSel("setIgnoresMouseEvents:"), true)
	f.panel.Send(fdaSel("setAlphaValue:"), 0.72)
}

func (f *fdaGuideFlow) endDrag() {
	fdaDragging.Store(false)
	f.dragBegan = false
	if f.panel != 0 {
		f.panel.Send(fdaSel("setIgnoresMouseEvents:"), false)
		f.panel.Send(fdaSel("setAlphaValue:"), 1.0)
	}
}

func fdaDefaultAppPath() string {
	var path string
	fdaWithPool(func() {
		path = fdaGoString(fdaClass("NSBundle").Send(fdaSel("mainBundle")).Send(fdaSel("bundlePath")))
	})
	if strings.HasSuffix(path, ".app") {
		return path
	}
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return path
}

func runFullDiskAccessGuide(ctx context.Context, appPath, displayName string) (permissionflow.Status, error) {
	if err := fdaLoadCore(); err != nil {
		return permissionflow.Unknown, err
	}
	if err := fdaRegisterClasses(); err != nil {
		return permissionflow.Unknown, err
	}

	resolvedApp := strings.TrimSpace(appPath)
	if resolvedApp == "" {
		resolvedApp = fdaDefaultAppPath()
	}
	if realPath, err := filepath.EvalSymlinks(resolvedApp); err == nil && realPath != "" {
		resolvedApp = realPath
	}
	name := strings.TrimSpace(displayName)
	if name == "" {
		base := filepath.Base(filepath.Clean(resolvedApp))
		name = strings.TrimSuffix(base, filepath.Ext(base))
	}

	f := &fdaGuideFlow{
		app:  resolvedApp,
		name: name,
		stop: make(chan struct{}),
	}

	fdaFlowMu.Lock()
	if fdaLastFlow != nil {
		fdaLastFlow.close()
	}
	fdaLastFlow = f
	fdaFlowMu.Unlock()
	defer func() {
		fdaFlowMu.Lock()
		if fdaLastFlow == f {
			fdaLastFlow = nil
		}
		fdaFlowMu.Unlock()
		mygo.RunOnMain(f.destroy)
	}()

	if err := openFullDiskAccessSettings(); err != nil {
		return permissionflow.Unknown, err
	}

	var (
		ticker       = time.NewTicker(fdaTrackInterval)
		started      = time.Now()
		seen         bool
		misses       int
		lastFrame    fdaBox
		wasVisible   bool
		ticks        int
		firstFrameAt time.Time
		reopened     bool
	)
	defer ticker.Stop()

	for {
		if ticks%int(fdaPollInterval/fdaTrackInterval) == 0 {
			if st, err := permissionflow.Check(permissionflow.FullDiskAccess); err != nil || st == permissionflow.Granted {
				return st, err
			}
		}
		ticks++

		pid, settingsActive := fdaSettingsProcess()
		switch {
		case pid != 0:
			seen, misses = true, 0
		case seen:
			if misses++; misses >= fdaSettingsMisses {
				return permissionflow.Check(permissionflow.FullDiskAccess)
			}
		case time.Since(started) > fdaSettingsWait:
			return permissionflow.Check(permissionflow.FullDiskAccess)
		}

		if fdaDragging.Load() && !fdaCGEventSourceButtonState(fdaCGEventSourceCombined, fdaCGMouseButtonLeft) {
			mygo.RunOnMain(f.endDrag)
		}

		if pid != 0 {
			show := settingsActive || fdaDragging.Load()
			if frame, ok := fdaSettingsFrame(pid); ok {
				if firstFrameAt.IsZero() {
					firstFrameAt = time.Now()
				} else if !reopened && time.Since(firstFrameAt) >= 650*time.Millisecond {
					reopened = true
					go func() { _ = openFullDiskAccessSettings() }()
				}
				if frame != lastFrame || show != wasVisible {
					lastFrame, wasVisible = frame, show
					mygo.RunOnMain(func() { f.place(frame, show) })
				}
			}
		}

		select {
		case <-ctx.Done():
			st, _ := permissionflow.Check(permissionflow.FullDiskAccess)
			return st, ctx.Err()
		case <-f.stop:
			return permissionflow.Check(permissionflow.FullDiskAccess)
		case <-ticker.C:
		}
	}
}

func fdaSettingsProcess() (pid int32, active bool) {
	fdaWithPool(func() {
		apps := fdaClass("NSRunningApplication").Send(fdaSel("runningApplicationsWithBundleIdentifier:"), fdaNSString(fdaSettingsBundleID))
		if fdaSendUint(apps, fdaSel("count")) == 0 {
			return
		}
		app := apps.Send(fdaSel("firstObject"))
		pid = int32(fdaSendInt(app, fdaSel("processIdentifier")))

		front := fdaClass("NSWorkspace").Send(fdaSel("sharedWorkspace")).Send(fdaSel("frontmostApplication"))
		if front == 0 {
			return
		}
		if int32(fdaSendInt(front, fdaSel("processIdentifier"))) == pid {
			active = true
			return
		}
		frontBundle := fdaGoString(front.Send(fdaSel("bundleIdentifier")))
		if frontBundle == fdaOpenPanelBundleID {
			active = true
		}
	})
	return pid, active
}

func fdaSettingsFrame(pid int32) (best fdaBox, ok bool) {
	fdaWithPool(func() {
		list := fdaCGWindowListCopyWindowInfo(fdaCGWindowListOnScreenOnly|fdaCGWindowListExcludeDesktop, 0)
		if list == 0 {
			return
		}
		defer fdaCFRelease(list)

		kPID := fdaNSString("kCGWindowOwnerPID")
		kLayer := fdaNSString("kCGWindowLayer")
		kAlpha := fdaNSString("kCGWindowAlpha")
		kBounds := fdaNSString("kCGWindowBounds")

		n := fdaSendUint(list, fdaSel("count"))
		for i := range n {
			w := list.Send(fdaSel("objectAtIndex:"), i)
			if v := w.Send(fdaSel("objectForKey:"), kPID); v == 0 || int32(fdaSendInt(v, fdaSel("integerValue"))) != pid {
				continue
			}
			if v := w.Send(fdaSel("objectForKey:"), kLayer); v != 0 && fdaSendInt(v, fdaSel("integerValue")) != 0 {
				continue
			}
			if v := w.Send(fdaSel("objectForKey:"), kAlpha); v != 0 && fdaSendFloat(v, fdaSel("doubleValue")) <= 0 {
				continue
			}
			b := w.Send(fdaSel("objectForKey:"), kBounds)
			if b == 0 {
				continue
			}
			num := func(k string) float64 {
				v := b.Send(fdaSel("objectForKey:"), fdaNSString(k))
				if v == 0 {
					return 0
				}
				return fdaSendFloat(v, fdaSel("doubleValue"))
			}
			cand := fdaBox{num("X"), num("Y"), num("Width"), num("Height")}
			if cand.W <= 320 || cand.H <= 240 {
				continue
			}
			if !ok || cand.W*cand.H > best.W*best.H {
				best, ok = cand, true
			}
		}
	})
	return best, ok
}

func (f *fdaGuideFlow) place(frame fdaBox, show bool) {
	if !show {
		if f.panel != 0 && f.shown {
			f.panel.Send(fdaSel("orderOut:"), objc.ID(0))
			f.shown = false
		}
		return
	}
	fdaWithPool(func() {
		screens := fdaClass("NSScreen").Send(fdaSel("screens"))
		n := objc.Send[uint](screens, fdaSel("count"))
		if n == 0 {
			return
		}
		mainHeight := objc.Send[fdaRect](screens.Send(fdaSel("objectAtIndex:"), uint(0)), fdaSel("frame")).Size.Height
		settings := fdaBox{X: frame.X, Y: mainHeight - frame.Y - frame.H, W: frame.W, H: frame.H}

		var bestScreen fdaBox
		bestArea := -1.0
		for i := range n {
			vis := fromFDARect(objc.Send[fdaRect](screens.Send(fdaSel("objectAtIndex:"), i), fdaSel("visibleFrame")))
			if i == 0 {
				bestScreen = vis
			}
			if !settings.intersects(vis) {
				continue
			}
			w := min(settings.maxX(), vis.maxX()) - max(settings.X, vis.X)
			h := min(settings.maxY(), vis.maxY()) - max(settings.Y, vis.Y)
			if w*h > bestArea {
				bestScreen, bestArea = vis, w*h
			}
		}

		panelW := min(max(fdaPanelMinWidth, settings.W-fdaSettingsSidebarWidth), bestScreen.W-2*fdaScreenInset)
		if f.panel == 0 {
			f.build(panelW)
		}
		f.layout(panelW)
		h := fdaPanelPadding + f.labelH + 8 + fdaCardHeight + fdaPanelPadding
		x := settings.X + fdaSettingsSidebarWidth
		y := settings.Y - h
		x = max(bestScreen.X+fdaScreenInset, min(x, bestScreen.maxX()-panelW-fdaScreenInset))
		y = max(bestScreen.Y+fdaScreenInset, min(y, bestScreen.maxY()-h-fdaScreenInset))
		target := fdaBox{X: x, Y: y, W: panelW, H: h}

		f.panel.Send(fdaSel("setFrame:display:"), target.ns(), true)
		f.panel.Send(fdaSel("invalidateShadow"))
		if !f.shown {
			f.panel.Send(fdaSel("orderFrontRegardless"))
			f.shown = true
		}
		fdaActive = f
	})
}

func (f *fdaGuideFlow) build(w float64) {
	panel := fdaClass("NSPanel").Send(fdaSel("alloc")).Send(fdaSel("initWithContentRect:styleMask:backing:defer:"),
		fdaRect{Size: fdaSize{w, 120}}, uint(fdaStyleMaskBorderless|fdaStyleMaskNonactivatingPanel), uint(fdaBackingStoreBuffered), false)
	panel.Send(fdaSel("setLevel:"), fdaModalPanelWindowLevel)
	panel.Send(fdaSel("setReleasedWhenClosed:"), false)
	panel.Send(fdaSel("setOpaque:"), false)
	panel.Send(fdaSel("setBackgroundColor:"), fdaClass("NSColor").Send(fdaSel("clearColor")))
	panel.Send(fdaSel("setHasShadow:"), true)
	panel.Send(fdaSel("setHidesOnDeactivate:"), false)
	panel.Send(fdaSel("setCollectionBehavior:"), uint(fdaCollectionCanJoinAllSpaces|fdaCollectionFullScreenAux))
	panel.Send(fdaSel("setMovableByWindowBackground:"), false)

	effect := fdaClass("NSVisualEffectView").Send(fdaSel("alloc")).Send(fdaSel("initWithFrame:"), fdaRect{})
	effect.Send(fdaSel("setMaterial:"), fdaVisualEffectMaterialPopover)
	effect.Send(fdaSel("setBlendingMode:"), fdaVisualEffectBlendingBehind)
	effect.Send(fdaSel("setState:"), fdaVisualEffectStateActive)
	mask := fdaRoundedMask(fdaPanelRadius)
	effect.Send(fdaSel("setMaskImage:"), mask)
	mask.Send(fdaSel("release"))
	panel.Send(fdaSel("setContentView:"), effect)
	effect.Send(fdaSel("release"))

	color := func(name string) objc.ID { return fdaClass("NSColor").Send(fdaSel(name)) }
	v := &f.views
	v.border = fdaNewBox(color("clearColor"), fdaPanelRadius)
	effect.Send(fdaSel("addSubview:"), v.border)
	v.border.Send(fdaSel("release"))

	label := fdaClass("NSTextField").Send(fdaSel("wrappingLabelWithString:"), fdaNSString(""))
	text := fdaClass("NSMutableAttributedString").Send(fdaSel("alloc")).Send(fdaSel("init"))
	for _, r := range fdaPanelTextRuns(f.name, fdaMacMajor) {
		font := fdaClass("NSFont").Send(fdaSel("systemFontOfSize:"), 12.5)
		if r.bold {
			font = fdaClass("NSFont").Send(fdaSel("boldSystemFontOfSize:"), 12.5)
		}
		attrs := fdaClass("NSMutableDictionary").Send(fdaSel("dictionary"))
		attrs.Send(fdaSel("setObject:forKey:"), font, fdaNSString("NSFont"))
		attrs.Send(fdaSel("setObject:forKey:"), color("labelColor"), fdaNSString("NSColor"))
		part := fdaClass("NSAttributedString").Send(fdaSel("alloc")).Send(fdaSel("initWithString:attributes:"), fdaNSString(r.text), attrs)
		text.Send(fdaSel("appendAttributedString:"), part)
		part.Send(fdaSel("release"))
	}
	label.Send(fdaSel("setAttributedStringValue:"), text)
	text.Send(fdaSel("release"))
	effect.Send(fdaSel("addSubview:"), label)
	v.label = label

	closeBtn := fdaClass("NSButton").Send(fdaSel("alloc")).Send(fdaSel("initWithFrame:"), fdaRect{})
	closeBtn.Send(fdaSel("setBordered:"), false)
	closeBtn.Send(fdaSel("setImagePosition:"), fdaImageOnly)
	if img := fdaSymbol("xmark.circle.fill", "关闭"); img != 0 {
		closeBtn.Send(fdaSel("setImage:"), img)
		closeBtn.Send(fdaSel("setContentTintColor:"), color("secondaryLabelColor"))
	} else {
		closeBtn.Send(fdaSel("setTitle:"), fdaNSString("✕"))
	}
	target := fdaClass("WeMemoFDACloseTarget").Send(fdaSel("alloc")).Send(fdaSel("init"))
	closeBtn.Send(fdaSel("setTarget:"), target)
	closeBtn.Send(fdaSel("setAction:"), fdaSel("close:"))
	effect.Send(fdaSel("addSubview:"), closeBtn)
	closeBtn.Send(fdaSel("release"))
	v.close = closeBtn

	cardBox := fdaNewBox(color("controlBackgroundColor").Send(fdaSel("colorWithAlphaComponent:"), 0.7), 10)
	effect.Send(fdaSel("addSubview:"), cardBox)
	cardBox.Send(fdaSel("release"))
	v.cardBox = cardBox

	icon := fdaClass("NSImageView").Send(fdaSel("imageViewWithImage:"),
		fdaClass("NSWorkspace").Send(fdaSel("sharedWorkspace")).Send(fdaSel("iconForFile:"), fdaNSString(f.app)))
	effect.Send(fdaSel("addSubview:"), icon)
	v.icon = icon

	nameView := fdaClass("NSTextField").Send(fdaSel("labelWithString:"), fdaNSString(f.name))
	nameView.Send(fdaSel("setFont:"), fdaClass("NSFont").Send(fdaSel("boldSystemFontOfSize:"), 14.5))
	effect.Send(fdaSel("addSubview:"), nameView)
	v.name = nameView

	hint := fdaClass("NSTextField").Send(fdaSel("labelWithString:"), fdaNSString(fdaDragHintText(fdaMacMajor)))
	hint.Send(fdaSel("setFont:"), fdaClass("NSFont").Send(fdaSel("systemFontOfSize:"), 9.5))
	hint.Send(fdaSel("setTextColor:"), color("secondaryLabelColor"))
	hint.Send(fdaSel("setAlignment:"), fdaTextAlignmentCenter)
	effect.Send(fdaSel("addSubview:"), hint)
	v.hint = hint

	if img := fdaSymbol("hand.draw", "拖拽"); img != 0 {
		hand := fdaClass("NSImageView").Send(fdaSel("imageViewWithImage:"), img)
		hand.Send(fdaSel("setContentTintColor:"), color("secondaryLabelColor"))
		effect.Send(fdaSel("addSubview:"), hand)
		v.hand = hand
	}

	card := fdaClass("WeMemoFDADragView").Send(fdaSel("alloc")).Send(fdaSel("initWithFrame:"), fdaRect{})
	effect.Send(fdaSel("addSubview:"), card)
	card.Send(fdaSel("release"))
	v.card = card
	f.panel = panel
}

func fdaRoundedMask(radius float64) objc.ID {
	side := 2*radius + 1
	img := fdaClass("NSImage").Send(fdaSel("alloc")).Send(fdaSel("initWithSize:"), fdaSize{side, side})
	img.Send(fdaSel("lockFocus"))
	fdaClass("NSColor").Send(fdaSel("blackColor")).Send(fdaSel("set"))
	fdaClass("NSBezierPath").Send(fdaSel("bezierPathWithRoundedRect:xRadius:yRadius:"), fdaRect{Size: fdaSize{side, side}}, radius, radius).Send(fdaSel("fill"))
	img.Send(fdaSel("unlockFocus"))
	type nsEdgeInsets struct{ Top, Left, Bottom, Right float64 }
	img.Send(fdaSel("setCapInsets:"), nsEdgeInsets{radius, radius, radius, radius})
	img.Send(fdaSel("setResizingMode:"), fdaImageResizingModeStretch)
	return img
}

func fdaNewBox(fill objc.ID, radius float64) objc.ID {
	box := fdaClass("NSBox").Send(fdaSel("alloc")).Send(fdaSel("initWithFrame:"), fdaRect{})
	box.Send(fdaSel("setBoxType:"), fdaBoxCustom)
	box.Send(fdaSel("setTitlePosition:"), fdaNoTitle)
	box.Send(fdaSel("setBorderWidth:"), 1.0)
	box.Send(fdaSel("setCornerRadius:"), radius)
	box.Send(fdaSel("setBorderColor:"), fdaClass("NSColor").Send(fdaSel("separatorColor")))
	box.Send(fdaSel("setFillColor:"), fill)
	return box
}

func fdaSymbol(name, description string) objc.ID {
	img := fdaClass("NSImage")
	if !objc.Send[bool](img, fdaSel("respondsToSelector:"), fdaSel("imageWithSystemSymbolName:accessibilityDescription:")) {
		return 0
	}
	return img.Send(fdaSel("imageWithSystemSymbolName:accessibilityDescription:"), fdaNSString(name), fdaNSString(description))
}

func (f *fdaGuideFlow) layout(w float64) {
	v := &f.views
	textW := w - 2*fdaPanelPadding - fdaCloseSize - 6
	v.label.Send(fdaSel("setPreferredMaxLayoutWidth:"), textW)
	f.labelH = math.Ceil(objc.Send[fdaSize](v.label, fdaSel("fittingSize")).Height)
	h := fdaPanelPadding + f.labelH + 8 + fdaCardHeight + fdaPanelPadding
	set := func(view objc.ID, r fdaBox) {
		if view != 0 {
			view.Send(fdaSel("setFrame:"), r.ns())
		}
	}
	card := fdaBox{fdaPanelPadding, fdaPanelPadding, w - 2*fdaPanelPadding, fdaCardHeight}
	hintW := 78.0
	set(v.border, fdaBox{0, 0, w, h})
	set(v.label, fdaBox{fdaPanelPadding, h - fdaPanelPadding - f.labelH, textW, f.labelH})
	set(v.close, fdaBox{w - fdaPanelPadding - fdaCloseSize, h - fdaPanelPadding - fdaCloseSize + 2, fdaCloseSize, fdaCloseSize})
	set(v.cardBox, card)
	set(v.icon, fdaBox{card.X + 8, card.Y + (fdaCardHeight-fdaIconSize)/2, fdaIconSize, fdaIconSize})
	set(v.name, fdaBox{card.X + 8 + fdaIconSize + 8, card.Y + (fdaCardHeight-20)/2, card.W - fdaIconSize - hintW - 24, 20})
	set(v.hand, fdaBox{card.maxX() - hintW/2 - 12, card.Y + 20, 24, 18})
	set(v.hint, fdaBox{card.maxX() - hintW - 4, card.Y + 5, hintW, 13})
	set(v.card, card)
	f.panel.Send(fdaSel("invalidateCursorRectsForView:"), v.card)
}

func (f *fdaGuideFlow) destroy() {
	if fdaActive == f {
		fdaActive = nil
		fdaDragging.Store(false)
	}
	if f.panel == 0 {
		return
	}
	f.panel.Send(fdaSel("orderOut:"), objc.ID(0))
	f.panel.Send(fdaSel("close"))
	f.panel.Send(fdaSel("release"))
	f.panel, f.views = 0, fdaPanelViews{}
}
