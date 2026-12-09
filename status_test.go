package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// /api/status 的额度字段是界面进度条的唯一数据源：
// 字段名、单位、以及「只读不占额度」都要钉住，否则界面会静默显示 0。
func TestStatusQuotaView(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
	}))
	defer up.Close()

	cfg := &Config{
		Port: 34567,
		Channels: []Channel{{
			Name: "q", BaseURL: up.URL, APIKeys: []string{"k1"},
			Models: []string{"m"}, Enabled: true,
			RPD: 1000, RPM: 60, TPM: 5000, TPD: 4000,
		}},
	}
	// 只需要 /api/status + 一个成功请求，自己拼 mux：newTestServer 只挂了 /chat
	stats := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}
	router := NewRouter(cfg, stats, "")
	t.Cleanup(router.Close)
	srv := &Server{router: router}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", srv.handleAPIStatus)
	mux.HandleFunc("/", srv.handleChat)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	if code, _ := postChat(t, ts, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`); code != 200 {
		t.Fatalf("正常请求应返回 200，得到 %d", code)
	}

	resp, err := http.Get(ts.URL + "/api/status")
	if err != nil {
		t.Fatalf("GET /api/status 失败: %v", err)
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("解析 /api/status 失败: %v", err)
	}

	reset, ok := body["quota_reset_sec"].(float64)
	if !ok || reset <= 0 || reset > 86400 {
		t.Fatalf("quota_reset_sec 应为 (0,86400]，得到 %v", body["quota_reset_sec"])
	}

	// 模型级请求数必须真的落在 models[].reqs 上：界面「模型」页的请求列与「未使用」徽标
	// 都直接读它。曾经把它累加进 req_count，界面就永远显示「0 请求 / 未使用」。
	models, _ := body["models"].([]any)
	if len(models) != 1 {
		t.Fatalf("models 长度应为 1，得到 %d", len(models))
	}
	mv := models[0].(map[string]any)
	if mv["name"] != "m" {
		t.Errorf("models[0].name = %v，want m", mv["name"])
	}
	if got, _ := mv["reqs"].(float64); got < 1 {
		t.Errorf("models[0].reqs = %v，一次成功请求后应 >= 1", mv["reqs"])
	}

	chans, _ := body["channels"].([]any)
	if len(chans) != 1 {
		t.Fatalf("channels 长度应为 1，得到 %d", len(chans))
	}
	keys, _ := chans[0].(map[string]any)["keys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("key 池应有 1 条记录，得到 %d", len(keys))
	}
	k := keys[0].(map[string]any)
	for field, want := range map[string]float64{
		"rpd": 1000, "rpm": 60, "tpm": 5000, "tpd": 4000,
	} {
		if got, _ := k[field].(float64); got != want {
			t.Errorf("%s = %v，want %v", field, k[field], want)
		}
	}
	if got, _ := k["day_reqs"].(float64); got < 1 {
		t.Errorf("day_reqs = %v，一次性请求后应 >= 1", k["day_reqs"])
	}
	if got, _ := k["rpm_used"].(float64); got < 1 {
		t.Errorf("rpm_used = %v，本分钟应已用 1 次", k["rpm_used"])
	}
	// 只读展示不能反过来占额度：再取一次状态，用量不该变
	resp2, err := http.Get(ts.URL + "/api/status")
	if err != nil {
		t.Fatalf("第二次 GET 失败: %v", err)
	}
	defer resp2.Body.Close()
	var body2 map[string]any
	_ = json.NewDecoder(resp2.Body).Decode(&body2)
	k2 := body2["channels"].([]any)[0].(map[string]any)["keys"].([]any)[0].(map[string]any)
	if k2["day_reqs"] != k["day_reqs"] || k2["rpm_used"] != k["rpm_used"] {
		t.Fatalf("读状态改变了用量：%v → %v", k["day_reqs"], k2["day_reqs"])
	}
}
