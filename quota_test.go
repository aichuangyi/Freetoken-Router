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
		if !q.Reserve(ch, key, now) {
			t.Fatalf("第 %d 次 Reserve 失败", i+1)
		}
	}
	q.AddTokens(key, 120)
	q.AddTokens(key, 80)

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
