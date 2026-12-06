package main

// limits.go 上下文窗口 / 最大输出的「按候选适配」。
//
// 为什么不能写死一个数：聚合之后候选模型是换来换去的 —— 128k 的免费额度用完了，
// 下一个候选可能只有 64k。客户端里那两栏（上下文窗口 / 最大输出）只能填一个静态数字：
//   - 填大了 → 网关会挑到装不下的候选，上游回 400/413，用户看到的是「请求失败」；
//   - 填小了 → 明明能发的大对话在客户端就被截断了。
//
// 真正的适配只能在网关这一层做，分四件事：
//  1. 每个渠道每个模型各自记窗口（channel.model_limits，拉清单时自动填）；
//  2. 按本次请求的估算大小直接跳过装不下的候选，不让它白撞一次 400；
//  3. 客户端要的输出长度超过该候选上限时按上限钳制，而不是让上游报错；
//  4. 上游仍然说「太长」时，把这次请求的大小记成该模型的窗口上限 —— 下次同样大的
//     请求不再撞它（免费档换模型时代替人肉记忆）。

import (
	"encoding/json"
	"strings"
)

const (
	// defaultWantOut 客户端没写 max_tokens 时，估「还要留多少输出位」用这个值。
	// 只影响「装不装得下」的判断，不会塞进请求体。
	defaultWantOut = 4096
	// clauseCost 每条消息的固定开销（role、分隔符等），各家实现都在 4 上下
	clauseCost = 4
)

// estimateTokens 粗略估算一段文本的 token 数。
// 中日韩字符：1 个字约 1 token（实际略多，按 1.2 算）；
// 其它字符：4 个字符约 1 token（OpenAI 的经验值）。
// 宁可估大 —— 估小会让请求撞上游 400，估大只是少试一个装不下的候选。
func estimateTokens(s string) int {
	if s == "" {
		return 0
	}
	ascii, wide := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
			continue
		}
		wide++
	}
	return wide + wide/5 + (ascii+3)/4
}

// PromptTokens 估算 messages 占的 token 数
func (req *ChatRequest) PromptTokens() int {
	if req == nil {
		return 0
	}
	n := 0
	for _, m := range req.Messages {
		n += estimateTokens(m.TextContent()) + clauseCost
	}
	return n
}

// WantTokens 客户端希望的单次输出长度；没写就按 defaultWantOut 估
func (req *ChatRequest) WantTokens() int {
	if req == nil || req.MaxTokens <= 0 {
		return defaultWantOut
	}
	return req.MaxTokens
}

// NeedTokens 这次请求大约要占多少上下文（输入 + 输出）。
// 0 表示拿不到内容（没有 messages）—— 这时不要拦，交给上游判。
func (req *ChatRequest) NeedTokens() int {
	p := req.PromptTokens()
	if p == 0 {
		return 0
	}
	return p + req.WantTokens()
}

// Fits 这个候选装得下这次请求吗？窗口未知（0）或请求大小未知时一律放行，交给上游判：
// 宁可贵一次 400，也不要凭猜把本来能用的候选提前否掉。
func (c Candidate) Fits(need int) bool {
	return need <= 0 || c.Limits.Context <= 0 || need <= c.Limits.Context
}

// shapePayload 每次尝试都要按候选改两处：
//   - model 换成候选的真实模型名（客户端只看到 freetoken-auto）；
//   - max_tokens / max_completion_tokens 超过该候选上限时钳到上限，
//     否则「客户端要 64000、这个免费档只给 4096」会被上游直接 400。
func shapePayload(body []byte, cand Candidate) []byte {
	out := withModel(body, cand.Model)
	if cand.Limits.MaxOut > 0 {
		out = clampMaxTokens(out, cand.Limits.MaxOut)
	}
	return out
}

// clampMaxTokens 把请求体里的输出长度压到上限；没有该字段或本来就没超就原样返回
func clampMaxTokens(body []byte, maxOut int) []byte {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return body
	}
	changed := false
	for _, k := range []string{"max_tokens", "max_completion_tokens"} {
		raw, ok := fields[k]
		if !ok {
			continue
		}
		var v int
		if err := json.Unmarshal(raw, &v); err != nil || v <= maxOut {
			continue
		}
		nb, err := json.Marshal(maxOut)
		if err != nil {
			continue
		}
		fields[k] = nb
		changed = true
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return body
	}
	return out
}

// contextOverflowHints 上游「装不下」时的常见说法。各家措辞不统一，宁可多认几种：
// 认错了只是多换一个候选；认不出来就会把 400 原样丢给用户，让人以为请求写错了。
var contextOverflowHints = []string{
	"context length", "context_length", "context window", "context_window",
	"maximum context", "too many tokens", "prompt is too long", "input is too long",
	"exceeds the maximum", "exceeds the context", "reduce the length",
	"上下文长度", "超出最大", "过长",
}

// isContextOverflow 判断这条上游错误是不是「请求太长，装不下」
func isContextOverflow(status int, body string) bool {
	if status != 400 && status != 413 && status != 422 {
		return false
	}
	low := strings.ToLower(body)
	for _, h := range contextOverflowHints {
		if strings.Contains(low, h) {
			return true
		}
	}
	return false
}
