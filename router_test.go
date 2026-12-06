package main

import (
	"encoding/json"
	"testing"
)

func msg(s string) ChatMessage {
	b, _ := json.Marshal(s)
	return ChatMessage{Role: "user", Content: b}
}

func TestClassifyRequest(t *testing.T) {
	simple := &ChatRequest{Messages: []ChatMessage{msg("帮我翻译一下这句话")}}
	complex := &ChatRequest{Messages: []ChatMessage{msg("请设计一个分布式架构，分析并发下的性能瓶颈，并给出实现方案")}}

	if got := ClassifyRequest(simple); got >= 50 {
		t.Fatalf("simple request score = %d, want < 50", got)
	}
	if got := ClassifyRequest(complex); got < 50 {
		t.Fatalf("complex request score = %d, want >= 50", got)
	}
}

func TestMultimodalTextContent(t *testing.T) {
	raw := json.RawMessage(`[{"type":"text","text":"hello"},{"type":"image_url","image_url":{"url":"x"}}]`)
	m := ChatMessage{Role: "user", Content: raw}
	if got := m.TextContent(); got != "hello\n[图片]\n" {
		t.Fatalf("TextContent = %q", got)
	}
}

func TestSortSmartSpreadsWithinTier(t *testing.T) {
	all := []Candidate{
		{Model: "heavy", Capability: 90, Load: 100, TTFT: 900},
		{Model: "light", Capability: 90, Load: 1, TTFT: 800},
		{Model: "weaker", Capability: 70, Load: 0, TTFT: 100},
	}
	sortSmart(all)
	if all[0].Model != "light" {
		t.Fatalf("first = %s, want light (same tier, lower load)", all[0].Model)
	}
	if all[2].Model != "weaker" {
		t.Fatalf("last = %s, want weaker", all[2].Model)
	}
}

func TestSelectModelSkipsCooldown(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"m1"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"m2"}, Enabled: true},
		},
		Profiles: map[string]ModelProfile{
			"m1": {Capability: 95},
			"m2": {Capability: 60},
		},
	}
	stats := &StatsFile{
		Models: map[string]*ModelStats{
			"a:m1": {ReqCount: 3, ErrCount: 3, ConsecFails: 3, CooldownUntil: 1 << 62},
		},
		Keys: map[string]*KeyStats{},
	}
	r := NewRouter(cfg, stats, "")
	t.Cleanup(r.Close)

	cands := r.selectModel("auto-smart", &ChatRequest{})
	if len(cands) != 1 || cands[0].Key != "b:m2" {
		t.Fatalf("candidates = %+v, want only b:m2", cands)
	}
}
