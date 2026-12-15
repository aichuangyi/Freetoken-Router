package main

import (
	"fmt"
	"hash/fnv"
	"sync"
	"time"
)

const minuteWindowMs int64 = 60_000

type tokSample struct {
	at int64
	n  int
}

// keyIDFor 用 key 的哈希做标识：配置里调整顺序不会错位，也不会在日志/文件里泄露明文 key
func keyIDFor(channel, key string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return fmt.Sprintf("%s#%x", channel, h.Sum64())
}

// modelKeyID 模型维度的计数 ID：同一把 key、不同模型分开算（只在配了 model_quotas 时才用）
func modelKeyID(keyID, model string) string { return keyID + "@" + model }

// Quota 管理每个服务商那一把 key 的分钟/每日窗口与健康状态
//
// 两套计数：
//   - key 级（minuteHit / minuteTok / keys）：所有模型共享，落盘 stats.json，健康状态也在这层
//   - key+model 级（modelHit / modelTok / modelDay）：只有渠道里显式配了 model_quotas 才计，
//     纯内存，重启后当天进度清零。宁可重启后「多试几次」再吃 429，也不虚报可用。
type Quota struct {
	mu        sync.Mutex
	minuteHit map[string][]int64
	minuteTok map[string][]tokSample
	modelHit  map[string][]int64
	modelTok  map[string][]tokSample
	keys      map[string]*KeyStats
	modelDay  map[string]*KeyStats
}

// dayKey 用 UTC 日期：Groq / Gemini 的免费额度都在 UTC 零点重置，
// 用本地日期算会差 8 小时，导致重置后仍被判成「今天已用完」。
func dayKey(t time.Time) string { return t.UTC().Format("2006-01-02") }

func newQuota(keys map[string]*KeyStats) *Quota {
	if keys == nil {
		keys = map[string]*KeyStats{}
	}
	return &Quota{
		minuteHit: map[string][]int64{},
		minuteTok: map[string][]tokSample{},
		modelHit:  map[string][]int64{},
		modelTok:  map[string][]tokSample{},
		keys:      keys,
		modelDay:  map[string]*KeyStats{},
	}
}

// resetDay 跨天清零。调用方必须持有 q.mu
func resetDay(ks *KeyStats) {
	today := dayKey(time.Now())
	if ks.Day != today {
		ks.Day = today
		ks.DayReqs = 0
		ks.DayTokens = 0
	}
}

// st 取（或创建）key 级状态，并处理跨天重置。调用方必须持有 q.mu
func (q *Quota) st(keyID string) *KeyStats {
	ks := q.keys[keyID]
	if ks == nil {
		ks = &KeyStats{}
		q.keys[keyID] = ks
	}
	resetDay(ks)
	return ks
}

// dayUsage 只读查询某 key 当日用量（不创建条目、不触发跨天重置；
// 跨天的旧条目按 0 计——成功路径刚用过 st()，Day 必然是今天）。调用方必须持有 q.mu
func (q *Quota) dayUsage(keyID string, now int64) (reqs, tokens int) {
	ks := q.keys[keyID]
	if ks == nil || ks.Day != dayKey(time.UnixMilli(now)) {
		return 0, 0
	}
	return ks.DayReqs, ks.DayTokens
}

// mst 同上，key+model 维度（内存态，不写 stats.json）
func (q *Quota) mst(id string) *KeyStats {
	ks := q.modelDay[id]
	if ks == nil {
		ks = &KeyStats{}
		q.modelDay[id] = ks
	}
	resetDay(ks)
	return ks
}

// pruneHits 丢弃窗口外的分钟请求记录。调用方必须持有 q.mu
func pruneHits(m map[string][]int64, id string, now int64) []int64 {
	hits := m[id]
	cut := now - minuteWindowMs
	i := 0
	for i < len(hits) && hits[i] < cut {
		i++
	}
	if i > 0 {
		hits = append([]int64(nil), hits[i:]...)
		m[id] = hits
	}
	return hits
}

// pruneTokens 同上，针对 token 采样。调用方必须持有 q.mu
func pruneTokens(m map[string][]tokSample, id string, now int64) []tokSample {
	s := m[id]
	cut := now - minuteWindowMs
	i := 0
	for i < len(s) && s[i].at < cut {
		i++
	}
	if i > 0 {
		s = append([]tokSample(nil), s[i:]...)
		m[id] = s
	}
	return s
}

// sumTokens 窗口内 token 合计
func sumTokens(s []tokSample) int {
	var used int
	for _, x := range s {
		used += x.n
	}
	return used
}

// checkKeyLocked key 级检查：所有模型共享的额度与健康状态。调用方必须持有 q.mu
// checkKeyLocked key 级检查：所有模型共享的额度与健康状态。调用方必须持有 q.mu
func (q *Quota) checkKeyLocked(ch *Channel, keyID string, now int64) bool {
	// 只认渠道级额度。这里的计数器是全渠道所有模型共享的一份，
	// 拿模型覆盖值来卡它，会让「A 模型用完」连累同渠道的 B 模型。
	// 模型覆盖项由 checkModelLocked 在 key+model 维度单独把关，两层都过才放行。
	rpm, rpd, tpm, tpd := ch.RPM, ch.RPD, ch.TPM, ch.TPD
	ks := q.st(keyID)
	if ks.Disabled {
		return false
	}
	if ks.CooldownUntil > now {
		return false
	}
	if rpd > 0 && ks.DayReqs >= rpd {
		return false
	}
	if rpm > 0 && len(pruneHits(q.minuteHit, keyID, now)) >= rpm {
		return false
	}
	if tpm > 0 && sumTokens(pruneTokens(q.minuteTok, keyID, now)) >= tpm {
		return false
	}
	if tpd > 0 && ks.DayTokens >= tpd {
		return false
	}
	return true
}

// checkModelLocked 模型级覆盖额度：只有渠道里显式配了该模型才检查。调用方必须持有 q.mu
func (q *Quota) checkModelLocked(ch *Channel, model, keyID string, now int64) bool {
	mq, ok := ch.ModelQuotas[model]
	if !ok {
		return true
	}
	id := modelKeyID(keyID, model)
	ks := q.mst(id)
	if mq.RPD > 0 && ks.DayReqs >= mq.RPD {
		return false
	}
	if mq.RPM > 0 && len(pruneHits(q.modelHit, id, now)) >= mq.RPM {
		return false
	}
	if mq.TPM > 0 && sumTokens(pruneTokens(q.modelTok, id, now)) >= mq.TPM {
		return false
	}
	if mq.TPD > 0 && ks.DayTokens >= mq.TPD {
		return false
	}
	return true
}

// checkLocked 两层都要过。调用方必须持有 q.mu
func (q *Quota) checkLocked(ch *Channel, model, keyID string, now int64) bool {
	return q.checkKeyLocked(ch, keyID, now) && q.checkModelLocked(ch, model, keyID, now)
}

// Available 只读检查，不占用配额
func (q *Quota) Available(ch *Channel, model, keyID string, now int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.checkLocked(ch, model, keyID, now)
}

// Reserve 检查并占用一次请求配额（key 级必记，配了模型覆盖项时模型级也记）
func (q *Quota) Reserve(ch *Channel, model, keyID string, now int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.checkLocked(ch, model, keyID, now) {
		return false
	}
	q.minuteHit[keyID] = append(pruneHits(q.minuteHit, keyID, now), now)
	q.st(keyID).DayReqs++
	if _, ok := ch.ModelQuotas[model]; ok {
		id := modelKeyID(keyID, model)
		q.modelHit[id] = append(pruneHits(q.modelHit, id, now), now)
		q.mst(id).DayReqs++
	}
	return true
}

// AddTokens 回填本次请求消耗的 token，用于 TPM/TPD 与每日用量
func (q *Quota) AddTokens(ch *Channel, model, keyID string, n int) {
	if n <= 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now().UnixMilli()
	q.minuteTok[keyID] = append(pruneTokens(q.minuteTok, keyID, now), tokSample{at: now, n: n})
	q.st(keyID).DayTokens += n
	if _, ok := ch.ModelQuotas[model]; ok {
		id := modelKeyID(keyID, model)
		q.modelTok[id] = append(pruneTokens(q.modelTok, id, now), tokSample{at: now, n: n})
		q.mst(id).DayTokens += n
	}
}

// CoolKey 429 退避：只延长不缩短
func (q *Quota) CoolKey(keyID string, d time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	until := time.Now().Add(d).UnixMilli()
	ks := q.st(keyID)
	if until > ks.CooldownUntil {
		ks.CooldownUntil = until
	}
}

// DisableKey 401/403：key 失效，长期禁用
func (q *Quota) DisableKey(keyID string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.st(keyID).Disabled = true
}

// SnapshotKeys 深拷贝，供保存 stats.json 用（只含 key 级，模型级是内存态）
func (q *Quota) SnapshotKeys() map[string]*KeyStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make(map[string]*KeyStats, len(q.keys))
	for k, v := range q.keys {
		c := *v
		out[k] = &c
	}
	return out
}

// MinuteUsage 当前分钟窗口内已用的请求数与 token 数（只读展示用，不动配额）
func (q *Quota) MinuteUsage(keyID string, now int64) (reqs, tokens int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	reqs = len(pruneHits(q.minuteHit, keyID, now))
	tokens = sumTokens(pruneTokens(q.minuteTok, keyID, now))
	return reqs, tokens
}

// ModelDayUsage 某把 key 在某模型上的当日用量（模型级覆盖额度的进度展示用）。
// 没配覆盖项时返回 0/0，界面据此只显示 key 级进度。
func (q *Quota) ModelDayUsage(keyID, model string) (reqs, tokens int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	// 纯读：不能走 q.mst(id)，它会 resetDay / 顺手建条目，把「查询」变成写操作。
	ks := q.modelDay[modelKeyID(keyID, model)]
	if ks == nil || ks.Day != dayKey(time.Now()) {
		return 0, 0
	}
	return ks.DayReqs, ks.DayTokens
}

// untilUTCReset 距下一个 UTC 零点的秒数。
// 免费额度（Groq / Gemini 等）都在 UTC 零点重置，界面上的倒计时也按这个口径，
// 否则本地时区的用户会以为「半夜 12 点就回血了」，实际还要再等 8 小时。
func untilUTCReset(now time.Time) int64 {
	u := now.UTC()
	next := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).Add(24 * time.Hour)
	return int64(next.Sub(u) / time.Second)
}
