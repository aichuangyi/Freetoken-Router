package main

import (
	"reflect"
	"testing"
)

// §10.1 归一化表驱动：前缀剥离 → 末段 → 小写 → 压连字符 → 循环删尾部修饰词。
func TestFamilyNormalization(t *testing.T) {
	cases := []struct{ in, want string }{
		// 剥前缀在取末段之前：「先剥前缀再取末段」是规格锁死的顺序
		{"models/Qwen3-Max", "qwen3-max"},
		{"models:qwen3-max", "qwen3-max"},
		{"MODELS/Qwen3-Max", "qwen3-max"},
		// 版本点压成单段连字符
		{"DeepSeek-V4.1", "deepseek-4.1"},
		{"deepseek-4.1-chat", "deepseek-4.1"}, // 尾部修饰词循环删除
		{"deepseek-4-1-preview-free", "deepseek-4.1"},
		{"deepseek-chat", "deepseek-3.2"}, // 显式别名写在被剥掉的后缀形态上：回退用未剥离键命中
		{"deepseek-v3-2", "deepseek-3.2"},
		{"qwen3-max-latest", "qwen3-max"},
		// 保留 thinking：那是不同产品，删了会误合并
		{"kimi-k2-thinking", "kimi-k2-thinking"},
		{"glm-4.6", "glm-4.6"},
		// 3 档非对话族
		{"bge-m3", "bge-m3"},
		{"text-embedding-3-large", "text-embedding-3-large"},
		// 未收录
		{"foo-3", "foo-3"},
		{"my-own-model-v2", "my-own-model-v2"},
		// 空与纯符号：退回小写原串，不能归一成空串把不同模型合并
		{"", ""},
		{"---", "---"},
	}
	for _, c := range cases {
		if got := familyOf(c.in); got != c.want {
			t.Errorf("familyOf(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// 同一模型的不同写法必须落同族（这是 L1 能成立的前提）
	if familyOf("DeepSeek-V4.1") != familyOf("deepseek-4.1-chat") {
		t.Error("DeepSeek 两种写法必须归一到同族")
	}
	if familyOf("models/Qwen3-Max") != familyOf("qwen3-max") {
		t.Error("剥前缀后的写法必须与裸写同族")
	}
	if familyOf("deepseek-chat") != familyOf("deepseek-3.2") {
		t.Error("显式别名 deepseek-chat 必须与 deepseek-3.2 同族")
	}
}

// 档位表：收录的给 0/1/2，3 档按前缀通配，其余 9。
func TestFamilyTier(t *testing.T) {
	cases := []struct {
		fam  string
		want int
	}{
		{"deepseek-4.1", 0}, {"qwen3-max", 0}, {"gpt-5", 0},
		{"deepseek-3.2", 1}, {"qwen3-plus", 1},
		{"qwen3-turbo", 2}, {"gpt-oss-20b", 2},
		{"bge-m3", 3}, {"text-embedding-3-large", 3}, {"rerank-x", 3}, {"tts-1", 3},
		{"foo-3", 9}, {"my-own-model-v2", 9},
	}
	for _, c := range cases {
		if got := familyTier(c.fam); got != c.want {
			t.Errorf("familyTier(%q) = %d, want %d", c.fam, got, c.want)
		}
	}
	if tierUnknown != 9 || tierNonChat != 3 {
		t.Errorf("档位常量漂移：tierUnknown=%d tierNonChat=%d", tierUnknown, tierNonChat)
	}
}

// 内置表只收 0/1/2 档；3 档不进 builtinFamilyOrder（不参与自动路由）。
func TestBuiltinFamilyOrderExcludesNonChat(t *testing.T) {
	if len(builtinFamilyOrder) == 0 {
		t.Fatal("内置族顺序为空")
	}
	for _, fam := range builtinFamilyOrder {
		if tier := familyTier(fam); tier == tierNonChat {
			t.Errorf("3 档族 %q 不应进内置顺序", fam)
		}
	}
	// 0 档必须整体排在 1 档之前、1 档在 2 档之前
	tierOf := func(fam string) int { return familyTier(fam) }
	for i, fam := range builtinFamilyOrder {
		for _, later := range builtinFamilyOrder[i+1:] {
			if tierOf(fam) > tierOf(later) {
				t.Errorf("内置顺序 %q(档 %d) 排在 %q(档 %d) 之后", fam, tierOf(fam), later, tierOf(later))
			}
		}
	}
}

// 能力序：清单 12 条必须全部解析成族且保持书写顺序，漏一条就说明归一化或别名表出问题。
func TestCapabilityFamilyOrder(t *testing.T) {
	if len(capabilityOrder) != 12 {
		t.Fatalf("能力序清单应为 12 条，实际 %d 条", len(capabilityOrder))
	}
	// v1.5.13：默认顺序改成「先知名、后生僻」：认得的模型族（kimi/deepseek/glm）排前，
	// 生僻小众族垫底，默认序一眼看出是按知名度排过的。
	want := []string{
		"kimi-k3", "deepseek-v4-1-flash-1017", "deepseek-flash", "glm-5-3",
		"glm-4.5-air",
		"nemotron-3-ultra-550b-a55b0", "conatus", "muse-ember-1-1",
		"sensenova-6-8-flash", "agnes-3-0-flash", "sensenova-6-8-flash-lite",
		"sensenova-u1-6-lite",
	}
	if !reflect.DeepEqual(capabilityFamilyOrder, want) {
		t.Fatalf("能力序 = %v, want %v", capabilityFamilyOrder, want)
	}
}

// mergePriorityList：用户在前 → 内置补齐 → 未知族按渠道数降序、字典序兜底。
func TestMergePriorityList(t *testing.T) {
	available := map[string]int{
		"deepseek-4.1": 2, // 2 个渠道
		"qwen3-max":    1,
		"foo-3":        2, // 未知，渠道数多 → 排前面
		"bar-9":        1, // 未知，渠道数少 → 排后面
		"bge-x":        1, // 3 档：永不进自动链
		"unused-fam":   0, // 没有渠道提供：跳过
	}
	got := mergePriorityList([]string{"qwen3-max", "qwen3-max", "  ", "foo-3"}, available, false)
	// 用户项去重保序在前；内置表补齐未出现的；未知族按渠道数 → 字典序
	if got[0] != "qwen3-max" || got[1] != "foo-3" {
		t.Fatalf("用户项应去重保序在最前：%v", got)
	}
	// 内置 0 档 deepseek-4.1 紧随其后（用户没排它）
	want := []string{"qwen3-max", "foo-3", "deepseek-4.1", "bar-9"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("合并结果 = %v, want %v", got, want)
	}
	for _, fam := range got {
		if fam == "bge-x" || fam == "unused-fam" {
			t.Fatalf("%q 不应出现在自动链里：%v", fam, got)
		}
	}
}

// 未知族同渠道数时按字典序，保证顺序稳定（界面刷新不跳行）。
func TestMergePriorityListUnknownTieBreak(t *testing.T) {
	available := map[string]int{"aaa-unknown": 1, "zzz-unknown": 1, "mmm-unknown": 1}
	got := mergePriorityList(nil, available, false)
	want := []string{"aaa-unknown", "mmm-unknown", "zzz-unknown"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("同渠道数未知族应按字典序：%v", got)
	}
}

// 路由默认序（用户没有自定义列表）：能力序 → 内置档位表 → 未知族垫底。
// 未知族必须垫底：旗舰档永远先于未收录族被调用（Codex 审核 P1：默认序不得污染路由）。
func TestDefaultOrderCapabilityBeforeBuiltin(t *testing.T) {
	available := map[string]int{
		"my-new-model": 1, // 用户新增：档位未收录、不在能力表 → 垫底
		"kimi-k3":      1, // 能力序第 1
		"glm-5-3":      1, // 能力序第 4
		"glm-4.5-air":  1, // 能力序第 5，同时也是内置 2 档族
		"deepseek-4.1": 3, // 内置 0 档，但不在能力表 → 必须排在能力序之后
	}
	got := mergePriorityList(nil, available, false)
	want := []string{"kimi-k3", "glm-5-3", "glm-4.5-air", "deepseek-4.1", "my-new-model"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("路由默认顺序 = %v, want %v", got, want)
	}
}

// 展示默认序与路由默认序一致（v1.5.13 修：展示序不再把未知族置顶——
// 界面上看到的顺序必须就是真正会用的顺序，提示文案才成立）。
func TestDisplayOrderMatchesRoutingOrder(t *testing.T) {
	available := map[string]int{
		"my-new-model": 1, // 用户新增：档位未收录、不在能力表 → 垫底
		"kimi-k3":      1, // 能力序第 1
		"glm-5-3":      1, // 能力序第 4
		"glm-4.5-air":  1, // 能力序第 5，同时也是内置 2 档族
		"deepseek-4.1": 3, // 内置 0 档，但不在能力表 → 排在能力序之后
	}
	got := mergePriorityList(nil, available, true)
	want := []string{"kimi-k3", "glm-5-3", "glm-4.5-air", "deepseek-4.1", "my-new-model"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("展示默认顺序 = %v, want %v", got, want)
	}
}

// 用户自定义列表时能力序不参与：用户排的必须原样生效，能力表里的族也不能被丢掉。
func TestUserListOverridesCapabilityOrder(t *testing.T) {
	available := map[string]int{"kimi-k3": 1, "glm-5-3": 1}
	got := mergePriorityList([]string{"glm-5-3"}, available, false)
	want := []string{"glm-5-3", "kimi-k3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("用户自定义顺序 = %v, want %v", got, want)
	}
}

// priorityList：用户配置优先，缺的按内置表补齐，最后是未知族。
func TestRouterPriorityList(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "sensenova", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"DeepSeek-V4.1"}, Enabled: true},
			{Name: "tokenrouter", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"deepseek-4.1-chat", "qwen3-max"}, Enabled: true},
			{Name: "off", BaseURL: "http://z", APIKeys: []string{"k3"}, Models: []string{"bge-m3"}, Enabled: false},
		},
	}
	stats := &StatsFile{Keys: map[string]*KeyStats{}, Models: map[string]*ModelStats{}}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)

	got := r.priorityList()
	// deepseek-4.1 用户没排 → 内置 0 档最前；qwen3-max 也是 0 档但 Order 更大
	if got[0] != "deepseek-4.1" || got[1] != "qwen3-max" {
		t.Fatalf("内置顺序应补齐：%v", got)
	}
	// 禁用渠道里的族不算可用
	for _, fam := range got {
		if fam == "bge-m3" {
			t.Fatalf("禁用渠道的族不应出现：%v", got)
		}
	}
	// 缓存：同配置同用户列表必须返回同一份内容
	if !reflect.DeepEqual(r.priorityList(), got) {
		t.Fatal("priorityList 缓存结果不一致")
	}
}

// 热重载换配置指针后缓存必须失效（否则改配置不生效）。
func TestPriorityListCacheInvalidation(t *testing.T) {
	cfg := &Config{Channels: []Channel{{Name: "a", BaseURL: "http://x", APIKeys: []string{"k"}, Models: []string{"DeepSeek-V4.1"}, Enabled: true}}}
	stats := &StatsFile{Keys: map[string]*KeyStats{}, Models: map[string]*ModelStats{}}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)
	first := r.priorityList()
	cfg2 := &Config{Channels: []Channel{{Name: "a", BaseURL: "http://x", APIKeys: []string{"k"}, Models: []string{"qwen3-max"}, Enabled: true}}}
	r.mu.Lock()
	r.cfg = cfg2
	r.mu.Unlock()
	second := r.priorityList()
	if reflect.DeepEqual(first, second) {
		t.Fatalf("配置指针变了但缓存没失效：%v", second)
	}
}
