package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// P0-3：失败尝试也必须计入 ReqTotal。
// 否则成功率分母偏小，且 load（负载）把频繁失败的渠道判成"最闲"，形成"越差越优先"的反向激励。
func TestFailureCountsTowardTotal(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
	}))
	defer dead.Close()

	cfg := &Config{
		Port:      34567,
		RouteMode: "auto-smart",
		Channels: []Channel{{
			Name: "d", BaseURL: dead.URL, APIKeys: []string{"k"},
			Models: []string{"m"}, Enabled: true,
		}},
		Profiles: map[string]ModelProfile{"m": {Capability: 70, SpeedTier: "medium"}},
	}
	ts, router := newTestServer(t, cfg)
	defer ts.Close()

	if code, _ := postChat(t, ts, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`); code == 200 {
		t.Fatalf("上游 500 不应回 200")
	}
	st := router.stats.Models["d:m"]
	if st == nil {
		t.Fatalf("没有记录模型统计，键集合：%v", keysOf(router.stats.Models))
	}
	if st.ErrCount == 0 {
		t.Fatalf("失败未计入 ErrCount：%+v", st)
	}
	if st.ReqTotal < st.ErrCount {
		t.Fatalf("ReqTotal(%d) 应包含失败次数(%d)", st.ReqTotal, st.ErrCount)
	}
}

// P0-2：配置文件"加载 → 保存 → 再加载"必须幂等。
// ${ENV} 占位不能落成明文；旧格式单 key（api_key）不能丢。
func TestConfigRoundTripKeepsRawKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"port":34567,"route_mode":"auto-smart","channels":[` +
		`{"name":"env","base_url":"http://example.com","api_keys":["${MY_KEY}"],"models":["m1"],"enabled":true},` +
		`{"name":"old","base_url":"http://example.com","api_key":"sk-old-single","models":["m2"],"enabled":true}]}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := loadConfigFile(path)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	assertKeys := func(c *Config) {
		t.Helper()
		for _, ch := range c.Channels {
			got := ch.Key()
			switch ch.Name {
			case "env":
				if got != "${MY_KEY}" {
					t.Fatalf("占位符被展开或丢失：%q", got)
				}
			case "old":
				if got != "sk-old-single" {
					t.Fatalf("旧格式 api_key 丢失：%q", got)
				}
			}
		}
	}
	assertKeys(cfg)

	// 模拟界面保存：走 JSON 序列化再写回
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sk-old-single") && strings.Count(string(data), "sk-old-single") > 1 {
		t.Fatalf("同一把 key 被写了两份：%s", data)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	again, err := loadConfigFile(path)
	if err != nil {
		t.Fatalf("二次加载失败：%v", err)
	}
	assertKeys(again)
	// 单 key 化：保存后不应再写出 api_keys 数组
	if strings.Contains(string(data), "api_keys") {
		t.Fatalf("旧 api_keys 字段被写回：%s", data)
	}
}

// 一个服务商只支持一把 key：旧配置里的 api_keys 只保留第一把，其余丢弃
func TestLegacyMultiKeyCollapsesToFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"channels":[{"name":"m","base_url":"http://example.com",` +
		`"api_keys":["k1","k2","k3"],"models":["m1"],"enabled":true}]}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfigFile(path)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	ch := cfg.Channels[0]
	if got := ch.Key(); got != "k1" {
		t.Fatalf("Key() = %q, want k1（只保留第一把）", got)
	}
	if len(ch.APIKeys) != 0 {
		t.Fatalf("api_keys 没被清空：%v", ch.APIKeys)
	}
}

// P0-4 附带 bug：上游对 stream 请求回 200 + text/event-stream，但正文是普通 JSON 错误。
// 这种情况必须识别为错误（换候选/回 5xx），不能作为 SSE 原样 200 透传给客户端。
func TestStreamJSONErrorIsNotPassthrough(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"error":{"message":"rate_limit_exceeded"}}`))
	}))
	defer bad.Close()

	cfg := testConfig(bad.URL)
	ts, _ := newTestServer(t, cfg)
	defer ts.Close()

	code, body := postChat(t, ts, `{"model":"`+cfg.Channels[0].Models[0]+`","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code == 200 {
		t.Fatalf("JSON 错误体不应以 200 透传，body=%s", body)
	}
	if strings.Contains(body, `"role":"assistant"`) || strings.Contains(body, "data: ") {
		t.Fatalf("客户端不应收到 SSE 帧：%s", body)
	}
}

func keysOf(m map[string]*ModelStats) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
