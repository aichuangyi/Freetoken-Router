package main

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// 模型画像（能力分 + 速度档）不再让用户在设置页逐个手填：那种配法又笨又不实用，
// 而且绝大多数人根本不知道 70 分是什么水平。现在改成从模型名里推断：
//
//	1. 名字里能解析出规模数字（72b、8x7b、1.5b）就直接按规模给分；
//	2. 解析不出来就看内置表（已知模型名 / mini、flash、pro 这类关键词）；
//	3. 还认不出就给中性分 50 / medium。
//
// 这些数字**只用于路由排序**（sortSmart 按能力分分档、tier 只做没有实测数据时的
// TTFT/TPS 兜底），界面上一个字都不显示，所以宁可粗糙也不必过度推导。
// config.json 的 profiles 仍然有效：手写的覆盖值优先于推断，方便个别模型调参。

var (
	// MoE 总量写法：8x7b / 8×7b，两个数相乘才是真实规模
	moeSizeRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*x\s*(\d+(?:\.\d+)?)\s*b`)
	// 普通规模写法：72b / 1.5b / 350b
	plainSizeRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*b`)
)

// profileRule 一条内置规则：名字里出现 key（独立片段）就给这个分档
type profileRule struct {
	key        string
	capability int
	tier       string
}

// knownNames 已知模型的固定值；比通用关键词更准，所以先匹配。
// 匹配按 key 长度从长到短，避免 gpt-4o 抢在 gpt-4o-mini 前面命中。
var knownNames = sortByLenDesc([]profileRule{
	{key: "gpt-4o-mini", capability: 45, tier: "ultra"},
	{key: "gpt-4o", capability: 70, tier: "medium"},
	{key: "gpt-4-turbo", capability: 75, tier: "medium"},
	{key: "claude-3-5-sonnet", capability: 78, tier: "medium"},
	{key: "claude-3-opus", capability: 85, tier: "slow"},
	{key: "claude-3-5-haiku", capability: 55, tier: "ultra"},
	{key: "gemini-2.5-pro", capability: 82, tier: "medium"},
	{key: "gemini-2.5-flash", capability: 62, tier: "fast"},
	{key: "deepseek-chat", capability: 65, tier: "medium"},
	{key: "deepseek-reasoner", capability: 80, tier: "slow"},
	{key: "o1", capability: 85, tier: "slow"},
	{key: "o3", capability: 85, tier: "slow"},
})

// keywordProfiles 通用关键词兜底：小模型快档 / 大模型慢档，同样先长后短
var keywordProfiles = sortByLenDesc([]profileRule{
	{key: "mini", capability: 40, tier: "ultra"},
	{key: "lite", capability: 40, tier: "ultra"},
	{key: "tiny", capability: 40, tier: "ultra"},
	{key: "nano", capability: 40, tier: "ultra"},
	{key: "flash", capability: 40, tier: "ultra"},
	{key: "air", capability: 40, tier: "ultra"},
	{key: "small", capability: 40, tier: "ultra"},
	{key: "opus", capability: 80, tier: "slow"},
	{key: "ultra", capability: 80, tier: "slow"},
	{key: "max", capability: 80, tier: "slow"},
	{key: "pro", capability: 80, tier: "slow"},
	{key: "large", capability: 80, tier: "slow"},
	{key: "turbo", capability: 80, tier: "slow"},
	{key: "plus", capability: 80, tier: "slow"},
})

// sortByLenDesc 按 key 长度从长到短排，保证「先长后短」的匹配顺序
func sortByLenDesc(rules []profileRule) []profileRule {
	sort.SliceStable(rules, func(i, j int) bool { return len(rules[i].key) > len(rules[j].key) })
	return rules
}

// inferProfile 按模型名推断能力分（0-100）与速度档（ultra/fast/medium/slow）。
func inferProfile(model string) (capability int, tier string) {
	name := strings.ToLower(strings.TrimSpace(model))

	// 1. 规模解析：MoE 总量优先（8x7b = 56），再试普通写法（72b）
	if size, ok := moeSize(name); ok {
		return sizeProfile(size)
	}
	if size, ok := plainSize(name); ok {
		return sizeProfile(size)
	}
	// 2. 内置表：已知模型名 → 通用关键词，都是独立片段匹配
	for _, r := range knownNames {
		if containsToken(name, r.key) {
			return r.capability, r.tier
		}
	}
	for _, r := range keywordProfiles {
		if containsToken(name, r.key) {
			return r.capability, r.tier
		}
	}
	// 3. 兜底：认不出来的给中性分，别把陌生模型顶到队首也别扔到队尾
	return 50, "medium"
}

// profileFor 优先用 config.json 里 profiles 的手写覆盖，否则 inferProfile。
func profileFor(cfg *Config, model string) (int, string) {
	if cfg != nil {
		if prof, ok := cfg.Profiles[model]; ok {
			tier := prof.SpeedTier
			if tier == "" {
				tier = "medium"
			}
			return prof.Capability, tier
		}
	}
	return inferProfile(model)
}

// sizeProfile 把「多少 B」换成能力分与速度档：规模越大分越高、档越慢
func sizeProfile(size float64) (int, string) {
	capability := int(math.Round(size))
	if capability < 1 {
		capability = 1
	}
	if capability > 100 {
		capability = 100
	}
	switch {
	case capability <= 8:
		return capability, "ultra"
	case capability <= 14:
		return capability, "fast"
	case capability <= 40:
		return capability, "medium"
	default:
		return capability, "slow"
	}
}

// moeSize 解析「8x7b」这类 MoE 总量写法，两个数相乘
func moeSize(name string) (float64, bool) {
	for _, m := range moeSizeRe.FindAllStringSubmatchIndex(name, -1) {
		if !sizeBoundaryOK(name, m[1]) {
			continue
		}
		a, errA := strconv.ParseFloat(name[m[2]:m[3]], 64)
		b, errB := strconv.ParseFloat(name[m[4]:m[5]], 64)
		if errA != nil || errB != nil {
			continue
		}
		return a * b, true
	}
	return 0, false
}

// plainSize 解析「72b」这类规模写法
func plainSize(name string) (float64, bool) {
	for _, m := range plainSizeRe.FindAllStringSubmatchIndex(name, -1) {
		if !sizeBoundaryOK(name, m[1]) {
			continue
		}
		v, err := strconv.ParseFloat(name[m[2]:m[3]], 64)
		if err != nil {
			continue
		}
		return v, true
	}
	return 0, false
}

// sizeBoundaryOK 要求 b 后面是非字母数字（结束 / - / _ / 空格 / /），
// 否则 32k、128k 这类上下文窗口写法、v2.5、gpt-4 都会被当成模型规模。
func sizeBoundaryOK(name string, end int) bool {
	return end >= len(name) || !isWordByte(name[end])
}

// containsToken 判断 key 是否以「独立片段」出现在名字里：两侧必须是开头/结尾
// 或非字母数字，避免 minimax 命中 mini、aion 命中 o1 这种误伤。
func containsToken(name, key string) bool {
	if key == "" {
		return false
	}
	for i := 0; ; {
		j := strings.Index(name[i:], key)
		if j < 0 {
			return false
		}
		start := i + j
		end := start + len(key)
		if (start == 0 || !isWordByte(name[start-1])) && (end == len(name) || !isWordByte(name[end])) {
			return true
		}
		i = start + 1
	}
}

func isWordByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
