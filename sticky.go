package main

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

// 会话粘性（v1.3 P1a）：同一个会话在粘性窗口内固定用同一个模型。
//
// 动机：编程任务中途换模型会断「风格 / 约定 / 工具习惯」的连贯性——历史虽然原样
// 透传、事实不断，但每个新模型都要重新对齐上下文。429 这类暂时性失败原本会立刻
// 触发换模型，粘性让「退避重试」优先于「换人」。
//
// 指纹 = system 全文 + 首条 user 消息：同一份代码库 / 同一个 agent 会话在开头就
// 决定了任务性质，后续轮次只有增量内容，指纹保持稳定。换了任务（新的 system 或
// 首条消息）自然得到新指纹，互不干扰。
//
// 边界：
//   - 只对 freetoken-auto（顺序路由）生效；显式指定模型名时客户端自己做了选择，不覆盖；
//   - 条目滑动 TTL：强连贯（tools/json_schema）30min、纯文本 5min，空闲超时视为会话结束；
//   - LRU 256 条封顶，超出淘汰最久未用的；
//   - LAN 模式下指纹带来源地址前缀，避免不同客户端共用指纹串台。
//   - v1.5.0 起粘的是「模型族」而不是具体 channel:model：同族换渠道
//     不会断掉语义，而且不会因为配置里删了某个型号就失效。

const (
	stickyMaxEntries = 256
	stickyTTL        = 30 * time.Minute // 强连贯（tools / json_schema）：会话粘性
	stickyWeakTTL    = 5 * time.Minute  // 纯文本：弱粘性，空闲 5 分钟即视为换话题
)

// stickyEntry 一个会话的粘性记录
type stickyEntry struct {
	family    string // 选中的模型族（v1.5.0）
	expiresAt int64  // 滑动过期时间（毫秒）
}

// StickyStore 会话指纹 → 模型的映射（并发安全）
type StickyStore struct {
	mu      sync.Mutex
	entries map[string]*stickyEntry
	order   []string // LRU：末尾是最近使用的
}

func newStickyStore() *StickyStore {
	return &StickyStore{entries: make(map[string]*stickyEntry)}
}

// sessionKey 计算会话指纹；无 user 消息（无法识别会话）返回空串
func sessionKey(req *ChatRequest, lanPrefix string) string {
	var sysText, userText string
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if sysText == "" {
				sysText = m.TextContent()
			}
		case "user":
			if userText == "" {
				userText = m.TextContent()
			}
		}
	}
	if userText == "" {
		return ""
	}
	h := sha256.Sum256([]byte("system=" + sysText + "\x1fuser=" + userText))
	return lanPrefix + hex.EncodeToString(h[:16])
}

// Lookup 查粘性模型族；条目不存在/已过期返回空串（顺带清理过期项）。
// ttl：命中时续期用的 TTL（强连贯 30min、弱连贯 5min），与写入时保持一致。
func (s *StickyStore) Lookup(key string, now int64, ttl time.Duration) string {
	if key == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok {
		return ""
	}
	if e.expiresAt <= now {
		s.removeLocked(key)
		return ""
	}
	s.touchLocked(key, now, ttl)
	return e.family
}

// Remember 记录（或刷新）粘性：强连贯（tools/json_schema）用 30min TTL
func (s *StickyStore) Remember(key, family string, now int64) {
	s.RememberWithTTL(key, family, now, stickyTTL)
}

// RememberWithTTL 按指定 TTL 记录（或刷新）粘性；纯文本弱连贯用 stickyWeakTTL
func (s *StickyStore) RememberWithTTL(key, family string, now int64, ttl time.Duration) {
	if key == "" || family == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok {
		if len(s.order) >= stickyMaxEntries {
			s.evictOldestLocked()
		}
		e = &stickyEntry{}
		s.entries[key] = e
		s.order = append(s.order, key)
	}
	e.family = family
	e.expiresAt = now + ttl.Milliseconds()
}

// Forget 释放粘性（401/403/404 等确定性失败：那条渠道有问题，别再钉在它上面）
func (s *StickyStore) Forget(key string) {
	if key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(key)
}

// touchLocked 刷新 LRU 顺序与 TTL；调用方必须持有 s.mu
func (s *StickyStore) touchLocked(key string, now int64, ttl time.Duration) {
	for i, k := range s.order {
		if k == key {
			s.order = append(s.order[:i], s.order[i+1:]...)
			s.order = append(s.order, key)
			break
		}
	}
	e := s.entries[key]
	e.expiresAt = now + ttl.Milliseconds()
}

// removeLocked 删除条目；调用方必须持有 s.mu
func (s *StickyStore) removeLocked(key string) {
	if _, ok := s.entries[key]; !ok {
		return
	}
	delete(s.entries, key)
	for i, k := range s.order {
		if k == key {
			s.order = append(s.order[:i], s.order[i+1:]...)
			return
		}
	}
}

// evictOldestLocked 淘汰最久未用的条目；调用方必须持有 s.mu
func (s *StickyStore) evictOldestLocked() {
	if len(s.order) == 0 {
		return
	}
	oldest := s.order[0]
	s.removeLocked(oldest)
}

// dayQuotaRemaining 渠道日额度剩余比例（未配置额度返回 1）：
// RPD/TPD 任一配置了就按两者中更紧的算，1.0 表示还有充足余量
func (r *Router) dayQuotaRemaining(ch *Channel, keyID string, now int64) float64 {
	frac := 1.0
	q := r.quota
	q.mu.Lock()
	defer q.mu.Unlock()
	if ch.RPD > 0 {
		if reqs, _ := q.dayUsage(keyID, now); reqs > 0 {
			if f := 1 - float64(reqs)/float64(ch.RPD); f < frac {
				frac = f
			}
		}
	}
	if ch.TPD > 0 {
		if _, tokens := q.dayUsage(keyID, now); tokens > 0 {
			if f := 1 - float64(tokens)/float64(ch.TPD); f < frac {
				frac = f
			}
		}
	}
	return frac
}

// isLoopbackListen 监听地址是不是纯回环（只有回环监听才没有「多客户端」问题）
func isLoopbackListen(listen string) bool {
	switch listen {
	case "", "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// lanSessionPrefix 非回环监听（LAN / 通配 0.0.0.0、::）给指纹加来源地址前缀，
// 避免不同客户端共用指纹串台；回环监听返回空串。
func lanSessionPrefix(listen, remoteAddr string) string {
	if isLoopbackListen(listen) || remoteAddr == "" {
		return ""
	}
	host := remoteAddr
	if i := strings.LastIndex(remoteAddr, ":"); i >= 0 {
		host = remoteAddr[:i]
	}
	return "lan:" + host + ":"
}
