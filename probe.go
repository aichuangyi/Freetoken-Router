package main

// probe.go 体检探针：软件启动时（以及用户手动点「立即体检」）对每个已启用服务商的
// 每个已配置模型发一次极小的真实请求，回答「今天哪些渠道还能用」。
//
// 隔离边界（这一条最重要，写错就等于破坏了路由）：
//   - 不调用 reportSuccess/reportFailure：ModelStats 的 ReqTotal/ConsecFails/冷却
//     是路由决策的输入，一次误判就能让好渠道被判定为「最闲」而被反复选中；
//   - 要调用 quota.Reserve/CoolKey/DisableKey：探针真的消耗上游免费额度，不记账会让
//     本地配额显示失真；撞 429 不冷却 key，紧接着的真实请求就会连环撞。
//
// 探针结果存 stats.json 的 probe 字段，整份替换（不在锁内原地修改），供界面展示。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------- 配置 ----------

// ProbeConfig 体检探针配置，全部可选
type ProbeConfig struct {
	Enabled    *bool `json:"enabled,omitempty"`     // 默认开启
	TimeoutSec int   `json:"timeout_sec,omitempty"` // 单次探针超时（秒），默认 12
	MaxTokens  int   `json:"max_tokens,omitempty"`  // 默认 16；填 1 会被推理模型当非法参数拒绝
}

const (
	defaultProbeTimeout   = 12
	defaultProbeMaxTokens = 16
	probeCoolDuration     = 30 * time.Second // 探针撞 429 的 key 冷却
	probeConcurrency      = 4
	probeBodyLimit        = 64 << 10
)

// probeCfg 取探针配置并补默认值
func (c *Config) probeCfg() ProbeConfig {
	var pc ProbeConfig
	if c != nil && c.Probe != nil {
		pc = *c.Probe
	}
	if pc.TimeoutSec <= 0 {
		pc.TimeoutSec = defaultProbeTimeout
	}
	if pc.MaxTokens <= 0 {
		pc.MaxTokens = defaultProbeMaxTokens
	}
	return pc
}

func (pc ProbeConfig) disabled() bool { return pc.Enabled != nil && !*pc.Enabled }

// ---------- 结果结构 ----------

// probeKind 的取值：ok / auth / quota / missing / empty / upstream / rejected / timeout / neterr / skipped
type ProbeItem struct {
	Channel   string `json:"channel"`
	Model     string `json:"model"`
	OK        bool   `json:"ok"`
	Kind      string `json:"kind"`
	Status    int    `json:"status,omitempty"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
	Detail    string `json:"detail,omitempty"`
	At        int64  `json:"at"`
}

type ProbeReport struct {
	At      int64       `json:"at"`
	Trigger string      `json:"trigger,omitempty"`
	Items   []ProbeItem `json:"items"`
}

func (r *ProbeReport) okCount() int {
	n := 0
	for _, it := range r.Items {
		if it.OK {
			n++
		}
	}
	return n
}

// ProbeReport 返回最近一次体检结果（只读；发布后不再原地修改）
func (r *Router) ProbeReport() *ProbeReport {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.stats.Probe
}

// ProbeRunning 是否有探针正在跑（界面用来禁用按钮/显示转圈）
func (r *Router) ProbeRunning() bool { return r.probeBusy.Load() }

// setProbe 整份替换结果并置脏，保证被强杀时也能落盘
func (r *Router) setProbe(rep *ProbeReport) {
	r.mu.Lock()
	r.stats.Probe = rep
	r.mu.Unlock()
	r.dirty.Store(true)
}

// ---------- 主流程 ----------

// ProbeAll 扫一轮。only 非空时只测该服务商，其余服务商沿用上一次结果。
// 返回的第二值为 false 表示已有探针在跑（本次未执行）。
func (r *Router) ProbeAll(ctx context.Context, trigger, only string) (*ProbeReport, bool) {
	if !r.probeMu.TryLock() {
		return r.ProbeReport(), false
	}
	defer r.probeMu.Unlock()
	r.probeBusy.Store(true)
	defer r.probeBusy.Store(false)

	cfg := r.Config()
	pc := cfg.probeCfg()
	if pc.disabled() {
		return r.ProbeReport(), false
	}

	type task struct {
		ch    *Channel
		model string
	}
	var tasks []task
	for i := range cfg.Channels {
		ch := &cfg.Channels[i]
		if only != "" && ch.Name != only {
			continue
		}
		// 停用的、没有模型、没有 key 的服务商一律不探（探了一定是 401，纯浪费）
		if !ch.Enabled || len(ch.Models) == 0 || ch.Key() == "" {
			continue
		}
		for _, m := range ch.Models {
			tasks = append(tasks, task{ch: ch, model: m})
		}
	}

	merged := r.prevItemsExcept(only)
	if len(tasks) == 0 {
		rep := &ProbeReport{At: time.Now().UnixMilli(), Trigger: trigger, Items: merged}
		r.setProbe(rep)
		return rep, true
	}

	items := make([]ProbeItem, 0, len(tasks)+len(merged))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, probeConcurrency)
	for _, t := range tasks {
		wg.Add(1)
		go func(t task) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				mu.Lock()
				items = append(items, ProbeItem{Channel: t.ch.Name, Model: t.model, Kind: "skipped", Detail: "已取消", At: time.Now().UnixMilli()})
				mu.Unlock()
				return
			}
			it := r.probeOne(ctx, t.ch, t.model, pc)
			mu.Lock()
			items = append(items, it)
			mu.Unlock()
		}(t)
	}
	wg.Wait()

	items = append(items, merged...)
	sort.Slice(items, func(i, j int) bool {
		if items[i].Channel != items[j].Channel {
			return items[i].Channel < items[j].Channel
		}
		return items[i].Model < items[j].Model
	})

	rep := &ProbeReport{At: time.Now().UnixMilli(), Trigger: trigger, Items: items}
	if ctx.Err() == nil {
		// 被取消时不要覆盖上一次完整结果：半份报告会让人误判「全部挂了」
		r.setProbe(rep)
	}
	log.Printf("[体检] %s：探测 %d 个模型，可用 %d 个", trigger, len(tasks), rep.okCount())
	return rep, true
}

// prevItemsExcept 取出上一次结果里要保留的部分（只有单服务商复检时用）
func (r *Router) prevItemsExcept(only string) []ProbeItem {
	if only == "" {
		return nil
	}
	prev := r.ProbeReport()
	if prev == nil {
		return nil
	}
	keep := make([]ProbeItem, 0, len(prev.Items))
	for _, it := range prev.Items {
		if it.Channel != only {
			keep = append(keep, it)
		}
	}
	return keep
}

// probeOne 探测单个 (服务商, 模型)。任何失败都记录成结果，不向上抛错。
func (r *Router) probeOne(ctx context.Context, ch *Channel, model string, pc ProbeConfig) ProbeItem {
	it := ProbeItem{Channel: ch.Name, Model: model, At: time.Now().UnixMilli()}

	// 每个服务商只有一把 key。keyID 一律用未展开的原始串计算，与 proxy.go 保持一致，
	// 否则配额会记到另一条 key 上。
	k := ch.Key()
	now := time.Now().UnixMilli()
	var apiKey, keyID string
	if eff := expandEnv(k); eff != "" {
		if id := keyIDFor(ch.Name, k); r.quota.Available(ch, model, id, now) {
			apiKey, keyID = eff, id
		}
	}
	if keyID == "" {
		it.Kind = "skipped"
		it.Detail = "没有可用 key（都在冷却、配额用尽，或 ${ENV} 未设置）"
		return it
	}

	// 记账：探针真的消耗额度，必须占一次配额
	if !r.quota.Reserve(ch, model, keyID, time.Now().UnixMilli()) {
		it.Kind = "skipped"
		it.Detail = "本地配额已用尽，未发请求"
		return it
	}

	body := probeBody(model, pc.MaxTokens)
	pctx, cancel := context.WithTimeout(ctx, time.Duration(pc.TimeoutSec)*time.Second)
	defer cancel()

	url := strings.TrimRight(ch.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(pctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		it.Kind = "neterr"
		it.Detail = truncateStr(err.Error(), 200)
		return it
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	start := time.Now()
	resp, err := upstreamClient.Do(req)
	it.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		it.Kind, it.Detail = classifyProbe(0, nil, err)
		return it
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, probeBodyLimit))

	it.Status = resp.StatusCode
	it.Kind, it.Detail = classifyProbe(resp.StatusCode, data, nil)
	it.OK = it.Kind == "ok"

	// key 级状态：这是确定性事实，不是误判，必须记
	switch {
	case resp.StatusCode == 429:
		r.quota.CoolKey(keyID, probeCoolDuration)
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		r.quota.DisableKey(keyID)
	}
	if n := usageTokens(data); n > 0 {
		r.quota.AddTokens(ch, model, keyID, n)
	}
	return it
}

func probeBody(model string, maxTokens int) []byte {
	b, err := json.Marshal(map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		"max_tokens": maxTokens,
		"stream":     false,
	})
	if err != nil {
		return []byte(`{"messages":[{"role":"user","content":"ping"}],"max_tokens":16}`)
	}
	return b
}

// classifyProbe 把一次响应归类。值必须能让用户分清「模型名错了」「key 过期了」「被限流了」。
func classifyProbe(status int, body []byte, err error) (kind, detail string) {
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || os.IsTimeout(err) {
			return "timeout", "请求超时"
		}
		return "neterr", truncateStr(err.Error(), 200)
	}

	msg := jsonErrorMsg(body)
	low := strings.ToLower(string(body))

	// 401 是明确的鉴权失败，必须压过下面所有关键词判定：
	// 有的网关 401 的 body 里就写着「模型不存在」，不能因此把 key 过期误判成模型名错误。
	if status == 401 {
		return "auth", firstNonEmpty(msg, "key 无效或无权限")
	}
	// 403 的 body 若明说 key/权限有问题，才是鉴权失败；否则各家常把
	// 「模型不存在」挡成 403，继续走下面的关键词判定。
	if status == 403 && containsAny(low, []string{
		"api key", "api_key", "api-key", "invalid token",
		"unauthorized", "authentication", "authorization", "permission",
	}) {
		return "auth", firstNonEmpty(msg, "key 无效或无权限")
	}

	// 「模型名过期」是免费池最常见的死法，各家返回的状态码并不统一（404/400/403 都有），
	// 所以关键词判定必须放在状态码分支之前。
	if status == 404 || containsAny(low, []string{
		"model_not_found", "model not found", "no such model", "invalid model",
		"model does not exist", "does not exist", "unsupported model", "模型不存在", "模型未找到",
	}) {
		if msg == "" {
			msg = "模型不存在或已下线"
		}
		return "missing", truncateStr(msg, 200)
	}

	switch {
	case status == 200:
		if probeHasContent(body) {
			return "ok", ""
		}
		return "empty", "200 但没有返回内容（推理模型或 max_tokens 过小）"
	case status == 403:
		return "auth", firstNonEmpty(msg, "key 无效或无权限")
	case status == 429:
		return "quota", firstNonEmpty(msg, "被限流")
	case status == 400 || status == 422:
		// 有的网关不接受 max_tokens（要么改名 max_completion_tokens，要么要求更大值）：
		// 这说明鉴权和模型都是通的，不能因此把好渠道标红
		if containsAny(low, []string{"max_tokens", "max_completion_tokens"}) {
			return "ok", "可用（参数受限：该网关不接受 max_tokens）"
		}
		return "rejected", firstNonEmpty(msg, "请求被拒")
	case status >= 500:
		return "upstream", firstNonEmpty(msg, fmt.Sprintf("上游返回 %d", status))
	default:
		return "rejected", firstNonEmpty(msg, fmt.Sprintf("HTTP %d", status))
	}
}

// probeHasContent 判断是否真的产出了内容（200 也可能是空壳）
func probeHasContent(body []byte) bool {
	var v struct {
		Choices []json.RawMessage `json:"choices"`
		Usage   struct {
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return false
	}
	return len(v.Choices) > 0 || v.Usage.CompletionTokens > 0
}

// usageTokens 取本次真实消耗的 token，取不到返回 0（不臆造数字）
func usageTokens(body []byte) int {
	var v struct {
		Usage struct {
			TotalTokens      int `json:"total_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			PromptTokens     int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return 0
	}
	if v.Usage.TotalTokens > 0 {
		return v.Usage.TotalTokens
	}
	return v.Usage.CompletionTokens + v.Usage.PromptTokens
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func truncateStr(s string, n int) string {
	s = strings.TrimSpace(s)
	// 按 rune 切：中文一个字 3 字节，按字节切会在汉字中间断出乱码
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// modelKey 统计维度：channel:model
func modelKey(channel, model string) string { return channel + ":" + model }

// splitModelKey 按已知渠道名从左切分。
// 不能用 LastIndex(":")：openrouter 的免费模型名本身带冒号（meta-llama/…:free）。
func splitModelKey(cfg *Config, key string) (channel, model string) {
	if cfg != nil {
		for _, ch := range cfg.Channels {
			if p := ch.Name + ":"; strings.HasPrefix(key, p) {
				return ch.Name, key[len(p):]
			}
		}
	}
	if i := strings.IndexByte(key, ':'); i >= 0 {
		return key[:i], key[i+1:]
	}
	return "", key
}
