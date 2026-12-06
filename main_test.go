package main

import (
	"os"
	"testing"
)

// TestMain 把测试的工作目录切到临时目录，
// 避免 NewRouter 的统计落盘覆盖真实 stats.json
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "freetoken-router-test-*")
	if err != nil {
		panic(err)
	}
	if err := os.Chdir(dir); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.Chdir("..")
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
