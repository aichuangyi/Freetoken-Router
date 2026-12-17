package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ---------- 配置 ----------

type Config struct {
	Listen      string `json:"listen,omitempty"`       // 监听地址，默认 127.0.0.1
	Port        int    `json:"port"`                   // 端口，默认 34567
	AuthToken   string `json:"auth_token,omitempty"`   // 可选：客户端需携带 Bearer <token>
	AdminToken  string `json:"admin_token,omitempty"`  // 可选：管理接口(/api/*)专用口令，未设置时回落到 auth_token
	OpenBrowser *bool  `json:"open_browser,omitempty"` // 可选：启动后自动打开界面窗口
	AutoUpdate  *bool  `json:"auto_update,omitempty"`  // 可选：启动时自动检查并更新（默认 true）
	AutoStart   *bool  `json:"auto_start,omitempty"`   // 可选：随 Windows 开机启动（默认 true）
	Language    string `json:"language,omitempty"`     // zh / en
	Theme       string `json:"theme,omitempty"`        // dark / light
	// ModelPriority 用户自定义的「模型族」顺序（v1.5.0）：从上到下即调用顺序，
	// 同名模型跨服务商一起排（L1）；空 = 用内置能力档位表。
	// 保存语义是三态：键缺失 = 保留旧值，null/[] = 恢复默认，有值 = 整体覆盖。
	// 不加 omitempty：三态要靠「键在但为 null/[]」表达，省略掉就退回「保留旧值」了。
	ModelPriority []string     `json:"model_priority"`
	Channels      []Channel    `json:"channels"`
	Probe         *ProbeConfig `json:"probe,omitempty"` // 可选：启动体检探针
}

func (c *Config) Address() string {
	host := strings.TrimSpace(c.Listen)
	if host == "" {
		host = "127.0.0.1"
	}
	port := c.Port
	if port == 0 {
		port = 34567
	}
	return fmt.Sprintf("%s:%d", host, port)
}

// AutoUpdateEnabled 默认开启：用户装完之后期望的是「打开就是最新版」，
// 不想自动更新的人在设置页取消勾选即可（写成 false 落盘）。
func (c *Config) AutoUpdateEnabled() bool {
	if c == nil || c.AutoUpdate == nil {
		return true
	}
	return *c.AutoUpdate
}

// AutoStartEnabled 默认开启：装完希望开机就在。false 落盘后不再跟随系统启动。
func (c *Config) AutoStartEnabled() bool {
	if c == nil || c.AutoStart == nil {
		return true
	}
	return *c.AutoStart
}

// Channel 一个上游 OpenAI 兼容渠道
type Channel struct {
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	// 每个服务商只填一把 key：同一账号的多把 key 共享同一份额度，多填不会多出额度，
	// 只会让配置、调度和界面都变复杂，所以本程序只支持一把。
	APIKey string `json:"api_key,omitempty"`
	// 兼容早期版本的 key 池：加载时只取第一把搬进 api_key，其余丢弃，保存后不再写回
	APIKeys []string `json:"api_keys,omitempty"`
	Models  []string `json:"models"`
	Enabled bool     `json:"enabled"`
	Builtin bool     `json:"builtin,omitempty"` // 内置厂商：界面可停用、可改 key，但不允许删除
	Weight  int      `json:"weight,omitempty"`
	RPM     int      `json:"rpm,omitempty"` // 每分钟请求上限，0 = 不限
	RPD     int      `json:"rpd,omitempty"` // 每 key 每天请求上限，0 = 不限
	TPM     int      `json:"tpm,omitempty"` // 每分钟 token 上限，0 = 不限
	TPD     int      `json:"tpd,omitempty"` // 每 key 每天 token 上限，0 = 不限
	// 按模型覆盖额度（可选）：配了哪个模型，那个模型就按自己的额度单独计
	ModelQuotas map[string]ModelQuota `json:"model_quotas,omitempty"`
	// 按模型记上游窗口（可选）：拉取模型清单能自动填，路由时按请求大小跳过装不下的候选。
	// 这两个数各家各模型都不一样，写死一个全局值必然出错。
	ModelLimits map[string]ModelLimits `json:"model_limits,omitempty"`
}

// ModelQuota 按模型覆盖额度：不少免费额度（如 Gemini 免费层）是「同一把 key、每个模型单独计量」，
// 只按 key 记总量会让一个模型把额度吃光，或者明明某个模型还有量却被整体判死。
// 未写的字段（0）表示该字段不加模型级限制，渠道级那道照旧生效（两层都要过）。
type ModelQuota struct {
	RPM int `json:"rpm,omitempty"`
	RPD int `json:"rpd,omitempty"`
	TPM int `json:"tpm,omitempty"`
	TPD int `json:"tpd,omitempty"`
}

// QuotaLimits 返回某模型「对外展示」的有效额度（模型覆盖项优先；0 = 视为不限）。
// 注意：路由闸门不要用它 —— 渠道级计数器是所有模型共享的，拿覆盖值去卡会连坐同渠道其它模型。
func (c *Channel) QuotaLimits(model string) (rpm, rpd, tpm, tpd int) {
	rpm, rpd, tpm, tpd = c.RPM, c.RPD, c.TPM, c.TPD
	mq, ok := c.ModelQuotas[model]
	if !ok {
		return rpm, rpd, tpm, tpd
	}
	if mq.RPM > 0 {
		rpm = mq.RPM
	}
	if mq.RPD > 0 {
		rpd = mq.RPD
	}
	if mq.TPM > 0 {
		tpm = mq.TPM
	}
	if mq.TPD > 0 {
		tpd = mq.TPD
	}
	return rpm, rpd, tpm, tpd
}

// ModelLimits 上游模型的实际窗口能力。免费档的候选换来换去（128k 用完可能只剩 64k），
// 所以这两个数属于「每个渠道每个模型」，不能当全局常量。
//   - Context：上下文窗口（token），0 = 未知（不拦，交上游判）
//   - MaxOut：单次最大输出（token），0 = 未知（不改写客户端传的 max_tokens）
type ModelLimits struct {
	Context int `json:"context,omitempty"`
	MaxOut  int `json:"max_out,omitempty"`
}

// LimitsOf 返回某模型的窗口；没配过就是零值（未知）
func (c *Channel) LimitsOf(model string) ModelLimits {
	if c.ModelLimits == nil {
		return ModelLimits{}
	}
	return c.ModelLimits[model]
}

// SetLimits 记下某模型的窗口；两个数都 <= 0 时删掉这条，避免配置里堆垃圾
func (c *Channel) SetLimits(model string, lim ModelLimits) {
	if lim.Context <= 0 && lim.MaxOut <= 0 {
		if c.ModelLimits != nil {
			delete(c.ModelLimits, model)
		}
		return
	}
	if c.ModelLimits == nil {
		c.ModelLimits = map[string]ModelLimits{}
	}
	c.ModelLimits[model] = lim
}

// Key 返回这个服务商唯一的一把 key。
// 早期版本支持 key 池（api_keys）：加载配置时已经收敛成第一把，这里再兜一次旧配置的兼容。
func (c *Channel) Key() string {
	if k := strings.TrimSpace(c.APIKey); k != "" {
		return k
	}
	for _, k := range c.APIKeys {
		if k = strings.TrimSpace(k); k != "" {
			return k
		}
	}
	return ""
}

// ---------- 统计（自动维护） ----------

// ModelStats 模型实测数据，按 channel:model 维度
type ModelStats struct {
	StreamTTFT    float64 `json:"stream_ttft_ms"`    // 流式首 token 延迟
	NonStreamTTFB float64 `json:"nonstream_ttfb_ms"` // 非流式首字节延迟（口径不同，分开存）
	TPSAvg        float64 `json:"tps_avg"`
	ReqCount      int64   `json:"req_count"`
	ReqTotal      int64   `json:"req_total"` // 尝试总数（成功+失败），成功率与负载的统一分母
	ErrCount      int64   `json:"err_count"`
	ConsecFails   int     `json:"consec_fails"`
	CooldownUntil int64   `json:"cooldown_until"`
	LastUsedAt    int64   `json:"last_used_at"`
	TokenTotal    int64   `json:"token_total"`
	// Recent / RecentN 最近失败位图（v1.5.0 滑动窗口冷却）：bit0 是最近一次，往高位是更早的。
	// 只靠「连续失败 2 次」会漏掉 50% 失败率但从不连挂的模型——每个请求都先撞它一次超时。
	Recent  uint16 `json:"recent,omitempty"`
	RecentN uint8  `json:"recent_n,omitempty"` // 已填的窗口位数，封顶 recentWindow
}

// KeyStats 单把 key 的配额与健康状态
type KeyStats struct {
	Day           string `json:"day"` // UTC 日期，用于每日重置（与额度口径一致）
	DayReqs       int    `json:"day_reqs"`
	DayTokens     int    `json:"day_tokens"`
	CooldownUntil int64  `json:"cooldown_until"`
	Disabled      bool   `json:"disabled"` // 401/403 后禁用
}

// DailyStat 当日计数；口径是「客户端请求」——一次请求只算一次，与上游尝试次数无关
type DailyStat struct {
	Date    string `json:"date"`
	Success int64  `json:"success"` // 客户端拿到完整成功的请求数
	Fail    int64  `json:"fail"`    // 网关回给客户端的错误请求数（冷却拒绝、上游全失败等）
}

// ClientTotals 全时段客户端请求计数（不清零）
type ClientTotals struct {
	Reqs int64 `json:"reqs"`
	OK   int64 `json:"ok"`
	Fail int64 `json:"fail"`
}

// FamilyDayEntry 单日单族的调用量（v1.6.0 近 7 天图表）
type FamilyDayEntry struct {
	Reqs   int64 `json:"reqs"`   // 成功服务该族的客户端请求数
	Tokens int64 `json:"tokens"` // 该族服务的 token 总量
}

// DayEntry 单日按族分布；口径同 DailyStat：客户端请求，一次成功只算一次
type DayEntry struct {
	Date  string                     `json:"date"`
	ByFam map[string]*FamilyDayEntry `json:"by_family"`
}

// StatsFile stats.json 的结构；Models 由 Router 加锁管理，Keys 由 Quota 加锁管理
type StatsFile struct {
	Models map[string]*ModelStats `json:"models"`
	Keys   map[string]*KeyStats   `json:"keys"`
	Daily  *DailyStat             `json:"daily,omitempty"`
	Totals ClientTotals           `json:"totals"`
	Probe  *ProbeReport           `json:"probe,omitempty"` // 最近一次体检结果，只由 probe.go 整份替换
	// History 最近 historyDays 天的按族调用量（v1.6.0），只追加不修改，倒序前先按天推进
	History []DayEntry `json:"history,omitempty"`
}

// ---------- OpenAI 请求/响应 ----------

// ChatMessage Content 用 RawMessage，字符串与多模态 parts 数组都能透传
type ChatMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// TextContent 把 content 归一化成纯文本，供分类器使用
func (m ChatMessage) TextContent() string {
	if len(m.Content) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(m.Content, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(m.Content, &parts); err == nil {
		var b strings.Builder
		for _, p := range parts {
			switch p.Type {
			case "text", "input_text", "output_text":
				b.WriteString(p.Text)
				b.WriteByte('\n')
			case "image_url", "image", "input_image":
				b.WriteString("[图片]\n")
			}
		}
		return b.String()
	}
	return ""
}

// ChatRequest OpenAI 兼容请求体（只解析路由需要的字段，其余原样透传）
type ChatRequest struct {
	Model     string        `json:"model"`
	Messages  []ChatMessage `json:"messages"`
	Stream    bool          `json:"stream,omitempty"`
	MaxTokens int           `json:"max_tokens,omitempty"` // 只为按候选上限钳制；其余字段原样透传
}

// GatewayModelID 对外唯一暴露的模型名；客户端选它，网关按服务商顺序选实际上游
const GatewayModelID = "freetoken-auto"

// ModelInfo /v1/models 响应项
type ModelInfo struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by"`
	// 聚合场景下这两个数只能报「所有候选里最小的那个」：客户端照它截断，
	// 换成窗口更小的候选时才不会 400。0 = 当前拿不到信息，不输出。
	ContextLength int `json:"context_length,omitempty"`
	MaxOutput     int `json:"max_output_tokens,omitempty"`
}

type ModelsResponse struct {
	Object string      `json:"object"`
	Data   []ModelInfo `json:"data"`
}
