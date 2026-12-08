package main

import "testing"

// 服务商顺序即调用顺序：排第一的服务商也必须先试它；冷却/额度用尽才降级
func TestSelectModelProviderOrderBeatsCapability(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "first", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"m1"}, Enabled: true},
			{Name: "second", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"m2"}, Enabled: true},
		},
	}

	// 场景一：都没冷却——列表第一的服务商必须先试它
	stats := &StatsFile{Keys: map[string]*KeyStats{}}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)

	cands := r.selectModel(&ChatRequest{})
	if len(cands) != 2 || cands[0].Key != "first:m1" {
		t.Fatalf("candidates = %+v, want first:m1 first", cands)
	}

	// 场景二：第一个服务商进入冷却——自动降级到第二个
	stats = &StatsFile{
		Keys: map[string]*KeyStats{},
		Models: map[string]*ModelStats{
			"first:m1": {CooldownUntil: 1 << 62},
		},
	}
	r2 := NewRouter(cfg, stats, "")
	t.Cleanup(r2.Close)

	cands = r2.selectModel(&ChatRequest{})
	if len(cands) != 1 || cands[0].Key != "second:m2" {
		t.Fatalf("candidates = %+v, want only second:m2 after cooldown", cands)
	}
}
