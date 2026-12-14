//go:build windows

package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

// 托盘/桌面窗口用到的 Win32 过程名写错时，LazyProc.Call 会在窗口回调里 panic，
// GUI 进程当场消失、日志里什么都没有（v1.5.3「右键一按就退出」就是这么死的：
// user32 里根本没有 TrackPopupMenuW / CreatePopupMenuW，只有不带 A/W 后缀的真名）。
//
// Find() 只做 GetProcAddress，不会调用过程，所以这里可以把每个名字都真解析一遍：
// 名字写错就是测试红，不用等用户去点托盘。
func TestTrayProcsResolve(t *testing.T) {
	procs := map[string]*windows.LazyProc{
		"shell32.Shell_NotifyIconW":       procShellNotifyIconW,
		"user32.ShowWindow":               procShowWindow,
		"user32.SetForegroundWindow":      procSetForegroundWindow,
		"user32.CallWindowProcW":          procCallWindowProcW,
		"user32.GetWindowLongPtrW":        procGetWindowLongPtrW,
		"user32.SetWindowLongPtrW":        procSetWindowLongPtrW,
		"user32.CreatePopupMenu":          procCreatePopupMenu,
		"user32.AppendMenuW":              procAppendMenuW,
		"user32.TrackPopupMenuEx":         procTrackPopupMenuEx,
		"user32.DestroyMenu":              procDestroyMenu,
		"user32.PostMessageW":             procPostMessageW,
		"user32.GetCursorPos":             procGetCursorPos,
		"user32.CreateIconFromResourceEx": procCreateIconFromResEx,
		"user32.LoadIconW":                procLoadIconW,
		"user32.DefWindowProcW":           procDefWindowProcW,
		"user32.RegisterWindowMessageW":   procRegisterWindowMsgW,
		"user32.MessageBoxW":              procMessageBoxW,
		"user32.GetSystemMetrics":         procGetSystemMetrics,
	}
	for name, p := range procs {
		if err := p.Find(); err != nil {
			t.Errorf("%s 解析失败: %v", name, err)
		}
	}
}
