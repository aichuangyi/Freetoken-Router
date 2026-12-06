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

// Quota 管理 key 池的分钟/每日窗口与健康状态
type Quota struct {
	mu        sync.Mutex
	minuteHit map[string][]int64
	minuteTok map[string][]tokSample
	keys      map[string]*KeyStats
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
		keys:      keys,
	}
}

// st 取（或创建）key 状态，并处理跨天重置。调用方必须持有 q.mu
func (q *Quota) st(keyID string) *KeyStats {
	ks := q.keys[keyID]
	if ks == nil {
		ks = &KeyStats{}
		q.keys[keyID] = ks
	}
	today := dayKey(time.Now())
	if ks.Day != today {
		ks.Day = today
		ks.DayReqs = 0
		ks.DayTokens = 0
	}
	return ks
}

// pruneHits 丢弃窗口外的分钟请求记录。调用方必须持有 q.mu
func (q *Quota) pruneHits(keyID string, now int64) []int64 {
	hits := q.minuteHit[keyID]
	cut := now - minuteWindowMs
	i := 0
	for i < len(hits) && hits[i] < cut {
		i++
	}
	if i > 0 {
		hits = append([]int64(nil), hits[i:]...)
		q.minuteHit[keyID] = hits
	}
	return hits
}

// pruneTokens 同上，针对 token 采样。调用方必须持有 q.mu
func (q *Quota) pruneTokens(keyID string, now int64) []tokSample {
	s := q.minuteTok[keyID]
	cut := now - minuteWindowMs
	i := 0
	for i < len(s) && s[i].at < cut {
		i++
	}
	if i > 0 {
		s = append([]tokSample(nil), s[i:]...)
		q.minuteTok[keyID] = s
	}
	return s
}

// checkLocked 配额/健康检查，调用方必须持有 q.mu
func (q *Quota) checkLocked(ch *Channel, keyID string, now int64) bool {
	ks := q.st(keyID)
	if ks.Disabled {
		return false
	}
	if ks.CooldownUntil > now {
		return false
	}
	if ch.RPD > 0 && ks.DayReqs >= ch.RPD {
		return false
	}
	if ch.RPM > 0 && len(q.pruneHits(keyID, now)) >= ch.RPM {
		return false
	}
	if ch.TPM > 0 {
		var used int
		for _, s := range q.pruneTokens(keyID, now) {
			used += s.n
		}
		if used >= ch.TPM {
			return false
		}
	}
	return true
}

// Available 只读检查，不占用配额
func (q *Quota) Available(ch *Channel, keyID string, now int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.checkLocked(ch, keyID, now)
}

// Reserve 检查并占用一次请求配额
func (q *Quota) Reserve(ch *Channel, keyID string, now int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.checkLocked(ch, keyID, now) {
		return false
	}
	hits := q.pruneHits(keyID, now)
	q.minuteHit[keyID] = append(hits, now)
	q.st(keyID).DayReqs++
	return true
}

// AddTokens 回填本次请求消耗的 token，用于 TPM 与每日用量
func (q *Quota) AddTokens(keyID string, n int) {
	if n <= 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now().UnixMilli()
	s := q.pruneTokens(keyID, now)
	q.minuteTok[keyID] = append(s, tokSample{at: now, n: n})
	q.st(keyID).DayTokens += n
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

// SnapshotKeys 深拷贝，供保存 stats.json 用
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
	reqs = len(q.pruneHits(keyID, now))
	for _, s := range q.pruneTokens(keyID, now) {
		tokens += s.n
	}
	return reqs, tokens
}

// untilUTCReset 距下一个 UTC 零点的秒数。
// 免费额度（Groq / Gemini 等）都在 UTC 零点重置，界面上的倒计时也按这个口径，
// 否则本地时区的用户会以为「半夜 12 点就回血了」，实际还要再等 8 小时。
func untilUTCReset(now time.Time) int64 {
	u := now.UTC()
	next := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).Add(24 * time.Hour)
	return int64(next.Sub(u) / time.Second)
}
