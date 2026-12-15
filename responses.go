package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// wireKind 客户端面使用的协议。Codex / OpenAI 新版 SDK 只发 Responses API
// （POST /v1/responses），而上游聚合站几乎只有 Chat Completions。
// 网关两头都要能接：说是「OpenAI 兼容」，客户端就会按 OpenAI 当前的协议来调。
type wireKind int

const (
	wireChat wireKind = iota
	wireResponses
)

// handleResponses 接 Responses API：翻译成 chat 请求走同一套路由/故障切换，
// 再把上游的 chat 响应翻译回 Responses 格式（流式逐帧翻译）。
func (s *Server) handleResponses(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErrJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// 与 /v1/chat/completions 完全一致：本机免口令，远程必须带 auth_token
	if !isLoopback(r) && !s.authorized(r) {
		s.router.countClient(false)
		log.Printf("[responses] 401 来源=%s 带了 Authorization=%v（口令不匹配）", r.RemoteAddr, r.Header.Get("Authorization") != "")
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key：请从本程序「概览 → 客户端入口」复制密钥，或在设置里关闭鉴权")
		return
	}
	s.router.maybeReload()

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		s.router.countClient(false)
		writeErrJSON(w, http.StatusBadRequest, "read body failed")
		return
	}
	if int64(len(raw)) > maxBodyBytes {
		s.router.countClient(false)
		writeErrJSON(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	body := bytes.TrimSpace(raw)
	if len(body) == 0 || body[0] != '{' {
		s.router.countClient(false)
		writeErrJSON(w, http.StatusBadRequest, "request body must be a JSON object")
		return
	}

	chatBody, err := responsesToChat(body)
	if err != nil {
		s.router.countClient(false)
		writeErrJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	var chatReq ChatRequest
	if err := json.Unmarshal(chatBody, &chatReq); err != nil {
		s.router.countClient(false)
		writeErrJSON(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	s.dispatchChat(w, r, chatBody, &chatReq, wireResponses)
}

// ---------- Responses 请求 → Chat Completions 请求 ----------

func responsesToChat(body []byte) ([]byte, error) {
	var req struct {
		Model             string            `json:"model"`
		Instructions      string            `json:"instructions"`
		Input             json.RawMessage   `json:"input"`
		Stream            bool              `json:"stream"`
		MaxOutputTokens   int               `json:"max_output_tokens"`
		Temperature       *float64          `json:"temperature"`
		TopP              *float64          `json:"top_p"`
		ParallelToolCalls *bool             `json:"parallel_tool_calls"`
		Tools             []json.RawMessage `json:"tools"`
		ToolChoice        json.RawMessage   `json:"tool_choice"`
		Text              json.RawMessage   `json:"text"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("invalid json: %v", err)
	}
	msgs, err := responsesInputToMessages(req.Input)
	if err != nil {
		return nil, err
	}
	// instructions 是 responses 协议里的 system prompt，chat 里必须变成第一条 system 消息
	if s := strings.TrimSpace(req.Instructions); s != "" {
		msgs = append([]map[string]any{{"role": "system", "content": s}}, msgs...)
	}
	if len(msgs) == 0 {
		return nil, fmt.Errorf("input is empty: send a string or a list of message items in `input`")
	}

	out := map[string]any{"model": req.Model, "messages": msgs}
	if req.Stream {
		out["stream"] = true
	}
	if req.MaxOutputTokens > 0 {
		out["max_tokens"] = req.MaxOutputTokens
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if req.ParallelToolCalls != nil {
		out["parallel_tool_calls"] = *req.ParallelToolCalls
	}
	if tools := responsesToolsToChat(req.Tools); len(tools) > 0 {
		out["tools"] = tools
		if tc := responsesToolChoiceToChat(req.ToolChoice); tc != nil {
			out["tool_choice"] = tc
		}
	}
	if rf := responsesTextToResponseFormat(req.Text); rf != nil {
		out["response_format"] = rf
	}
	return json.Marshal(out)
}

// responsesInputToMessages 把 responses 的 input（字符串或 item 列表）翻成 chat 的 messages。
// 除了普通消息，item 列表里还混着上一轮的工具调用与工具结果：
//
//	function_call        → assistant.tool_calls（连续的几条必须合并成一条 assistant）
//	function_call_output → role=tool
//	reasoning/item_reference → chat 协议没有对应物，丢掉（不影响对话内容）
func responsesInputToMessages(raw json.RawMessage) ([]map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return []map[string]any{{"role": "user", "content": s}}, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, fmt.Errorf("input must be a string or a list of items")
	}
	var msgs []map[string]any
	var pendingCalls []map[string]any
	flush := func() {
		if len(pendingCalls) == 0 {
			return
		}
		msgs = append(msgs, map[string]any{"role": "assistant", "content": nil, "tool_calls": pendingCalls})
		pendingCalls = nil
	}
	for _, it := range items {
		var item struct {
			Type      string          `json:"type"`
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			Name      string          `json:"name"`
			Arguments string          `json:"arguments"`
			CallID    string          `json:"call_id"`
			Output    json.RawMessage `json:"output"`
		}
		if err := json.Unmarshal(it, &item); err != nil {
			continue
		}
		switch item.Type {
		case "", "message":
			flush()
			role := item.Role
			switch role {
			case "assistant", "user":
			case "system", "developer":
				role = "system"
			default:
				role = "user"
			}
			msgs = append(msgs, map[string]any{"role": role, "content": responsesContentToChat(item.Content)})
		case "function_call":
			id := item.CallID
			if id == "" {
				id = "call_" + newID()
			}
			args := item.Arguments
			if args == "" {
				args = "{}"
			}
			pendingCalls = append(pendingCalls, map[string]any{
				"id": id, "type": "function",
				"function": map[string]any{"name": item.Name, "arguments": args},
			})
		case "function_call_output":
			flush()
			msgs = append(msgs, map[string]any{
				"role": "tool", "tool_call_id": item.CallID,
				"content": responsesContentToText(item.Output),
			})
		default:
			// reasoning / item_reference / web_search_call 等：chat 上游没有对应字段
			flush()
		}
	}
	flush()
	return msgs, nil
}

// responsesContentToChat 把 content（字符串或 parts 数组）翻成 chat 的 content。
// 纯文本一律压成单个字符串：绝大多数免费上游只吃字符串，parts 数组会 400。
func responsesContentToChat(raw json.RawMessage) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s
	}
	var parts []struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		ImageURL json.RawMessage `json:"image_url"`
	}
	if err := json.Unmarshal(trimmed, &parts); err != nil {
		return ""
	}
	var texts []string
	var chatParts []map[string]any
	for _, p := range parts {
		switch p.Type {
		case "input_image", "image_url", "image":
			if url := imageURLOf(p.ImageURL); url != "" {
				chatParts = append(chatParts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}})
			}
		default:
			if p.Text != "" {
				texts = append(texts, p.Text)
				chatParts = append(chatParts, map[string]any{"type": "text", "text": p.Text})
			}
		}
	}
	if len(chatParts) == 0 {
		return ""
	}
	if len(chatParts) == len(texts) {
		return strings.Join(texts, "\n")
	}
	return chatParts
}

// responsesContentToText 只要文本（工具输出用）
func responsesContentToText(raw json.RawMessage) string {
	v := responsesContentToChat(raw)
	switch t := v.(type) {
	case string:
		return t
	case []map[string]any:
		var b strings.Builder
		for _, p := range t {
			if s, ok := p["text"].(string); ok {
				b.WriteString(s)
			}
		}
		return b.String()
	}
	return ""
}

// imageURLOf responses 的 image_url 既可以是字符串，也可以是 {url:...} 对象
func imageURLOf(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s
	}
	var o struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(trimmed, &o); err == nil {
		return o.URL
	}
	return ""
}

// responsesToolsToChat 把 responses 的工具定义翻成 chat 形状。
// responses 是扁平结构 {type:"function",name,parameters}，chat 要 {type:"function",function:{...}}。
// 非 function 类工具（local_shell / web_search / custom）上游不认，直接丢掉。
func responsesToolsToChat(raws []json.RawMessage) []map[string]any {
	var out []map[string]any
	for _, raw := range raws {
		var t struct {
			Type        string          `json:"type"`
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
			Function    *struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			} `json:"function"`
		}
		if err := json.Unmarshal(raw, &t); err != nil {
			continue
		}
		if t.Function != nil {
			out = append(out, map[string]any{"type": "function", "function": t.Function})
			continue
		}
		if t.Type != "" && t.Type != "function" {
			continue
		}
		if strings.TrimSpace(t.Name) == "" {
			continue
		}
		fn := map[string]any{"name": t.Name}
		if t.Description != "" {
			fn["description"] = t.Description
		}
		if len(t.Parameters) > 0 && string(bytes.TrimSpace(t.Parameters)) != "null" {
			fn["parameters"] = json.RawMessage(t.Parameters)
		} else {
			fn["parameters"] = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, map[string]any{"type": "function", "function": fn})
	}
	return out
}

func responsesToolChoiceToChat(raw json.RawMessage) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		switch s {
		case "auto", "none", "required":
			return s
		}
		return nil
	}
	var o struct {
		Name     string `json:"name"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(trimmed, &o); err != nil {
		return nil
	}
	name := o.Name
	if o.Function != nil && o.Function.Name != "" {
		name = o.Function.Name
	}
	if name == "" {
		return nil
	}
	return map[string]any{"type": "function", "function": map[string]any{"name": name}}
}

// responsesTextToResponseFormat text.format → response_format（结构化输出）
func responsesTextToResponseFormat(raw json.RawMessage) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var t struct {
		Format json.RawMessage `json:"format"`
	}
	if err := json.Unmarshal(trimmed, &t); err != nil || len(t.Format) == 0 {
		return nil
	}
	var f struct {
		Type        string          `json:"type"`
		Name        string          `json:"name"`
		Schema      json.RawMessage `json:"schema"`
		Strict      *bool           `json:"strict"`
		Description string          `json:"description"`
	}
	if err := json.Unmarshal(t.Format, &f); err != nil {
		return nil
	}
	switch f.Type {
	case "json_object":
		return map[string]any{"type": "json_object"}
	case "json_schema":
		js := map[string]any{}
		if f.Name != "" {
			js["name"] = f.Name
		}
		if len(f.Schema) > 0 {
			js["schema"] = json.RawMessage(f.Schema)
		}
		if f.Strict != nil {
			js["strict"] = *f.Strict
		}
		return map[string]any{"type": "json_schema", "json_schema": js}
	}
	return nil
}

// ---------- Chat Completions → Responses 响应 ----------

func newID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func responsesUsage(in, out int) map[string]any {
	return map[string]any{
		"input_tokens":          in,
		"input_tokens_details":  map[string]any{"cached_tokens": 0},
		"output_tokens":         out,
		"output_tokens_details": map[string]any{"reasoning_tokens": 0},
		"total_tokens":          in + out,
	}
}

// responsesEnvelope ChatGPT 之外的 responses 对象外壳。Codex 这类客户端会读
// id / status / output / usage，缺字段有些版本会直接反序列化失败，所以该有的都写上。
func responsesEnvelope(id string, createdAt int64, status, model string, output []any, usage any) map[string]any {
	if output == nil {
		output = []any{}
	}
	if model == "" {
		model = GatewayModelID
	}
	return map[string]any{
		"id":                   id,
		"object":               "response",
		"created_at":           createdAt,
		"status":               status,
		"model":                model,
		"output":               output,
		"usage":                usage,
		"error":                nil,
		"incomplete_details":   nil,
		"instructions":         nil,
		"max_output_tokens":    nil,
		"metadata":             map[string]any{},
		"parallel_tool_calls":  true,
		"previous_response_id": nil,
		"reasoning":            map[string]any{"effort": nil, "summary": nil},
		"store":                false,
		"temperature":          nil,
		"text":                 map[string]any{"format": map[string]any{"type": "text"}},
		"tool_choice":          "auto",
		"tools":                []any{},
		"top_p":                nil,
		"truncation":           "disabled",
		"user":                 nil,
	}
}

func messageItem(id, text string) map[string]any {
	return map[string]any{
		"type": "message", "id": id, "status": "completed", "role": "assistant",
		"content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}},
	}
}

func toolCallItem(id, callID, name, args string) map[string]any {
	return map[string]any{
		"type": "function_call", "id": id, "call_id": callID,
		"name": name, "arguments": args, "status": "completed",
	}
}

// chatContentText chat 的 content 可能是字符串，也可能是 parts 数组
func chatContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Text)
		}
		return b.String()
	}
	return ""
}

type chatResult struct {
	ID      string `json:"id"`
	Created int64  `json:"created"`
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content   json.RawMessage `json:"content"`
			Refusal   string          `json:"refusal"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

// responseFromChat 把一条 chat completion 整包翻成 responses 对象
func responseFromChat(cc *chatResult) map[string]any {
	var output []any
	inTok, outTok := 0, 0
	if cc.Usage != nil {
		inTok, outTok = cc.Usage.PromptTokens, cc.Usage.CompletionTokens
	}
	if len(cc.Choices) > 0 {
		msg := cc.Choices[0].Message
		text := chatContentText(msg.Content)
		if text == "" && msg.Refusal != "" {
			text = msg.Refusal
		}
		if text != "" || len(msg.ToolCalls) == 0 {
			output = append(output, messageItem("msg_"+newID(), text))
		}
		for _, tc := range msg.ToolCalls {
			callID := tc.ID
			if callID == "" {
				callID = "call_" + newID()
			}
			args := tc.Function.Arguments
			if args == "" {
				args = "{}"
			}
			output = append(output, toolCallItem("fc_"+newID(), callID, tc.Function.Name, args))
		}
	}
	return responsesEnvelope("resp_"+newID(), time.Now().Unix(), "completed", cc.Model,
		output, responsesUsage(inTok, outTok))
}

// relayResponsesNonStream 非流式：整包读完翻译，确认不是错误体才提交
func relayResponsesNonStream(w http.ResponseWriter, resp *http.Response, started time.Time) relayResult {
	var res relayResult
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	res.ttfbMs = float64(time.Since(started).Milliseconds())
	if err != nil {
		res.errMsg = "read upstream body: " + err.Error()
		return res
	}
	if msg := jsonErrorMsg(body); msg != "" {
		res.errMsg = msg
		return res
	}
	var cc chatResult
	if err := json.Unmarshal(body, &cc); err != nil {
		res.errMsg = "upstream returned a non-chat body: " + err.Error()
		return res
	}
	payload, err := json.Marshal(responseFromChat(&cc))
	if err != nil {
		res.errMsg = "encode response: " + err.Error()
		return res
	}
	if cc.Usage != nil {
		res.tokens = cc.Usage.CompletionTokens
	}
	elapsed := time.Since(started).Seconds()
	if res.tokens > 0 && elapsed > 0 {
		res.tps = float64(res.tokens) / elapsed
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
	res.committed = true
	return res
}

// chatStreamChunk chat SSE 单帧里 Responses 翻译需要的字段
type chatStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content   json.RawMessage `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// relayResponsesStream 把上游 chat SSE 逐帧翻译成 Responses 事件流：
// response.created → output_item.added → output_text.delta … → output_item.done → response.completed
// 与 relayStream 一样：拿到真实内容前先缓冲，错误帧仍可换渠道。
func relayResponsesStream(w http.ResponseWriter, resp *http.Response, started time.Time) relayResult {
	var res relayResult
	reader := bufio.NewReaderSize(resp.Body, 64<<10)

	var pending bytes.Buffer
	committed := false
	sawFrame := false
	dataFrames := 0
	chars := 0
	contentAt := time.Time{}
	usageIn, usageOut := 0, 0

	responseID := "resp_" + newID()
	createdAt := time.Now().Unix()
	seq := 0
	nextIndex := 0

	var msgID string
	var msgText strings.Builder
	msgIndex := 0
	msgOpen, msgDone := false, false

	type toolState struct {
		id     string
		callID string
		name   string
		index  int
		upIdx  int
		args   strings.Builder
		done   bool
	}
	var tools []*toolState

	write := func(event string, payload map[string]any) {
		seq++
		payload["type"] = event
		payload["sequence_number"] = seq
		data, err := json.Marshal(payload)
		if err != nil {
			return
		}
		var b bytes.Buffer
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", event, data)
		if committed {
			_, _ = w.Write(b.Bytes())
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			return
		}
		pending.Write(b.Bytes())
	}

	commit := func() {
		if committed {
			return
		}
		committed = true
		h := w.Header()
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pending.Bytes())
		pending.Reset()
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}

	openMsg := func() {
		if msgOpen {
			return
		}
		msgOpen = true
		msgID = "msg_" + newID()
		msgIndex = nextIndex
		nextIndex++
		write("response.output_item.added", map[string]any{
			"output_index": msgIndex,
			"item":         map[string]any{"type": "message", "id": msgID, "status": "in_progress", "role": "assistant", "content": []any{}},
		})
		write("response.content_part.added", map[string]any{
			"item_id": msgID, "output_index": msgIndex, "content_index": 0,
			"part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
		})
	}

	closeMsg := func() {
		if !msgOpen || msgDone {
			return
		}
		msgDone = true
		text := msgText.String()
		write("response.output_text.done", map[string]any{
			"item_id": msgID, "output_index": msgIndex, "content_index": 0,
			"text": text, "logprobs": []any{},
		})
		write("response.content_part.done", map[string]any{
			"item_id": msgID, "output_index": msgIndex, "content_index": 0,
			"part": map[string]any{"type": "output_text", "text": text, "annotations": []any{}},
		})
		write("response.output_item.done", map[string]any{
			"output_index": msgIndex, "item": messageItem(msgID, text),
		})
	}

	getTool := func(upIdx int, callID, name string) *toolState {
		for _, t := range tools {
			if t.upIdx == upIdx {
				if t.callID == "" && callID != "" {
					t.callID = callID
				}
				if t.name == "" && name != "" {
					t.name = name
				}
				return t
			}
		}
		closeMsg()
		t := &toolState{id: "fc_" + newID(), callID: callID, name: name, index: nextIndex, upIdx: upIdx}
		nextIndex++
		tools = append(tools, t)
		write("response.output_item.added", map[string]any{
			"output_index": t.index,
			"item":         map[string]any{"type": "function_call", "id": t.id, "call_id": t.callID, "name": t.name, "arguments": "", "status": "in_progress"},
		})
		return t
	}

	closeTools := func() {
		for _, t := range tools {
			if t.done {
				continue
			}
			t.done = true
			callID := t.callID
			if callID == "" {
				callID = "call_" + newID()
			}
			args := t.args.String()
			if args == "" {
				args = "{}"
			}
			write("response.function_call_arguments.done", map[string]any{
				"item_id": t.id, "output_index": t.index, "name": t.name, "arguments": args,
			})
			write("response.output_item.done", map[string]any{
				"output_index": t.index, "item": toolCallItem(t.id, callID, t.name, args),
			})
		}
	}

	// handleChunk 处理一帧；返回非空表示上游报错
	handleChunk := func(data []byte) string {
		var chunk chatStreamChunk
		if err := json.Unmarshal(data, &chunk); err != nil {
			return ""
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return chunk.Error.Message
		}
		if chunk.Usage != nil {
			if chunk.Usage.PromptTokens > 0 {
				usageIn = chunk.Usage.PromptTokens
			}
			if chunk.Usage.CompletionTokens > 0 {
				usageOut = chunk.Usage.CompletionTokens
			}
		}
		for _, c := range chunk.Choices {
			if s := chatContentText(c.Delta.Content); s != "" {
				openMsg()
				msgText.WriteString(s)
				chars += utf8.RuneCountInString(s)
				if contentAt.IsZero() {
					contentAt = time.Now()
				}
				write("response.output_text.delta", map[string]any{
					"item_id": msgID, "output_index": msgIndex, "content_index": 0,
					"delta": s, "logprobs": []any{},
				})
			}
			for _, tc := range c.Delta.ToolCalls {
				t := getTool(tc.Index, tc.ID, tc.Function.Name)
				if a := tc.Function.Arguments; a != "" {
					t.args.WriteString(a)
					write("response.function_call_arguments.delta", map[string]any{
						"item_id": t.id, "output_index": t.index, "delta": a,
					})
				}
			}
		}
		return ""
	}

	write("response.created", map[string]any{
		"response": responsesEnvelope(responseID, createdAt, "in_progress", GatewayModelID, nil, nil),
	})

	failCommitted := func(msg string) {
		write("response.failed", map[string]any{
			"response": map[string]any{"id": responseID, "object": "response", "status": "failed",
				"error": map[string]any{"code": "upstream_error", "message": msg}},
		})
	}

	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			// 上游对 stream 请求回普通 JSON（如 {"error":...}）：不能当 SSE 翻译
			if !committed && !sawFrame && len(trimmed) > 0 && trimmed[0] == '{' {
				rest, _ := io.ReadAll(io.LimitReader(reader, maxBodyBytes))
				full := append(append([]byte{}, line...), rest...)
				if msg := jsonErrorMsg(full); msg != "" {
					res.errMsg = msg
				} else {
					res.errMsg = "上游返回了非 SSE 响应"
				}
				return res
			}
			sawFrame = true
			isData := bytes.HasPrefix(trimmed, []byte("data:"))
			data := []byte(nil)
			if isData {
				data = bytes.TrimSpace(trimmed[len("data:"):])
			}
			isDone := isData && bytes.Equal(data, []byte("[DONE]"))
			if isData && !isDone {
				dataFrames++
				if msg := handleChunk(data); msg != "" {
					if !committed {
						res.errMsg = msg
						return res
					}
					failCommitted(msg)
					res.errMsg = msg
					res.brokeStream = true
					return res
				}
			}
			// 与 relayStream 同口径：拿到内容或连续 3 帧后才提交，错误帧还能换渠道
			if !committed && (chars > 0 || len(tools) > 0 || dataFrames >= 3) {
				commit()
			}
		}
		if err != nil {
			if committed && err != io.EOF {
				msg := "upstream stream ended unexpectedly"
				failCommitted(msg)
				res.errMsg = msg
				res.brokeStream = true
				return res
			}
			break
		}
	}

	if !committed {
		if res.errMsg == "" {
			res.errMsg = "上游未返回任何内容"
		}
		return res
	}

	closeMsg()
	closeTools()

	tokens := usageOut
	if tokens == 0 && chars > 0 {
		// 上游不给 usage 时按字符估算（v1.5.9 修）：原来按 chars/3 算，对中文（1 字≈1 token）
		// 和英文都严重低报，统计页的 tps 与 token 数因此偏小。改成 0.7 tokens/字符。
		tokens = int(math.Round(float64(chars) * 0.7))
	}
	type indexed struct {
		idx  int
		item map[string]any
	}
	var items []indexed
	if msgOpen {
		items = append(items, indexed{msgIndex, messageItem(msgID, msgText.String())})
	}
	for _, t := range tools {
		callID := t.callID
		if callID == "" {
			callID = "call_" + newID()
		}
		args := t.args.String()
		if args == "" {
			args = "{}"
		}
		items = append(items, indexed{t.index, toolCallItem(t.id, callID, t.name, args)})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].idx < items[j].idx })
	var output []any
	for _, it := range items {
		output = append(output, it.item)
	}
	write("response.completed", map[string]any{
		"response": responsesEnvelope(responseID, createdAt, "completed", GatewayModelID, output, responsesUsage(usageIn, tokens)),
	})

	res.committed = true
	res.tokens = tokens
	elapsed := time.Since(started).Seconds()
	if tokens > 0 && elapsed > 0 {
		res.tps = float64(tokens) / elapsed
	}
	if !contentAt.IsZero() {
		res.ttftMs = float64(contentAt.Sub(started).Milliseconds())
	} else {
		res.ttftMs = float64(time.Since(started).Milliseconds())
	}
	return res
}
