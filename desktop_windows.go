//go:build windows

package main

import (
	"os"
	"path/filepath"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

var (
	procMessageBoxW      = windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW")
	procGetSystemMetrics = windows.NewLazySystemDLL("user32.dll").NewProc("GetSystemMetrics")
)

// windowSize 窗口取屏幕的 92%（显示器普遍 1080p 起步，直接给足空间，不再挤窄栏布局）
func windowSize() (uint, uint) {
	w, h := 1440, 900
	if sw, _, _ := procGetSystemMetrics.Call(0); sw > 0 {
		if int(sw)*92/100 < w {
			w = int(sw) * 92 / 100
		}
	}
	if sh, _, _ := procGetSystemMetrics.Call(1); sh > 0 {
		if int(sh)*92/100 < h {
			h = int(sh) * 92 / 100
		}
	}
	if w < 1000 {
		w = 1000
	}
	if h < 640 {
		h = 640
	}
	return uint(w), uint(h)
}

// runDesktop 打开 WebView2 原生窗口并阻塞到窗口关闭。
// 返回 false 表示 WebView2 运行时不可用，调用方应回落到系统浏览器。
func runDesktop(url string) bool {
	dataPath := ""
	if cache, err := os.UserCacheDir(); err == nil {
		dataPath = filepath.Join(cache, "FreeTokenRouter", "WebView2")
		_ = os.MkdirAll(dataPath, 0o755)
	}

	width, height := windowSize()
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  dataPath,
		WindowOptions: webview2.WindowOptions{
			Title:  "FreeToken Router",
			Width:  width,
			Height: height,
			Center: true,
			// rsrc 嵌入的图标：manifest=1、图标组=2（LoadImageW 对组 id 有效，对图片 id 无效）
			IconId: 2,
		},
	})
	if w == nil {
		return false
	}
	// 托盘：× 关闭窗口 → 隐藏到右下角驻留，单击图标显示窗口，右键菜单「打开窗口 / 退出」。
	// 关机/注销等系统消息不经子类拦截，一切照旧退出（以系统为主）。
	if win := w.Window(); win != nil {
		trayInstance.start(windows.Handle(win))
		currentTray = &trayInstance
		defer func() {
			currentTray = nil
			trayInstance.stop()
		}()
	}
	defer w.Destroy()

	w.Navigate(url)
	w.Run()
	return true
}

// showFatal 弹原生错误框（GUI 子系统没有控制台）
func showFatal(title, msg string) {
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(msg)
	const mbIconError = 0x00000010
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbIconError)
}

// showUpdateConfirm 自动更新前的确认框：确定=立即更新并重启；取消=后台预下载，下次启动打开即是最新版。
// 返回 true 表示用户点了确定。MB_OKCANCEL + 问号图标，文案由调用方给。
func showUpdateConfirm(title, msg string) bool {
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(msg)
	const mbOKCancel = 0x00000001
	const mbIconQuestion = 0x00000020
	const idOK = 1
	ret, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbOKCancel|mbIconQuestion)
	return ret == idOK
}
