package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 指纹稳定性：同一 system + 首条 user → 同一指纹；换任务 → 新指纹；无 user → 空
func TestSessionKeyStable(t *testing.T) {
	reqA := chatFromJSON(t, `{"messages":[{"role":"system","content":"you are a coder"},{"role":"user","content":"fix the bug"}]}`)
	reqB := chatFromJSON(t, `{"messages":[{"role":"system","content":"you are a coder"},{"role":"user","content":"fix the bug"},{"role":"assistant","content":"done"},{"role":"user","content":"and now write tests"}]}`)
	reqC := chatFromJSON(t, `{"messages":[{"role":"system","content":"you are a coder"},{"role":"user","content":"write tests"}]}`)
	reqD := chatFromJSON(t, `{"messages":[{"role":"system","content":"you are a coder"}]}`)

	ka := sessionKey(&reqA, "")
	kb := sessionKey(&reqB, "")
	if ka != kb {
		t.Fatalf("同会话增量轮次指纹应一致：%q vs %q", ka, kb)
	}
	if kb == sessionKey(&reqC, "") {
		t.Fatalf("换了任务（新首条 user）指纹应不同")
	}
	if sessionKey(&reqD, "") != "" {
		t.Fatalf("无 user 消息应返回空指纹")
	}
	if len(ka) != 32 {
		t.Fatalf("指纹应为 16 字节 hex，实际长度 %d", len(ka))
	}
	// LAN 前缀参与指纹，不同来源不串台
	if sessionKey(&reqA, "lan:1.2.3.4:") == sessionKey(&reqA, "lan:5.6.7.8:") {
		t.Fatalf("LAN 前缀应参与指纹")
	}
}

// 粘性重排（v1.5.0 族级）：命中族整块提前；置顶前三免疫；用户置顶豁免；冷却回落。
// v1.5.3 拆分后路由序 = 能力序 → 内置档位表 → 未知族垫底（Codex 审核 P1：未知族不得污染路由）；
// 未知族置顶只发生在界面展示序（priority_resolved）。本测试走路由序：
// deepseek-4.1 / qwen3-max / glm-4.6 在前，foo-3 / zzz-9 两个未收录族垫底（rank 3、4）。
func TestSelectModelStickyRearrange(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"DeepSeek-V4.1"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"qwen3-max"}, Enabled: true},
			{Name: "c", BaseURL: "http://z", APIKeys: []string{"k3"}, Models: []string{"glm-4.6"}, Enabled: true},
			{Name: "d", BaseURL: "http://w", APIKeys: []string{"k4"}, Models: []string{"foo-3"}, Enabled: true},
			{Name: "e", BaseURL: "http://v", APIKeys: []string{"k5"}, Models: []string{"zzz-9"}, Enabled: true},
		},
	}
	stats := &StatsFile{Keys: map[string]*KeyStats{}, Models: map[string]*ModelStats{}}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)

	req := &ChatRequest{Model: "freetoken-auto"}
	// 路由序：内置档位表在前（deepseek-4.1 旗舰档 Order 0 → qwen3-max → glm-4.6），未知族垫底
	if got := r.selectModel(req, "", false)[0].Key; got != "a:DeepSeek-V4.1" {
		t.Fatalf("路由序首个应为旗舰档 deepseek-4.1，实际 %q", got)
	}

	// 命中 rank>=3 的族：整块提前（zzz-9 从 rank 4 提到最前）
	r.sticky.Remember("fp", "zzz-9", time.Now().UnixMilli())
	if got := r.selectModel(req, "fp", false)[0].Key; got != "e:zzz-9" {
		t.Fatalf("粘性应把 zzz-9 整块提到最前，实际 %q", got)
	}
	r.sticky.Forget("fp")

	// 置顶前三免疫：命中 glm-4.6（rank 2），重排是白搬
	r.sticky.Remember("fp", "glm-4.6", time.Now().UnixMilli())
	if got := r.selectModel(req, "fp", false)[0].Key; got != "a:DeepSeek-V4.1" {
		t.Fatalf("置顶前三的族不该被重排（顺序保持不变），首个 = %q", got)
	}
	r.sticky.Forget("fp")

	// 用户置顶豁免：model_priority 前三里有候选族，粘性不得顶掉用户意图
	cfg.ModelPriority = []string{"glm-4.6", "qwen3-max", "deepseek-4.1"}
	r.sticky.Remember("fp", "zzz-9", time.Now().UnixMilli())
	if got := r.selectModel(req, "fp", false)[0].Key; got != "c:glm-4.6" {
		t.Fatalf("用户置顶的族不该被粘性顶掉，首个 = %q", got)
	}
	r.sticky.Forget("fp")

	cfg.ModelPriority = nil // 上一小节置顶过，清掉免得污染冷却小节
	// 冷却中的粘性模型被过滤后，回落到顺序首位（族级冷却只挪序，这里是模型冷却删候选）
	stats.Models["b:qwen3-max"] = &ModelStats{CooldownUntil: 1 << 62}
	r.sticky.Remember("fp", "qwen3-max", time.Now().UnixMilli())
	if got := r.selectModel(req, "fp", false)[0].Key; got != "a:DeepSeek-V4.1" {
		t.Fatalf("冷却的粘性模型应被过滤，实际 %q", got)
	}
	r.sticky.Forget("fp")

	// 过期条目等同不存在：按路由序，首个仍是旗舰档 deepseek-4.1
	r.sticky.Remember("fp2", "qwen3-max", time.Now().UnixMilli()-stickyTTL.Milliseconds()-1)
	if got := r.selectModel(req, "fp2", false)[0].Key; got != "a:DeepSeek-V4.1" {
		t.Fatalf("过期粘性应失效，实际 %q", got)
	}
}

// LRU 淘汰与 Forget
func TestStickyStoreLRU(t *testing.T) {
	s := newStickyStore()
	now := time.Now().UnixMilli()
	for i := 0; i < stickyMaxEntries; i++ {
		s.Remember("fp"+string(rune('a'+i)), "m", now)
	}
	s.Remember("overflow", "m", now) // 触发淘汰最久未用的 fp"a"
	if s.Lookup("fp"+string(rune('a')), now, stickyTTL) != "" {
		t.Fatalf("最久未用的条目应被淘汰")
	}
	if s.Lookup("overflow", now, stickyTTL) != "m" {
		t.Fatalf("新条目应存在")
	}
	s.Forget("overflow")
	if s.Lookup("overflow", now, stickyTTL) != "" {
		t.Fatalf("Forget 后应查不到")
	}
	// 空指纹是 no-op
	s.Forget("")
	s.Remember("", "m", now)
}

// 日额度剩余比例：RPD/TPD 取更紧者；未配置返回 1
func TestDayQuotaRemaining(t *testing.T) {
	cfg := &Config{Channels: []Channel{{Name: "a", RPD: 100, TPD: 1000}}}
	stats := &StatsFile{Keys: map[string]*KeyStats{
		"k1": {Day: time.Now().UTC().Format("2006-01-02"), DayReqs: 90, DayTokens: 100},
	}}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)
	if got := r.dayQuotaRemaining(&cfg.Channels[0], "k1", time.Now().UnixMilli()); got < 0.09 || got > 0.11 {
		t.Fatalf("RPD 剩余应为 0.1，实际 %v", got)
	}
	stats.Keys["k1"].DayReqs = 0
	stats.Keys["k1"].DayTokens = 900
	if got := r.dayQuotaRemaining(&cfg.Channels[0], "k1", time.Now().UnixMilli()); got < 0.09 || got > 0.11 {
		t.Fatalf("TPD 更紧时应取 TPD，实际 %v", got)
	}
	// 未配置额度：满额
	cfg2 := &Config{Channels: []Channel{{Name: "a"}}}
	r2 := NewRouter(cfg2, stats, "")
	t.Cleanup(r2.Close)
	if got := r2.dayQuotaRemaining(&cfg2.Channels[0], "k1", time.Now().UnixMilli()); got != 1 {
		t.Fatalf("未配置额度应返回 1，实际 %v", got)
	}
}

// 端到端：首轮 401 切到 b 并记住；同会话第二轮直接钉在 b 上，a 不再被调用
func TestStickyRememberAndRelease(t *testing.T) {
	var callsA, callsB int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 两个渠道共用一个上游：按 Authorization 头区分渠道
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer k1") {
			atomic.AddInt32(&callsA, 1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
			return
		}
		atomic.AddInt32(&callsB, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","choices":[],"usage":{"completion_tokens":1}}`))
	}))
	defer up.Close()

	ts, router := newTestServer(t, testConfig(up.URL))
	body := `{"model":"freetoken-auto","messages":[{"role":"system","content":"sys"},{"role":"user","content":"task one"}]}`
	if code, b := postChat(t, ts, body); code != http.StatusOK {
		t.Fatalf("首轮应切到 b 成功：%d %s", code, b)
	}
	creq := chatFromJSON(t, body)
	fp := sessionKey(&creq, "")
	if got := router.sticky.Lookup(fp, time.Now().UnixMilli(), stickyTTL); got != "m2" {
		t.Fatalf("成功后应记住 m2 族，实际 %q", got)
	}

	// 同会话第二轮：钉在 b:m2，a 不再被调用
	if code, b := postChat(t, ts, body); code != http.StatusOK {
		t.Fatalf("第二轮应成功：%d %s", code, b)
	}
	if got := atomic.LoadInt32(&callsA); got != 1 {
		t.Fatalf("a 的调用应停留在 1（第二轮直接走粘性 b），实际 %d", got)
	}
	if got := atomic.LoadInt32(&callsB); got != 2 {
		t.Fatalf("b 应有 2 次调用，实际 %d", got)
	}

	// 换个任务（新指纹）：a 的 key 已禁用，仍从顺序走（b 兜底），行为不变
	body2 := `{"model":"freetoken-auto","messages":[{"role":"system","content":"sys"},{"role":"user","content":"task two"}]}`
	if code, _ := postChat(t, ts, body2); code != http.StatusOK {
		t.Fatalf("新会话应成功：%d", code)
	}
}

// v1.3 P2：请求特征分级——tools/functions/json_schema → 强连贯；纯文本 → 弱连贯
func TestRequestNeedsTools(t *testing.T) {
	cases := []struct {
		body string
		want bool
	}{
		{`{"model":"freetoken-auto","messages":[]}`, false},
		{`{"tools":[]}`, false},
		{`{"tools":null}`, false},
		{`{"tools":[{}]}`, true},
		{`{"functions":[{}]}`, true},
		{`{"response_format":{"type":"json_schema"}}`, true},
		{`{"response_format":{"type":"text"}}`, false},
		{`null`, false},                         // 非对象
		{`[1,2]`, false},                        // 数组不是对象
		{`{"unknown":{"tools":[{}]}}`, false},   // tools 嵌在未知键下不算顶层
		{`{"tools":[{}],"junk":[1,2,3]}`, true}, // 未知键照常跳过
		{`{"response_format":{"type":"json_schema","schema":{"a":1}}}`, true},
	}
	for _, c := range cases {
		if got := requestNeedsTools([]byte(c.body)); got != c.want {
			t.Fatalf("body=%s → %v，期望 %v", c.body, got, c.want)
		}
	}
}

// v1.3 P2：弱连贯 TTL 5min、强连贯 30min；Remember 委托强 TTL
func TestStickyWeakTTL(t *testing.T) {
	now := time.Now().UnixMilli()
	// 到期检查用没命中过的条目：命中会滑动续期（空闲超时才失效）
	s := newStickyStore()
	s.RememberWithTTL("fp", "a:m1", now, stickyWeakTTL)
	if got := s.Lookup("fp", now+stickyWeakTTL.Milliseconds()+1, stickyWeakTTL); got != "" {
		t.Fatalf("弱粘性到期应失效")
	}
	// 未到期有效
	s2 := newStickyStore()
	s2.RememberWithTTL("fp", "a:m1", now, stickyWeakTTL)
	if got := s2.Lookup("fp", now+stickyWeakTTL.Milliseconds()-1, stickyWeakTTL); got != "a:m1" {
		t.Fatalf("弱粘性未到期应有效，实际 %q", got)
	}
	s.RememberWithTTL("fp2", "a:m1", now, stickyTTL)
	if got := s.Lookup("fp2", now+stickyWeakTTL.Milliseconds()+1, stickyTTL); got != "a:m1" {
		t.Fatalf("强粘性在弱 TTL 之外仍应有效，实际 %q", got)
	}
	// Remember 默认强 TTL
	s.Remember("fp3", "a:m1", now)
	if got := s.Lookup("fp3", now+stickyWeakTTL.Milliseconds()+1, stickyTTL); got != "a:m1" {
		t.Fatalf("Remember 应委托 stickyTTL")
	}
}

// v1.3 P2：noTools 过滤——强连贯请求跳过标记渠道，弱连贯不受影响
func TestSelectModelNoToolsFilter(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"m1"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"m2"}, Enabled: true},
		},
	}
	stats := &StatsFile{Keys: map[string]*KeyStats{}, Models: map[string]*ModelStats{}}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)
	r.LearnNoTools("a")
	req := &ChatRequest{Model: "freetoken-auto"}
	if got := len(r.selectModel(req, "", true)); got != 1 {
		t.Fatalf("强连贯应过滤 noTools 渠道，剩 %d 个候选", got)
	}
	if got := r.selectModel(req, "", true)[0].Key; got != "b:m2" {
		t.Fatalf("强连贯首个应为 b:m2，实际 %q", got)
	}
	if got := len(r.selectModel(req, "", false)); got != 2 {
		t.Fatalf("弱连贯不受 noTools 影响，应有 2 个候选，实际 %d", got)
	}
}

// v1.3.1 审核 P2：StickyStore 并发读写混压——LRU 顺序与条目数不失控（无 -race 环境下的结构验证）
func TestStickyConcurrentStress(t *testing.T) {
	st := newStickyStore()
	var wg sync.WaitGroup
	for g := 0; g < 100; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := fmt.Sprintf("k-%d", id)
			for i := 0; i < 50; i++ {
				st.RememberWithTTL(key, "ch:model", time.Now().UnixMilli(), stickyTTL)
				if st.Lookup(key, time.Now().UnixMilli(), stickyTTL) == "" {
					t.Errorf("goroutine %d 第 %d 轮：刚写入的条目查不到", id, i)
				}
				if id%7 == 0 {
					st.Forget(key)
				}
			}
		}(g)
	}
	wg.Wait()

	seen := map[string]bool{}
	for _, k := range st.order {
		if seen[k] {
			t.Fatalf("order 出现重复条目: %s", k)
		}
		seen[k] = true
	}
	if len(st.order) != len(st.entries) {
		t.Fatalf("order=%d 与 entries=%d 不一致", len(st.order), len(st.entries))
	}
	if len(st.entries) > stickyMaxEntries {
		t.Fatalf("条目数 %d 超过上限 %d", len(st.entries), stickyMaxEntries)
	}
}

// v1.3.1 审核 P2：非回环监听（含 ::）才加来源前缀，回环不加
func TestLanSessionPrefix(t *testing.T) {
	if lanSessionPrefix("127.0.0.1", "127.0.0.1:1234") != "" {
		t.Fatal("回环监听不该加前缀")
	}
	if lanSessionPrefix("localhost", "127.0.0.1:9") != "" {
		t.Fatal("localhost 监听不该加前缀")
	}
	got := lanSessionPrefix("::", "[::1]:5555")
	if !strings.HasPrefix(got, "lan:[::1]:") {
		t.Fatalf(":: 监听应加来源前缀，得到 %q", got)
	}
	got = lanSessionPrefix("0.0.0.0", "192.168.1.9:7000")
	if got != "lan:192.168.1.9:" {
		t.Fatalf("0.0.0.0 监听的前缀错误: %q", got)
	}
}
