package main

import (
	"sync"
	"testing"
	"time"
)

// 并发压测：key 级与 model 级两套计数共用一把锁，这里让 100 个 goroutine
// 同时抢同一个模型，`go test -race` 下不能有任何告警。
// 只测并发正确性不够——计数还必须精确：丢一次 Reserve 界面就少一格，多记一次就会提前 429。
func TestQuotaConcurrent(t *testing.T) {
	q := newQuota(nil)
	ch := &Channel{
		Name:        "t",
		ModelQuotas: map[string]ModelQuota{"a": {RPD: 5000, TPD: 1_000_000}},
	}
	key := keyIDFor("t", "k1")

	const goroutines, per = 100, 50
	const tokens = 7
	var wg sync.WaitGroup
	start := make(chan struct{})
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < per; i++ {
				now := time.Now().UnixMilli()
				if q.Reserve(ch, "a", key, now) {
					q.AddTokens(ch, "a", key, tokens)
				}
				// 只读接口也一起打：它们和写路径共用同一把锁，最容易被漏掉
				q.MinuteUsage(key, now)
				q.ModelDayUsage(key, "a")
				q.Available(ch, "a", key, now)
			}
		}()
	}
	close(start)
	wg.Wait()

	wantReqs, wantTokens := goroutines*per, goroutines*per*tokens
	if r, tk := q.ModelDayUsage(key, "a"); r != wantReqs || tk != wantTokens {
		t.Fatalf("模型级计数 = %d/%d，want %d/%d（有竞争丢失或重复计数）", r, tk, wantReqs, wantTokens)
	}
	// key 级是全模型共享的那份，必须和模型级同步增长
	ks := q.SnapshotKeys()[key]
	if ks.DayReqs != wantReqs || ks.DayTokens != wantTokens {
		t.Fatalf("key 级计数 = %d/%d，want %d/%d", ks.DayReqs, ks.DayTokens, wantReqs, wantTokens)
	}
}
