package main

import (
	"strings"
	"unicode/utf8"
)

var complexKeywords = []string{
	"架构", "设计", "优化", "重构", "分析", "对比", "实现", "证明", "推导",
	"debug", "architecture", "design", "optimize", "refactor",
	"algorithm", "复杂度", "性能", "分布式", "并发",
}

var simpleKeywords = []string{
	"翻译", "总结", "改写", "润色", "是什么", "为什么", "你好",
	"translate", "summarize", "rewrite", "explain",
}

// ClassifyRequest 判断请求复杂度，返回 0-100
// 分数越高越复杂，均衡模式据此选择强模型或快模型
func ClassifyRequest(req *ChatRequest) int {
	score := 0
	totalLen := 0
	turns := len(req.Messages)
	hasCode, hasMath, hasLongDoc := false, false, false

	for _, m := range req.Messages {
		text := m.TextContent()
		totalLen += utf8.RuneCountInString(text)
		if strings.Contains(text, "```") {
			hasCode = true
		}
		if strings.Contains(text, "$$") || strings.Contains(text, "\\frac") || strings.Contains(text, "\\int") {
			hasMath = true
		}
		if utf8.RuneCountInString(text) > 2000 {
			hasLongDoc = true
		}
	}

	switch {
	case totalLen > 4000:
		score += 30
	case totalLen > 1000:
		score += 20
	case totalLen > 300:
		score += 10
	}

	switch {
	case turns >= 8:
		score += 15
	case turns >= 4:
		score += 8
	}

	if hasCode {
		score += 20
	}
	if hasMath {
		score += 20
	}
	if hasLongDoc {
		score += 15
	}

	lastMsg := ""
	if turns > 0 {
		lastMsg = req.Messages[turns-1].TextContent()
	}
	// 关键词按命中个数累加：短但信息密度高的技术需求，也应该判为复杂
	complexHits := 0
	for _, kw := range complexKeywords {
		if strings.Contains(lastMsg, kw) {
			complexHits++
		}
	}
	if complexHits > 5 {
		complexHits = 5
	}
	score += complexHits * 10

	simpleHits := 0
	for _, kw := range simpleKeywords {
		if strings.Contains(lastMsg, kw) {
			simpleHits++
		}
	}
	if simpleHits > 3 {
		simpleHits = 3
	}
	score -= simpleHits * 8

	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return score
}
