package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// defaultChannelOrder 是新装用户看到的默认调用顺序：模板 config.json 里 channels 的顺序
// 就是调用顺序（越靠前越优先先用）。这是实机实测挑出来的顺序，别随手改。
var defaultChannelOrder = []string{"sensenova", "qiniu", "tokenrouter", "agnes", "openrouter"}

// templateConfigPath 返回仓库里的模板 config.json 路径。
// 测试跑在临时工作目录里（main_test.go 的 TestMain 会切过去），所以按本文件位置定位。
func templateConfigPath(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("拿不到测试文件自身路径，无法定位模板 config.json")
	}
	return filepath.Join(filepath.Dir(file), "config.json")
}

// TestTemplateChannelOrder 锁住模板 config.json 的渠道顺序——它就是发给用户的默认顺序。
func TestTemplateChannelOrder(t *testing.T) {
	raw, err := os.ReadFile(templateConfigPath(t))
	if err != nil {
		t.Fatalf("读不到模板 config.json: %v", err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("模板 config.json 解析失败: %v", err)
	}
	if len(cfg.Channels) != len(defaultChannelOrder) {
		t.Fatalf("模板服务商数量 = %d，期望 %d", len(cfg.Channels), len(defaultChannelOrder))
	}
	for i, want := range defaultChannelOrder {
		if got := cfg.Channels[i].Name; got != want {
			t.Errorf("模板第 %d 个服务商 = %q，期望 %q（默认调用顺序被改动过？）", i+1, got, want)
		}
	}
	// 换顺序不能把某个服务商弄丢或重复
	seen := map[string]bool{}
	for _, ch := range cfg.Channels {
		if seen[ch.Name] {
			t.Errorf("模板里服务商 %q 重复了", ch.Name)
		}
		seen[ch.Name] = true
	}
}

// TestBuiltinProvidersMatchDefaultOrder 保证「内置不可删」名单和默认顺序是同一份、同一序。
func TestBuiltinProvidersMatchDefaultOrder(t *testing.T) {
	if len(builtinProviders) != len(defaultChannelOrder) {
		t.Fatalf("builtinProviders 有 %d 项，默认顺序有 %d 项", len(builtinProviders), len(defaultChannelOrder))
	}
	for i, want := range defaultChannelOrder {
		if got := builtinProviders[i]; got != want {
			t.Errorf("builtinProviders[%d] = %q，期望 %q", i, got, want)
		}
	}
}
