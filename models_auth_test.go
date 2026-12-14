package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 客户端「拉取模型列表」这一步经常不带 Authorization，或者还留着已经改掉的旧口令。
// 本机必须放行，否则用户在自己客户端里只会看到「列不出模型」，联想不到该去改 key。
// 远程（非本机来源）仍然必须带口令，否则等于把网关模型清单无条件公开。
func TestModelsLoopbackBypassesAuth(t *testing.T) {
	cfg := testConfig("http://127.0.0.1:9")
	cfg.AuthToken = "secret-token"
	stats := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}
	rt := NewRouter(cfg, stats, "")
	defer rt.Close()
	srv := &Server{router: rt}

	cases := []struct {
		name       string
		remoteAddr string
		want       int
	}{
		{"本机无口令", "127.0.0.1:54321", http.StatusOK},
		{"本机旧口令", "127.0.0.1:54321", http.StatusOK},
		{"远程无口令", "203.0.113.9:54321", http.StatusUnauthorized},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.RemoteAddr = c.remoteAddr
		if c.name == "本机旧口令" {
			req.Header.Set("Authorization", "Bearer 过期口令")
		}
		rec := httptest.NewRecorder()
		srv.handleModels(rec, req)
		if rec.Code != c.want {
			t.Fatalf("%s：期望 %d，实际 %d", c.name, c.want, rec.Code)
		}
	}
}

// 聊天接口与模型清单同一策略：本机免口令，远程必须带 auth_token。
// 本机不带口令的请求应走到「请求体必须是 JSON 对象」那步（400），而不是 401 ——
// 401 只应该出现在「远程来源没带/带错口令」时。
func TestChatLoopbackBypassesAuth(t *testing.T) {
	cfg := testConfig("http://127.0.0.1:9")
	cfg.AuthToken = "secret-token"
	stats := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}
	rt := NewRouter(cfg, stats, "")
	defer rt.Close()
	srv := &Server{router: rt}

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	srv.handleChat(rec, req)
	if rec.Code == http.StatusUnauthorized {
		t.Fatal("本机无口令的聊天请求不应 401")
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.RemoteAddr = "203.0.113.9:54321"
	rec = httptest.NewRecorder()
	srv.handleChat(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("远程无口令的聊天请求应 401，实际 %d", rec.Code)
	}
}
