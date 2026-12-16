package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

// newPriorityServer 建一个只挂 /api/config 的测试服务；配置落在 configPath()（TestMain 已把 cwd
// 换到临时目录），Router 拿同一路径，POST 后的 ReloadNow 真正生效。
func newPriorityServer(t *testing.T, cfg *Config) (*httptest.Server, *Router) {
	t.Helper()
	if err := os.WriteFile(configPath(), mustJSON(cfg), 0644); err != nil {
		t.Fatalf("写初始配置失败: %v", err)
	}
	stats := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}
	r := NewRouter(cfg, stats, configPath())
	t.Cleanup(r.Close)
	srv := &Server{router: r}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", srv.handleAPIConfig)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, r
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func postConfig(t *testing.T, ts *httptest.Server, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(ts.URL+"/api/config", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST 失败: %v", err)
	}
	defer resp.Body.Close()
	b := make([]byte, 65536)
	n, _ := resp.Body.Read(b)
	return resp.StatusCode, string(b[:n])
}

func savedPriority(t *testing.T) []string {
	t.Helper()
	var cfg Config
	data, err := os.ReadFile(configPath())
	if err != nil {
		t.Fatalf("读配置失败: %v", err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("解析配置失败: %v", err)
	}
	return cfg.ModelPriority
}

// §7.2 三态：model_priority 键缺失 = 保留旧值；null / [] = 恢复默认；其余 = 整体覆盖。
// 旧实现整对象 Decode 会把缺失字段解析成 nil、又被 omitempty 从磁盘删掉——
// 用户只改「开机自启」就丢掉已排好的顺序，这正是三态要修的。
func TestModelPriorityThreeStates(t *testing.T) {
	cfg := &Config{
		Port: 34568,
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"DeepSeek-V4.1"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"qwen3-max"}, Enabled: true},
		},
		ModelPriority: []string{"foo-3"},
	}
	ts, r := newPriorityServer(t, cfg)

	// 1) 键缺失：只改别的字段，已排好的顺序必须原样保留
	if code, body := postConfig(t, ts, `{"port":34569}`); code != 200 {
		t.Fatalf("改端口应成功：%d %s", code, body)
	}
	if got := strings.Join(savedPriority(t), ","); got != "foo-3" {
		t.Fatalf("缺失 model_priority 应保留旧值，磁盘上是 %q", got)
	}

	// 2) null：显式恢复默认
	if code, _ := postConfig(t, ts, `{"port":34568,"model_priority":null}`); code != 200 {
		t.Fatal("null 应被接受")
	}
	if got := savedPriority(t); got != nil {
		t.Fatalf("null 应清空，实际 %v", got)
	}

	// 3) []：同样恢复默认
	if code, _ := postConfig(t, ts, `{"port":34568,"model_priority":[]}`); code != 200 {
		t.Fatal("[] 应被接受")
	}
	if got := savedPriority(t); got != nil {
		t.Fatalf("[] 应清空，实际 %v", got)
	}

	// 4) 有值：整体覆盖，且热重载后 priorityList 立即反映
	if code, _ := postConfig(t, ts, `{"port":34568,"model_priority":["qwen3-max","foo-3"]}`); code != 200 {
		t.Fatal("有值应被接受")
	}
	if got := strings.Join(savedPriority(t), ","); got != "qwen3-max,foo-3" {
		t.Fatalf("有值应整体覆盖，磁盘上是 %q", got)
	}
	pl := r.priorityList()
	if len(pl) == 0 || pl[0] != "qwen3-max" {
		t.Fatalf("热重载后 priorityList 应以用户列表打头：%v", pl)
	}
}

// §7.3 上限与裁剪：条数、单条长度、空元素。
func TestModelPriorityLimits(t *testing.T) {
	cfg := &Config{Port: 34568, Channels: []Channel{
		{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"DeepSeek-V4.1"}, Enabled: true},
	}}
	ts, _ := newPriorityServer(t, cfg)

	// 4001 条 → 400
	entries := make([]string, 0, maxModelPriorityEntries+1)
	for i := 0; i < maxModelPriorityEntries+1; i++ {
		entries = append(entries, `"fam"`)
	}
	body := `{"port":34568,"model_priority":[` + strings.Join(entries, ",") + `]}`
	if code, b := postConfig(t, ts, body); code != http.StatusBadRequest {
		t.Fatalf("4001 条应 400，得到 %d %s", code, b)
	}

	// 65 rune 单条 → 400
	long := strings.Repeat("x", maxModelPriorityEntryLen+1)
	if code, _ := postConfig(t, ts, `{"port":34568,"model_priority":["`+long+`"]}`); code != http.StatusBadRequest {
		t.Fatal("65 rune 条目应 400")
	}

	// 空元素 → 400（读侧会去重丢弃空串，提交空串是误操作）
	if code, _ := postConfig(t, ts, `{"port":34568,"model_priority":[""]}`); code != http.StatusBadRequest {
		t.Fatal("空元素应 400")
	}

	// 合法边界：4000 条、64 rune 都应通过
	ok := make([]string, 0, maxModelPriorityEntries)
	for i := 0; i < maxModelPriorityEntries; i++ {
		ok = append(ok, `"fam"`)
	}
	if code, _ := postConfig(t, ts, `{"port":34568,"model_priority":[`+strings.Join(ok, ",")+`]}`); code != 200 {
		t.Fatal("4000 条应通过")

	}
	if code, b := postConfig(t, ts, `{"port":34568,"model_priority":["`+strings.Repeat("x", maxModelPriorityEntryLen)+`"]}`); code != 200 {
		t.Fatalf("64 rune 应通过，得到 %d %s", code, b)
	}
}

// GET /api/config 附 priority_resolved（界面优先级面板的唯一数据源）；
// /api/status 的 models[].family / providers（行结构显示族与渠道，按模型名给渠道名列表）。
func TestPriorityResolvedAndStatusView(t *testing.T) {
	cfg := &Config{
		Port: 34568,
		Channels: []Channel{
			// 同族多渠道：providers 按模型名计渠道数（DeepSeek-V4.1→1，deepseek-4.1-chat→2）
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"DeepSeek-V4.1", "deepseek-4.1-chat"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"deepseek-4.1-chat"}, Enabled: true},
			{Name: "c", BaseURL: "http://z", APIKeys: []string{"k3"}, Models: []string{"qwen3-max"}, Enabled: true},
		},
	}
	ts, r := newPriorityServer(t, cfg)
	srv := &Server{router: r}

	resp, err := http.Get(ts.URL + "/api/config")
	if err != nil {
		t.Fatalf("GET /api/config 失败: %v", err)
	}
	defer resp.Body.Close()
	var m map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	var resolved []string
	if err := json.Unmarshal(m["priority_resolved"], &resolved); err != nil {
		t.Fatalf("priority_resolved 缺失或非法: %v", err)
	}
	// deepseek-4.1 是 0 档内置最前；qwen3-max 由启用的 c 渠道提供，进内置补齐
	if resolved[0] != "deepseek-4.1" {
		t.Fatalf("priority_resolved 首项 = %q, want deepseek-4.1（%v）", resolved[0], resolved)
	}
	found := false
	for _, f := range resolved {
		if f == "qwen3-max" {
			found = true
		}
	}
	if !found {
		t.Fatalf("qwen3-max 应在内置补齐里：%v", resolved)
	}

	// /api/status：family + providers
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", srv.handleAPIStatus)
	sts := httptest.NewServer(mux)
	defer sts.Close()
	resp2, err := http.Get(sts.URL + "/api/status")
	if err != nil {
		t.Fatalf("GET /api/status 失败: %v", err)
	}
	defer resp2.Body.Close()
	var st map[string]any
	if err := json.NewDecoder(resp2.Body).Decode(&st); err != nil {
		t.Fatalf("解析 /api/status 失败: %v", err)
	}
	models, _ := st["models"].([]any)
	byName := map[string]map[string]any{}
	for _, mv := range models {
		obj := mv.(map[string]any)
		byName[obj["name"].(string)] = obj
	}

	// providers 按模型名给渠道名列表：DeepSeek-V4.1 只在渠道 a；deepseek-4.1-chat 在 a、b
	for name, want := range map[string]int{"DeepSeek-V4.1": 1, "deepseek-4.1-chat": 2} {
		mv, ok := byName[name]
		if !ok {
			t.Fatalf("models 缺 %q：%v", name, models)
		}
		if mv["family"] != "deepseek-4.1" {
			t.Errorf("%s.family = %v, want deepseek-4.1", name, mv["family"])
		}
		got, _ := mv["providers"].([]any)
		if len(got) != want {
			t.Errorf("%s.providers = %v, want %d（按模型名的启用渠道数）", name, mv["providers"], want)
		}
	}
}

// 前端 payload 契约（Codex 审核 P1）：ui/app.js 的 configPayload() 提交的形状是
// channels 数组 + 顶层 model_priority。v1.5.3 修复前 model_priority 被嵌进
// channels.map 内部，服务端顶层找不到，面板编辑静默不落盘。此测试按 app.js 的
// 实际提交形状打一次 POST，断言顺序真的写进了配置文件。
func TestFrontendPayloadShapePersistsPriority(t *testing.T) {
	cfg := &Config{
		Port: 34568,
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"DeepSeek-V4.1"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"qwen3-max"}, Enabled: true},
		},
	}
	ts, _ := newPriorityServer(t, cfg)

	// 与 ui/app.js configPayload() 同构：channels 在前，model_priority 是顶层键，port 必填
	body := `{"port":34568,"channels":[{"name":"a","base_url":"http://x","api_key":"k1","models":["DeepSeek-V4.1"],"enabled":true},{"name":"b","base_url":"http://y","api_key":"k2","models":["qwen3-max"],"enabled":true}],"model_priority":["qwen3-max","deepseek-4.1"]}`
	if code, b := postConfig(t, ts, body); code != 200 {
		t.Fatalf("前端形状提交应成功：%d %s", code, b)
	}
	if got := savedPriority(t); !reflect.DeepEqual(got, []string{"qwen3-max", "deepseek-4.1"}) {
		t.Fatalf("顶层 model_priority 应落盘，实际 %v", got)
	}
}

// 回归（v1.5.12）：优先级面板的 ▲▼ / ⤒ 调序与「恢复默认」都必须真的写回后端。
// 此前 moveFamily 只改内存 state.priority、从不提交，而面板没有保存按钮，
// 于是用户排好的顺序在重启后被服务端默认整条覆盖——排了等于白排。
// 此测试静态钉住 app.js：调序必须走 persistProviders（唯一提交 /api/config 并
// reload 的入口），恢复默认必须显式 POST /api/config，两者都不许退化成只改内存。
func TestPriorityPanelEditsPersistToBackend(t *testing.T) {
	js, err := uiFS.ReadFile("ui/app.js")
	if err != nil {
		t.Fatalf("读取 ui/app.js: %v", err)
	}
	src := string(js)

	// 1) 调序：截取 moveFamily 的函数体，确认它把顺序交给了 persistProviders。
	const decl = "function moveFamily("
	idx := strings.Index(src, decl)
	if idx < 0 {
		t.Fatal("ui/app.js 里找不到 moveFamily：优先级调序函数被改名或删除了")
	}
	rest := src[idx+len(decl):]
	end := strings.Index(rest, "\nfunction ")
	if end < 0 {
		t.Fatal("截取 moveFamily 函数体失败（后面没有下一个顶层函数）")
	}
	body := src[idx : idx+len(decl)+end+1]
	if !strings.Contains(body, "persistProviders(") {
		t.Error("moveFamily 未调用 persistProviders()：调序只改内存，不会落盘（重启后顺序回到默认）")
	}

	// 2) 恢复默认：ppReset 处理器必须显式提交 /api/config，而不是只清内存。
	resetIdx := strings.Index(src, "$('ppReset').addEventListener")
	if resetIdx < 0 {
		t.Fatal("ui/app.js 里找不到 ppReset 的恢复默认处理器，面板结构变了")
	}
	resetBody := src[resetIdx : resetIdx+1200]
	if !strings.Contains(resetBody, "/api/config") {
		t.Error("恢复默认未提交 /api/config：重置只改内存，不会落盘")
	}
}
