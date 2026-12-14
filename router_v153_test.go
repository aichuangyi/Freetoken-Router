package main

import "testing"

// v1.5.3 回归：族尝试预算、滑动窗口失败计数、粘性族重排的边界。

// familyTryBudget 是族冷却判据的唯一来源：预算算错会让「只试了 1 个就说整族 429」，
// 或者「试满 5 个也不冷却」。0 / 负数必须落在 0，不能变成「已试满」。
func TestFamilyTryBudget(t *testing.T) {
	cases := []struct {
		total int
		want  int
	}{
		{0, 0},
		{-1, 0},
		{1, 1},
		{2, maxPerFamily},
		{5, maxPerFamily},
	}
	for _, c := range cases {
		if got := familyTryBudget(c.total); got != c.want {
			t.Fatalf("familyTryBudget(%d) = %d，期望 %d", c.total, got, c.want)
		}
	}
	if familyTryBudget(2) != 2 || familyTryBudget(maxPerFamily+3) != maxPerFamily {
		t.Fatalf("预算应封顶在 maxPerFamily=%d", maxPerFamily)
	}
}

// windowFails 窗口没填满一律返回 0：5 次里挂 2 次就被判死是冤枉，
// 填满之后才按 popcount 算。边界 4/5、9/10 必须精确。
func TestWindowFails(t *testing.T) {
	st := &ModelStats{}
	if got := windowFails(st); got != 0 {
		t.Fatalf("空统计应为 0，实际 %d", got)
	}

	// 窗口没填满：即使位图里全是失败位也不计数
	st.Recent = uint16(1<<recentWindow) - 1
	st.RecentN = uint8(recentWindow - 1)
	if got := windowFails(st); got != 0 {
		t.Fatalf("窗口未填满应为 0，实际 %d", got)
	}

	st.RecentN = uint8(recentWindow)
	for _, c := range []struct {
		recent uint16
		want   int
	}{
		{0, 0},
		{0b1111, 4},
		{0b11111, 5},
		{uint16(1<<recentWindow) - 1, recentWindow},
	} {
		st.Recent = c.recent
		if got := windowFails(st); got != c.want {
			t.Fatalf("Recent=%0*b 应为 %d 次失败，实际 %d", recentWindow, c.recent, c.want, got)
		}
	}

	// 阈值两侧：4 次不够冷却，5 次就够
	st.Recent = 0b1111
	below := windowFails(st)
	st.Recent = 0b11111
	at := windowFails(st)
	if below >= recentFailThreshold || at < recentFailThreshold {
		t.Fatalf("阈值 %d 两侧判定错误：4 次=%d，5 次=%d", recentFailThreshold, below, at)
	}

	// shiftRecent 只填到 recentWindow 为止，且位图不越界
	fresh := &ModelStats{}
	for i := 0; i < recentWindow*3; i++ {
		shiftRecent(fresh, false)
	}
	if fresh.RecentN != uint8(recentWindow) || fresh.Recent != 0 {
		t.Fatalf("全成功窗口应填满且位图为 0，实际 N=%d Recent=%b", fresh.RecentN, fresh.Recent)
	}
}

func v153Cand(fam string, rank int) Candidate {
	return Candidate{Family: fam, FamilyRank: rank}
}

func famSeq(all []Candidate) []string {
	out := make([]string, 0, len(all))
	for _, c := range all {
		out = append(out, c.Family)
	}
	return out
}

// reorderStickyFamily 粘性命中把整族提前，但有两条豁免：
// 命中族已在置顶前三（本来就在最前）、用户 model_priority 置顶的族出现在候选里。
func TestReorderStickyFamily(t *testing.T) {
	all := []Candidate{
		v153Cand("a", 0), v153Cand("a", 0),
		v153Cand("b", 1),
		v153Cand("c", 2),
		v153Cand("d", 3), v153Cand("d", 3),
		v153Cand("e", 4),
	}

	// 空输入 / 空族：不改顺序
	if got := reorderStickyFamily(nil, "d", nil); got != nil {
		t.Fatalf("空候选应返回 nil，实际 %v", famSeq(got))
	}
	if got := reorderStickyFamily(all, "", nil); got != nil {
		t.Fatalf("空族应返回 nil，实际 %v", famSeq(got))
	}

	// 命中族不在候选里
	if got := reorderStickyFamily(all, "zzz", nil); got != nil {
		t.Fatalf("未出现的族应返回 nil，实际 %v", famSeq(got))
	}

	// 命中族已在置顶前三：免疫
	if got := reorderStickyFamily(all, "b", nil); got != nil {
		t.Fatalf("档位 < %d 应免疫，实际 %v", stickyImmunityTop, famSeq(got))
	}

	// 用户亲手置顶的族在候选里：豁免粘性
	if got := reorderStickyFamily(all, "d", []string{"a", "q"}); got != nil {
		t.Fatalf("用户置顶豁免应返回 nil，实际 %v", famSeq(got))
	}
	// 用户置顶的族都不在候选里：不豁免
	if got := reorderStickyFamily(all, "d", []string{"q", "w"}); got == nil {
		t.Fatalf("用户置顶族不在候选里不应豁免")
	}

	// 正常情况：整族提前，其余相对顺序不变
	got := reorderStickyFamily(all, "d", nil)
	want := []string{"d", "d", "a", "a", "b", "c", "e"}
	if s := famSeq(got); len(s) != len(want) {
		t.Fatalf("长度变了：%v", s)
	} else {
		for i := range want {
			if s[i] != want[i] {
				t.Fatalf("重排结果 %v，期望 %v", s, want)
			}
		}
	}
	// 不能就地改原切片
	if all[0].Family != "a" || all[len(all)-1].Family != "e" {
		t.Fatalf("原候选切片被就地修改：%v", famSeq(all))
	}

	// 尾巴上的族同样能提前
	if s := famSeq(reorderStickyFamily(all, "e", nil)); s[0] != "e" || len(s) != len(all) {
		t.Fatalf("末尾族应提前到首位，实际 %v", s)
	}
}
