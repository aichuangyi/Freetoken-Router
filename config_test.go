package main

import "testing"

func TestExpandEnv(t *testing.T) {
	t.Setenv("FREETOKEN_ROUTER_TEST_KEY", "secret-key")
	cases := map[string]string{
		"${FREETOKEN_ROUTER_TEST_KEY}":          "secret-key",
		"$FREETOKEN_ROUTER_TEST_KEY":            "$FREETOKEN_ROUTER_TEST_KEY", // 只认 ${} 形式
		"${MISSING_VAR}":                        "${MISSING_VAR}",
		"pre-${FREETOKEN_ROUTER_TEST_KEY}-post": "pre-secret-key-post",
		"plain":                                 "plain",
	}
	for in, want := range cases {
		if got := expandEnv(in); got != want {
			t.Fatalf("expandEnv(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAutoStartDefault(t *testing.T) {
	// 开机启动默认开启：nil（老配置没这个字段）按 true 处理
	var c Config
	if !c.AutoStartEnabled() {
		t.Fatal("AutoStartEnabled() 默认应为 true")
	}
	on, off := true, false
	if !(&Config{AutoStart: &on}).AutoStartEnabled() {
		t.Fatal("AutoStart=true 应为 true")
	}
	if (&Config{AutoStart: &off}).AutoStartEnabled() {
		t.Fatal("AutoStart=false 应为 false")
	}
}
