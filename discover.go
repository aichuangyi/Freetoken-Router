package main

// discover.go 从上游拉取模型清单：GET {base_url}/models。
//
// 为什么需要它：新加一家服务商时，「这家到底有哪些模型名」只能靠翻文档猜，
// 猜错了在界面上看不出任何异常，直到真发请求才报「模型不存在」。
// /v1/models 是 OpenAI 兼容标准端点，绝大多数聚合站都实现了，直接问它最可靠。
//
// 与体检探针的区别：
//   - 探针发的是 chat/completions，真消耗 token 与每日额度，所以必须 quota.Reserve 记账；
//   - 拉清单是一次元数据读取，不计 RPD/TPD，所以不 Reserve，避免白吃用户的日额度。
//     但 401/403 与 429 仍然是确定性的 key 状态事实，照样要记（否则后面每个真实请求都会连环撞）。
//
// 本文件不写 stats.json、不改路由指标，只做一次 HTTP 读取后把 id 列表交给界面。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	discoverTimeout   = 20 * time.Second
	discoverBodyLimit = 1 << 20 // 1MB：OpenRouter 这类站点的模型清单能到几百 KB
	discoverCool      = 30 * time.Second
)

// FetchModels 向上游要一次模型 id 列表。任何失败都以 error 返回，界面直接展示原文。
func (r *Router) FetchModels(ctx context.Context, name string) ([]string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("缺少服务商名称")
	}
	ch := r.channelByName(name)
	if ch == nil {
		return nil, fmt.Errorf("找不到服务商 %q", name)
	}
	base := strings.TrimSpace(expandEnv(ch.BaseURL))
	if base == "" {
		return nil, errors.New("这个服务商还没填 Base URL")
	}
	if len(ch.Keys()) == 0 {
		return nil, errors.New("这个服务商还没有 API Key，先填一个再拉取")
	}

	apiKey, keyID := r.pickDiscoverKey(ch)
	if keyID == "" {
		return nil, errors.New("没有可用 key：都在冷却、已停用，或 ${ENV} 占位符没设置")
	}

	url := strings.TrimRight(base, "/") + "/models"
	pctx, cancel := context.WithTimeout(ctx, discoverTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(pctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := upstreamClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, fmt.Errorf("请求 %s 超时（%d 秒）", url, int(discoverTimeout.Seconds()))
		}
		return nil, fmt.Errorf("连不上上游：%v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, discoverBodyLimit))

	// key 级状态是确定性事实，与探针一致地记账
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		r.quota.DisableKey(keyID)
	case resp.StatusCode == 429:
		r.quota.CoolKey(keyID, discoverCool)
	}

	if resp.StatusCode != http.StatusOK {
		msg := jsonErrorMsg(data)
		if msg == "" {
			msg = truncateStr(strings.TrimSpace(string(data)), 200)
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return nil, fmt.Errorf("上游返回 HTTP %d：%s", resp.StatusCode, msg)
	}

	ids, err := parseModelIDs(data)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, errors.New("上游返回了空清单（这家可能不支持 /v1/models，请手动填模型名）")
	}
	sortModelIDs(ids) // 固定顺序，方便界面勾选
	return ids, nil
}

// channelByName 精确匹配优先，其次忽略大小写；界面传的是配置里的原始名字
func (r *Router) channelByName(name string) *Channel {
	cfg := r.Config()
	if cfg == nil {
		return nil
	}
	for i := range cfg.Channels {
		if cfg.Channels[i].Name == name {
			return &cfg.Channels[i]
		}
	}
	lower := strings.ToLower(name)
	for i := range cfg.Channels {
		if strings.ToLower(cfg.Channels[i].Name) == lower {
			return &cfg.Channels[i]
		}
	}
	return nil
}

// pickDiscoverKey 优先挑本地状态健康的 key；全都不健康时退回第一把能展开的，
// 让上游自己回答（比直接报「没有可用 key」更有诊断价值）。
// keyID 一律用未展开的原始串计算，与 proxy.go / probe.go 保持一致。
func (r *Router) pickDiscoverKey(ch *Channel) (apiKey, keyID string) {
	now := time.Now().UnixMilli()
	var fallbackKey, fallbackID string
	for _, k := range ch.Keys() {
		eff := expandEnv(k)
		if eff == "" {
			continue // ${ENV} 没配
		}
		id := keyIDFor(ch.Name, k)
		if fallbackID == "" {
			fallbackKey, fallbackID = eff, id
		}
		// 拉清单不针对某个模型：只按渠道级额度（含 tpd）判断 key 能不能用
		if r.quota.Available(ch, "", id, now) {
			return eff, id
		}
	}
	return fallbackKey, fallbackID
}

// parseModelIDs 兼容几种常见返回形态：
//
//	{"data":[{"id":"gpt-4o"}]}      标准 OpenAI
//	{"data":["gpt-4o"]}             部分聚合站偷懒
//	{"models":[{"id":"x"}]} / {"models":["x"]}
//	["x","y"]                       裸数组
//
// 用「递归找 id」而不是给每种形状写 struct：各家字段名不统一，硬编 struct
// 会在下一家服务商上静默失败（解析出 0 个模型而不是报错）。
func parseModelIDs(data []byte) ([]string, error) {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("上游返回的不是 JSON：%s", truncateStr(strings.TrimSpace(string(data)), 160))
	}

	var ids []string
	seen := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case []any:
			for _, e := range t {
				walk(e)
			}
		case string:
			addModelID(&ids, seen, t)
		case map[string]any:
			if s, ok := t["id"].(string); ok {
				addModelID(&ids, seen, s)
				return // 已是模型项，别再往子节点跑
			}
			for _, k := range []string{"data", "models"} {
				if sub, ok := t[k]; ok {
					walk(sub)
				}
			}
		}
	}
	walk(raw)
	return ids, nil
}

func addModelID(ids *[]string, seen map[string]bool, s string) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 200 || seen[s] {
		return
	}
	seen[s] = true
	*ids = append(*ids, s)
}

// sortModelIDs 让清单稳定（按字母序），否则同一家每次刷新顺序都不一样，勾选体验很差
func sortModelIDs(ids []string) {
	sort.Strings(ids)
}
