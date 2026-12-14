//go:build windows

package main

import (
	"embed"
	"log"
	"sync"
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
	procCreatePopupMenu     = windows.NewLazySystemDLL("user32.dll").NewProc("CreatePopupMenu") // 真名无 W 后缀
	procAppendMenuW         = windows.NewLazySystemDLL("user32.dll").NewProc("AppendMenuW")
	procTrackPopupMenuEx    = windows.NewLazySystemDLL("user32.dll").NewProc("TrackPopupMenuEx") // user32 只导出 TrackPopupMenu / TrackPopupMenuEx，没有 A/W 后缀
	procDestroyMenu         = windows.NewLazySystemDLL("user32.dll").NewProc("DestroyMenu")
	procPostMessageW        = windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW")
	procGetCursorPos        = windows.NewLazySystemDLL("user32.dll").NewProc("GetCursorPos")
	procCreateIconFromResEx = windows.NewLazySystemDLL("user32.dll").NewProc("CreateIconFromResourceEx") // 注意：无 W 后缀，按原始字节解析
	procLoadIconW           = windows.NewLazySystemDLL("user32.dll").NewProc("LoadIconW")
	procDefWindowProcW      = windows.NewLazySystemDLL("user32.dll").NewProc("DefWindowProcW")
	procRegisterWindowMsgW  = windows.NewLazySystemDLL("user32.dll").NewProc("RegisterWindowMessageW")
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
	iconVersion       = 0x00030000         // CreateIconFromResourceEx 的图标版本
	trayInitMsg       = wmUserBase + 0x501 // 消息循环起来后再挂图标（线程没有消息泵时 shell 会拒绝 NIM_ADD）
	nimAdd            = 0                  // Shell_NotifyIconW 的 NIM_ADD=0（NIM_MODIFY 才是 1）
	nimDelete         = 2                  // Shell_NotifyIconW 的 NIM_DELETE
	// v1.5.5：升级进行中的窗口守卫。这几个消息平时交给库/系统处理，
	// 只在升级应用期间拦下——否则用户随手关窗口就等于把替换过程拦腰截断。
	wmClose           = 0x0010 // WM_CLOSE：× / Alt+F4 / 任务栏关闭
	wmQueryEndSession = 0x0011 // WM_QUERYENDSESSION：注销/关机前询问，返回 0 = 不同意
	wmEndSession      = 0x0016 // WM_ENDSESSION：系统已经决定结束会话
)

// POINT 对应 winuser.h 的 POINTL（GetCursorPos 出参，托盘菜单要弹在鼠标处）
type point struct {
	X int32
	Y int32
}

// notifyIconData 对应 winuser.h 的 NOTIFYICONDATAW（用到 guidItem 为止的旧版布局，
// Shell_NotifyIconW 按 cbSize 识别，越界字段不会被读到）。
type notifyIconData struct {
	CbSize       uint32
	HWnd         windows.Handle
	UID          uint32
	UFlags       uint32
	CallbackMsg  uint32
	HIcon        windows.Handle
	SzTip        [128]uint16
	DwState      uint32
	DwStateMask  uint32
	SzInfo       [256]uint16
	UTimeout     uint32
	SzInfoTitle  [64]uint16
	DwInfoFlags  uint32
	GuidItem     [16]byte
	HBalloonIcon windows.Handle
}

// tray 管理托盘图标与主窗口的显示/退出回调。全部调用都发生在窗口消息循环线程，
// 不需要加锁。直接用主窗口 HWND 做托盘消息窗口，不创建独立消息窗口。
type tray struct {
	mu        sync.Mutex     // 防止重复挂载时并发改写 nid
	winHwnd   windows.Handle // 被子类化的主窗口（同时作为托盘消息窗口）
	origProc  uintptr        // 主窗口原始窗口过程
	iconAdded bool
	icon      windows.Handle
}

// taskbarCreatedMsg Explorer 重启后广播的注册消息；0 表示没注册上（消息循环里跳过）。
var taskbarCreatedMsg uintptr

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

	// Explorer 重启后会广播 TaskbarCreated，收到就把图标重新挂回去
	if name, err := windows.UTF16PtrFromString("TaskbarCreated"); err == nil {
		if m, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(name))); m != 0 {
			taskbarCreatedMsg = m
		}
	}

	// 图标不在这里直接挂：此刻窗口消息循环还没开始跑，线程没有消息泵，
	// shell 会直接拒绝 NIM_ADD（本机实测恒失败）。投一条消息，等 Run 转起来后再挂。
	procPostMessageW.Call(uintptr(t.winHwnd), trayInitMsg, 0, 0)
}

// addIcon 真正把图标挂进托盘：必须等窗口消息循环跑起来之后调用（见 start 里的 PostMessage）。
func (t *tray) addIcon() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.winHwnd == 0 {
		return
	}
	if t.icon == 0 {
		t.icon = makeTrayIcon()
	}
	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = t.winHwnd
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.CallbackMsg = trayCallbackMsg
	nid.HIcon = t.icon
	copyUTF16(&nid.SzTip, "FreeToken Router")
	if t.iconAdded {
		// Explorer 重启后旧条目已失效：先删再重加
		procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
		t.iconAdded = false
	}
	ret, _, errno := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	if ret == 0 {
		log.Printf("tray: NIM_ADD failed, errno=%v hwnd=%v icon=%v", errno, t.winHwnd, t.icon)
		return
	}
	log.Printf("tray: NIM_ADD ok, hwnd=%v icon=%v", t.winHwnd, t.icon)
	t.iconAdded = true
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
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		log.Printf("tray: CreatePopupMenu 失败，右键菜单跳过")
		return
	}
	showLabel, _ := windows.UTF16PtrFromString("打开窗口")
	quitLabel, _ := windows.UTF16PtrFromString("退出")
	procAppendMenuW.Call(menu, mfString, trayCmdShowWindow, uintptr(unsafe.Pointer(showLabel)))
	procAppendMenuW.Call(menu, mfString, trayCmdQuit, uintptr(unsafe.Pointer(quitLabel)))
	// 弹出前必须激活窗口，否则菜单不会自动消失（TrackPopupMenu 的老要求）
	procSetForegroundWindow.Call(uintptr(t.winHwnd))
	// v1.5.4 修复（右键一按就退出的真凶）：原来调的是 user32!TrackPopupMenuW，而 user32 根本没有
	// 这个导出名（只有 TrackPopupMenu / TrackPopupMenuEx，无 A/W 后缀）。LazyProc.Call 找不到过程
	// 会 panic，panic 又发生在窗口回调里 → GUI 进程无声消失，用户只看到「右键一按程序就退了」。
	// 现在改用确实存在的 TrackPopupMenuEx。注意两者参数个数不同：
	//   TrackPopupMenu   (hMenu, uFlags, x, y, nReserved, hWnd, prcRect)  —— 7 个
	//   TrackPopupMenuEx (hMenu, uFlags, x, y, hWnd, lptpm)              —— 6 个
	// 参数错位会把非 0 的 nReserved / 野指针 prcRect 递进去，同样会崩，绝不能混用。
	// 坐标是屏幕坐标：从鼠标位置弹，用户才看得见（原来硬传 0,0 → 弹在屏幕左上角）。
	const (
		tpmFlags      = tpmReturnCmd | tpmRightButton
		fallbackMenuX = 640
		fallbackMenuY = 360
	)
	var pt point
	var cmd uintptr
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
		cmd, _, _ = procTrackPopupMenuEx.Call(
			menu, tpmFlags, uintptr(int64(pt.X)), uintptr(int64(pt.Y)), uintptr(t.winHwnd), 0)
	} else {
		// GetCursorPos 失败（极少见）：退回屏幕中央，至少菜单可见
		cmd, _, _ = procTrackPopupMenuEx.Call(
			menu, tpmFlags, fallbackMenuX, fallbackMenuY, uintptr(t.winHwnd), 0)
	}
	if cmd == 0 {
		log.Printf("tray: TrackPopupMenuEx 没有返回命令（menu=%v pos=%d,%d）", menu, pt.X, pt.Y)
	} else {
		log.Printf("tray: 菜单选择 cmd=%v", cmd)
	}
	procDestroyMenu.Call(menu)
	procPostMessageW.Call(uintptr(t.winHwnd), 0x0000, 0, 0) // WM_NULL：让菜单彻底消失
	switch cmd {
	case trayCmdShowWindow:
		t.showWindow()
	case trayCmdQuit:
		// 升级中退出＝把下载/替换/重启拦腰截断（文件可能已经换掉一半）。
		// 这里明确告诉用户为什么点不动，而不是静默忽略。
		if updateInProgress() {
			log.Printf("tray: 升级进行中，忽略退出菜单")
			warnUpdating()
			return
		}
		t.quit()
	}
}

// traySubclassProc 主窗口子类过程：最先处理「升级应用期间」的守卫（拒绝关窗口、拒绝注销/关机），
// 其次吞掉 WM_CLOSE（改为隐藏到托盘）、处理托盘回调消息，其余消息原样交给库的窗口过程。
func traySubclassProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	// 兜底：回调里任何 panic 都会把整个网关从消息循环线程带走。GUI 子系统没有控制台，
	// 用户只会看到「程序自己退了」（v1.5.3 的「右键一按就退出」就是这么死的）。
	// 托盘出问题最多是菜单/图标不好用，绝不值得连服务一起死——记一笔日志，继续跑。
	defer func() {
		if r := recover(); r != nil {
			log.Printf("tray: 子类过程 panic 已拦截: %v (msg=0x%x)", r, msg)
		}
	}()
	// Explorer 重启广播。注意 taskbarCreatedMsg 注册失败时是 0，而 0 正好是 WM_NULL，
	// 若写成 switch 的 case 就会把每条 WM_NULL 都当成「托盘重建」去重挂图标，必须先判非 0。
	if taskbarCreatedMsg != 0 && msg == taskbarCreatedMsg {
		if t := currentTray; t != nil {
			t.addIcon()
		}
		return 0
	}
	switch msg {
	case trayInitMsg:
		// 消息循环已经跑起来了：这时候挂图标才会被 shell 接受
		if t := currentTray; t != nil {
			t.addIcon()
		}
		return 0
	case wmClose: // × / Alt+F4 / 任务栏关闭 → 收进托盘而不是退出
		if updateInProgress() {
			// 升级正在后台应用（下载 → 替换程序文件 → 起新进程 → 旧进程退出）：此刻关窗口
			// 就是把替换拦腰截断，可能留下「文件换了、新进程没起来」的半截状态。
			// 界面此时也铺着「正在升级」遮罩，这里再兜一层——用户还能从任务栏/Alt+F4 绕过去。
			log.Printf("tray: 升级进行中，忽略关闭窗口")
			return 0
		}
		if t := currentTray; t != nil && t.iconAdded {
			procShowWindow.Call(hwnd, swHide)
			return 0
		}
		// 托盘图标没挂上：照旧关闭并退出，绝不留一个看不见、也叫不回来的后台进程
		log.Printf("tray: 托盘图标未挂上，关闭窗口即退出")
	case wmQueryEndSession, wmEndSession:
		// 注销 / 关机：平时以系统为准（原样交出去），升级期间不同意——
		// WM_QUERYENDSESSION 返回 0 表示「现在别关」，Windows 会提示用户稍后再试。
		// 让更新在几十秒的应用窗口里被关机打断，比让用户多等一会儿更糟。
		if updateInProgress() {
			log.Printf("tray: 升级进行中，拒绝结束会话（msg=0x%x）", msg)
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

// updateInProgress 升级是否正在应用（下载 / 解压 / 替换 / 等新进程就绪）。
// 抽成一层：窗口回调与托盘菜单都要问，测试也能直接验（不必碰真实窗口过程）。
func updateInProgress() bool {
	if globalUpdater == nil {
		return false
	}
	return globalUpdater.Applying()
}

// warnUpdating 升级中用户点了托盘「退出」：说清为什么点不动，而不是静默忽略。
// MessageBoxW 会阻塞窗口消息循环，但升级跑在独立 goroutine 里，不受影响。
func warnUpdating() {
	t, _ := windows.UTF16PtrFromString("正在升级")
	m, _ := windows.UTF16PtrFromString("更新正在应用（下载并替换程序文件），此时退出会打断升级。\n\n请稍候：完成后窗口会自动用新版本重启。")
	const (
		mbOK       = 0x00000000
		mbIconInfo = 0x00000040
	)
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbOK|mbIconInfo)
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
