package main

// http_concurrency_test.go：端到端并发实测——多个「电脑」同时调用会不会冲突。
// 用法：go test -count=1 -run TestConcurrentChatRequests
// （-race 下跑更严：go test -race -run TestConcurrentChatRequests）

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestConcurrentChatRequests 模拟局域网里 N 台电脑同时调用：
//   - 上游记录「同一瞬间有多少个请求在飞」，证明网关没有把它们串行化
//   - 全部请求必须 200，且成功计数精确等于总数（丢一次/重复记一次都不行）
func TestConcurrentChatRequests(t *testing.T) {
	var inFlight, maxInFlight, total atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			old := maxInFlight.Load()
			if cur <= old || maxInFlight.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond) // 让并发窗口重叠
		inFlight.Add(-1)
		total.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer up.Close()

	ts, router := newTestServer(t, testConfig(up.URL))

	const goroutines, per = 40, 5
	var wg sync.WaitGroup
	start := make(chan struct{})
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < per; i++ {
				code, body := postChat(t, ts, `{"model":"m1","messages":[{"role":"user","content":"hi"}]}`)
				if code != http.StatusOK {
					t.Errorf("并发请求失败: status=%d body=%s", code, body)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()

	if got := total.Load(); got != goroutines*per {
		t.Fatalf("上游只收到 %d 次请求，want %d（有请求丢了）", got, goroutines*per)
	}
	if got := maxInFlight.Load(); got < 10 {
		t.Fatalf("上游同一瞬间最多只有 %d 个请求在飞——网关把并发串行化了", got)
	}
	// 成功计数必须精确：totals.reqs 与实际请求数一致（wg.Wait 后读，无并发）
	snap := router.snapshot()
	if snap.Totals.Reqs != goroutines*per {
		t.Fatalf("totals.reqs=%d，want %d（并发下计数有丢失/重复）", snap.Totals.Reqs, goroutines*per)
	}
	t.Logf("40 并发 × 5 = %d 请求全部 200，上游实测峰值并发 %d", goroutines*per, maxInFlight.Load())
}
