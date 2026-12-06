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

// windowSize 取屏幕尺寸的 88%，避免在小屏（如 1366×768）上超出可视区域
func windowSize() (uint, uint) {
	w, h := 1240, 860
	if sw, _, _ := procGetSystemMetrics.Call(0); sw > 0 {
		if int(sw)*88/100 < w {
			w = int(sw) * 88 / 100
		}
	}
	if sh, _, _ := procGetSystemMetrics.Call(1); sh > 0 {
		if int(sh)*88/100 < h {
			h = int(sh) * 88 / 100
		}
	}
	if w < 900 {
		w = 900
	}
	if h < 600 {
		h = 600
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
