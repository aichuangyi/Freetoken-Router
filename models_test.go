package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 客户端只看得到一个入口模型：上游模型名与 auto-* 别名都不外露，聚合才不会被绕过
func TestModelsEndpointExposesSingleGatewayModel(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"total_tokens":3}}`))
	}))
	defer up.Close()

	stats := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}
	rt := NewRouter(testConfig(up.URL), stats, "")
	defer rt.Close()
	mux := http.NewServeMux()
	srv := &Server{router: rt}
	mux.HandleFunc("/v1/models", srv.handleModels)
	mux.HandleFunc("/v1/chat/completions", srv.handleChat)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/v1/models")
	if err != nil {
		t.Fatalf("get models: %v", err)
	}
	defer resp.Body.Close()
	var out ModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Data) != 1 || out.Data[0].ID != GatewayModelID {
		t.Fatalf("清单应只有 %q，实际 %+v", GatewayModelID, out.Data)
	}

	// 客户端用唯一入口模型发请求，实际走哪家由网关按 route_mode 决定
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"freetoken-auto","messages":[]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d %s", rec.Code, rec.Body.String())
	}
}
