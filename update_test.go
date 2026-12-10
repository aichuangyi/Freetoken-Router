package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVersionNewer(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"v1.1.0", "1.0.1", true},
		{"v1.0.2", "1.0.1", true},
		{"v1.0.10", "1.0.9", true},
		{"v2.0.0", "1.99.99", true},
		{"v1.0.1", "1.0.1", false},
		{"1.0.1", "v1.0.1", false},
		{"v1.0.0", "1.0.1", false},
		{"v1.0.1-beta", "1.0.1", false}, // 同号的预发布版不算更新
		{"", "1.0.1", false},
		{"v1.1", "1.0.9", true},
	}
	for _, c := range cases {
		if got := versionNewer(c.latest, c.current); got != c.want {
			t.Errorf("versionNewer(%q,%q) = %v，want %v", c.latest, c.current, got, c.want)
		}
	}
}

// 更新包必须认准 FreeTokenRouter-*.zip：选错资产就等于把文档包当程序装。
func TestPickUpdateAsset(t *testing.T) {
	assets := []ghAsset{
		{Name: "notes.txt", URL: "u0"},
		{Name: "FreeTokenRouter-v1.2.0.zip", URL: "u1"},
		{Name: "FreeTokenRouter-docs.zip", URL: "u2"},
	}
	if a, ok := pickUpdateAsset(assets, "v1.2.0"); !ok || a.URL != "u1" {
		t.Fatalf("应精确选中 v1.2.0 的包，得到 %+v ok=%v", a, ok)
	}
	// 精确匹配不到时退回 FreeTokenRouter-*.zip，而不是随便一个 zip
	if a, ok := pickUpdateAsset(assets, "v9.9.9"); !ok || a.Name != "FreeTokenRouter-v1.2.0.zip" {
		t.Fatalf("应退回到 FreeTokenRouter 前缀的 zip，得到 %+v ok=%v", a, ok)
	}
	if _, ok := pickUpdateAsset([]ghAsset{{Name: "a.zip", URL: "u"}}, "v1"); !ok {
		t.Fatal("只有一个 zip 时应兜底选它")
	}
	if _, ok := pickUpdateAsset([]ghAsset{{Name: "a.exe", URL: "u"}}, "v1"); ok {
		t.Fatal("没有 zip 时不该硬选一个非 zip 资产")
	}
}

// fakeExe 造一个最小可识别的 PE：MZ 头 + 填充到 minUpdateSize 以上
func fakeExe(size int) []byte {
	b := bytes.Repeat([]byte{0x41}, size)
	b[0], b[1] = 'M', 'Z'
	return b
}

func writeZip(t *testing.T, path string, entries map[string][]byte) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create: %v", err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip.Write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("写 zip: %v", err)
	}
}

// 自更新的核心动作：从包里取出 exe、换成目标文件、留一份 .old 备份。
func TestStageAndApplyExe(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "update.zip")
	want := fakeExe(minUpdateSize + 4096)
	writeZip(t, zipPath, map[string][]byte{
		"README.md":           []byte("docs"),
		"FreeTokenRouter.exe": want,
	})

	target := filepath.Join(dir, "FreeTokenRouter.exe")
	if err := os.WriteFile(target, []byte("old-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	staged := target + ".new"
	if err := stageExeFromZip(zipPath, staged); err != nil {
		t.Fatalf("stageExeFromZip: %v", err)
	}
	if err := applyStaged(staged, target); err != nil {
		t.Fatalf("applyStaged: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("替换后 exe 内容与更新包不一致")
	}
	old, err := os.ReadFile(target + ".old")
	if err != nil {
		t.Fatalf("应保留 .old 备份：%v", err)
	}
	if string(old) != "old-binary" {
		t.Fatalf(".old 里应是旧程序，得到 %q", old)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatal("换完之后不该留下 .new")
	}
}

// 更新包不对时要明确报错，绝不把半个文件甩到程序位置。
func TestStageExeRejectsBadPayload(t *testing.T) {
	dir := t.TempDir()

	noExe := filepath.Join(dir, "noexe.zip")
	writeZip(t, noExe, map[string][]byte{"README.md": []byte("docs")})
	if err := stageExeFromZip(noExe, filepath.Join(dir, "a.exe")); err == nil {
		t.Fatal("包里没有 exe 时应报错")
	}

	notPE := filepath.Join(dir, "notpe.zip")
	writeZip(t, notPE, map[string][]byte{"FreeTokenRouter.exe": bytes.Repeat([]byte("<html>"), minUpdateSize/6+16)})
	if err := stageExeFromZip(notPE, filepath.Join(dir, "b.exe")); err == nil {
		t.Fatal("载荷不是 PE 时应报错（常见于代理返回的错误页）")
	}

	notZip := filepath.Join(dir, "notzip.zip")
	if err := os.WriteFile(notZip, []byte("<html>404</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := stageExeFromZip(notZip, filepath.Join(dir, "c.exe")); err == nil {
		t.Fatal("不是 zip 时应报错")
	}

	// 失败后不能留下半截文件
	for _, p := range []string{"a.exe", "b.exe", "c.exe"} {
		if _, err := os.Stat(filepath.Join(dir, p)); !os.IsNotExist(err) {
			t.Fatalf("%s 不该被创建", p)
		}
	}
}

// Check 要能从 release JSON 里认出「有新版本」并选对可下载资产。
func TestUpdaterCheck(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/"+updateRepo+"/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(ghRelease{
			TagName: "v9.9.9",
			Body:    "changes",
			HTMLURL: "https://example.com/rel",
			Assets: []ghAsset{
				{Name: "FreeTokenRouter-docs.zip", URL: srvURL + "/docs.zip", Size: 10},
				{Name: "FreeTokenRouter-v9.9.9.zip", URL: srvURL + "/dl.zip", Size: 20},
			},
		})
	}))
	defer srv.Close()
	srvURL = srv.URL
	t.Setenv("FTR_UPDATE_API", srv.URL)

	u := &Updater{}
	if err := u.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	st := u.State()
	if st.Current != Version {
		t.Errorf("current = %q，want %q", st.Current, Version)
	}
	if st.Latest != "v9.9.9" || !st.HasUpdate {
		t.Fatalf("应识别出新版本，得到 %+v", st)
	}
	if u.assetURL != srvURL+"/dl.zip" || u.assetSz != 20 {
		t.Fatalf("资产选错了：%s size=%d", u.assetURL, u.assetSz)
	}
	if st.CheckedAt == 0 {
		t.Error("checked_at 未记录")
	}
}

// 没有可下载资产时不该喊「有新版本」：界面会摆一个点不动的按钮。
func TestUpdaterCheckNoAsset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ghRelease{TagName: "v9.9.9"})
	}))
	defer srv.Close()
	t.Setenv("FTR_UPDATE_API", srv.URL)

	u := &Updater{}
	if err := u.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if st := u.State(); st.HasUpdate {
		t.Fatalf("没有资产时不该报有更新：%+v", st)
	}
	if err := u.ApplyAsync(); err == nil {
		t.Fatal("没有可用版本时 ApplyAsync 应报错")
	}
}

// 自动更新每个版本 24 小时只尝试一次，避免失败后每次启动都重来。
func TestUpdateAttemptMarker(t *testing.T) {
	dir := t.TempDir()
	old := updateMarkerPath
	updateMarkerPath = filepath.Join(dir, "update-attempt.json")
	t.Cleanup(func() { updateMarkerPath = old })

	if recentUpdateAttempt("v1.2.3") {
		t.Fatal("还没有标记时不该判定为尝试过")
	}
	recordUpdateAttempt("v1.2.3")
	if !recentUpdateAttempt("v1.2.3") {
		t.Fatal("刚记录过应判定为尝试过")
	}
	if recentUpdateAttempt("v1.2.4") {
		t.Fatal("别的版本不该被这条标记挡住")
	}
	// 超过 24 小时就不再豁免
	data, _ := json.Marshal(updateAttempt{Tag: "v1.2.3", At: time.Now().Add(-25 * time.Hour).Unix()})
	if err := os.WriteFile(updateMarkerPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if recentUpdateAttempt("v1.2.3") {
		t.Fatal("超过 24 小时应允许再试一次")
	}
}

// /api/update 是界面的唯一数据源：本机 GET 免口令，POST 在没有新版本时要明确拒绝。
func TestAPIUpdateHandler(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ghRelease{TagName: "v" + Version})
	}))
	defer srv.Close()
	t.Setenv("FTR_UPDATE_API", srv.URL)

	cfg := &Config{Port: 34567, Channels: []Channel{}}
	stats := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}
	router := NewRouter(cfg, stats, "")
	t.Cleanup(router.Close)
	s := &Server{router: router}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/update", nil)
	req.RemoteAddr = "127.0.0.1:5555"
	s.handleAPIUpdate(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET 应返回 200，得到 %d", rec.Code)
	}
	var st UpdateState
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if st.Current != Version {
		t.Errorf("current = %q，want %q", st.Current, Version)
	}
	if !st.Auto {
		t.Error("auto_update 默认应为 true")
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/update", nil)
	req.RemoteAddr = "127.0.0.1:5555"
	s.handleAPIUpdate(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("没有新版本时 POST 应返回 409，得到 %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/update", nil)
	req.RemoteAddr = "127.0.0.1:5555"
	s.handleAPIUpdate(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT 应返回 405，得到 %d", rec.Code)
	}
}

// auto_update: false 要能落盘并被识别（默认 true）。
func TestAutoUpdateFlag(t *testing.T) {
	if (&Config{}).AutoUpdateEnabled() != true {
		t.Error("未配置时默认开启自动更新")
	}
	f := false
	if (&Config{AutoUpdate: &f}).AutoUpdateEnabled() {
		t.Error("auto_update=false 应关闭自动更新")
	}
	var nilCfg *Config
	if !nilCfg.AutoUpdateEnabled() {
		t.Error("nil 配置应回落到默认开启")
	}
}

// downloadFile 的 digest 校验：digest 匹配通过、不匹配拒绝、空 digest 跳过。
func TestDownloadFileDigest(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "payload.bin")
	payload := fakeExe(minUpdateSize + 2048)

	// 计算正确的 SHA256
	h := sha256.Sum256(payload)
	goodDigest := hex.EncodeToString(h[:])

	// 1. digest 匹配 → 通过
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload)
	}))
	defer srv.Close()
	if err := downloadFile(context.Background(), srv.URL, dest, int64(len(payload)), goodDigest); err != nil {
		t.Fatalf("digest 匹配时不应报错: %v", err)
	}

	// 2. digest 不匹配 → 拒绝
	badDigest := bytes.Repeat([]byte{0x42}, 64)
	badDigestHex := hex.EncodeToString(badDigest[:])
	dest2 := filepath.Join(dir, "payload2.bin")
	if err := downloadFile(context.Background(), srv.URL, dest2, int64(len(payload)), badDigestHex); err == nil {
		t.Fatal("digest 不匹配时应拒绝")
	}

	// 3. 空 digest → 跳过校验（本地联调假服务无 digest）
	dest3 := filepath.Join(dir, "payload3.bin")
	if err := downloadFile(context.Background(), srv.URL, dest3, int64(len(payload)), ""); err != nil {
		t.Fatalf("空 digest 应跳过校验: %v", err)
	}
}

// waitForNewVersion：标记出现 → true；超时无标记 → false。
func TestWaitForNewVersion(t *testing.T) {
	dir := t.TempDir()
	old := updateOKMarkerPath
	updateOKMarkerPath = filepath.Join(dir, "update-ok")
	t.Cleanup(func() { updateOKMarkerPath = old })

	// 立即写标记 → 应该立刻返回 true
	if err := os.WriteFile(updateOKMarkerPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !waitForNewVersion(filepath.Join(dir, "exe"), 1*time.Second) {
		t.Error("标记存在时应返回 true")
	}
	// 标记应被消费掉
	if _, err := os.Stat(updateOKMarkerPath); !os.IsNotExist(err) {
		t.Error("waitForNewVersion 找到标记后应删除它")
	}

	// 没有标记 → 超时返回 false
	if waitForNewVersion(filepath.Join(dir, "exe"), 500*time.Millisecond) {
		t.Error("超时且无标记时应返回 false")
	}
}

// rollbackUpdate：.old 存在 → 两步改名恢复；.old 不存在 → 报错。
func TestRollbackUpdate(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "FreeTokenRouter.exe")
	old := exe + ".old"

	// 准备 .old 和当前 exe
	if err := os.WriteFile(old, []byte("old-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("new-binary"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := rollbackUpdate(exe); err != nil {
		t.Fatalf("rollbackUpdate: %v", err)
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old-binary" {
		t.Fatalf("回滚后 exe 应为旧版，得到 %q", got)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("回滚后 .old 应被消耗")
	}

	// .old 不存在 → 报错
	if err := rollbackUpdate(exe); err == nil {
		t.Fatal(".old 不存在时应报错")
	}
}

// defer 标记：写一次读回来；没标记、坏 JSON 都当没有。
func TestUpdateDeferMarker(t *testing.T) {
	dir := t.TempDir()
	old := updateDeferPath
	updateDeferPath = filepath.Join(dir, "update-defer.json")
	t.Cleanup(func() { updateDeferPath = old })

	if deferredUpdateTag() != "" {
		t.Fatal("没有标记时不该有待更新版本")
	}
	writeDeferUpdate("v1.2.1")
	if got := deferredUpdateTag(); got != "v1.2.1" {
		t.Fatalf("deferredUpdateTag = %q，want v1.2.1", got)
	}
	// 标记损坏时当没有，不能让坏文件把启动流程卡住
	if err := os.WriteFile(updateDeferPath, []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	if deferredUpdateTag() != "" {
		t.Fatal("坏 JSON 应当没有 defer 标记")
	}
}

// FTR_UPDATE_NO_DIALOG=1（联调/e2e）跳过确认框直接放行。
func TestConfirmUpdateRestartNoDialog(t *testing.T) {
	t.Setenv("FTR_UPDATE_NO_DIALOG", "1")
	if !confirmUpdateRestart("v1.2.1") {
		t.Fatal("FTR_UPDATE_NO_DIALOG=1 应直接放行")
	}
}

// autoUpdateStep：点取消 → 写 defer、不记录 attempt；defer 在位 → 直接自动更新并记录 attempt。
func TestAutoUpdateStepCancelAndDefer(t *testing.T) {
	dir := t.TempDir()
	oldDefer, oldMarker := updateDeferPath, updateMarkerPath
	updateDeferPath = filepath.Join(dir, "update-defer.json")
	updateMarkerPath = filepath.Join(dir, "update-attempt.json")
	t.Cleanup(func() { updateDeferPath, updateMarkerPath = oldDefer, oldMarker })

	oldConfirm := confirmUpdateRestartFn
	confirmUpdateRestartFn = func(string) bool { return false } // 模拟用户点取消
	t.Cleanup(func() { confirmUpdateRestartFn = oldConfirm })

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ghRelease{
			TagName: "v9.9.9",
			Assets:  []ghAsset{{Name: "FreeTokenRouter-v9.9.9.zip", URL: srvURL + "/dl.zip", Size: 20}},
		})
	}))
	defer srv.Close()
	srvURL = srv.URL
	t.Setenv("FTR_UPDATE_API", srv.URL)

	u := &Updater{}
	if err := u.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}

	// 第一次启动：弹窗被取消 → 写 defer，不记录 attempt
	u.autoUpdateStep()
	if recentUpdateAttempt("v9.9.9") {
		t.Fatal("取消时不应记录 attempt")
	}
	if got := deferredUpdateTag(); got != "v9.9.9" {
		t.Fatalf("取消后应写下 defer 标记，得到 %q", got)
	}

	// 第二次启动：defer 在位 → 直接自动更新（记录 attempt、清 defer，不再弹窗）
	u.autoUpdateStep()
	if !recentUpdateAttempt("v9.9.9") {
		t.Fatal("defer 分支应记录 attempt")
	}
	if deferredUpdateTag() != "" {
		t.Fatal("defer 处理完应清掉标记")
	}
}

// 取消后后台下载的待应用包：下次启动直接换上（exe 替换、标记清理、记录 attempt、旧进程退出）。
func TestStageAndApplyPendingUpdate(t *testing.T) {
	dir := t.TempDir()
	oldDefer, oldMarker, oldOK, oldZip, oldPending := updateDeferPath, updateMarkerPath, updateOKMarkerPath, updateZipName, updatePendingPath
	updateDeferPath = filepath.Join(dir, "update-defer.json")
	updateMarkerPath = filepath.Join(dir, "update-attempt.json")
	updateOKMarkerPath = filepath.Join(dir, "update-ok")
	updateZipName = filepath.Join(dir, "pkg.zip")
	updatePendingPath = filepath.Join(dir, "FreeTokenRouter.exe.pending")
	t.Cleanup(func() {
		updateDeferPath, updateMarkerPath, updateOKMarkerPath, updateZipName, updatePendingPath = oldDefer, oldMarker, oldOK, oldZip, oldPending
	})

	// applyPendingUpdate 操作的是 selfExePath()：测试里指向临时目录的假 exe，
	// 避免动到真实测试二进制（Windows 上运行中的 exe 无法写入）。
	selfExePath = func() (string, error) { return filepath.Join(dir, "FreeTokenRouter.exe"), nil }
	t.Cleanup(func() { selfExePath = func() (string, error) { return os.Executable() } })

	exe := filepath.Join(dir, "FreeTokenRouter.exe")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o644); err != nil {
		t.Fatal(err)
	}

	want := fakeExe(minUpdateSize + 4096)
	// 用 Store（不压缩）：deflate 会把 0x41 填充压到 1KB 以下，wire 尺寸校验会拒
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	fw, err := zw.CreateHeader(&zip.FileHeader{Name: "FreeTokenRouter.exe", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(want); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zipBytes := zbuf.Bytes()
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + updateRepo + "/releases/latest":
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName: "v9.9.9",
				Assets:  []ghAsset{{Name: "FreeTokenRouter-v9.9.9.zip", URL: srvURL + "/dl.zip", Size: int64(len(zipBytes))}},
			})
		case "/dl.zip":
			_, _ = w.Write(zipBytes)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL
	t.Setenv("FTR_UPDATE_API", srv.URL)

	u := &Updater{}
	if err := u.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if err := u.stagePendingUpdate(); err != nil {
		t.Fatalf("stagePendingUpdate: %v", err)
	}
	pending := filepath.Join(dir, "FreeTokenRouter.exe.pending")
	if !validExeFile(pending) {
		t.Fatal("待应用包应通过 PE 校验")
	}

	// 模拟新进程就绪：预置标记，waitForNewVersion 立刻命中
	if err := os.WriteFile(updateOKMarkerPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	exitCalled := false
	exitProcess = func(int) { exitCalled = true }
	t.Cleanup(func() { exitProcess = os.Exit })
	restartSelfFn = func(string) error { return nil }
	t.Cleanup(func() { restartSelfFn = restartSelf })
	writeDeferUpdate("v9.9.9")

	if !applyPendingUpdate() {
		t.Fatal("有待应用包时应替换并重启")
	}
	if !exitCalled {
		t.Fatal("新进程就绪后旧进程应退出")
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("替换后 exe 内容应与更新包一致")
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatal("应用后待应用包应被清掉")
	}
	if deferredUpdateTag() != "" {
		t.Fatal("defer 标记应被清掉")
	}
	if !recentUpdateAttempt("v9.9.9") {
		t.Fatal("应记录 attempt")
	}
}

// 没有 defer 标记的待应用包是陈旧的：不应用、直接清掉。
func TestApplyPendingStale(t *testing.T) {
	dir := t.TempDir()
	oldDefer, oldPending := updateDeferPath, updatePendingPath
	updateDeferPath = filepath.Join(dir, "update-defer.json")
	updatePendingPath = filepath.Join(dir, "FreeTokenRouter.exe.pending")
	t.Cleanup(func() { updateDeferPath, updatePendingPath = oldDefer, oldPending })

	exe := filepath.Join(dir, "FreeTokenRouter.exe")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(dir, "FreeTokenRouter.exe.pending")
	if err := os.WriteFile(pending, fakeExe(minUpdateSize+16), 0o644); err != nil {
		t.Fatal(err)
	}

	if applyPendingUpdate() {
		t.Fatal("没有 defer 标记时不应应用陈旧包")
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatal("陈旧待应用包应被清掉")
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "old-binary" {
		t.Fatal("exe 不应被动")
	}
}

// 待应用包损坏（小文件/非 PE）：不应用、清掉、按旧版继续启动。
func TestApplyPendingCorrupt(t *testing.T) {
	dir := t.TempDir()
	oldDefer, oldPending := updateDeferPath, updatePendingPath
	updateDeferPath = filepath.Join(dir, "update-defer.json")
	updatePendingPath = filepath.Join(dir, "FreeTokenRouter.exe.pending")
	t.Cleanup(func() { updateDeferPath, updatePendingPath = oldDefer, oldPending })

	exe := filepath.Join(dir, "FreeTokenRouter.exe")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(dir, "FreeTokenRouter.exe.pending")
	if err := os.WriteFile(pending, bytes.Repeat([]byte("<html>"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	writeDeferUpdate("v9.9.9")

	if applyPendingUpdate() {
		t.Fatal("损坏的待应用包不应被应用")
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatal("损坏的待应用包应被清掉")
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "old-binary" {
		t.Fatal("exe 不应被动")
	}
	if deferredUpdateTag() != "v9.9.9" {
		t.Fatal("defer 标记应保留（等下次正常流程）")
	}
}

// 洞 1：自更新重启的新进程不能清 .old（新版本还没证明健康，.old 是唯一退路）。
func TestCleanupOldBackupSkipsOnRestart(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skip("取不到测试二进制路径")
	}
	old := exe + ".old"
	if err := os.WriteFile(old, []byte("backup"), 0o644); err != nil {
		t.Skipf("无法在测试二进制旁写 .old：%v", err)
	}

	t.Setenv("FTR_RESTARTED", "1")
	cleanupOldBackup()
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("重启进程不该清 .old：%v", err)
	}

	t.Setenv("FTR_RESTARTED", "")
	cleanupOldBackup()
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("正常启动应清掉 .old")
	}
}

// 洞 2：写标记（main.go）与读标记（waitForNewVersion）必须落在同一个 exe 旁边——
// CWD 不是 exe 目录时（快捷方式设了起始位置、从 bat 启动）也要对得上。
func TestWaitForNewVersionMarkerNextToExe(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()

	oldOK, oldSelf := updateOKMarkerPath, selfExePath
	updateOKMarkerPath = "update-ok" // 生产形态：相对名，按 exe 解析
	selfExePath = func() (string, error) { return filepath.Join(dir, "FreeTokenRouter.exe"), nil }
	t.Cleanup(func() { updateOKMarkerPath, selfExePath = oldOK, oldSelf })

	// 模拟 CWD 与 exe 目录不同：标记写在 exe 旁边
	if err := os.WriteFile(filepath.Join(dir, "update-ok"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// 模拟 CWD 与 exe 目录不同：把 CWD 挪到另一个目录
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })

	if !waitForNewVersion(filepath.Join(dir, "exe"), 2*time.Second) {
		t.Fatal("CWD 与 exe 目录不同时，标记仍应被发现")
	}
	if _, err := os.Stat(filepath.Join(dir, "update-ok")); !os.IsNotExist(err) {
		t.Fatal("找到标记后应删除它")
	}
}

// P2-4：回滚时把 .failed 中间文件清掉，免得残留一个假的可执行文件。
func TestRollbackUpdateClearsFailedMarker(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "FreeTokenRouter.exe")
	if err := os.WriteFile(exe+".old", []byte("old-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("new-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe+".failed", []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := rollbackUpdate(exe); err != nil {
		t.Fatalf("rollbackUpdate: %v", err)
	}
	if _, err := os.Stat(exe + ".failed"); !os.IsNotExist(err) {
		t.Fatal("回滚后 .failed 应被清掉")
	}
}

// P2-7：defer 记录的 tag 比当前版本旧（跨两个版本点了取消）→ 整套作废，不应用。
func TestApplyPendingUpdateRejectsOldTag(t *testing.T) {
	dir := t.TempDir()
	oldDefer, oldPending, oldSelf := updateDeferPath, updatePendingPath, selfExePath
	updateDeferPath = filepath.Join(dir, "update-defer.json")
	updatePendingPath = filepath.Join(dir, "FreeTokenRouter.exe.pending")
	selfExePath = func() (string, error) { return filepath.Join(dir, "FreeTokenRouter.exe"), nil }
	t.Cleanup(func() { updateDeferPath, updatePendingPath, selfExePath = oldDefer, oldPending, oldSelf })

	exe := filepath.Join(dir, "FreeTokenRouter.exe")
	_ = os.WriteFile(exe, []byte("old-binary"), 0o644)
	pending := filepath.Join(dir, "FreeTokenRouter.exe.pending")
	_ = os.WriteFile(pending, fakeExe(minUpdateSize+16), 0o644)
	writeDeferUpdate("1.2.2") // 比当前版本旧

	if applyPendingUpdate() {
		t.Fatal("旧 tag 的待应用包不应被应用")
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatal("旧 tag 的待应用包应被清掉")
	}
	if deferredUpdateTag() != "" {
		t.Fatal("旧 tag 时 defer 标记应一并作废")
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "old-binary" {
		t.Fatal("exe 不应被动")
	}
}

// P2-7：defer 记录超过 7 天没被应用 → 作废，不拿旧下载糊弄人。
func TestApplyPendingUpdateExpiredDefer(t *testing.T) {
	dir := t.TempDir()
	oldDefer, oldPending, oldSelf := updateDeferPath, updatePendingPath, selfExePath
	updateDeferPath = filepath.Join(dir, "update-defer.json")
	updatePendingPath = filepath.Join(dir, "FreeTokenRouter.exe.pending")
	selfExePath = func() (string, error) { return filepath.Join(dir, "FreeTokenRouter.exe"), nil }
	t.Cleanup(func() { updateDeferPath, updatePendingPath, selfExePath = oldDefer, oldPending, oldSelf })

	exe := filepath.Join(dir, "FreeTokenRouter.exe")
	_ = os.WriteFile(exe, []byte("old-binary"), 0o644)
	pending := filepath.Join(dir, "FreeTokenRouter.exe.pending")
	_ = os.WriteFile(pending, fakeExe(minUpdateSize+16), 0o644)
	// 8 天前写的 defer 记录
	rec := deferRecord{Tag: "v9.9.9", At: time.Now().Add(-8 * 24 * time.Hour).Unix()}
	b, _ := json.Marshal(rec)
	_ = os.WriteFile(updateDeferPath, b, 0o644)

	if applyPendingUpdate() {
		t.Fatal("过期的 defer 记录不应触发应用旧包")
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatal("过期 defer 对应的待应用包应被清掉")
	}
}
