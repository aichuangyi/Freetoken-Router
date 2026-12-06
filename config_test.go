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
