package main

import (
	"sort"
	"strings"
	"sync"
)

// 本文件实现 v1.5.0 的「模型族」：把各服务商对同一个模型的不同写法归一成同一个族 ID，
// 再按内置能力档位表给出默认的族优先级（L1）。服务商顺序是 L2、渠道内模型顺序是 L3。
//
// 归一化刻意保守：认不出来就各自独立。宁可两个族分开排，也不能把两个不同模型错误合并
// ——错并会让坏模型拖累好模型，而且用户看不出原因。

// familySuffixes 归一化时循环删除的尾部修饰词（它们不改变模型本身）。
// 注意 -thinking / -reasoning / -coder / -vision 不在此列：那些是不同产品，删了会误合并。
var familySuffixes = []string{"-chat", "-instruct", "-latest", "-preview", "-free"}

// tierUnknown 是「未收录任何档位」的族所属档位。
const tierUnknown = 9

// familyDef 内置档位表的一项。
type familyDef struct {
	ID      string   // 规范族 ID
	Tier    int      // 0 旗舰 / 1 主力 / 2 轻量 / 3 非对话
	Order   int      // 同档内书写次序，仅作兜底
	Aliases []string // 额外别名（rawFamilyKey 形式），启动时并入 familyAliases
}

// defaultFamilies 内置默认档位表：按综合能力粗分四档。
// 它只是默认建议值，不是权威排名；用户可在模型页整体覆盖（ModelPriority）。
var defaultFamilies = []familyDef{
	// 0 档：旗舰，强推理、长上下文、tools 完整
	{ID: "deepseek-4.1", Tier: 0, Order: 0, Aliases: []string{"deepseek-v4-1", "deepseek-4-1", "ds-v4", "deepseek-v4-1-20250929"}},
	{ID: "deepseek-r1", Tier: 0, Order: 1, Aliases: []string{"deepseek-r1-0528", "deepseek-reasoner"}},
	{ID: "qwen3-max", Tier: 0, Order: 2, Aliases: []string{"qwen3-max-2025-09-23"}},
	{ID: "glm-4.6", Tier: 0, Order: 3},
	{ID: "kimi-k2-thinking", Tier: 0, Order: 4},
	{ID: "gpt-5", Tier: 0, Order: 5},
	{ID: "gemini-2.5-pro", Tier: 0, Order: 6},
	{ID: "claude-4.5-sonnet", Tier: 0, Order: 7},

	// 1 档：主力，日常通用，速度与能力平衡
	{ID: "deepseek-3.2", Tier: 1, Order: 0, Aliases: []string{"deepseek-v3-2", "deepseek-chat"}},
	{ID: "qwen3-plus", Tier: 1, Order: 1},
	{ID: "qwen3-coder", Tier: 1, Order: 2},
	{ID: "glm-4.5", Tier: 1, Order: 3},
	{ID: "kimi-k2", Tier: 1, Order: 4},
	{ID: "minimax-m2", Tier: 1, Order: 5},
	{ID: "gpt-oss-120b", Tier: 1, Order: 6},
	{ID: "gemini-2.5-flash", Tier: 1, Order: 7},
	{ID: "doubao-1.5-pro", Tier: 1, Order: 8},
	{ID: "ernie-4.5", Tier: 1, Order: 9},

	// 2 档：轻量，快、便宜，适合短任务
	{ID: "qwen3-turbo", Tier: 2, Order: 0},
	{ID: "qwen3-8b", Tier: 2, Order: 1},
	{ID: "glm-4.5-air", Tier: 2, Order: 2},
	{ID: "gpt-oss-20b", Tier: 2, Order: 3},
	{ID: "llama-4-scout", Tier: 2, Order: 4},
	{ID: "mistral-small", Tier: 2, Order: 5},
	{ID: "gemini-2.5-flash-lite", Tier: 2, Order: 6},
}

// tier3Prefixes 3 档「非对话」族按前缀通配识别（嵌入、语音、重排、OCR 等）。
// 这些族不进自动路由候选，但客户端显式指定模型名时仍可直连（见 proxy.go 的 isAlias 分支）。
var tier3Prefixes = []string{"bge-", "text-embedding-", "whisper-", "tts-", "rerank-", "ocr-"}

var (
	// familyAliases 别名 → 规范族 ID。由 defaultFamilies 在 init 时构建。
	familyAliases = map[string]string{}
	// familyTierByID 规范族 ID → 档位。
	familyTierByID = map[string]int{}
	// builtinFamilyOrder 内置表按 Tier → Order → 字典序 展开的规范族 ID 有序表（不含 3 档）。
	builtinFamilyOrder []string
)

func init() {
	for _, def := range defaultFamilies {
		familyTierByID[def.ID] = def.Tier
		// 规范 ID 自身经归一化后的形态也要指回规范 ID：
		// 例如 "gemini-2.5-pro" 归一化成 "gemini-2-5-pro"，否则用户渠道里写哪个都能落同族。
		raw := rawFamilyKey(def.ID)
		if raw != "" && raw != def.ID {
			familyAliases[raw] = def.ID
		}
		for _, alias := range def.Aliases {
			familyAliases[alias] = def.ID
		}
	}

	order := make([]familyDef, 0, len(defaultFamilies))
	for _, def := range defaultFamilies {
		if def.Tier <= 2 {
			order = append(order, def)
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].Tier != order[j].Tier {
			return order[i].Tier < order[j].Tier
		}
		if order[i].Order != order[j].Order {
			return order[i].Order < order[j].Order
		}
		return order[i].ID < order[j].ID
	})
	builtinFamilyOrder = make([]string, 0, len(order))
	for _, def := range order {
		builtinFamilyOrder = append(builtinFamilyOrder, def.ID)
	}
}

// rawModelKey 把上游模型名归一成「未删尾部修饰词的原始键」。
// 步骤严格按序（顺序本身是规格的一部分）：
//  1. 先剥前缀 models/ 、models: （可能多层）
//  2. 再取最后一段（最后一个 / 之后）
//  3. 转小写
//  4. 非字母数字压成 -
//  5. 折叠连续 -、去首尾 -
//
// 不删尾部修饰词、不删版本号、不删日期后缀（交给别名表处理）。
func rawModelKey(model string) string {
	s := stripModelPrefix(strings.TrimSpace(model))
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}

	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return collapseDashes(b.String())
}

// stripFamilySuffixes 循环删除尾部修饰词（-chat / -instruct / -latest / -preview / -free）。
// 删完可能又露出新的修饰词（如 -chat-latest），所以要循环。
func stripFamilySuffixes(key string) string {
	for {
		trimmed := key
		for _, suffix := range familySuffixes {
			if len(key) > len(suffix) && strings.HasSuffix(key, suffix) {
				trimmed = key[:len(key)-len(suffix)]
				break
			}
		}
		if trimmed == key {
			break
		}
		key = collapseDashes(trimmed)
		if key == "" {
			break
		}
	}
	return key
}

// rawFamilyKey 把上游模型名归一成「原始族键」：先取未删修饰词的原始键，再循环删尾部修饰词。
// 整串没有可用的字母数字（例如纯中文模型名）时退回小写原串，
// 保证不同模型不会因为都归一成空串而被错误合并。
func rawFamilyKey(model string) string {
	key := stripFamilySuffixes(rawModelKey(model))
	if key != "" {
		return key
	}
	return strings.ToLower(strings.TrimSpace(model))
}

// stripModelPrefix 循环剥掉开头的 models/ 与 models: 前缀。
func stripModelPrefix(s string) string {
	for {
		lower := strings.ToLower(s)
		switch {
		case strings.HasPrefix(lower, "models/"):
			s = s[len("models/"):]
		case strings.HasPrefix(lower, "models:"):
			s = s[len("models:"):]
		default:
			return s
		}
	}
}

// collapseDashes 把连续 - 压成一个并去掉首尾 -。
func collapseDashes(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if r == '-' {
			if prevDash {
				continue
			}
			prevDash = true
		} else {
			prevDash = false
		}
		b.WriteRune(r)
	}
	return strings.Trim(b.String(), "-")
}

// resolveFamily 把原始族键解析成规范族 ID：先查内置别名表，查不到就用自身。
func resolveFamily(rawKey string) string {
	if canon, ok := familyAliases[rawKey]; ok {
		return canon
	}
	return rawKey
}

var (
	familyCacheMu sync.RWMutex
	familyCache   = map[string]string{}
)

// familyCacheLimit 缓存上限，超过就整体丢弃（模型名规模受配置限制，这里只是兜底）。
const familyCacheLimit = 1024

// familyOf 模型名 → 规范族 ID，带缓存。
func familyOf(model string) string {
	familyCacheMu.RLock()
	if v, ok := familyCache[model]; ok {
		familyCacheMu.RUnlock()
		return v
	}
	familyCacheMu.RUnlock()

	base := rawFamilyKey(model)
	v := resolveFamily(base)
	if v == base {
		// 剥离后的键没命中别名时，再拿未剥离的原始键查一次：
		// 显式别名（如 deepseek-chat → deepseek-3.2）写在完整模型名上，
		// 先剥掉 -chat 会让它永远查不到。
		if alt := resolveFamily(rawModelKey(model)); alt != rawModelKey(model) {
			v = alt
		}
	}

	familyCacheMu.Lock()
	if len(familyCache) >= familyCacheLimit {
		familyCache = map[string]string{}
	}
	familyCache[model] = v
	familyCacheMu.Unlock()
	return v
}

// familyTier 返回族的档位：0 旗舰 / 1 主力 / 2 轻量 / 3 非对话 / 9 未收录。
func familyTier(id string) int {
	if tier, ok := familyTierByID[id]; ok {
		return tier
	}
	for _, prefix := range tier3Prefixes {
		if strings.HasPrefix(id, prefix) {
			return 3
		}
	}
	return tierUnknown
}

// mergePriorityList 合并出当前生效的族顺序：
//  1. 用户列表在前（去重、丢弃空串；不校验是否存在于当前配置，用户可能先排好再配渠道）
//  2. 内置表按 Tier → Order 追加，跳过已出现在用户列表的、当前没有任何启用渠道提供的、以及 3 档（非对话）
//  3. 未收录族（档位 9）按「渠道数降序 → 字典序」追加
//
// available 是「族 → 提供它的启用渠道数」。
func mergePriorityList(user []string, available map[string]int) []string {
	seen := make(map[string]bool, len(user)+len(builtinFamilyOrder))
	out := make([]string, 0, len(user)+len(builtinFamilyOrder))

	for _, fam := range user {
		fam = strings.TrimSpace(fam)
		if fam == "" || seen[fam] {
			continue
		}
		seen[fam] = true
		out = append(out, fam)
	}

	for _, fam := range builtinFamilyOrder {
		if seen[fam] || available[fam] <= 0 {
			continue
		}
		seen[fam] = true
		out = append(out, fam)
	}

	rest := make([]string, 0, len(available))
	for fam, n := range available {
		if n <= 0 || seen[fam] || familyTier(fam) != tierUnknown {
			continue
		}
		rest = append(rest, fam)
	}
	sort.Slice(rest, func(i, j int) bool {
		if available[rest[i]] != available[rest[j]] {
			return available[rest[i]] > available[rest[j]]
		}
		return rest[i] < rest[j]
	})
	return append(out, rest...)
}
