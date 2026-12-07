package main

import "testing"

// TestInferProfile 锁住「按模型名推断能力分」的规则：规模数字优先，内置表兜底，
// 认不出来给 50/medium。误匹配（把 32k 当 32B、把 gpt-4 当 4B）是这里最容易踩的坑。
func TestInferProfile(t *testing.T) {
	cases := []struct {
		model string
		cap   int
		tier  string
	}{
		// 规模解析：名字里的 B 数直接当能力分，档位按规模
		{"Qwen/Qwen2.5-72B-Instruct", 72, "slow"},
		{"llama-3.1-70b", 70, "slow"},
		{"meta-llama/Llama-3.1-7B-Instruct", 7, "ultra"},
		{"1.5b", 2, "ultra"},           // 四舍五入，最小 1
		{"mixtral-8x7b", 56, "slow"},   // MoE 总量：8x7 = 56
		{"8b", 8, "ultra"},             // <=8 ultra
		{"14b", 14, "fast"},            // <=14 fast
		{"40b", 40, "medium"},          // <=40 medium
		{"41b", 41, "slow"},            // >40 slow
		{"nemotron-350b", 100, "slow"}, // >100 截到 100
		{"qwen-32k", 50, "medium"},     // 32k 是窗口不是规模，不许解析成 32
		{"gpt-4", 50, "medium"},        // gpt-4 也不许解析成 4B
		// 内置表：已知模型名
		{"gpt-4o", 70, "medium"},
		{"openai/gpt-4o-mini", 45, "ultra"}, // 先长后短，mini 不被 gpt-4o 抢走
		{"claude-3-opus", 85, "slow"},
		{"gemini-2.5-pro", 82, "medium"},
		{"deepseek-reasoner", 80, "slow"},
		// 内置表：通用关键词（独立片段匹配）
		{"sensenova-6.8-flash-lite", 40, "ultra"},
		{"mistral-large-2512", 80, "slow"},
		{"minimax/minimax-m3", 50, "medium"}, // minimax 里的 mini / max 不算独立片段
		// 兜底
		{"aion-labs/aion-2.0", 50, "medium"},
		{"", 50, "medium"},
	}
	for _, c := range cases {
		cap, tier := inferProfile(c.model)
		if cap != c.cap || tier != c.tier {
			t.Errorf("inferProfile(%q) = %d/%s, want %d/%s", c.model, cap, tier, c.cap, c.tier)
		}
	}
}

// TestProfileForOverride 手写在 config.json 里的覆盖值必须优先，否则用户改过的分会被推断覆盖
func TestProfileForOverride(t *testing.T) {
	cfg := &Config{Profiles: map[string]ModelProfile{
		"llama-3.1-70b": {Capability: 12, SpeedTier: "ultra"},
		"only-cap":      {Capability: 66},
	}}
	if cap, tier := profileFor(cfg, "llama-3.1-70b"); cap != 12 || tier != "ultra" {
		t.Fatalf("override = %d/%s, want 12/ultra", cap, tier)
	}
	// 只写了 capability 时档位回落 medium
	if cap, tier := profileFor(cfg, "only-cap"); cap != 66 || tier != "medium" {
		t.Fatalf("override without tier = %d/%s, want 66/medium", cap, tier)
	}
	// 没覆盖的模型走推断
	if cap, tier := profileFor(cfg, "gpt-4o"); cap != 70 || tier != "medium" {
		t.Fatalf("inferred = %d/%s, want 70/medium", cap, tier)
	}
	// 空配置（profiles 全清）也照推断走
	if cap, _ := profileFor(&Config{}, "Qwen/Qwen2.5-72B-Instruct"); cap != 72 {
		t.Fatalf("empty config capability = %d, want 72", cap)
	}
}

// TestCandidateCapabilityFromName 路由候选里的能力分来自模型名推断，且排序确实按它分档
func TestCandidateCapabilityFromName(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"gpt-4o-mini"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"Qwen/Qwen2.5-72B-Instruct"}, Enabled: true},
		},
	}
	stats := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)

	cands := r.selectModel("auto-smart", &ChatRequest{})
	if len(cands) != 2 {
		t.Fatalf("candidates = %d, want 2", len(cands))
	}
	// 服务商列表顺序最优先：渠道 a 排在前面，即使能力分更低也先试它
	if cands[0].Model != "gpt-4o-mini" || cands[0].Capability != 45 {
		t.Fatalf("first = %s/%d, want gpt-4o-mini/45 (list order wins)", cands[0].Model, cands[0].Capability)
	}
	if cands[1].Model != "Qwen/Qwen2.5-72B-Instruct" || cands[1].Capability != 72 {
		t.Fatalf("second = %s/%d, want Qwen/Qwen2.5-72B-Instruct/72", cands[1].Model, cands[1].Capability)
	}
}
