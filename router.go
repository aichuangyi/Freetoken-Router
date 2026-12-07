package main

import (
	"encoding/json"
	"log"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const maxAttempts = 3

// Candidate 一个候选目标（渠道 + 模型，key 在尝试时选定）
type Candidate struct {
	Channel    *Channel
	Model      string
	APIKey     string
	KeyID      string
	Key        string // "channel:model"，模型统计维度
	Capability int
	TTFT       float64 // ms，优先实测
	TPS        float64
	ErrRate    float64
	Load       int64 // 累计请求数，同档位内用来摊平流量
	Limits     ModelLimits
	ChOrder    int // 渠道在配置数组里的下标：服务商顺序即调用顺序，排序时最优先
}

// Router 持有配置、模型统计与 key 配额；配置支持热重载
type Router struct {
	mu        sync.RWMutex
	cfg       *Config
	stats     *StatsFile
	quota     *Quota
	cfgPath   string
	cfgMtime  time.Time
	lastChk   int64 // atomic，热重载检查节流
	dirty     atomic.Bool
	stop      chan struct{}
	closeOne  sync.Once
	probeMu   sync.Mutex // 探针串行化：启动自检与手动「立即体检」不并发
	probeBusy atomic.Bool
}

func NewRouter(cfg *Config, stats *StatsFile, cfgPath string) *Router {
	r := &Router{
		cfg:     cfg,
		stats:   stats,
		quota:   newQuota(stats.Keys),
		cfgPath: cfgPath,
		stop:    make(chan struct{}),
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
	r.mu.RUnlock()
	if same {
		return
	}
	cfg, err := loadConfigFile(r.cfgPath)
	if err != nil {
		log.Printf("[config] 热重载失败，继续使用旧配置: %v", err)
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
	fi, err := os.Stat(r.cfgPath)
	var mt time.Time
	if err == nil {
		mt = fi.ModTime()
	}
	r.mu.Lock()
	r.cfg = cfg
	r.cfgMtime = mt
	r.mu.Unlock()
	return nil
}

// selectModel 按路由模式返回排好序的候选列表
func (r *Router) selectModel(mode string, req *ChatRequest) []Candidate {
	need := req.NeedTokens()
	now := time.Now().UnixMilli()
	r.mu.RLock()
	cfg := r.cfg
	var all []Candidate
	for ci := range cfg.Channels {
		ch := &cfg.Channels[ci]
		if !ch.Enabled {
			continue
		}
		for _, m := range ch.Models {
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
			all = append(all, cand)
		}
	}
	r.mu.RUnlock()

	if len(all) == 0 {
		return nil
	}

	switch mode {
	case "auto-fast":
		sortFast(all)
	case "auto-balance":
		if ClassifyRequest(req) >= 50 {
			sortSmart(all)
		} else {
			// 简单请求：能力达标的模型里挑最快的
			filtered := make([]Candidate, 0, len(all))
			for _, c := range all {
				if c.Capability >= 40 {
					filtered = append(filtered, c)
				}
			}
			if len(filtered) == 0 {
				filtered = all
			}
			sortFast(filtered)
			return filtered
		}
	default: // auto-smart 或未知别名
		sortSmart(all)
	}
	return all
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
		out = append(out, cand)
	}
	sortSmart(out)
	return out
}

// buildCandidate 组装候选；调用方必须持有 r.mu 读锁
func (r *Router) buildCandidate(ch *Channel, model string, st *ModelStats, cfg *Config) Candidate {
	// 能力分与速度档按模型名自动推断（名字里的规模数字优先，猜不出走内置表），
	// 用户在 config.json 的 profiles 里手写的覆盖值仍然优先；界面上不展示这些数字。
	capability, tier := profileFor(cfg, model)
	ttft := tierToTTFT(tier)
	tps := tierToTPS(tier)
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
		Capability: capability,
		TTFT:       ttft,
		TPS:        tps,
		ErrRate:    errRate,
		Load:       load,
		Limits:     ch.LimitsOf(model),
	}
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

// sortSmart 服务商顺序最优先（列表里越靠上的越先用，额度用完/故障才降级到下一个），
// 之后能力分按 4 分一档：同档内挑请求少的，避免头部渠道被瞬间打满
func sortSmart(all []Candidate) {
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].ChOrder != all[j].ChOrder {
			return all[i].ChOrder < all[j].ChOrder
		}
		ti, tj := all[i].Capability/4, all[j].Capability/4
		if ti != tj {
			return ti > tj
		}
		if all[i].Load != all[j].Load {
			return all[i].Load < all[j].Load
		}
		if all[i].TTFT != all[j].TTFT {
			return all[i].TTFT < all[j].TTFT
		}
		return all[i].ErrRate < all[j].ErrRate
	})
}

// sortFast 服务商顺序最优先，之后速度优先，按 300ms 一档摊平
func sortFast(all []Candidate) {
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].ChOrder != all[j].ChOrder {
			return all[i].ChOrder < all[j].ChOrder
		}
		bi, bj := int(all[i].TTFT/300), int(all[j].TTFT/300)
		if bi != bj {
			return bi < bj
		}
		if all[i].Load != all[j].Load {
			return all[i].Load < all[j].Load
		}
		return all[i].Capability > all[j].Capability
	})
}

// reportSuccess 回填实测数据，重置连续失败与冷却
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

	r.mu.Unlock()
	r.dirty.Store(true)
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

// reportFailure 连续失败 2 次开始冷却，之后指数退避，上限 5 分钟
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
	if st.ConsecFails >= 2 {
		d := time.Duration(30*(1<<uint(min(st.ConsecFails-2, 4)))) * time.Second
		if d > 5*time.Minute {
			d = 5 * time.Minute
		}
		st.CooldownUntil = time.Now().Add(d).UnixMilli()
	}
	st.LastUsedAt = time.Now().UnixMilli()
	r.mu.Unlock()
	r.dirty.Store(true)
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

// tierToTTFT 依据 speed_tier 估算首 token 延迟（ms）
func tierToTTFT(tier string) float64 {
	switch tier {
	case "ultra":
		return 200
	case "fast":
		return 500
	case "medium":
		return 1200
	case "slow":
		return 3000
	default:
		return 1500
	}
}

func tierToTPS(tier string) float64 {
	switch tier {
	case "ultra":
		return 150
	case "fast":
		return 80
	case "medium":
		return 40
	case "slow":
		return 15
	default:
		return 50
	}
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
