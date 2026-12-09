package main

import (
	"archive/zip"
	"bytes"
	"context"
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
