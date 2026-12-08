package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 客户端口径：一次客户端请求只记一次成功/失败，与上游尝试次数无关。
// 回归于「首页 4 次请求 / 3 次成功」，而客户端实际是 3 次 503 冷却拒绝 + 1 次成功。
func TestClientRequestAccounting(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"total_tokens":3}}`))
	}))
	defer up.Close()

	ts, rt := newTestServer(t, testConfig(up.URL))

	// 1) 正常请求 → 客户端成功
	if code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[]}`); code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d %s", code, body)
	}
	// 2) 不存在的模型 → 客户端失败（404），上游零尝试
	if code, body := postChat(t, ts, `{"model":"no-such-model","messages":[]}`); code != http.StatusNotFound {
		t.Fatalf("期望 404，实际 %d %s", code, body)
	}
	// 3) 全部候选冷却 → 客户端失败（503），上游同样零尝试
	for _, key := range []string{"a:m1", "b:m2"} {
		rt.reportFailure(key)
		rt.reportFailure(key) // 连续 2 次失败起进入冷却
	}
	if code, body := postChat(t, ts, `{"model":"freetoken-auto","messages":[]}`); code != http.StatusServiceUnavailable {
		t.Fatalf("期望 503，实际 %d %s", code, body)
	}

	snap := rt.snapshot()
	if snap.Totals.Reqs != 3 || snap.Totals.OK != 1 || snap.Totals.Fail != 2 {
		t.Fatalf("客户端累计应为 3 次 / 成功 1 / 失败 2，实际 %d/%d/%d", snap.Totals.Reqs, snap.Totals.OK, snap.Totals.Fail)
	}
	if snap.Daily == nil || snap.Daily.Success != 1 || snap.Daily.Fail != 2 {
		t.Fatalf("当日应为成功 1 / 失败 2，实际 %+v", snap.Daily)
	}
	// 被冷却拒绝的请求不打上游：成功尝试数只来自第 1 次请求
	if st := snap.Models["a:m1"]; st == nil || st.ReqCount != 1 {
		t.Fatalf("模型成功尝试数应为 1，实际 %+v", st)
	}
}
