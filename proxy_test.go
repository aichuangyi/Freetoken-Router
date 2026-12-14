package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newTestServer(t *testing.T, cfg *Config) (*httptest.Server, *Router) {
	t.Helper()
	stats := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}
	router := NewRouter(cfg, stats, "")
	t.Cleanup(router.Close)
	srv := &Server{router: router}
	ts := httptest.NewServer(http.HandlerFunc(srv.handleChat))
	t.Cleanup(ts.Close)
	return ts, router
}

func postChat(t *testing.T, ts *httptest.Server, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(ts.URL, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func testConfig(baseURL string) *Config {
	return &Config{
		Port: 34567,
		Channels: []Channel{
			{Name: "a", BaseURL: baseURL, APIKeys: []string{"k1"}, Models: []string{"m1"}, Enabled: true},
			{Name: "b", BaseURL: baseURL, APIKeys: []string{"k2"}, Models: []string{"m2"}, Enabled: true},
		},
	}
}

// v1.3：429（无 Retry-After）强连贯原地退避重试，第二次调用成功——不换候选、不放弃
func TestFailoverOn429(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"x","choices":[],"usage":{"completion_tokens":7}}`))
	}))
	defer up.Close()

	ts, _ := newTestServer(t, testConfig(up.URL))
	code, body := postChat(t, ts, `{"model":"freetoken-auto","tools":[{}],"messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("upstream calls = %d, want 2", got)
	}
}

// 单 key：401 说明这把 key 不行，同渠道没有第二把可换，直接换候选/报错
func TestSingleKeyDoesNotRetryItself(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
	}))
	defer up.Close()

	cfg := &Config{
		Channels: []Channel{{
			Name: "a", BaseURL: up.URL, APIKey: "k1",
			Models: []string{"m1"}, Enabled: true,
		}},
	}
	ts, _ := newTestServer(t, cfg)
	if code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[]}`); code == http.StatusOK {
		t.Fatalf("401 不该被当成成功，body = %s", body)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("upstream calls = %d, want 1（单 key 没有第二次机会）", got)
	}
}

// 路由响应头：界面靠它显示实际选中的渠道
func TestRouteHeader(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":1}}`))
	}))
	defer up.Close()

	ts, _ := newTestServer(t, testConfig(up.URL))
	resp, err := http.Post(ts.URL, "application/json",
		strings.NewReader(`{"model":"m1","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("X-FreeToken-Route"); got != "a:m1" {
		t.Fatalf("X-FreeToken-Route = %q, want a:m1", got)
	}
}

// P0-3：null 请求体必须 400，不能 panic
func TestNullBodyRejected(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("upstream should not be called")
	}))
	defer up.Close()

	ts, _ := newTestServer(t, testConfig(up.URL))
	for _, body := range []string{"null", "[]", "   ", `"str"`} {
		code, _ := postChat(t, ts, body)
		if code != http.StatusBadRequest {
			t.Fatalf("body %q: status = %d, want 400", body, code)
		}
	}
}

// P0-4：多模态 content 数组必须透传，不能被当成非法 JSON
func TestMultimodalContentPassesThrough(t *testing.T) {
	var gotContent json.RawMessage
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Model    string `json:"model"`
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if len(payload.Messages) > 0 {
			gotContent = payload.Messages[0].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":2}}`))
	}))
	defer up.Close()

	ts, _ := newTestServer(t, testConfig(up.URL))
	body := `{"model":"m1","messages":[{"role":"user","content":[{"type":"text","text":"看图"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AA=="}}]}]}`
	code, resp := postChat(t, ts, body)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, resp)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(gotContent)), "[") {
		t.Fatalf("upstream content = %s, want array", gotContent)
	}
}

// P0-1 变体：流式首帧就是错误对象时，也必须能换渠道
func TestFailoverOnStreamErrorFrame(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"quota exceeded\"}}\n\n"))
			return
		}
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}],\"usage\":{\"completion_tokens\":3}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer up.Close()

	ts, _ := newTestServer(t, testConfig(up.URL))
	code, body := postChat(t, ts, `{"model":"freetoken-auto","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if !strings.Contains(body, "hi") {
		t.Fatalf("body = %s, want stream content", body)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("upstream calls = %d, want 2", got)
	}
}

// P1：4xx 是请求问题，原样回传，且只调用一次
func TestClientErrorNotRetried(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad param"}}`))
	}))
	defer up.Close()

	ts, _ := newTestServer(t, testConfig(up.URL))
	code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("upstream calls = %d, want 1", got)
	}
	if !strings.Contains(body, "bad param") {
		t.Fatalf("body = %s, want passthrough error", body)
	}
}

// P2：auth_token 开启后远程来源必须校验；本机（127.0.0.1）免口令（v1.5.6 策略）。
// httptest 服务器对客户端来说就是本机回环：不带口令的请求同样放行。
// 远程来源没带/带错口令的 401 由 TestChatLoopbackBypassesAuth 钉住。
func TestAuthToken(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":1}}`))
	}))
	defer up.Close()

	cfg := testConfig(up.URL)
	cfg.AuthToken = "secret"
	ts, _ := newTestServer(t, cfg)

	code, _ := postChat(t, ts, `{"model":"m1","messages":[]}`)
	if code != http.StatusOK {
		t.Fatalf("no token（本机）: status = %d, want 200", code)
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL, strings.NewReader(`{"model":"m1","messages":[]}`))
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("with token: status = %d, want 200", resp.StatusCode)
	}
}

// P2：RPD 配额用尽后不再发请求
func TestDailyQuotaExhausted(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":1}}`))
	}))
	defer up.Close()

	cfg := &Config{
		Port: 34567,
		Channels: []Channel{{
			Name: "a", BaseURL: up.URL, APIKeys: []string{"k1"},
			Models: []string{"m1"}, Enabled: true, RPD: 1,
		}},
	}
	ts, _ := newTestServer(t, cfg)

	if code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[]}`); code != http.StatusOK {
		t.Fatalf("first request: %d %s", code, body)
	}
	if code, _ := postChat(t, ts, `{"model":"freetoken-auto","messages":[]}`); code != http.StatusServiceUnavailable {
		t.Fatalf("second request: status = %d, want 503", code)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("upstream calls = %d, want 1", got)
	}
}

// v1.3 P0：429（无 Retry-After）原地退避重试成功，且不记模型失败、不冷却 key
func Test429BackoffRetrySucceedsInPlace(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"x","choices":[],"usage":{"completion_tokens":7}}`))
	}))
	defer up.Close()

	ts, router := newTestServer(t, testConfig(up.URL))
	code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[{"role":"user","content":"hi"}],"tools":[{}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("upstream calls = %d, want 2（原地重试，不是换候选）", got)
	}
	// 429 是暂时性信号：模型统计上不能记失败
	for _, k := range []string{"a:m1", "b:m2"} {
		if st := router.stats.Models[k]; st != nil && st.ErrCount > 0 {
			t.Fatalf("%s ErrCount = %d, want 0（429 不该记模型失败）", k, st.ErrCount)
		}
	}
	// 重试用的就是同一把 key：退避路径不该给它设冷却
	now := time.Now().UnixMilli()
	for id, ks := range router.quota.SnapshotKeys() {
		if ks.CooldownUntil > now {
			t.Fatalf("key %s 冷却到 %d，429 原地重试后不该冷却", id, ks.CooldownUntil)
		}
	}
}

// v1.3 P0：429 带 Retry-After > 3s：不等，立即换候选并按 Retry-After 冷却 key
func Test429RetryAfterLongSwitchesImmediately(t *testing.T) {
	var aCalls, bCalls int32
	upA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&aCalls, 1)
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
	}))
	defer upA.Close()
	upB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&bCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":3}}`))
	}))
	defer upB.Close()

	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: upA.URL, APIKeys: []string{"k1"}, Models: []string{"m1"}, Enabled: true},
			{Name: "b", BaseURL: upB.URL, APIKeys: []string{"k2"}, Models: []string{"m2"}, Enabled: true},
		},
	}
	ts, router := newTestServer(t, cfg)
	start := time.Now()
	code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("elapsed = %v, want < 5s（Retry-After=10 不该傻等）", elapsed)
	}
	if got := atomic.LoadInt32(&aCalls); got != 1 {
		t.Fatalf("channel a calls = %d, want 1", got)
	}
	if got := atomic.LoadInt32(&bCalls); got != 1 {
		t.Fatalf("channel b calls = %d, want 1", got)
	}
	// 换候选时 key 按 Retry-After 冷却
	cooled := false
	for _, ks := range router.quota.SnapshotKeys() {
		if ks.CooldownUntil > time.Now().UnixMilli() {
			cooled = true
		}
	}
	if !cooled {
		t.Fatal("换候选后 429 的 key 应按 Retry-After 冷却")
	}
}

// v1.3 P0：429 带 Retry-After ≤ 3s：按短退避原地重试
func Test429RetryAfterShortBackoffRetries(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":3}}`))
	}))
	defer up.Close()

	ts, _ := newTestServer(t, testConfig(up.URL))
	code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("upstream calls = %d, want 2（Retry-After=2 应原地退避重试）", got)
	}
}

// v1.3 P0：流已提交后上游 RST 断开：发错误帧、记失败，不换渠道
func TestStreamBrokenAfterCommit(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for i := 0; i < 20; i++ {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"tok\"}}]}\n\n")
			fl.Flush()
		}
		// 模拟上游中途崩溃：hijack 后 RST 断开（不是干净 EOF）
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, err := hj.Hijack()
			if err == nil {
				if tc, ok := conn.(*net.TCPConn); ok {
					_ = tc.SetLinger(0)
				}
				conn.Close()
			}
		}
	}))
	defer up.Close()

	ts, router := newTestServer(t, testConfig(up.URL))
	code, body := postChat(t, ts, `{"model":"freetoken-auto","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if !strings.Contains(body, "upstream stream ended unexpectedly") {
		t.Fatalf("body = %s, want error frame", body)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("upstream calls = %d, want 1（流已提交不能换渠道）", got)
	}
	if router.stats.Daily == nil || router.stats.Daily.Fail != 1 {
		t.Fatalf("Daily.Fail = %v, want 1", router.stats.Daily)
	}
	if st := router.stats.Models["a:m1"]; st == nil || st.ErrCount == 0 {
		t.Fatal("流中断应记模型失败")
	}
}

// v1.3 P0：流已提交后收到错误帧：发错误帧中断并记失败
func TestStreamErrorFrameAfterCommit(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"mid-stream quota\"}}\n\n"))
	}))
	defer up.Close()

	ts, router := newTestServer(t, testConfig(up.URL))
	code, body := postChat(t, ts, `{"model":"freetoken-auto","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if !strings.Contains(body, "mid-stream quota") {
		t.Fatalf("body = %s, want error frame", body)
	}
	if router.stats.Daily == nil || router.stats.Daily.Fail != 1 {
		t.Fatalf("Daily.Fail = %v, want 1", router.stats.Daily)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("upstream calls = %d, want 1", got)
	}
}

// v1.3 P0：5xx 同候选先重试一次：一次 500 不是渠道死刑
func Test5xxRetriesSameCandidateOnce(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"teapot"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":3}}`))
	}))
	defer up.Close()

	ts, _ := newTestServer(t, testConfig(up.URL))
	code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("upstream calls = %d, want 2", got)
	}
}

// v1.3 P0：同候选 5xx 两次：换下一个候选
func Test5xxTwiceSwitchesCandidate(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n <= 2 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"bad gateway"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":3}}`))
	}))
	defer up.Close()

	ts, _ := newTestServer(t, testConfig(up.URL))
	code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("upstream calls = %d, want 3（同候选重试一次 + 换候选一次）", got)
	}
}

// v1.3 P0：429 强连贯退避用尽（连续 3 次 429）：换候选——也验证退避路径没把 key 冷却掉
func Test429BackoffExhaustedSwitchesCandidate(t *testing.T) {
	var aCalls, bCalls int32
	upA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&aCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	}))
	defer upA.Close()
	upB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&bCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":3}}`))
	}))
	defer upB.Close()

	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: upA.URL, APIKeys: []string{"k1"}, Models: []string{"m1"}, Enabled: true},
			{Name: "b", BaseURL: upB.URL, APIKeys: []string{"k2"}, Models: []string{"m2"}, Enabled: true},
		},
	}
	ts, _ := newTestServer(t, cfg)
	code, body := postChat(t, ts, `{"model":"freetoken-auto","tools":[{}],"messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if got := atomic.LoadInt32(&aCalls); got != 3 {
		t.Fatalf("channel a calls = %d, want 3（退避重试两次后才换候选）", got)
	}
	if got := atomic.LoadInt32(&bCalls); got != 1 {
		t.Fatalf("channel b calls = %d, want 1", got)
	}
}

// v1.3 P1b：404 = 渠道没这个模型 → 拉黑 channel:model 10 分钟、不记模型失败、立即换候选
func Test404BlacklistsChannelModel(t *testing.T) {
	var aCalls, bCalls int32
	upA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&aCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"model not found"}}`))
	}))
	defer upA.Close()
	upB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&bCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":3}}`))
	}))
	defer upB.Close()

	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: upA.URL, APIKeys: []string{"k1"}, Models: []string{"m1"}, Enabled: true},
			{Name: "b", BaseURL: upB.URL, APIKeys: []string{"k2"}, Models: []string{"m2"}, Enabled: true},
		},
	}
	ts, router := newTestServer(t, cfg)
	body := `{"model":"freetoken-auto","messages":[{"role":"system","content":"sys"},{"role":"user","content":"task"}]}`
	if code, b := postChat(t, ts, body); code != http.StatusOK {
		t.Fatalf("404 后应切到 b 成功：%d %s", code, b)
	}
	if got := atomic.LoadInt32(&aCalls); got != 1 {
		t.Fatalf("a 的调用应只有 1（404 立即换候选，不重试），实际 %d", got)
	}
	if got := atomic.LoadInt32(&bCalls); got != 1 {
		t.Fatalf("b 的调用应为 1，实际 %d", got)
	}
	st := router.stats.Models["a:m1"]
	if st == nil {
		t.Fatalf("a:m1 应有统计条目（拉黑）")
	}
	if st.ErrCount != 0 || st.ConsecFails != 0 {
		t.Fatalf("404 不该记模型失败：ErrCount=%d ConsecFails=%d", st.ErrCount, st.ConsecFails)
	}
	cooldown := st.CooldownUntil - time.Now().UnixMilli()
	if cooldown < 9*time.Minute.Milliseconds() || cooldown > 10*time.Minute.Milliseconds() {
		t.Fatalf("a:m1 应被拉黑约 10 分钟，剩余 %v", time.Duration(cooldown*int64(time.Millisecond)))
	}
	if router.stats.Daily.Fail != 0 {
		t.Fatalf("404 切走后客户端拿到 200，不该记客户端失败")
	}

	// 拉黑期内同会话再来：直接走 b（a 被 selectModel 过滤）
	if code, _ := postChat(t, ts, body); code != http.StatusOK {
		t.Fatalf("第二轮应成功：%d", code)
	}
	if got := atomic.LoadInt32(&aCalls); got != 1 {
		t.Fatalf("拉黑期内 a 不应再被调用，实际 %d", got)
	}
}

// v1.3 P2：弱连贯（纯文本）429：无 Retry-After 也不原地退避，立即冷却 key 换候选
func Test429WeakSwitchesImmediately(t *testing.T) {
	var aCalls, bCalls int32
	upA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&aCalls, 1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	}))
	defer upA.Close()
	upB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&bCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":3}}`))
	}))
	defer upB.Close()

	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: upA.URL, APIKeys: []string{"k1"}, Models: []string{"m1"}, Enabled: true},
			{Name: "b", BaseURL: upB.URL, APIKeys: []string{"k2"}, Models: []string{"m2"}, Enabled: true},
		},
	}
	ts, router := newTestServer(t, cfg)
	start := time.Now()
	// 纯文本请求（弱连贯）：429 后不该有 1s 退避等待
	code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("elapsed = %v, want < 1.5s（弱连贯不该原地退避）", elapsed)
	}
	if got := atomic.LoadInt32(&aCalls); got != 1 {
		t.Fatalf("channel a calls = %d, want 1（弱连贯立即换候选）", got)
	}
	if got := atomic.LoadInt32(&bCalls); got != 1 {
		t.Fatalf("channel b calls = %d, want 1", got)
	}
	// 换候选时 key 冷却；429 仍不记模型失败
	cooled := false
	for _, ks := range router.quota.SnapshotKeys() {
		if ks.CooldownUntil > time.Now().UnixMilli() {
			cooled = true
		}
	}
	if !cooled {
		t.Fatal("弱连贯 429 换候选后 key 应冷却")
	}
	for _, k := range []string{"a:m1", "b:m2"} {
		if mst := router.stats.Models[k]; mst != nil && mst.ErrCount > 0 {
			t.Fatalf("%s ErrCount = %d, want 0", k, mst.ErrCount)
		}
	}
}

// v1.3 P2：上游 400 且报错含 tool → 学渠道级 no_tools；之后强连贯请求直接跳过该渠道，
// 弱连贯请求仍会试（纯文本渠道接纯文本请求没问题）
func TestLearnNoToolsFrom400(t *testing.T) {
	var aCalls, bCalls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer k1") {
			atomic.AddInt32(&aCalls, 1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"tools is not supported by this model"}}`))
			return
		}
		atomic.AddInt32(&bCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":3}}`))
	}))
	defer up.Close()

	ts, router := newTestServer(t, testConfig(up.URL))
	toolsBody := `{"model":"freetoken-auto","tools":[{}],"messages":[{"role":"user","content":"task one"}]}`
	if code, body := postChat(t, ts, toolsBody); code != http.StatusOK {
		t.Fatalf("首轮（强连贯）应切到 b 成功：%d %s", code, body)
	}
	if router.noTools["a"] != true {
		t.Fatalf("400 含 tool 应学到 noTools[a]，实际 %v", router.noTools["a"])
	}
	if got := atomic.LoadInt32(&aCalls); got != 1 {
		t.Fatalf("a calls = %d, want 1", got)
	}
	// 强连贯新会话：a 被过滤，直接走 b
	toolsBody2 := `{"model":"freetoken-auto","tools":[{}],"messages":[{"role":"user","content":"task two"}]}`
	if code, _ := postChat(t, ts, toolsBody2); code != http.StatusOK {
		t.Fatalf("第二轮（强连贯）应直接走 b：%d", code)
	}
	if got := atomic.LoadInt32(&aCalls); got != 1 {
		t.Fatalf("a calls = %d, want 1（强连贯应跳过 noTools 渠道）", got)
	}
	if got := atomic.LoadInt32(&bCalls); got != 2 {
		t.Fatalf("b calls = %d, want 2", got)
	}
	// 弱连贯新会话：a 不被过滤，会再试一次然后切 b
	plainBody := `{"model":"freetoken-auto","messages":[{"role":"user","content":"task three"}]}`
	if code, _ := postChat(t, ts, plainBody); code != http.StatusOK {
		t.Fatalf("第三轮（弱连贯）应成功：%d", code)
	}
	if got := atomic.LoadInt32(&aCalls); got != 2 {
		t.Fatalf("a calls = %d, want 2（弱连贯不跳过 noTools 渠道）", got)
	}
	if got := atomic.LoadInt32(&bCalls); got != 3 {
		t.Fatalf("b calls = %d, want 3", got)
	}
}

// v1.3.1 审核 P1：候选遍历总上限——5 家全 429（强连贯退避用尽）也只试前 3 家
func TestFailoverCandidateCap(t *testing.T) {
	var mu sync.Mutex
	used := map[string]int{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		used[r.Header.Get("Authorization")]++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	}))
	defer up.Close()

	cfg := &Config{Port: 34567, Channels: []Channel{}}
	for i := 0; i < 5; i++ {
		name := string(rune('a' + i))
		cfg.Channels = append(cfg.Channels, Channel{Name: name, BaseURL: up.URL,
			APIKeys: []string{"k" + name + name}, Models: []string{"m"}, Enabled: true})
	}

	ts, _ := newTestServer(t, cfg)
	code, _ := postChat(t, ts, `{"model":"freetoken-auto","tools":[{}],"messages":[{"role":"user","content":"hi"}]}`)
	if code == http.StatusOK {
		t.Fatal("全 429 不该成功")
	}

	mu.Lock()
	defer mu.Unlock()
	for i := 3; i < 5; i++ {
		name := string(rune('a' + i))
		if used["k"+name+name] != 0 {
			t.Fatalf("候选 #%d（%s）不该被调用，used=%v", i, name, used)
		}
	}
	total := 0
	for _, n := range used {
		total += n
	}
	if total == 0 {
		t.Fatal("没有任何候选被调用")
	}
}
