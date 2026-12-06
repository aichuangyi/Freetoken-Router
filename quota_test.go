package main

import (
	"testing"
	"time"
)

// 额度倒计时必须按 UTC 零点算：本地时区差 8 小时会让用户误判回血时间
func TestUntilUTCReset(t *testing.T) {
	cases := []struct {
		at   time.Time
		want int64
	}{
		{time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC), 86400},
		{time.Date(2025, 3, 1, 23, 0, 0, 0, time.UTC), 3600},
		{time.Date(2025, 3, 1, 15, 30, 0, 0, time.UTC), 8*3600 + 30*60},
	}
	for _, c := range cases {
		if got := untilUTCReset(c.at); got != c.want {
			t.Errorf("untilUTCReset(%s) = %d, want %d", c.at, got, c.want)
		}
	}
	// 本地时区传入也一样：内部先转 UTC
	local := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC).In(time.FixedZone("CST", 8*3600))
	if got := untilUTCReset(local); got != 86400 {
		t.Errorf("untilUTCReset(local) = %d, want 86400", got)
	}
}

// MinuteUsage 只读：既要报出本分钟用量，又不能顶掉别人的额度
func TestMinuteUsage(t *testing.T) {
	q := newQuota(nil)
	ch := &Channel{Name: "t", RPD: 100, RPM: 10, TPM: 0}
	key := keyIDFor("t", "k1")
	now := time.Now().UnixMilli()
	reqs, tokens := q.MinuteUsage(key, now)
	if reqs != 0 || tokens != 0 {
		t.Fatalf("空窗口应为 0/0，得到 %d/%d", reqs, tokens)
	}
	for i := 0; i < 3; i++ {
		if !q.Reserve(ch, "", key, now) {
			t.Fatalf("第 %d 次 Reserve 失败", i+1)
		}
	}
	q.AddTokens(ch, "", key, 120)
	q.AddTokens(ch, "", key, 80)

	reqs, tokens = q.MinuteUsage(key, now)
	if reqs != 3 || tokens != 200 {
		t.Fatalf("MinuteUsage = %d/%d，want 3/200", reqs, tokens)
	}
	// 只读检查不能占额度：DayReqs 仍是 3
	if got := q.SnapshotKeys()[key].DayReqs; got != 3 {
		t.Fatalf("DayReqs = %d，want 3（MinuteUsage 不应占额度）", got)
	}
	// 窗口滑过之后归零
	if reqs, tokens := q.MinuteUsage(key, now+61_000); reqs != 0 || tokens != 0 {
		t.Fatalf("窗口外应为 0/0，得到 %d/%d", reqs, tokens)
	}
}

// 模型级额度必须互相隔离：A 模型用完不能连累同渠道的 B 模型
func TestModelQuotaIsolation(t *testing.T) {
	q := newQuota(nil)
	ch := &Channel{
		Name:        "t",
		RPD:         100, // 渠道级照旧生效，且是全模型共享的一份
		ModelQuotas: map[string]ModelQuota{"a": {RPD: 1}},
	}
	key := keyIDFor("t", "k1")
	now := time.Now().UnixMilli()

	if !q.Reserve(ch, "a", key, now) {
		t.Fatal("a 第一次应放行")
	}
	if q.Reserve(ch, "a", key, now) {
		t.Fatal("a 的当日额度 1 已用完，第二次应拒绝")
	}
	if !q.Reserve(ch, "b", key, now) {
		t.Fatal("b 没配模型额度，不该被 a 的额度连累")
	}
	// key 级仍按渠道额度累计：a/b 各一次 = 2
	if got := q.SnapshotKeys()[key].DayReqs; got != 2 {
		t.Fatalf("key 级 DayReqs = %d，want 2", got)
	}
	if r, _ := q.ModelDayUsage(key, "a"); r != 1 {
		t.Fatalf("a 的模型级用量 = %d，want 1", r)
	}
	if r, tk := q.ModelDayUsage(key, "b"); r != 0 || tk != 0 {
		t.Fatalf("b 没配额度，不该有模型级计数，得到 %d/%d", r, tk)
	}
}

// 模型级 TPD：token 到上限后拒该模型，但仍不影响其它模型
func TestModelQuotaTPD(t *testing.T) {
	q := newQuota(nil)
	ch := &Channel{Name: "t", ModelQuotas: map[string]ModelQuota{"a": {TPD: 100}}}
	key := keyIDFor("t", "k1")
	now := time.Now().UnixMilli()

	if !q.Reserve(ch, "a", key, now) {
		t.Fatal("首次应放行")
	}
	q.AddTokens(ch, "a", key, 100)
	if q.Available(ch, "a", key, now) {
		t.Fatal("a 的 TPD 已满，应判不可用")
	}
	if !q.Available(ch, "b", key, now) {
		t.Fatal("b 不该受 a 的 TPD 影响")
	}
	if r, tk := q.ModelDayUsage(key, "a"); r != 1 || tk != 100 {
		t.Fatalf("a 的用量 = %d/%d，want 1/100", r, tk)
	}
}

// 渠道级额度仍是硬顶：模型覆盖值更大也不能突破共享的那份
func TestChannelQuotaIsSharedCap(t *testing.T) {
	q := newQuota(nil)
	ch := &Channel{Name: "t", RPD: 1, ModelQuotas: map[string]ModelQuota{"a": {RPD: 10}}}
	key := keyIDFor("t", "k1")
	now := time.Now().UnixMilli()

	if !q.Reserve(ch, "a", key, now) {
		t.Fatal("首次应放行")
	}
	if q.Reserve(ch, "b", key, now) {
		t.Fatal("渠道级 RPD=1 已用完，换模型也应拒绝")
	}
}
