package main

import (
	"testing"
	"time"
)

// v1.5.0 L1：模型族优先级压过一切实测数据——0 档族永远先于 2 档族，
// 哪怕前者错误率 50%、首 token 慢 5 倍。实测数据只用于冷却与界面展示，不再重排候选。
func TestSelectModelFamilyOrderBeatsStats(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "slow", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"DeepSeek-V4.1"}, Enabled: true},
			{Name: "fast", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"qwen3-turbo"}, Enabled: true},
		},
	}
	stats := &StatsFile{
		Keys: map[string]*KeyStats{},
		Models: map[string]*ModelStats{
			// 0 档族数据再差也不降级：错误率 50%、首 token 慢 5 倍
			"slow:DeepSeek-V4.1": {ReqTotal: 10, ErrCount: 5, StreamTTFT: 999},
			// 2 档族数据再好也只排在 0 档后面
			"fast:qwen3-turbo": {ReqTotal: 10, ErrCount: 0, StreamTTFT: 100},
		},
	}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)

	cands := r.selectModel(&ChatRequest{}, "", false)
	want := []string{"slow:DeepSeek-V4.1", "fast:qwen3-turbo"}
	if len(cands) != len(want) {
		t.Fatalf("candidates = %d, want %d: %+v", len(cands), len(want), cands)
	}
	for i, k := range want {
		if cands[i].Key != k {
			t.Fatalf("candidates[%d] = %s, want %s（实测数据不得重排：%v）", i, cands[i].Key, k, cands)
		}
	}
}

// 同族跨渠道：L2 是服务商配置顺序（渠道数组下标），与实测数据无关；
// L3 是渠道内模型顺序（Models 数组下标）——▲▼ 改的就是它。
func TestSelectModelSameFamilyKeepsProviderAndModelOrder(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"},
				Models: []string{"DeepSeek-V4.1", "deepseek-4.1-chat"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"},
				Models: []string{"deepseek-4.1-chat", "DeepSeek-V4.1"}, Enabled: true},
		},
	}
	stats := &StatsFile{
		Keys: map[string]*KeyStats{},
		Models: map[string]*ModelStats{
			// b 渠道数据全面更好，旧契约会把它排到最前；新契约里 L2/L3 不看数据
			"b:deepseek-4.1-chat": {ReqTotal: 10, ErrCount: 0, StreamTTFT: 100},
			"b:DeepSeek-V4.1":     {ReqTotal: 10, ErrCount: 0, StreamTTFT: 100},
			"a:DeepSeek-V4.1":     {ReqTotal: 10, ErrCount: 5, StreamTTFT: 999},
			"a:deepseek-4.1-chat": {ReqTotal: 10, ErrCount: 5, StreamTTFT: 999},
		},
	}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)

	cands := r.selectModel(&ChatRequest{}, "", false)
	// 族 deepseek-4.1 → 渠道 a 在前 → 渠道内按 Models 数组序；b 同理跟在后面
	want := []string{"a:DeepSeek-V4.1", "a:deepseek-4.1-chat", "b:deepseek-4.1-chat", "b:DeepSeek-V4.1"}
	if len(cands) != len(want) {
		t.Fatalf("candidates = %d, want %d: %+v", len(cands), len(want), cands)
	}
	for i, k := range want {
		if cands[i].Key != k {
			t.Fatalf("candidates[%d] = %s, want %s（%v）", i, cands[i].Key, k, cands)
		}
	}
}

// 族级冷却只挪顺序不删候选：整族挪到末尾，普通对话仍能兜底，不会被削成 503。
func TestSelectModelFamilyCooldownMovesToEnd(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"DeepSeek-V4.1"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"qwen3-turbo"}, Enabled: true},
		},
	}
	stats := &StatsFile{Keys: map[string]*KeyStats{}, Models: map[string]*ModelStats{}}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)

	r.CoolFamily("deepseek-4.1", 10*time.Minute)

	cands := r.selectModel(&ChatRequest{}, "", false)
	if len(cands) != 2 {
		t.Fatalf("族级冷却不得删候选，得到 %d 个：%+v", len(cands), cands)
	}
	if cands[0].Key != "b:qwen3-turbo" {
		t.Fatalf("冷却族应挪到末尾，首个 = %q", cands[0].Key)
	}
	if cands[1].Key != "a:DeepSeek-V4.1" {
		t.Fatalf("冷却族仍在候选里，尾部 = %q", cands[1].Key)
	}
}

// 未收录族（无档位）按渠道数降序、同数字典序兜底：顺序稳定，界面刷新不跳行。
func TestSelectModelUnknownFamilyTieBreak(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"m1"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"m2"}, Enabled: true},
		},
	}
	stats := &StatsFile{Keys: map[string]*KeyStats{}, Models: map[string]*ModelStats{}}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)

	cands := r.selectModel(&ChatRequest{}, "", false)
	if len(cands) != 2 || cands[0].Key != "a:m1" || cands[1].Key != "b:m2" {
		t.Fatalf("未知族同渠道数应按字典序：%+v", cands)
	}
}
