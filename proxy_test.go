package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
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
		Profiles: map[string]ModelProfile{
			"m1": {Capability: 90, SpeedTier: "fast"},
			"m2": {Capability: 80, SpeedTier: "fast"},
		},
	}
}

// P0-1：429 后必须真的换下一个候选，而不是直接放弃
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
	code, body := postChat(t, ts, `{"model":"auto-smart","messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("upstream calls = %d, want 2", got)
	}
}

// P2：同渠道有第二把 key 时，401 应换 key 而不是直接放弃该渠道
func TestKeyPoolRetryOn401(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"completion_tokens":1}}`))
	}))
	defer up.Close()

	cfg := &Config{
		Channels: []Channel{{
			Name: "a", BaseURL: up.URL, APIKeys: []string{"k1", "k2"},
			Models: []string{"m1"}, Enabled: true,
		}},
		Profiles: map[string]ModelProfile{"m1": {Capability: 80}},
	}
	ts, _ := newTestServer(t, cfg)
	code, body := postChat(t, ts, `{"model":"auto-smart","messages":[]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("upstream calls = %d, want 2 (key pool retry)", got)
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
	code, body := postChat(t, ts, `{"model":"auto-smart","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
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
	code, body := postChat(t, ts, `{"model":"auto-smart","messages":[{"role":"user","content":"hi"}]}`)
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

// P2：auth_token 开启后必须校验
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
	if code != http.StatusUnauthorized {
		t.Fatalf("no token: status = %d, want 401", code)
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
		Profiles: map[string]ModelProfile{"m1": {Capability: 80}},
	}
	ts, _ := newTestServer(t, cfg)

	if code, body := postChat(t, ts, `{"model":"auto-smart","messages":[]}`); code != http.StatusOK {
		t.Fatalf("first request: %d %s", code, body)
	}
	if code, _ := postChat(t, ts, `{"model":"auto-smart","messages":[]}`); code != http.StatusServiceUnavailable {
		t.Fatalf("second request: status = %d, want 503", code)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("upstream calls = %d, want 1", got)
	}
}
