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

	cands := r.selectModel(&ChatRequest{}, "", false)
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

	cands = r2.selectModel(&ChatRequest{}, "", false)
	if len(cands) != 1 || cands[0].Key != "second:m2" {
		t.Fatalf("candidates = %+v, want only second:m2 after cooldown", cands)
	}
}

// 方案二：冷启动门槛 + 错误率排在速度前面。
// 排序链：服务商顺序 → 已积累样本 → 错误率 → 负载 → 首 token。
func TestSelectModelColdStartAndErrRateFirst(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"a1", "a2"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"b1", "b2"}, Enabled: true},
			{Name: "c", BaseURL: "http://z", APIKeys: []string{"k3"}, Models: []string{"c1", "c2"}, Enabled: true},
		},
	}
	stats := &StatsFile{
		Keys: map[string]*KeyStats{},
		Models: map[string]*ModelStats{
			// a2 样本不足（4 < 门槛 5）：数据再好看也不参与排序，与 a 一起按配置顺序垫后
			"a:a2": {ReqTotal: 4, ErrCount: 0, StreamTTFT: 100},
			// b1 快但一半失败：错误率优先于速度，排 b2 后面
			"b:b1": {ReqTotal: 10, ErrCount: 5, StreamTTFT: 100},
			// b2 慢但全成功：错误率优先于速度，排 b1 前面
			"b:b2": {ReqTotal: 10, ErrCount: 0, StreamTTFT: 500},
			// c2 样本刚好够（5）：已实测优先，哪怕首 token 慢得多也排冷启动的 c1 前面
			"c:c2": {ReqTotal: 5, ErrCount: 0, StreamTTFT: 999},
			// c1 冷启动：TTFT 再好看也不参与排序
			"c:c1": {ReqTotal: 0, StreamTTFT: 100},
		},
	}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)

	cands := r.selectModel(&ChatRequest{}, "", false)
	want := []string{"a:a1", "a:a2", "b:b2", "b:b1", "c:c2", "c:c1"}
	if len(cands) != len(want) {
		t.Fatalf("candidates = %d, want %d: %+v", len(cands), len(want), cands)
	}
	for i, k := range want {
		if cands[i].Key != k {
			t.Fatalf("candidates[%d] = %s, want %s（顺序：%v）", i, cands[i].Key, k, cands)
		}
	}
}
