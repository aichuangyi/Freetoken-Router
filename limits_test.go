package main

// limits_test.go v0.5.5：上下文窗口 / 最大输出的按候选适配。
// 覆盖：估算、按窗口跳过候选、全装不下时 400、max_tokens 钳制、上游报「太长」后学习。

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// chatFromJSON 用 JSON 造请求：客户端就是这么发过来的，顺带验证字段名对得上
func chatFromJSON(t *testing.T, s string) ChatRequest {
	t.Helper()
	var req ChatRequest
	if err := json.Unmarshal([]byte(s), &req); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return req
}

func TestEstimateTokensMixed(t *testing.T) {
	if n := estimateTokens(""); n != 0 {
		t.Fatalf("空串应为 0，得到 %d", n)
	}
	// 纯英文：4 字符 ≈ 1 token（"hello world!" 12 字符 ≈ 3）
	if n := estimateTokens("hello world!"); n < 2 || n > 5 {
		t.Fatalf("英文估算 %d 不在合理区间", n)
	}
	// 中文：1 字约 1 token，稍微放大一点更安全
	if n := estimateTokens("你好世界"); n < 4 || n > 6 {
		t.Fatalf("中文估算 %d 不在合理区间", n)
	}
	// 中英混排不该退化成 0 或暴涨
	if n := estimateTokens("你好 hello 世界 world"); n < 4 || n > 12 {
		t.Fatalf("混排估算 %d 不在合理区间", n)
	}
}

func TestNeedTokens(t *testing.T) {
	req := chatFromJSON(t, `{"model":"freetoken-auto","max_tokens":1000,"messages":[{"role":"user","content":"hi"}]}`)
	if got, want := req.NeedTokens(), req.PromptTokens()+1000; got != want {
		t.Fatalf("NeedTokens=%d want=%d", got, want)
	}
	// 客户端没写 max_tokens：按 defaultWantOut 估，不能当成 0
	bare := chatFromJSON(t, `{"messages":[{"role":"user","content":"hi"}]}`)
	if got := bare.WantTokens(); got != defaultWantOut {
		t.Fatalf("WantTokens=%d want=%d", got, defaultWantOut)
	}
	// 没有 messages：拿不到内容就不要拦
	if got := (&ChatRequest{}).NeedTokens(); got != 0 {
		t.Fatalf("空请求 NeedTokens=%d want=0", got)
	}
}

func TestClampMaxTokens(t *testing.T) {
	cand := Candidate{Model: "m1", Limits: ModelLimits{MaxOut: 2048}}
	out := shapePayload([]byte(`{"model":"x","max_tokens":64000,"messages":[]}`), cand)
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if n, _ := got["max_tokens"].(float64); int(n) != 2048 {
		t.Fatalf("max_tokens 未钳制: %v", got["max_tokens"])
	}
	// max_completion_tokens 是同一件事的另一个写法，也要钳
	out = shapePayload([]byte(`{"model":"x","max_completion_tokens":64000}`), cand)
	got = nil
	_ = json.Unmarshal(out, &got)
	if n, _ := got["max_completion_tokens"].(float64); int(n) != 2048 {
		t.Fatalf("max_completion_tokens 未钳制: %v", got["max_completion_tokens"])
	}
	// 上限未知时不许动：乱钳只会把正常回答截短
	out = shapePayload([]byte(`{"model":"x","max_tokens":64000}`), Candidate{Model: "m1"})
	got = nil
	_ = json.Unmarshal(out, &got)
	if n, _ := got["max_tokens"].(float64); int(n) != 64000 {
		t.Fatalf("未知上限却改了 max_tokens: %v", got["max_tokens"])
	}
	// 本来就没超上限：原样保留
	out = shapePayload([]byte(`{"model":"x","max_tokens":512}`), cand)
	got = nil
	_ = json.Unmarshal(out, &got)
	if n, _ := got["max_tokens"].(float64); int(n) != 512 {
		t.Fatalf("小值被改动: %v", got["max_tokens"])
	}
}

func TestIsContextOverflow(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   bool
	}{
		{400, `{"error":{"message":"This model's maximum context length is 8192 tokens"}}`, true},
		{413, `{"error":"request entity too large"}`, false}, // 只说大，没说上下文
		{400, `{"error":{"message":"unsupported parameter: tools"}}`, false},
		{429, `{"error":{"message":"rate limit"}}`, false},
		{422, `{"detail":"prompt is too long"}`, true},
	}
	for _, c := range cases {
		if got := isContextOverflow(c.status, c.body); got != c.want {
			t.Fatalf("isContextOverflow(%d,%q)=%v want %v", c.status, c.body, got, c.want)
		}
	}
}

// 大请求不许落到小窗口的候选上：128k 的额度用完了，剩下的 64k 装不下就不该去撞
func TestSelectModelSkipsTooSmallCandidate(t *testing.T) {
	ts, router := newTestServer(t, testConfig("http://127.0.0.1:1"))
	_ = ts
	cfg := router.Config()
	cfg.Channels[0].SetLimits("m1", ModelLimits{Context: 8000})
	cfg.Channels[1].SetLimits("m2", ModelLimits{Context: 200000})

	big := strings.Repeat("a", 160000) // ≈ 40000 tokens
	req := chatFromJSON(t, `{"model":"freetoken-auto","messages":[{"role":"user","content":"`+big+`"}]}`)
	if req.NeedTokens() <= 8000 {
		t.Fatalf("测试数据太小：need=%d", req.NeedTokens())
	}
	cands := router.selectModel(&req, "", false)
	if len(cands) != 1 || cands[0].Model != "m2" {
		t.Fatalf("应只剩 m2，实际 %d 个: %+v", len(cands), cands)
	}
	// 小请求两个候选都该在
	small := chatFromJSON(t, `{"messages":[{"role":"user","content":"hi"}]}`)
	if got := len(router.selectModel(&small, "", false)); got != 2 {
		t.Fatalf("小请求应有两个候选，实际 %d", got)
	}
}

// 谁都装不下：回 400 并说清差距，不能是语焉不详的 503
func TestHandleChatTooLargeReturns400(t *testing.T) {
	cfg := testConfig("http://127.0.0.1:1")
	cfg.Channels[0].ModelLimits = map[string]ModelLimits{"m1": {Context: 8000}}
	cfg.Channels[1].ModelLimits = map[string]ModelLimits{"m2": {Context: 4000}}
	ts, _ := newTestServer(t, cfg)
	big := strings.Repeat("a", 160000)
	code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[{"role":"user","content":"`+big+`"}]}`)
	if code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400: %s", code, body)
	}
	if !strings.Contains(body, "request too large") || !strings.Contains(body, "8000") {
		t.Fatalf("400 文案没说清差距: %s", body)
	}
}

// 上游说「太长」：记成该模型上限（只往小改），并且不当成模型故障
func TestLearnContextLimit(t *testing.T) {
	ts, router := newTestServer(t, testConfig("http://127.0.0.1:1"))
	_ = ts
	router.LearnContextLimit("a", "m1", 9000)
	if lim := router.channelByName("a").LimitsOf("m1"); lim.Context != 8999 {
		t.Fatalf("学习后 Context=%d want 8999", lim.Context)
	}
	// 8999 装不下、8998 装得下
	if (Candidate{Limits: router.channelByName("a").LimitsOf("m1")}).Fits(9000) {
		t.Fatal("Fits 应判定装不下")
	}
	if !(Candidate{Limits: router.channelByName("a").LimitsOf("m1")}).Fits(8000) {
		t.Fatal("Fits 应判定装得下")
	}
	// 更小的请求也被拒：说明真实上限更小，必须跟着往下收
	router.LearnContextLimit("a", "m1", 5000)
	if lim := router.channelByName("a").LimitsOf("m1"); lim.Context != 4999 {
		t.Fatalf("上限没跟着往下收: %d", lim.Context)
	}
	// 反过来绝不允许往上放：大请求成功不代表小请求也一定装得下
	router.LearnContextLimit("a", "m1", 20000)
	if lim := router.channelByName("a").LimitsOf("m1"); lim.Context != 4999 {
		t.Fatalf("上限被反向放大: %d", lim.Context)
	}
	// 窗口未知时一律放行，不能凭猜否掉候选
	if !(Candidate{}).Fits(1000000) {
		t.Fatal("未知窗口应放行")
	}
}

// 并发回归（修 P0）：LearnContextLimit 早期是持锁原地改 ModelLimits map，
// 而 GET /api/config 在读锁外 marshal 同一份 map → fatal error:
// concurrent map iteration and map write（不可 recover，进程直接退出）。
// 现在学习走写时复制：并发「学习上限」与「序列化配置」任何竞争都会被 -race 抓到。
func TestLearnContextLimitConcurrentMarshal(t *testing.T) {
	ts, router := newTestServer(t, testConfig("http://127.0.0.1:1"))
	_ = ts
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			router.LearnContextLimit("a", "m1", 1000+i*100)
		}(i)
		go func() {
			defer wg.Done()
			_ = router.ConfigJSON()
			_, _ = json.Marshal(router.Config())
		}()
	}
	wg.Wait()
	// ConfigJSON 必须是可解析的 JSON（曾误把 []byte 交给 json.Encoder，被编成 base64 字符串）
	var snap Config
	if err := json.Unmarshal(router.ConfigJSON(), &snap); err != nil {
		t.Fatalf("ConfigJSON 不是合法 JSON: %v", err)
	}
	if len(snap.Channels) == 0 {
		t.Fatal("ConfigJSON 没带出渠道")
	}
	if lim := router.channelByName("a").LimitsOf("m1"); lim.Context <= 0 {
		t.Fatal("学习没生效")
	}
}

// 端到端：客户端要 64000，候选只给 2048，发到上游的必须是 2048
func TestMaxTokensClampedToCandidateMaxOut(t *testing.T) {
	var seen string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer up.Close()

	cfg := testConfig(up.URL)
	cfg.Channels[0].ModelLimits = map[string]ModelLimits{"m1": {MaxOut: 2048}}
	ts, _ := newTestServer(t, cfg)
	code, body := postChat(t, ts, `{"model":"m1","max_tokens":64000,"messages":[{"role":"user","content":"hi"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status=%d: %s", code, body)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(seen), &got); err != nil {
		t.Fatalf("上游请求体不是 JSON: %s", seen)
	}
	if n, _ := got["max_tokens"].(float64); int(n) != 2048 {
		t.Fatalf("上游收到 max_tokens=%v want 2048", got["max_tokens"])
	}
}

// 对外报的窗口只能是候选里最小的那个：客户端照着它截断才不会因为换模型而炸
func TestContextRangeReportsMinimum(t *testing.T) {
	ts, router := newTestServer(t, testConfig("http://127.0.0.1:1"))
	_ = ts
	cfg := router.Config()
	cfg.Channels[0].SetLimits("m1", ModelLimits{Context: 128000, MaxOut: 8192})
	cfg.Channels[1].SetLimits("m2", ModelLimits{Context: 64000, MaxOut: 4096})
	minCtx, minOut := router.ContextRange()
	if minCtx != 64000 || minOut != 4096 {
		t.Fatalf("ContextRange=(%d,%d) want (64000,4096)", minCtx, minOut)
	}
	if maxCtx := router.MaxContext(); maxCtx != 128000 {
		t.Fatalf("MaxContext=%d want 128000", maxCtx)
	}
}
