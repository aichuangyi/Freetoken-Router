package main

import (
	"encoding/json"
	"testing"
)

// responses_test 覆盖 v1.5.7 新增的 /v1/responses 翻译层里最容易回归的两处：
// 只有 tool_calls 的 chat 回复不能凭空塞一条空 message（Responses 协议里有些 SDK
// 会对空 content 反序列化失败），以及普通文本回复的结构与 usage 映射。

func chatResultFromJSON(t *testing.T, raw string) *chatResult {
	t.Helper()
	var cc chatResult
	if err := json.Unmarshal([]byte(raw), &cc); err != nil {
		t.Fatalf("构造 chatResult 失败: %v", err)
	}
	return &cc
}

func outputItems(t *testing.T, out map[string]any) []any {
	t.Helper()
	items, ok := out["output"].([]any)
	if !ok {
		t.Fatalf("response.output 类型异常: %T", out["output"])
	}
	return items
}

// 1) 只有 function_call 的回复：output 里只应有 function_call，不能多一条空 message。
func TestResponseFromChatToolOnlyHasNoEmptyMessage(t *testing.T) {
	cc := chatResultFromJSON(t, `{"choices":[{"message":{"role":"assistant","content":null,
		"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"SH\"}"}}]}}],
		"usage":{"prompt_tokens":11,"completion_tokens":7}}`)
	out := responseFromChat(cc)
	items := outputItems(t, out)
	if len(items) != 1 {
		t.Fatalf("只有 tool_calls 时 output 应只有 1 项，得到 %d 项", len(items))
	}
	item, ok := items[0].(map[string]any)
	if !ok || item["type"] != "function_call" {
		t.Fatalf("首项应为 function_call，得到 %v", items[0])
	}
	if item["call_id"] != "call_1" || item["name"] != "get_weather" {
		t.Fatalf("function_call 字段未透传: %v", item)
	}
	if out["status"] != "completed" {
		t.Fatalf("状态应为 completed，得到 %v", out["status"])
	}
}

// 2) 纯文本回复：output 里是一条 message，content 里带 output_text。
func TestResponseFromChatText(t *testing.T) {
	cc := chatResultFromJSON(t, `{"choices":[{"message":{"role":"assistant","content":"你好"}}],
		"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	out := responseFromChat(cc)
	items := outputItems(t, out)
	if len(items) != 1 {
		t.Fatalf("文本回复应只有 1 项，得到 %d 项", len(items))
	}
	item := items[0].(map[string]any)
	if item["type"] != "message" || item["role"] != "assistant" {
		t.Fatalf("首项应为 assistant message，得到 %v", item)
	}
	parts, ok := item["content"].([]any)
	if !ok || len(parts) == 0 {
		t.Fatalf("message.content 结构异常: %v", item["content"])
	}
	part := parts[0].(map[string]any)
	if part["text"] != "你好" {
		t.Fatalf("output_text 内容不对: %v", part["text"])
	}
}

// 3) 空回复（无文本也无工具调用）仍然给出一条空 message，保证 output 非空可解析。
func TestResponseFromChatEmptyStillHasMessage(t *testing.T) {
	cc := chatResultFromJSON(t, `{"choices":[{"message":{"role":"assistant","content":""}}]}`)
	out := responseFromChat(cc)
	if len(outputItems(t, out)) != 1 {
		t.Fatalf("空回复应保留 1 条 message，output=%v", out["output"])
	}
}

// 4) 请求侧翻译：instructions → system、input 字符串 → user、max_output_tokens → max_tokens。
func TestResponsesToChatBasic(t *testing.T) {
	raw := []byte(`{"model":"freetoken-auto","instructions":"你是助手","input":"说句话","max_output_tokens":64}`)
	out, err := responsesToChat(raw)
	if err != nil {
		t.Fatalf("responsesToChat 失败: %v", err)
	}
	var chat ChatRequest
	if err := json.Unmarshal(out, &chat); err != nil {
		t.Fatalf("翻译结果不是合法 chat 请求: %v (%s)", err, out)
	}
	if len(chat.Messages) < 2 {
		t.Fatalf("应翻译出 system + user 两条消息，得到 %d 条: %s", len(chat.Messages), out)
	}
	if chat.Messages[0].Role != "system" {
		t.Fatalf("首条应为 system，得到 %q", chat.Messages[0].Role)
	}
	last := chat.Messages[len(chat.Messages)-1]
	if last.Role != "user" {
		t.Fatalf("末条应为 user，得到 %q", last.Role)
	}
	if chat.MaxTokens != 64 {
		t.Fatalf("max_output_tokens 未映射到 max_tokens: %d", chat.MaxTokens)
	}
}
