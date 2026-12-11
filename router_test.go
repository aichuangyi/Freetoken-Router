package main

import (
	"encoding/json"
	"testing"
)

func msg(s string) ChatMessage {
	b, _ := json.Marshal(s)
	return ChatMessage{Role: "user", Content: b}
}

func TestMultimodalTextContent(t *testing.T) {
	raw := json.RawMessage(`[{"type":"text","text":"hello"},{"type":"image_url","image_url":{"url":"x"}}]`)
	m := ChatMessage{Role: "user", Content: raw}
	if got := m.TextContent(); got != "hello\n[图片]\n" {
		t.Fatalf("TextContent = %q", got)
	}
}

func TestSelectModelSkipsCooldown(t *testing.T) {
	cfg := &Config{
		Channels: []Channel{
			{Name: "a", BaseURL: "http://x", APIKeys: []string{"k1"}, Models: []string{"m1"}, Enabled: true},
			{Name: "b", BaseURL: "http://y", APIKeys: []string{"k2"}, Models: []string{"m2"}, Enabled: true},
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

	cands := r.selectModel(&ChatRequest{}, "", false)
	if len(cands) != 1 || cands[0].Key != "b:m2" {
		t.Fatalf("candidates = %+v, want only b:m2", cands)
	}
}
