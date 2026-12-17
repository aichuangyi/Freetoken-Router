package main

import (
	"encoding/json"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// modelScoreMinSamples 冷启动门槛：某模型累计请求数不到这个数，其实测数据不参与排序——
// 3 次请求挂 1 次就是 33% 错误率，拿这种噪声当决策依据只会把模型冤枉死。
// 样本攒够之前，模型保持配置顺序，靠已测模型的冷却/额度用尽自然轮到它。
const modelScoreMinSamples = 5

// 滑动窗口冷却（v1.5.0）：最近 recentWindow 次里失败 ≥ recentFailThreshold 次就冷却。
// 窗口没填满时只看连续失败——5 次里挂 2 次就被打入冷宫是冤枉。
const (
	recentWindow        = 10
	recentFailThreshold = 5
)

// Candidate 一个候选目标（渠道 + 模型，key 在尝试时选定）
type Candidate struct {
	Channel *Channel
	Model   string
	APIKey  string
	KeyID   string
	Key     string // "channel:model"，模型统计维度
	// TTFT/TPS/ErrRate/Load 仅供统计展示（/api/stats 透出给界面），不参与路由：
	// v1.5.0 删掉 sortCandidates 后，路由只按「族 → 渠道 → 渠道内模型」三层顺序走。
	TTFT       float64 // ms，优先实测
	TPS        float64
	ErrRate    float64
	Load       int64 // 累计请求数
	Limits     ModelLimits
	ChOrder    int    // 渠道在配置数组里的下标（L2）：服务商顺序即调用顺序
	Family     string // 模型族 ID（L1）：同族模型在候选里挨在一起
	FamilyRank int    // 族在 priorityList 里的下标，越小越优先
	MOrder     int    // 模型在渠道 Models 数组里的下标（L3）：渠道内 ▲▼ 改的就是它
}

// Router 持有配置、模型统计与 key 配额；配置支持热重载
type Router struct {
	mu     sync.RWMutex
	cfg    *Config
	stats  *StatsFile
	quota  *Quota
	sticky *StickyStore // 会话粘性（v1.3）：同会话窗口内固定模型
	// familyCooldown 族级冷却（v1.5.0）：整族候选都 429 后把该族排到候选末尾一段时间。
	// 只影响顺序、不删候选；纯内存，重启即失。
	familyCooldown map[string]int64
	// priorityList 缓存：配置指针或用户 model_priority 变了才重算（见 priorityList）
	prioMu           sync.Mutex
	prioCfg          *Config
	prioUser         string
	prioCache        []string
	prioDisplayCache []string        // 展示序缓存（priority_resolved 用；与 prioCache 同一把键）
	noTools          map[string]bool // 渠道名 → 不支持 tools（v1.3 P2 运行时学习，不落盘）
	cfgPath          string
	cfgMtime         time.Time
	rejectedMtime    time.Time // 最近一次被 checkExposure 拒绝的 mtime（r.mu 保护）：相同 mtime 直接返回，防每秒刷日志
	lastChk          int64     // atomic，热重载检查节流
	dirty            atomic.Bool
	stop             chan struct{}
	closeOne         sync.Once
	probeMu          sync.Mutex // 探针串行化：启动自检与手动「立即体检」不并发
	probeBusy        atomic.Bool
}

func NewRouter(cfg *Config, stats *StatsFile, cfgPath string) *Router {
	r := &Router{
		cfg:            cfg,
		stats:          stats,
		quota:          newQuota(stats.Keys),
		sticky:         newStickyStore(),
		familyCooldown: make(map[string]int64),
		noTools:        make(map[string]bool),
		cfgPath:        cfgPath,
		stop:           make(chan struct{}),
	}
	if cfgPath != "" {
		if fi, err := os.Stat(cfgPath); err == nil {
			r.cfgMtime = fi.ModTime()
		}
	}
	go r.saveLoop()
	return r
}

// Config 返回当前配置快照指针（热重载会整体替换，调用方不要修改）
func (r *Router) Config() *Config {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cfg
}

// ConfigJSON 序列化当前配置，marshal 在读锁内完成：ModelLimits 是运行时会被
// LearnContextLimit 写时复制的 map，在读锁外 marshal 仍可能与写侧撞上——
// Go 的 map 竞争是 fatal error（不可 recover），进程会直接退出。
func (r *Router) ConfigJSON() []byte {
	r.mu.RLock()
	defer r.mu.RUnlock()
	data, err := json.Marshal(r.cfg)
	if err != nil {
		return []byte("{}")
	}
	return data
}

// maybeReload 每秒最多检查一次 config.json 的 mtime，变了就整体替换
func (r *Router) maybeReload() {
	if r.cfgPath == "" {
		return
	}
	now := time.Now().UnixMilli()
	last := atomic.LoadInt64(&r.lastChk)
	if now-last < 1000 {
		return
	}
	if !atomic.CompareAndSwapInt64(&r.lastChk, last, now) {
		return
	}
	fi, err := os.Stat(r.cfgPath)
	if err != nil {
		return
	}
	r.mu.RLock()
	same := fi.ModTime().Equal(r.cfgMtime)
	rejected := fi.ModTime().Equal(r.rejectedMtime)
	r.mu.RUnlock()
	if same || rejected {
		return
	}
	cfg, err := loadConfigFile(r.cfgPath)
	if err != nil {
		log.Printf("[config] 热重载失败，继续使用旧配置: %v", err)
		return
	}
	// 暴露面检查（与 ReloadNow 同一道闸）：手改 config.json 把 listen 改成
	// 0.0.0.0 并清掉 auth_token 时，自动热重载不能免检生效——网关会瞬间暴露到局域网。
	// 拒绝时保留旧配置与旧 mtime：文件再变一次会重新尝试，不刷屏。
	if err := cfg.checkExposure(); err != nil {
		r.mu.Lock()
		r.rejectedMtime = fi.ModTime()
		r.mu.Unlock()
		log.Printf("[config] 热重载被拒绝，继续使用旧配置: %v", err)
		return
	}
	r.mu.Lock()
	r.cfg = cfg
	r.cfgMtime = fi.ModTime()
	r.mu.Unlock()
	log.Printf("[config] 已热重载，渠道 %d 个", len(cfg.Channels))
}

// ReloadNow 立即重载配置（界面保存后调用，不走 mtime 节流）
func (r *Router) ReloadNow() error {
	if r.cfgPath == "" {
		return nil
	}
	cfg, err := loadConfigFile(r.cfgPath)
	if err != nil {
		return err
	}
	// 暴露面检查（v1.5.3 修1）：界面的保存路径在 ui.go 里查过一次，但外部手改 config.json
	// 走这条路以前会绕过——把 listen 改成 0.0.0.0 再清掉 auth_token 就免检生效了。
	if err := cfg.checkExposure(); err != nil {
		return err
	}
	fi, err := os.Stat(r.cfgPath)
	var mt time.Time
	if err == nil {
		mt = fi.ModTime()
	}
	r.mu.Lock()
	r.cfg = cfg
	r.cfgMtime = mt
	r.rejectedMtime = time.Time{}
	r.mu.Unlock()
	return nil
}

// selectModel 按「模型族 → 渠道 → 渠道内模型」三层顺序返回候选（列表顺序即调用顺序）。
// v1.5.0：族优先级是 L1，服务商配置顺序降为 L2，渠道内模型顺序是 L3——
// 同族的模型会跨渠道挨在一起，而不是被服务商顺序切开。
// 冷却的候选在这里过滤；族级冷却只把整族挪到末尾，不删（删了整族消失 = 直接 503）。
// sessKey 非空时把粘性模型所在族提前，置顶前三免疫（见 reorderStickyFamily）。
// strong=true（tools/json_schema 请求）时跳过运行时标记为不支持 tools 的渠道。
func (r *Router) selectModel(req *ChatRequest, sessKey string, strong bool) []Candidate {
	need := req.NeedTokens()
	now := time.Now().UnixMilli()
	// 族顺序先算：priorityList 自己要拿 r.mu 读锁，塞进下面持锁区里会死锁
	prio := r.priorityList()

	r.mu.RLock()
	cfg := r.cfg
	userTop := make([]string, 0, stickyImmunityTop)
	for _, f := range cfg.ModelPriority {
		if f == "" {
			continue
		}
		userTop = append(userTop, f)
		if len(userTop) >= stickyImmunityTop {
			break
		}
	}
	var all []Candidate
	for rank, fam := range prio {
		// 3 档非对话族（嵌入/语音/重排/OCR）不进降级链：排进来只会让普通对话先撞一次 400。
		// 显式点名要它们时走 directCandidates。
		if familyTier(fam) == tierNonChat {
			continue
		}
		for ci := range cfg.Channels {
			ch := &cfg.Channels[ci]
			if !ch.Enabled {
				continue
			}
			// 强连贯请求（tools/json_schema）跳过不支持该参数的渠道：纯文本渠道
			// 只会回 400，交给它就是浪费一次上游往返
			if strong && r.noTools[ch.Name] {
				continue
			}
			for mi, m := range ch.Models {
				if familyOf(m) != fam {
					continue
				}
				// 按模型看配额：配了 model_quotas 的渠道里，A 模型用完不代表 B 也不能用
				if !r.anyKeyAvailable(ch, m, now) {
					continue
				}
				st := r.stats.Models[ch.Name+":"+m]
				if st != nil && st.CooldownUntil > now {
					continue
				}
				cand := r.buildCandidate(ch, m, st, cfg)
				// 这次请求装不下就直接跳过：丢给上游只会换回一个 400
				if !cand.Fits(need) {
					continue
				}
				cand.ChOrder = ci
				cand.Family = fam
				cand.FamilyRank = rank
				cand.MOrder = mi
				all = append(all, cand)
			}
		}
	}
	// 族级冷却快照：CoolFamily 可能正持写锁改它，拷一份再解锁
	var cooled map[string]int64
	for f, until := range r.familyCooldown {
		if until <= now {
			continue
		}
		if cooled == nil {
			cooled = make(map[string]int64, len(r.familyCooldown))
		}
		cooled[f] = until
	}
	r.mu.RUnlock()

	if len(all) == 0 {
		return nil
	}

	// 粘性重排：命中族整块提前（族内仍按 L2/L3），置顶前三免疫。
	// 必须排在族冷却之前（v1.5.3 修10）：反过来的话粘性会把冷却族提回队首，冷却等于白做——
	// 先保证粘性命中，再把冷却族挪尾，冷却优先级更高。
	if sessKey != "" {
		stickyTTLNow := stickyWeakTTL
		if strong {
			stickyTTLNow = stickyTTL
		}
		if stickyFam := r.sticky.Lookup(sessKey, now, stickyTTLNow); stickyFam != "" {
			if reordered := reorderStickyFamily(all, stickyFam, userTop); reordered != nil {
				all = reordered
			}
		}
	}
	// 族级冷却：把整族候选挪到末尾（一个都不删——删了整族会让普通对话直接 503）
	if reordered := splitCooledFamilies(all, cooled); reordered != nil {
		all = reordered
	}
	return all
}

// indexOfModel 模型在渠道 Models 里的下标（L3 顺序）；找不到返回 0。
func indexOfModel(models []string, model string) int {
	for i, m := range models {
		if m == model {
			return i
		}
	}
	return 0
}

// directCandidates 指定具体模型名时，跨渠道找所有提供该模型的渠道
func (r *Router) directCandidates(model string, req *ChatRequest) []Candidate {
	need := req.NeedTokens()
	now := time.Now().UnixMilli()
	r.mu.RLock()
	defer r.mu.RUnlock()
	cfg := r.cfg
	var out []Candidate
	for ci := range cfg.Channels {
		ch := &cfg.Channels[ci]
		if !ch.Enabled {
			continue
		}
		found := false
		for _, m := range ch.Models {
			if m == model {
				found = true
				break
			}
		}
		if !found || !r.anyKeyAvailable(ch, model, now) {
			continue
		}
		st := r.stats.Models[ch.Name+":"+model]
		if st != nil && st.CooldownUntil > now {
			continue
		}
		cand := r.buildCandidate(ch, model, st, cfg)
		if !cand.Fits(need) {
			continue
		}
		cand.ChOrder = ci
		cand.MOrder = indexOfModel(ch.Models, model)
		out = append(out, cand)
	}
	return out
}

// buildCandidate 组装候选；调用方必须持有 r.mu 读锁
func (r *Router) buildCandidate(ch *Channel, model string, st *ModelStats, cfg *Config) Candidate {
	ttft := 0.0
	tps := 0.0
	errRate := 0.0
	load := int64(0)
	if st != nil {
		switch {
		case st.StreamTTFT > 0:
			ttft = st.StreamTTFT
		case st.NonStreamTTFB > 0:
			// 非流式只有首字节口径，加一点余量，避免系统性偏爱
			ttft = st.NonStreamTTFB + 100
		}
		if st.TPSAvg > 0 {
			tps = st.TPSAvg
		}
		if st.ReqTotal > 0 {
			errRate = float64(st.ErrCount) / float64(st.ReqTotal)
		}
		load = st.ReqTotal
	}
	return Candidate{
		Channel:    ch,
		Model:      model,
		Key:        ch.Name + ":" + model,
		TTFT:       ttft,
		TPS:        tps,
		ErrRate:    errRate,
		Load:       load,
		Limits:     ch.LimitsOf(model),
		Family:     familyOf(model),
		FamilyRank: -1, // 由调用方按族顺序填写；-1 表示没进过族排序
	}
}

// stickyImmunityTop 置顶前三免疫（v1.5.0 §6.3）：命中族档位在这个数之内，粘性不重排——
// 它本来就排在最前面，重排只是白搬一次。
const stickyImmunityTop = 3

// tierNonChat 3 档族（嵌入/语音/重排/OCR 等）：不进自动降级链。
const tierNonChat = 3

// priorityList 返回 L1 路由序：用户 model_priority 优先，缺的按能力序 → 内置档位表补齐，
// 未知族垫底。能力序与内置档位永远先于未收录族被调用（Codex 审核 P1：默认序不得污染路由）。
// 结果按「配置指针 + 用户列表」缓存：热重载会换配置指针，用户改列表则字符串变。
func (r *Router) priorityList() []string {
	return r.priorityListWith(false)
}

// priorityDisplayList 界面展示序（GET /api/config 的 priority_resolved 数据源）。
// v1.5.13 起与路由序完全一致（展示序不再把未知族置顶），路由调用一律用 priorityList。
func (r *Router) priorityDisplayList() []string {
	return r.priorityListWith(true)
}

// availableFamilies 统计「族 → 提供它的启用渠道数」：同一渠道里同族多个模型只算一个渠道。
// 抽成独立函数（v1.5.3）：缓存命中时不必再为一次查表遍历全部渠道。
func availableFamilies(cfg *Config) map[string]int {
	available := make(map[string]int, 32)
	for ci := range cfg.Channels {
		ch := &cfg.Channels[ci]
		if !ch.Enabled {
			continue
		}
		seen := make(map[string]bool, len(ch.Models))
		for _, m := range ch.Models {
			fam := familyOf(m)
			if seen[fam] {
				continue
			}
			seen[fam] = true
			available[fam]++
		}
	}
	return available
}

// priorityListWith 按「配置指针 + 用户列表」缓存：命中缓存直接返回，未命中才算渠道族。
// 以前是先遍历全部渠道建 map 再查缓存，缓存形同虚设（v1.5.3 修8）。
func (r *Router) priorityListWith(displayOrder bool) []string {
	r.mu.RLock()
	cfg := r.cfg
	user := append([]string(nil), cfg.ModelPriority...)
	r.mu.RUnlock()

	key := strings.Join(user, "\x1f")
	r.prioMu.Lock()
	if r.prioCfg == cfg && r.prioUser == key {
		if displayOrder && r.prioDisplayCache != nil {
			cached := r.prioDisplayCache
			r.prioMu.Unlock()
			return cached
		}
		if !displayOrder && r.prioCache != nil {
			cached := r.prioCache
			r.prioMu.Unlock()
			return cached
		}
	}
	r.prioMu.Unlock()

	merged := mergePriorityList(user, availableFamilies(cfg), displayOrder)

	r.prioMu.Lock()
	if displayOrder {
		r.prioDisplayCache = merged
	} else {
		r.prioCache = merged
	}
	r.prioCfg = cfg
	r.prioUser = key
	r.prioMu.Unlock()
	return merged
}

// splitCooledFamilies 把族级冷却中的族整块挪到候选末尾：只改顺序，一个候选都不删
// （删了整族会消失，普通对话请求会直接 503）。
// 没有冷却族时返回 nil，调用方保持原列表。
func splitCooledFamilies(all []Candidate, cooled map[string]int64) []Candidate {
	if len(cooled) == 0 {
		return nil
	}
	hot := make([]Candidate, 0, len(all))
	cold := make([]Candidate, 0, len(all))
	for _, c := range all {
		if _, ok := cooled[c.Family]; ok {
			cold = append(cold, c)
			continue
		}
		hot = append(hot, c)
	}
	// 全冷或全热：挪了也没区别，别白拼一次切片
	if len(cold) == 0 || len(hot) == 0 {
		return nil
	}
	return append(hot, cold...)
}

// reorderStickyFamily 粘性命中时把整个族块提到最前（族内仍按 L2/L3 顺序）。
// 两条豁免：
//   - 命中族档位已在置顶前三（stickyImmunityTop）：本来就在最前；
//   - 用户 model_priority 前 stickyImmunityTop 项里有族出现在候选里：用户亲手置顶的
//     是明确意图，不能被一次会话的粘性顶掉。
//
// 返回 nil 表示不改顺序。
func reorderStickyFamily(all []Candidate, fam string, userTop []string) []Candidate {
	if fam == "" || len(all) == 0 {
		return nil
	}
	hit := -1
	for _, c := range all {
		if c.Family == fam {
			hit = c.FamilyRank
			break
		}
	}
	if hit < 0 || hit < stickyImmunityTop {
		return nil
	}
	if len(userTop) > 0 {
		pinned := make(map[string]bool, len(userTop))
		for _, f := range userTop {
			pinned[f] = true
		}
		for _, c := range all {
			if pinned[c.Family] {
				return nil
			}
		}
	}
	out := make([]Candidate, 0, len(all))
	for _, c := range all {
		if c.Family == fam {
			out = append(out, c)
		}
	}
	for _, c := range all {
		if c.Family != fam {
			out = append(out, c)
		}
	}
	return out
}

// CoolFamily 把某族整体冷却一段时间（同族候选全部 429 时由 proxy 调用）。
// 取 max(old, until)：两个并发的 429 不该把冷却时间改短。
func (r *Router) CoolFamily(fam string, d time.Duration) {
	if fam == "" || d <= 0 {
		return
	}
	until := time.Now().Add(d).UnixMilli()
	r.mu.Lock()
	if r.familyCooldown == nil {
		r.familyCooldown = make(map[string]int64)
	}
	if old := r.familyCooldown[fam]; until > old {
		r.familyCooldown[fam] = until
	}
	r.mu.Unlock()
}

// shiftRecent 把最近失败位图左移一位：bit0 永远是最新一次尝试。
// 计数只增到 recentWindow 为止，窗口才不会被历史填满后虚高。
func shiftRecent(st *ModelStats, failure bool) {
	st.Recent <<= 1
	if failure {
		st.Recent |= 1
	} else {
		st.Recent &^= 1
	}
	st.Recent &= (1 << recentWindow) - 1
	if st.RecentN < recentWindow {
		st.RecentN++
	}
}

// windowFails 最近窗口里的失败次数；窗口没填满返回 0（只看连续失败）。
func windowFails(st *ModelStats) int {
	if st.RecentN < recentWindow {
		return 0
	}
	n := 0
	for i := 0; i < recentWindow; i++ {
		if st.Recent&(1<<uint(i)) != 0 {
			n++
		}
	}
	return n
}

// MaxContext 当前可用候选里已知的最大窗口。用于「谁都装不下」时把差距说清楚：
// 用户看到「要 210000、最大只有 128000」才知道该截短对话，而不是猜哪里坏了。
func (r *Router) MaxContext() int {
	now := time.Now().UnixMilli()
	r.mu.RLock()
	defer r.mu.RUnlock()
	max := 0
	for ci := range r.cfg.Channels {
		ch := &r.cfg.Channels[ci]
		if !ch.Enabled {
			continue
		}
		for _, m := range ch.Models {
			if !r.anyKeyAvailable(ch, m, now) {
				continue
			}
			if lim := ch.LimitsOf(m).Context; lim > max {
				max = lim
			}
		}
	}
	return max
}

// LearnContextLimit 上游说「太长」时，把这次请求的大小记成该模型的窗口上限。
//   - 只改内存、不落盘：一次估算失误最多影响到重启；写进 config 反而会把错误永久固化。
//   - 只往下压：并发请求里大的那个先撞了，不代表小的也装不下，不能反过来放宽。
func (r *Router) LearnContextLimit(chName, model string, need int) {
	if need <= 1 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for ci := range r.cfg.Channels {
		ch := &r.cfg.Channels[ci]
		if ch.Name != chName {
			continue
		}
		lim := ch.LimitsOf(model)
		// 已知上限已经不大于这次的大小：再记一次只会把上限往大改，没有意义
		if lim.Context > 0 && lim.Context <= need-1 {
			return
		}
		lim.Context = need - 1
		// 写时复制：GET /api/config 会在读锁外 marshal 这份 ModelLimits map，
		// 原地改会撞上 concurrent map iteration and map write——Go 的 map 竞争是
		// fatal error（不可 recover），整个网关直接退出。克隆渠道切片与该渠道的
		// map，改副本后整体替换，与热重载「整体替换」语义一致，读侧一个锁都不用加。
		channels := make([]Channel, len(r.cfg.Channels))
		copy(channels, r.cfg.Channels)
		if ch.ModelLimits != nil {
			clone := make(map[string]ModelLimits, len(ch.ModelLimits)+1)
			for k, v := range ch.ModelLimits {
				clone[k] = v
			}
			channels[ci].ModelLimits = clone
		}
		channels[ci].SetLimits(model, lim)
		newCfg := *r.cfg
		newCfg.Channels = channels
		r.cfg = &newCfg
		return
	}
}

// anyKeyAvailable 这个服务商的 key 还有配额吗（每个服务商只有一把 key）
func (r *Router) anyKeyAvailable(ch *Channel, model string, now int64) bool {
	k := ch.Key()
	if k == "" {
		return false
	}
	return r.quota.Available(ch, model, keyIDFor(ch.Name, k), now)
}

// pickKey 用这个服务商唯一的一把 key 占一次配额。
// 只支持单 key：同一账号的多把 key 共享同一份额度，轮换没有任何收益，只会让计数和冷却变复杂。
func (r *Router) pickKey(ch *Channel, model string, now int64) (key, keyID string, ok bool) {
	k := ch.Key()
	if k == "" {
		return "", "", false
	}
	id := keyIDFor(ch.Name, k)
	if !r.quota.Reserve(ch, model, id, now) {
		return "", "", false
	}
	return k, id, true
}

// reportSuccess 回填实测数据，重置连续失败与冷却。
//
// 滑动窗口只左移不清空：一次成功不代表前面那些失败没发生过。50% 失败率的模型
// 靠 Recent 才会进冷却，这正是 v1.5.0 要修的「每次请求白等一个超时」。
func (r *Router) reportSuccess(modelKey string, stream bool, ttftMs, ttfbMs, tps float64, tokens int) {
	const alpha = 0.2
	r.mu.Lock()
	st := r.stats.Models[modelKey]
	if st == nil {
		st = &ModelStats{}
		r.stats.Models[modelKey] = st
	}
	if stream && ttftMs > 0 {
		st.StreamTTFT = ema(st.StreamTTFT, ttftMs, alpha)
	}
	if !stream && ttfbMs > 0 {
		st.NonStreamTTFB = ema(st.NonStreamTTFB, ttfbMs, alpha)
	}
	if tps > 0 {
		st.TPSAvg = ema(st.TPSAvg, tps, alpha)
	}
	st.ReqCount++
	st.ReqTotal++
	st.TokenTotal += int64(tokens)
	st.ConsecFails = 0
	st.CooldownUntil = 0
	st.LastUsedAt = time.Now().UnixMilli()
	shiftRecent(st, false)
	// v1.6.0：按族记当天调用量（近 7 天图表）。口径同 DailyStat——
	// 一个客户端请求只成功一次，reportSuccess 恰好只被调用一次。
	r.bumpFamilyDay(familyOf(modelOf(modelKey)), tokens)
	r.mu.Unlock()
	r.dirty.Store(true)
}

// historyDays 近 7 天图表保留的天数。留 30 天而不是 7：图表只画 7 天，
// 但多留些天，用户切到「近 30 天」之类需求时不必等历史重新攒。
const historyDays = 30

// modelOf 从 "channel:model" 形式的 modelKey 里取出模型名
func modelOf(modelKey string) string {
	if i := strings.Index(modelKey, ":"); i >= 0 {
		return modelKey[i+1:]
	}
	return modelKey
}

// familyDay 今天的按族桶：没有就建，跨天追加新桶（只追加不改写，历史天永远稳定）。
// 调用方必须持有 r.mu
func (r *Router) familyDay() *DayEntry {
	today := dayKey(time.Now())
	if len(r.stats.History) == 0 || r.stats.History[len(r.stats.History)-1].Date != today {
		r.stats.History = append(r.stats.History, DayEntry{Date: today, ByFam: map[string]*FamilyDayEntry{}})
	}
	// 只留最近 historyDays 天：更早的图表用不到，stats.json 不该无限膨胀
	if len(r.stats.History) > historyDays {
		r.stats.History = r.stats.History[len(r.stats.History)-historyDays:]
	}
	return &r.stats.History[len(r.stats.History)-1]
}

// bumpFamilyDay 给某族的当天桶记一次成功调用。未收录的族 familyOf 返回它自己的
// 原始族键（各自独立，不合并），前端按调用量排序后把尾部并进「其他」展示。
// 调用方必须持有 r.mu
func (r *Router) bumpFamilyDay(fam string, tokens int) {
	if fam == "" {
		return
	}
	d := r.familyDay()
	e := d.ByFam[fam]
	if e == nil {
		e = &FamilyDayEntry{}
		d.ByFam[fam] = e
	}
	e.Reqs++
	e.Tokens += int64(tokens)
}

// countClient 按「客户端请求」记账：一次请求的成功/失败只算一次，与上游尝试次数无关
func (r *Router) countClient(ok bool) {
	r.mu.Lock()
	if r.stats.Daily == nil {
		r.stats.Daily = &DailyStat{}
	}
	today := time.Now().UTC().Format("2006-01-02")
	if r.stats.Daily.Date != today {
		// 跨日清零
		r.stats.Daily.Date = today
		r.stats.Daily.Success = 0
		r.stats.Daily.Fail = 0
	}
	r.stats.Totals.Reqs++
	if ok {
		r.stats.Totals.OK++
		r.stats.Daily.Success++
	} else {
		r.stats.Totals.Fail++
		r.stats.Daily.Fail++
	}
	r.mu.Unlock()
	r.dirty.Store(true)
}

// reportFailure 记一次失败并判定是否冷却（v1.5.0 两条判据任一满足即冷却）：
//   - 连续失败 ≥ 2 次：抄近路的坏模型；
//   - 最近 10 次里失败 ≥ 5 次：50% 失败率的模型永远凑不出「连续 2 次」，
//     不修的话每个请求都会先撞它一次超时才降级。
//
// 退避时长不变：30s 起翻倍，封顶 5min。
func (r *Router) reportFailure(modelKey string) {
	r.mu.Lock()
	st := r.stats.Models[modelKey]
	if st == nil {
		st = &ModelStats{}
		r.stats.Models[modelKey] = st
	}
	st.ErrCount++
	st.ReqTotal++
	st.ConsecFails++
	st.LastUsedAt = time.Now().UnixMilli()
	shiftRecent(st, true)
	if st.ConsecFails >= 2 || windowFails(st) >= recentFailThreshold {
		d := time.Duration(30*(1<<uint(min(max(st.ConsecFails-2, 0), 4)))) * time.Second
		if d > 5*time.Minute {
			d = 5 * time.Minute
		}
		st.CooldownUntil = time.Now().Add(d).UnixMilli()
	}
	r.mu.Unlock()
	r.dirty.Store(true)
}

// BlacklistModel 把 channel:model 拉黑一段时间（404：渠道没这个模型）。
// 与 reportFailure 的区别：不记模型失败（ErrCount/ConsecFails 不动）——
// 模型本身没坏，是渠道没这个货；只让 selectModel 在冷却期内过滤掉它。
func (r *Router) BlacklistModel(modelKey string, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.stats.Models[modelKey]
	if st == nil {
		st = &ModelStats{}
		r.stats.Models[modelKey] = st
	}
	st.CooldownUntil = time.Now().Add(d).UnixMilli()
	st.LastUsedAt = time.Now().UnixMilli()
	r.dirty.Store(true)
}

// LearnNoTools 标记某渠道不支持 tools（上游 400 且错误信息含 tool）：
// 强连贯请求直接跳过该渠道，不浪费一次上游往返。运行时内存，重启即失。
func (r *Router) LearnNoTools(channelName string) {
	if channelName == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.noTools[channelName] = true
}

func ema(prev, next float64, alpha float64) float64 {
	if prev <= 0 {
		return next
	}
	return prev*(1-alpha) + next*alpha
}

// snapshot 深拷贝统计，避免保存时与请求路径并发读写
func (r *Router) snapshot() *StatsFile {
	out := &StatsFile{
		Models: make(map[string]*ModelStats),
		Keys:   r.quota.SnapshotKeys(),
	}
	r.mu.RLock()
	for k, v := range r.stats.Models {
		c := *v
		out.Models[k] = &c
	}
	if r.stats.Daily != nil {
		d := *r.stats.Daily
		out.Daily = &d
	}
	out.Totals = r.stats.Totals
	// History 深拷贝：ByFam 里是指针，直接带出去会和请求路径的写入共享同一批对象
	if len(r.stats.History) > 0 {
		out.History = make([]DayEntry, len(r.stats.History))
		for i, d := range r.stats.History {
			nd := DayEntry{Date: d.Date, ByFam: map[string]*FamilyDayEntry{}}
			for f, e := range d.ByFam {
				ne := *e
				nd.ByFam[f] = &ne
			}
			out.History[i] = nd
		}
	}
	if r.stats.Probe != nil {
		p := *r.stats.Probe
		p.Items = append([]ProbeItem(nil), r.stats.Probe.Items...)
		out.Probe = &p
	}
	r.mu.RUnlock()
	return out
}

// saveLoop 每 3 秒检查一次 dirty，有变化才落盘（合并写，避免每请求全量写）
func (r *Router) saveLoop() {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-t.C:
			if r.dirty.CompareAndSwap(true, false) {
				if err := saveStatsAtomic(r.snapshot()); err != nil {
					log.Printf("[stats] 保存失败: %v", err)
				}
			}
		}
	}
}

// Close 停止后台保存并落盘最终状态
func (r *Router) Close() {
	r.closeOne.Do(func() {
		close(r.stop)
		_ = saveStatsAtomic(r.snapshot())
	})
}

// ContextRange 所有可用候选里「最小的上下文窗口」和「最小的单次输出」。
// 对外报窗口必须报最小值：客户端照着它截断，换到小窗口候选时才不会 400。
// 报最大值是骗人的 —— 128k 的额度用完了，下一条请求落到 64k 的候选上，大对话就废了。
// 0 表示当前没有任何已知窗口（拿不到信息就不输出，不要编）。
func (r *Router) ContextRange() (minCtx, minMaxOut int) {
	now := time.Now().UnixMilli()
	r.mu.RLock()
	defer r.mu.RUnlock()
	for ci := range r.cfg.Channels {
		ch := &r.cfg.Channels[ci]
		if !ch.Enabled {
			continue
		}
		for _, m := range ch.Models {
			if !r.anyKeyAvailable(ch, m, now) {
				continue
			}
			lim := ch.LimitsOf(m)
			if lim.Context > 0 && (minCtx == 0 || lim.Context < minCtx) {
				minCtx = lim.Context
			}
			if lim.MaxOut > 0 && (minMaxOut == 0 || lim.MaxOut < minMaxOut) {
				minMaxOut = lim.MaxOut
			}
		}
	}
	return minCtx, minMaxOut
}
