//go:build windows

package main

import (
	"embed"
	"log"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 托盘（系统托盘图标）：点 × 关闭窗口后驻留右下角，单击显示窗口，右键弹「打开窗口 / 退出」。
// 只在桌面窗口模式启用；窗口被系统关闭（注销/关机）时一切照旧退出——以系统为主。

//go:embed assets/icon.ico
var trayIconFS embed.FS

// trayIconBytes 读嵌入的 .ico 字节（CreateIconFromResourceEx 需要原始字节流）。
func trayIconBytes() []byte {
	data, err := trayIconFS.ReadFile("assets/icon.ico")
	if err != nil {
		return nil
	}
	return data
}

var (
	procShellNotifyIconW    = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	procShowWindow          = windows.NewLazySystemDLL("user32.dll").NewProc("ShowWindow")
	procSetForegroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("SetForegroundWindow")
	procCallWindowProcW     = windows.NewLazySystemDLL("user32.dll").NewProc("CallWindowProcW")
	procGetWindowLongPtrW   = windows.NewLazySystemDLL("user32.dll").NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW   = windows.NewLazySystemDLL("user32.dll").NewProc("SetWindowLongPtrW")
	procCreatePopupMenuW    = windows.NewLazySystemDLL("user32.dll").NewProc("CreatePopupMenuW")
	procAppendMenuW         = windows.NewLazySystemDLL("user32.dll").NewProc("AppendMenuW")
	procTrackPopupMenu      = windows.NewLazySystemDLL("user32.dll").NewProc("TrackPopupMenuW")
	procDestroyMenu         = windows.NewLazySystemDLL("user32.dll").NewProc("DestroyMenu")
	procPostMessageW        = windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW")
	procCreateIconFromResEx = windows.NewLazySystemDLL("user32.dll").NewProc("CreateIconFromResourceEx") // 注意：无 W 后缀，按原始字节解析
	procLoadIconW           = windows.NewLazySystemDLL("user32.dll").NewProc("LoadIconW")
	procDefWindowProcW      = windows.NewLazySystemDLL("user32.dll").NewProc("DefWindowProcW")
)

const (
	wmUserBase        = 0x0400
	trayCallbackMsg   = wmUserBase + 0x500 // 托盘回调消息 id（避开库内部用的 WM_USER 段）
	trayCmdShowWindow = 1
	trayCmdQuit       = 2
	gwlpWndProc       = ^uintptr(0) - 3 // GWLP_WNDPROC = -4
	swShow            = 5               // SW_SHOW
	swHide            = 0               // SW_HIDE
	nifMessage        = 0x00000001      // NIF_MESSAGE
	nifIcon           = 0x00000002      // NIF_ICON
	nifTip            = 0x00000004      // NIF_TIP
	tpmReturnCmd      = 0x00000100
	tpmRightButton    = 0x00000002
	mfString          = 0x00000000
	idiApplication    = 32512
	iconVersion       = 0x00030000 // CreateIconFromResourceEx 的图标版本
)

// notifyIconData 对应 winuser.h 的 NOTIFYICONDATAW（用到 guidItem 为止的旧版布局，
// Shell_NotifyIconW 按 cbSize 识别，越界字段不会被读到）。
type notifyIconData struct {
	CbSize      uint32
	HWnd        windows.Handle
	UID         uint32
	UFlags      uint32
	CallbackMsg uint32
	HIcon       windows.Handle
	SzTip       [128]uint16
	DwState     uint32
	DwStateMask uint32
	SzInfo      [256]uint16
	UTimeout    uint32
	SzInfoTitle [64]uint16
	DwInfoFlags uint32
	GuidItem    [16]byte
}

// tray 管理托盘图标与主窗口的显示/退出回调。全部调用都发生在窗口消息循环线程，
// 不需要加锁。直接用主窗口 HWND 做托盘消息窗口，不创建独立消息窗口。
type tray struct {
	winHwnd   windows.Handle // 被子类化的主窗口（同时作为托盘消息窗口）
	origProc  uintptr        // 主窗口原始窗口过程
	iconAdded bool
	icon      windows.Handle
}

// trayInstance 全局实例：desktop_windows.go 在窗口创建后 start，
// 消息循环线程内读写，不需要锁。
var trayInstance tray

// makeTrayIcon 从嵌入的 .ico 构造 HICON。CreateIconFromResourceEx 需要的是
// 单个图标的 DIB 数据（BITMAPINFOHEADER 开头），不是整个 .ico 文件——
// 传整个文件（目录+多图像）必然失败。按 ICO 目录选最接近 32×32 的条目
// （托盘标准尺寸），失败时退回系统默认图标（诚实降级，而不是托盘没图标）。
func makeTrayIcon() windows.Handle {
	ico := trayIconBytes()
	if len(ico) < 6 {
		return 0
	}
	count := int(uint16(ico[4]) | uint16(ico[5])<<8)
	var bestOff, bestSz uint32
	bestDiff := 1 << 30
	for i := 0; i < count; i++ {
		off := 6 + i*16
		if off+16 > len(ico) {
			break
		}
		w := int(ico[off])
		if w == 0 {
			w = 256
		}
		imageOff := uint32(ico[off+12]) | uint32(ico[off+13])<<8 | uint32(ico[off+14])<<16 | uint32(ico[off+15])<<24
		imageSz := uint32(ico[off+8]) | uint32(ico[off+9])<<8 | uint32(ico[off+10])<<16 | uint32(ico[off+11])<<24
		if imageOff+imageSz > uint32(len(ico)) || imageSz < 40 {
			continue
		}
		diff := w - 32
		if diff < 0 {
			diff = -diff
		}
		if diff < bestDiff {
			bestDiff = diff
			bestOff = imageOff
			bestSz = imageSz
		}
	}
	if bestSz > 0 {
		// (presbits, dwResSize, fIcon=1, dwVersion=0x30000, cx, cy, Usage=0)
		h, _, _ := procCreateIconFromResEx.Call(
			uintptr(unsafe.Pointer(&ico[bestOff])),
			uintptr(bestSz),
			1,
			iconVersion,
			0, 0, 0)
		if h != 0 {
			return windows.Handle(h)
		}
	}
	h, _, _ := procLoadIconW.Call(0, uintptr(idiApplication))
	return windows.Handle(h)
}

// start 子类化主窗口（吞掉 WM_CLOSE）、加入托盘图标。
// 直接用主窗口 HWND 做托盘消息窗口，不创建独立消息窗口。
func (t *tray) start(winHwnd windows.Handle) {
	t.winHwnd = winHwnd

	// 子类化主窗口：WM_CLOSE 不交给库（库会直接销毁窗口退出），改为隐藏到托盘
	orig, _, _ := procGetWindowLongPtrW.Call(uintptr(winHwnd), gwlpWndProc)
	t.origProc = orig
	procSetWindowLongPtrW.Call(uintptr(winHwnd), gwlpWndProc, windows.NewCallback(traySubclassProc))

	t.icon = makeTrayIcon()
	if t.icon == 0 {
		log.Printf("tray: makeTrayIcon returned 0")
	}
	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = t.winHwnd
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.CallbackMsg = trayCallbackMsg
	nid.HIcon = t.icon
	copyUTF16(&nid.SzTip, "FreeToken Router")
	ret, _, errno := procShellNotifyIconW.Call(1, uintptr(unsafe.Pointer(&nid))) // NIM_ADD = 1
	if ret == 0 {
		log.Printf("tray: Shell_NotifyIconW NIM_ADD failed, errno=%v hwnd=%v icon=%v", errno, t.winHwnd, t.icon)
	} else {
		log.Printf("tray: Shell_NotifyIconW NIM_ADD ok, hwnd=%v icon=%v", t.winHwnd, t.icon)
	}
	t.iconAdded = ret != 0
}

// stop 移除托盘图标（幂等：退出路径与菜单退出都会走到）。
func (t *tray) stop() {
	if t.iconAdded {
		var nid notifyIconData
		nid.CbSize = uint32(unsafe.Sizeof(nid))
		nid.HWnd = t.winHwnd
		procShellNotifyIconW.Call(2, uintptr(unsafe.Pointer(&nid))) // NIM_DELETE = 2
		t.iconAdded = false
	}
}

// quit 走正常退出：移除图标后向主窗口投递原始 WM_CLOSE，库销毁窗口、
// 消息循环结束，main 走正常收尾。
func (t *tray) quit() {
	t.stop()
	if t.origProc != 0 {
		procCallWindowProcW.Call(t.origProc, uintptr(t.winHwnd), 0x0010, 0, 0) // WM_CLOSE
	}
}

// showWindow 单击托盘图标：显示并激活主窗口。
func (t *tray) showWindow() {
	procShowWindow.Call(uintptr(t.winHwnd), swShow)
	procSetForegroundWindow.Call(uintptr(t.winHwnd))
}

// showMenu 右键菜单：打开窗口 / 退出。TrackPopupMenu 要求调用前激活窗口、
// 调用后补一条 WM_NULL，否则菜单点不消失（Windows 的老毛病）。
func (t *tray) showMenu() {
	menu, _, _ := procCreatePopupMenuW.Call()
	showLabel, _ := windows.UTF16PtrFromString("打开窗口")
	quitLabel, _ := windows.UTF16PtrFromString("退出")
	procAppendMenuW.Call(uintptr(menu), mfString, trayCmdShowWindow, uintptr(unsafe.Pointer(showLabel)))
	procAppendMenuW.Call(uintptr(menu), mfString, trayCmdQuit, uintptr(unsafe.Pointer(quitLabel)))
	procSetForegroundWindow.Call(uintptr(t.winHwnd))
	cmd, _, _ := procTrackPopupMenu.Call(
		uintptr(menu), tpmReturnCmd|tpmRightButton, 0, 0, 0, uintptr(t.winHwnd), 0)
	procDestroyMenu.Call(uintptr(menu))
	procPostMessageW.Call(uintptr(t.winHwnd), 0x0000, 0, 0) // WM_NULL
	switch cmd {
	case trayCmdShowWindow:
		t.showWindow()
	case trayCmdQuit:
		t.quit()
	}
}

// traySubclassProc 主窗口子类过程：吞掉 WM_CLOSE（改为隐藏到托盘），
// 处理托盘回调消息（单击/右键），其余消息（含 WM_QUERYENDSESSION/WM_ENDSESSION——
// 关机注销以系统为准）原样交给库的窗口过程。
func traySubclassProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch msg {
	case 0x0010: // WM_CLOSE：× / Alt+F4 / 任务栏关闭 → 隐藏而不是退出
		if t := currentTray; t != nil {
			procShowWindow.Call(hwnd, swHide)
			return 0
		}
	case trayCallbackMsg:
		// 托盘回调：单击显示窗口，右键弹菜单
		if t := currentTray; t != nil {
			switch lparam {
			case 0x0202: // WM_LBUTTONUP
				t.showWindow()
			case 0x0205: // WM_RBUTTONUP
				t.showMenu()
			}
		}
		return 0
	}
	if t := currentTray; t != nil && t.origProc != 0 {
		r, _, _ := procCallWindowProcW.Call(t.origProc, hwnd, msg, wparam, lparam)
		return r
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return r
}

var currentTray *tray // 消息循环线程内读写，不需要锁

func copyUTF16(dst *[128]uint16, src string) {
	n := len(src)
	if n > 127 {
		n = 127
	}
	for i := 0; i < n; i++ {
		dst[i] = uint16(src[i])
	}
}
