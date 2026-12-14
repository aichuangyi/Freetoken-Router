//go:build windows

package main

import "testing"

// 升级期间窗口层面必须拒绝「关闭 / 注销 / 关机」：
// 这三条消息一旦交给原窗口过程，窗口就被真的拆掉，正在替换的 exe 可能只换了一半。
func TestTrayBlocksCloseWhileApplying(t *testing.T) {
	if updateInProgress() {
		t.Fatal("测试前置：不应已经处于升级中")
	}
	globalUpdater.applying = true
	defer func() { globalUpdater.applying = false }()

	if !updateInProgress() {
		t.Fatal("applying=true 时 updateInProgress 应返回 true")
	}
	for _, msg := range []uintptr{wmClose, wmQueryEndSession, wmEndSession} {
		if got := traySubclassProc(0, msg, 0, 0); got != 0 {
			t.Fatalf("升级中 msg=0x%x 应被拦下并返回 0，实际返回 %d", msg, got)
		}
	}

	globalUpdater.applying = false
	if updateInProgress() {
		t.Fatal("非升级态 updateInProgress 应为 false")
	}
}
