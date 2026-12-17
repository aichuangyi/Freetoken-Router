package main

import (
	"testing"
	"time"
)

// v1.6.0 回归：近 7 天调用情况的数据源——reportSuccess 按族记当天调用量。
// 口径同 DailyStat：一个客户端请求只成功一次，reportSuccess 恰好只被调用一次，
// 所以族请求数 == 该族成功服务的客户端请求数，与 DailyStat.Success 一致。

func v160Router() *Router {
	return &Router{stats: &StatsFile{Models: map[string]*ModelStats{}}, quota: newQuota(nil)}
}

func TestReportSuccessFamilyHistory(t *testing.T) {
	r := v160Router()
	r.reportSuccess("ch1:deepseek-chat", false, 0, 10, 0, 100)
	r.reportSuccess("ch2:deepseek-v3-2", false, 0, 10, 0, 50) // 同族不同写法
	r.reportSuccess("ch1:qwen3-max", false, 0, 10, 0, 30)

	if len(r.stats.History) != 1 {
		t.Fatalf("History 应有 1 个当天桶，实际 %d", len(r.stats.History))
	}
	d := r.stats.History[0]
	if d.Date != dayKey(time.Now()) {
		t.Fatalf("桶日期应为今天 %s，实际 %s", dayKey(time.Now()), d.Date)
	}
	if ds := d.ByFam["deepseek-3.2"]; ds == nil || ds.Reqs != 2 || ds.Tokens != 150 {
		t.Fatalf("deepseek-3.2 应为 2 次 / 150 tokens，实际 %+v", ds)
	}
	if qm := d.ByFam["qwen3-max"]; qm == nil || qm.Reqs != 1 || qm.Tokens != 30 {
		t.Fatalf("qwen3-max 应为 1 次 / 30 tokens，实际 %+v", qm)
	}
}

// modelKey 是 "channel:model"，取第一个冒号后的模型名；没冒号就原样返回。
func TestModelOf(t *testing.T) {
	if got := modelOf("ch1:deepseek-chat"); got != "deepseek-chat" {
		t.Fatalf("modelOf(\"ch1:deepseek-chat\") = %q，期望 deepseek-chat", got)
	}
	if got := modelOf("ch:model:extra"); got != "model:extra" {
		t.Fatalf("modelOf 只应切第一个冒号，实际 %q", got)
	}
	if got := modelOf("deepseek-chat"); got != "deepseek-chat" {
		t.Fatalf("没冒号的 modelKey 应原样返回，实际 %q", got)
	}
}

// History 只保留最近 historyDays 天：更早的图表用不到，stats.json 不该无限膨胀。
// 跨天追加新桶而不是改写历史天——历史天的数据必须稳定。
func TestHistoryTrim(t *testing.T) {
	r := v160Router()
	r.stats.History = make([]DayEntry, historyDays+1)
	for i := range r.stats.History {
		// 全部严格早于今天：最后一天是昨天，reportSuccess 应追加今天的桶再裁剪
		d := time.Now().UTC().Add(-time.Duration(historyDays-i+1) * 24 * time.Hour)
		r.stats.History[i] = DayEntry{Date: d.Format("2006-01-02")}
	}
	r.reportSuccess("ch1:deepseek-chat", false, 0, 10, 0, 1)

	if got := len(r.stats.History); got != historyDays {
		t.Fatalf("History 应裁剪到 %d 天，实际 %d", historyDays, got)
	}
	if r.stats.History[0].Date != time.Now().UTC().Add(-time.Duration(historyDays-1)*24*time.Hour).Format("2006-01-02") {
		t.Fatalf("裁剪后最旧的一天应为 %s，实际 %s",
			time.Now().UTC().Add(-time.Duration(historyDays-1)*24*time.Hour).Format("2006-01-02"),
			r.stats.History[0].Date)
	}
	if last := r.stats.History[len(r.stats.History)-1]; last.Date != dayKey(time.Now()) {
		t.Fatalf("最新桶应为今天 %s，实际 %s", dayKey(time.Now()), last.Date)
	}
}

// snapshot 必须深拷贝 History：ByFam 里是指针，直接带出去会和请求路径的写入共享。
func TestSnapshotHistoryDeepCopy(t *testing.T) {
	r := v160Router()
	r.reportSuccess("ch1:deepseek-chat", false, 0, 10, 0, 10)

	snap := r.snapshot()
	snap.History[0].ByFam["deepseek-3.2"].Reqs = 999
	if got := r.stats.History[0].ByFam["deepseek-3.2"].Reqs; got != 1 {
		t.Fatalf("改快照污染了内部统计：reqs=%d，深拷贝没做干净", got)
	}
}
