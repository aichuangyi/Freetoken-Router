package main

import (
	"errors"
	"testing"
)

// 「是否正在升级」是界面遮罩、窗口拦截、托盘退出三处共用的唯一判断，
// 所以必须能从 Updater 外部只读地拿到，且还没开始升级时默认为 false。
func TestUpdaterApplyingFlag(t *testing.T) {
	u := &Updater{}
	if u.Applying() {
		t.Fatal("新建的 Updater 不应处于升级中")
	}
	if st := u.State(); st.Applying {
		t.Fatal("State().Applying 在未升级时应为 false")
	}

	u.applying = true
	if !u.Applying() {
		t.Fatal("applying=true 时 Applying() 应返回 true")
	}
	if st := u.State(); !st.Applying {
		t.Fatal("State().Applying 应透出 applying 标记（界面靠它显示遮罩）")
	}

	u.applying = false
	if u.Applying() {
		t.Fatal("applying=false 后 Applying() 应恢复 false")
	}
}

// 升级中途失败的每条路径（起不来新进程、15 秒未就绪、回滚失败/成功）都必须
// 同时复位 applying 并留下原因：只复位不给原因，前端遮罩停在「正在升级」转圈；
// 只给原因不复位，窗口永远关不掉。
func TestApplyFailureResetsApplying(t *testing.T) {
	u := &Updater{applying: true}
	u.applyFailed(errors.New("新版本启动失败"))
	if u.Applying() {
		t.Fatal("失败后 Applying() 必须恢复 false，否则遮罩和窗口拦截会永久生效")
	}
	if st := u.State(); st.Applying || st.Error == "" {
		t.Fatalf("失败态应为 applying=false 且 error 非空，实际 applying=%v error=%q", st.Applying, st.Error)
	}

	u.applying = true
	u.finishApply()
	if u.Applying() {
		t.Fatal("finishApply 应复位 applying")
	}
}
