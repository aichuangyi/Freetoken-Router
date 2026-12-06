package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 冒烟测试：用本地 mock 上游把三档路由、故障转移与流式转发端到端跑一遍。
// 与 tools/smoke.py 等价，但不依赖本机 Python，`go test -run TestSmoke -v` 即可。

const (
	smokeSimplePrompt  = "帮我翻译一下这句话"
	smokeComplexPrompt = "请设计一个分布式架构，分析并发下的性能瓶颈，并给出实现方案"
)

// mockUpstream 模拟 OpenAI 兼容上游：strong-m 慢、fast-m 快，校验 Bearer key，支持流式。
func mockUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer GOOD_KEY" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"bad key"}}`)
			return
		}
		var req ChatRequest
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		if strings.Contains(req.Model, "strong") {
			time.Sleep(250 * time.Millisecond)
		} else {
			time.Sleep(20 * time.Millisecond)
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			for _, part := range []string{"你", "好"} {
				chunk := fmt.Sprintf(`{"id":"x","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{"content":%q}}]}`, req.Model, part)
				_, _ = io.WriteString(w, "data: "+chunk+"\n\n")
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"x","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`, req.Model)
	}))
	t.Cleanup(up.Close)
	return up
}

// deadUpstream 模拟全挂的渠道（500），用来验证故障转移。
func deadUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"message":"boom"}}`)
	}))
	t.Cleanup(up.Close)
	return up
}

func smokeConfig(upURL, deadURL, mode string) *Config {
	chs := []Channel{
		{Name: "up", BaseURL: upURL, APIKeys: []string{"GOOD_KEY"}, Models: []string{"strong-m", "fast-m"}, Enabled: true},
	}
	if deadURL != "" {
		// dead-m 能力分最高，理论上会被优先选中，但上游 500 → 必须落到 up 渠道
		chs = append([]Channel{
			{Name: "dead", BaseURL: deadURL, APIKeys: []string{"GOOD_KEY"}, Models: []string{"dead-m"}, Enabled: true},
		}, chs...)
	}
	return &Config{
		Port:      34567,
		RouteMode: mode,
		Channels:  chs,
		Profiles: map[string]ModelProfile{
			"strong-m": {Capability: 95, SpeedTier: "slow"},
			"fast-m":   {Capability: 60, SpeedTier: "ultra"},
			"dead-m":   {Capability: 99, SpeedTier: "ultra"},
		},
	}
}

func smokeBody(model, prompt string, stream bool) string {
	b, _ := json.Marshal(map[string]any{
		"model":    model,
		"stream":   stream,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
	})
	return string(b)
}

func smokeRun(t *testing.T, cfg *Config, model, prompt string, stream bool) (int, string) {
	t.Helper()
	ts, _ := newTestServer(t, cfg)
	return postChat(t, ts, smokeBody(model, prompt, stream))
}

// TestSmokeRouting 覆盖三档路由的选择结果。
func TestSmokeRouting(t *testing.T) {
	up := mockUpstream(t)
	cases := []struct {
		name, mode, prompt, want string
	}{
		{"smart复杂", "auto-smart", smokeComplexPrompt, "strong-m"},
		{"fast简单", "auto-fast", smokeSimplePrompt, "fast-m"},
		{"balance简单", "auto-balance", smokeSimplePrompt, "fast-m"},
		{"balance复杂", "auto-balance", smokeComplexPrompt, "strong-m"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, body := smokeRun(t, smokeConfig(up.URL, "", c.mode), "auto", c.prompt, false)
			if code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", code, body)
			}
			if !strings.Contains(body, fmt.Sprintf(`"model":%q`, c.want)) {
				t.Fatalf("mode %s 期望由 %s 服务，实际返回 %s", c.mode, c.want, body)
			}
		})
	}
}

// TestSmokeExplicitModel 指定模型时不走分类器。
func TestSmokeExplicitModel(t *testing.T) {
	up := mockUpstream(t)
	code, body := smokeRun(t, smokeConfig(up.URL, "", "auto-smart"), "fast-m", smokeComplexPrompt, false)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if !strings.Contains(body, `"model":"fast-m"`) {
		t.Fatalf("期望 fast-m，实际 %s", body)
	}
}

// TestSmokeStream 流式请求应原样透传 SSE。
func TestSmokeStream(t *testing.T) {
	up := mockUpstream(t)
	code, body := smokeRun(t, smokeConfig(up.URL, "", "auto-fast"), "auto", smokeSimplePrompt, true)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if !strings.Contains(body, "data:") || !strings.Contains(body, "[DONE]") {
		t.Fatalf("流式响应缺少 SSE 帧: %s", body)
	}
}

// TestSmokeFailover 首选渠道 500 时应自动换候选并成功返回。
func TestSmokeFailover(t *testing.T) {
	up := mockUpstream(t)
	dead := deadUpstream(t)
	code, body := smokeRun(t, smokeConfig(up.URL, dead.URL, "auto-smart"), "auto", smokeComplexPrompt, false)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if strings.Contains(body, "dead-m") {
		t.Fatalf("不应由死渠道服务: %s", body)
	}
	if !strings.Contains(body, `"model":"strong-m"`) {
		t.Fatalf("期望转移到 strong-m，实际 %s", body)
	}
}
