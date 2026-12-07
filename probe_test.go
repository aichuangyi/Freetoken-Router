package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// newProbeRouter 造一个只用于探针测试的 Router
func newProbeRouter(t *testing.T, cfg *Config) *Router {
	t.Helper()
	stats := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)
	return r
}

// 分类必须能让用户分清「模型名失效」「key 过期」「被限流」
func TestProbeClassify(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		err    error
		want   string
	}{
		{"正常", 200, `{"choices":[{"message":{"content":"pong"}}]}`, nil, "ok"},
		{"只有 usage 也算通", 200, `{"usage":{"completion_tokens":3}}`, nil, "ok"},
		{"200 空壳", 200, `{"choices":[]}`, nil, "empty"},
		{"404", 404, `{"error":{"message":"not here"}}`, nil, "missing"},
		{"400 invalid model", 400, `{"error":{"message":"invalid model: foo"}}`, nil, "missing"},
		{"403 model does not exist", 403, `{"error":{"message":"model does not exist"}}`, nil, "missing"},
		{"401", 401, `{"error":{"message":"invalid api key"}}`, nil, "auth"},
		{"429", 429, `{"error":{"message":"rate limited"}}`, nil, "quota"},
		{"400 max_tokens 受限仍算可用", 400, `{"error":{"message":"max_tokens must be greater than 0"}}`, nil, "ok"},
		{"400 其它", 400, `{"error":{"message":"messages is required"}}`, nil, "rejected"},
		{"502", 502, `bad gateway`, nil, "upstream"},
		{"超时", 0, "", context.DeadlineExceeded, "timeout"},
		{"网络错误", 0, "", errors.New("connection reset"), "neterr"},
		// 401 压过关键词：body 里写「模型不存在」也不能把 key 过期误判成模型名错误（P1-3）
		{"401 body 说模型不存在", 401, `{"error":{"message":"model does not exist"}}`, nil, "auth"},
		// 403 的 body 明说 key/权限问题才是鉴权失败
		{"403 api key 无效", 403, `{"error":{"message":"api key is invalid"}}`, nil, "auth"},
		{"403 没权限", 403, `{"error":{"message":"permission denied"}}`, nil, "auth"},
	}
	for _, c := range cases {
		got, _ := classifyProbe(c.status, []byte(c.body), c.err)
		if got != c.want {
			t.Errorf("%s: kind = %q, 想要 %q", c.name, got, c.want)
		}
	}
}

// 探针绝不能污染 ModelStats（ReqTotal/ConsecFails 会进路由决策），但必须记 key 级消耗
func TestProbeDoesNotTouchModelStats(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"pong"}}],"usage":{"total_tokens":5}}`))
	}))
	defer up.Close()

	r := newProbeRouter(t, testConfig(up.URL))
	rep, ok := r.ProbeAll(context.Background(), "test", "")
	if !ok {
		t.Fatalf("探针没有执行")
	}
	if len(rep.Items) != 2 {
		t.Fatalf("期望探 2 个模型，实际 %d 个", len(rep.Items))
	}
	for _, it := range rep.Items {
		if !it.OK {
			t.Fatalf("%s/%s 应该可用，kind=%s detail=%s", it.Channel, it.Model, it.Kind, it.Detail)
		}
	}

	snap := r.snapshot()
	if n := len(snap.Models); n != 0 {
		t.Fatalf("探针污染了模型统计：%d 条", n)
	}
	ks := snap.Keys[keyIDFor("a", "k1")]
	if ks == nil || ks.DayReqs != 1 {
		t.Fatalf("探针应记 1 次 key 级消耗，实际 %+v", ks)
	}
	if ks.Disabled || ks.CooldownUntil != 0 {
		t.Fatalf("成功的探针不应改变 key 状态：%+v", ks)
	}
}

// ${ENV} 必须在发请求时才展开，否则用环境变量管 key 的用户每家都显示认证失败
func TestProbeUsesExpandedKey(t *testing.T) {
	t.Setenv("FTR_PROBE_KEY", "sk-real-value")
	var bad int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-real-value" {
			atomic.StoreInt32(&bad, 1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"pong"}}]}`))
	}))
	defer up.Close()

	cfg := &Config{Channels: []Channel{{
		Name: "a", BaseURL: up.URL, APIKeys: []string{"${FTR_PROBE_KEY}"},
		Models: []string{"m1"}, Enabled: true,
	}}}
	r := newProbeRouter(t, cfg)

	rep, _ := r.ProbeAll(context.Background(), "test", "")
	if len(rep.Items) != 1 || !rep.Items[0].OK {
		t.Fatalf("期望 1 条可用结果，实际 %+v", rep.Items)
	}
	if atomic.LoadInt32(&bad) == 1 {
		t.Fatalf("探针没有展开 ${ENV}，直接把占位符当 Bearer 发了")
	}
}

// 没有 key 的服务商不该发请求（发了必然是 401，纯浪费额度）
func TestProbeSkipsNoKey(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(200)
	}))
	defer up.Close()

	cfg := &Config{Channels: []Channel{{
		Name: "a", BaseURL: up.URL, Models: []string{"m1"}, Enabled: true,
	}}}
	r := newProbeRouter(t, cfg)

	rep, _ := r.ProbeAll(context.Background(), "test", "")
	if n := atomic.LoadInt32(&calls); n != 0 {
		t.Fatalf("没有 key 却发了 %d 次请求", n)
	}
	if len(rep.Items) != 0 {
		t.Fatalf("没有可用 key 的服务商不该出现在结果里，实际 %+v", rep.Items)
	}
}

// 模型名带冒号（openrouter 的 :free）时，渠道切分不能从右找
func TestSplitModelKeyKeepsColonInModel(t *testing.T) {
	cfg := &Config{Channels: []Channel{{Name: "openrouter"}, {Name: "groq"}}}
	key := modelKey("openrouter", "meta-llama/llama-3.1-8b-instruct:free")
	ch, m := splitModelKey(cfg, key)
	if ch != "openrouter" {
		t.Fatalf("渠道 = %q，想要 openrouter", ch)
	}
	if m != "meta-llama/llama-3.1-8b-instruct:free" {
		t.Fatalf("模型 = %q，冒号被切掉了", m)
	}
	// 渠道名本身带冒号前缀碰撞时也不能误判
	if ch, m := splitModelKey(cfg, "groqllama:m1"); ch != "groqllama" || m != "m1" {
		t.Fatalf("未知渠道回退切分不对：%q / %q", ch, m)
	}
	if !strings.HasPrefix(key, "openrouter:") {
		t.Fatalf("modelKey 拼接不对：%q", key)
	}
}
