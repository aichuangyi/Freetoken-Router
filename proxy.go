package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const maxBodyBytes = 32 << 20

// upstreamClient 单例，复用连接；超时由每次请求的 context 控制
var upstreamClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
	},
}

// Server 持有 router，负责 HTTP 层
type Server struct {
	router *Router
}

// ---------- 路由入口 ----------

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErrJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.authorized(r) {
		s.router.countClient(false)
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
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

	// 必须是 JSON 对象：null/数组/空串一律拒绝，避免 map 为 nil 时 panic
	body := bytes.TrimSpace(raw)
	if len(body) == 0 || body[0] != '{' {
		s.router.countClient(false)
		writeErrJSON(w, http.StatusBadRequest, "request body must be a JSON object")
		return
	}

	var chatReq ChatRequest
	if err := json.Unmarshal(body, &chatReq); err != nil {
		s.router.countClient(false)
		writeErrJSON(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	chatReq.Model = strings.TrimSpace(chatReq.Model)
	switch chatReq.Model {
	case "", "auto", "default", GatewayModelID:
		// freetoken-auto / 空模型名 / auto 都走设置里的默认路由模式
		chatReq.Model = s.router.Config().RouteMode
		if chatReq.Model == "" {
			chatReq.Model = "auto-smart"
		}
	}

	isAlias := strings.HasPrefix(chatReq.Model, "auto-")
	var cands []Candidate
	if isAlias {
		cands = s.router.selectModel(chatReq.Model, &chatReq)
	} else {
		cands = s.router.directCandidates(chatReq.Model, &chatReq)
	}
	if len(cands) == 0 {
		// 一个候选都没有，得说清是哪一种：
		//   1. 这次请求比所有候选的窗口都大 —— 客户端该截短对话，回 400 并报出差距；
		//   2. 没启用任何服务商 —— 该去模型页配置；
		//   3. 都冷却/额度用尽 —— 等一会儿或者等额度重置。
		// 三种处置完全不同，混成一句 503 只会让人乱猜。
		if need := chatReq.NeedTokens(); need > 0 {
			if maxCtx := s.router.MaxContext(); maxCtx > 0 && need > maxCtx {
				s.router.countClient(false)
				writeErrJSON(w, http.StatusBadRequest, fmt.Sprintf(
					"request too large: about %d tokens (conversation + max_tokens), but the largest available model takes %d. Shorten the conversation, lower max_tokens, or add a provider with a bigger context window",
					need, maxCtx))
				return
			}
		}
		if isAlias {
			// 区分「一个服务商都没启用」和「都进入冷却/配额用尽」，否则首启动的提示会误导
			enabled := 0
			if cfg := s.router.Config(); cfg != nil {
				for _, ch := range cfg.Channels {
					if ch.Enabled {
						enabled++
					}
				}
			}
			if enabled == 0 {
				s.router.countClient(false)
				writeErrJSON(w, http.StatusServiceUnavailable, "no provider enabled yet: open the Models page, fill in an API key and add at least one model")
			} else {
				s.router.countClient(false)
				writeErrJSON(w, http.StatusServiceUnavailable, "no available channel/model (all in cooldown or quota exhausted)")
			}
		} else {
			s.router.countClient(false)
			writeErrJSON(w, http.StatusNotFound, fmt.Sprintf("model %q is not available", chatReq.Model))
		}
		return
	}

	s.serveWithFailover(w, r, body, &chatReq, cands)
}

// serveWithFailover 依次尝试候选；只有在上游响应未提交给客户端时才允许换下一个
func (s *Server) serveWithFailover(w http.ResponseWriter, r *http.Request, body []byte, chatReq *ChatRequest, cands []Candidate) {
	attempts := 0
	lastErr := ""

	for _, cand := range cands {
		// 每个服务商只有一把 key：这层循环只为处理 ${ENV} 占位符没配好的情况（视为失效后自然退出）
		for attempts < maxAttempts {
			now := time.Now().UnixMilli()
			key, keyID, ok := s.router.pickKey(cand.Channel, cand.Model, now)
			if !ok {
				break // 该渠道没有可用 key，换下一个候选
			}
			cand.APIKey = expandEnv(key)
			if cand.APIKey == "" {
				// 占位符对应的环境变量没配：这把 key 视为失效，避免反复选中它
				s.router.quota.DisableKey(keyID)
				continue
			}
			attempts++
			cand.KeyID = keyID

			payload := shapePayload(body, cand)

			ctx := r.Context()
			var cancel context.CancelFunc
			if chatReq.Stream {
				ctx, cancel = context.WithTimeout(ctx, 20*time.Minute)
			} else {
				ctx, cancel = context.WithTimeout(ctx, 10*time.Minute)
			}

			started := time.Now()
			resp, err := callUpstream(ctx, cand, payload)
			if err != nil {
				cancel()
				lastErr = err.Error()
				s.router.reportFailure(cand.Key)
				log.Printf("[route] %s 连接失败: %v", cand.Key, err)
				break
			}

			status := resp.StatusCode
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				snippet := drainClose(resp.Body)
				cancel()
				s.router.quota.DisableKey(cand.KeyID)
				s.router.reportFailure(cand.Key)
				lastErr = fmt.Sprintf("upstream %d: %s", status, snippet)
				log.Printf("[route] %s 返回 %d，禁用该 key", cand.Key, status)
				if s.router.anyKeyAvailable(cand.Channel, cand.Model, time.Now().UnixMilli()) {
					continue
				}
				break
			}
			if retryableStatus(status) {
				snippet := drainClose(resp.Body)
				cancel()
				if status == http.StatusTooManyRequests {
					s.router.quota.CoolKey(cand.KeyID, 20*time.Second)
				}
				s.router.reportFailure(cand.Key)
				lastErr = fmt.Sprintf("upstream %d: %s", status, snippet)
				// 429 是 key 级限流：同渠道还有其它 key 就先换 key，用尽才换候选
				if status == http.StatusTooManyRequests && attempts < maxAttempts &&
					s.router.anyKeyAvailable(cand.Channel, cand.Model, time.Now().UnixMilli()) {
					log.Printf("[route] %s 返回 %d，同渠道换 key 重试", cand.Key, status)
					continue
				}
				log.Printf("[route] %s 返回 %d，尝试下一个候选", cand.Key, status)
				break // 5xx 视为渠道/模型故障，换候选；key 级问题已在上面的分支处理
			}
			if status != http.StatusOK {
				body := drainClose(resp.Body)
				cancel()
				// 「太长装不下」不是模型故障：不记失败（否则健康模型会被打进冷却），
				// 只把这次请求的大小记成该模型的窗口上限 —— 下次同类请求在路由阶段就被过滤掉。
				if isContextOverflow(status, body) {
					need := chatReq.NeedTokens()
					lastErr = fmt.Sprintf("upstream %d: context too long for %s", status, cand.Key)
					log.Printf("[route] %s 装不下本次请求（约 %d tokens），记为该模型上限后换候选: %s", cand.Key, need, body)
					s.router.LearnContextLimit(cand.Channel.Name, cand.Model, need)
					break
				}
				// 参数不兼容型 4xx（unsupported parameter / extra fields / tools 不支持…）
				// 多半是选错了渠道：换下一个候选往往就能成功；纯请求非法才原样回传
				if isParamMismatch(status, body) {
					lastErr = fmt.Sprintf("upstream %d: %s", status, body)
					log.Printf("[route] %s 返回 %d 且疑似参数不兼容，换下一个候选: %s", cand.Key, status, body)
					break
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				// 终态失败已原样回传给客户端：按「客户端请求」口径记一次失败，
				// 否则 Daily.Fail/Totals.Fail 会比实际客户端失败数偏低
				s.router.countClient(false)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
				return
			}

			w.Header().Set("X-FreeToken-Route", cand.Key)
			var rr relayResult
			if chatReq.Stream {
				rr = relayStream(w, resp, started)
			} else {
				rr = relayNonStream(w, resp, started)
			}
			_ = resp.Body.Close()

			if rr.errMsg != "" && !rr.committed {
				// 上游 200 但报文里是 error，客户端一个字节都还没收到，可以换渠道
				cancel()
				s.router.reportFailure(cand.Key)
				lastErr = "upstream error: " + rr.errMsg
				log.Printf("[route] %s 响应体报错: %s", cand.Key, rr.errMsg)
				break
			}

			cancel()
			if !rr.committed {
				s.router.countClient(false)
				writeErrJSON(w, http.StatusBadGateway, "empty upstream response")
				return
			}
			s.router.reportSuccess(cand.Key, chatReq.Stream, rr.ttftMs, rr.ttfbMs, rr.tps, rr.tokens)
			if rr.tokens > 0 {
				s.router.quota.AddTokens(cand.Channel, cand.Model, cand.KeyID, rr.tokens)
			}
			s.router.countClient(true)
			return
		}
	}

	msg := "all candidate channels failed"
	if lastErr != "" {
		msg += ": " + lastErr
	}
	s.router.countClient(false)
	writeErrJSON(w, http.StatusServiceUnavailable, msg)
}

// ---------- 上游调用与回传 ----------

func callUpstream(ctx context.Context, cand Candidate, payload []byte) (*http.Response, error) {
	url := strings.TrimRight(cand.Channel.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cand.APIKey)
	req.Header.Set("Accept", "text/event-stream, application/json")
	return upstreamClient.Do(req)
}

// withModel 替换请求体里的 model 字段，其余字段原样保留
func withModel(body []byte, model string) []byte {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return body
	}
	target, err := json.Marshal(model)
	if err != nil {
		return body
	}
	fields["model"] = target
	out, err := json.Marshal(fields)
	if err != nil {
		return body
	}
	return out
}

type relayResult struct {
	ttftMs    float64
	ttfbMs    float64
	tps       float64
	tokens    int
	errMsg    string // 响应体里的上游错误
	committed bool   // 是否已向客户端写过 header
}

type sseChunk struct {
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Choices []struct {
		Delta struct {
			Content json.RawMessage `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *struct {
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// relayStream 转发 SSE。首帧先验证，确认不是错误帧才提交 header，从而支持换渠道重试
func relayStream(w http.ResponseWriter, resp *http.Response, started time.Time) relayResult {
	var res relayResult
	reader := bufio.NewReaderSize(resp.Body, 64<<10)

	sawFirst := false
	var buf [][]byte
	chars := 0
	contentAt := time.Time{}
	usageTokens := 0
	gotContent := false
	dataFrames := 0

	inspect := func(data []byte) string {
		var chunk sseChunk
		if err := json.Unmarshal(data, &chunk); err != nil {
			return ""
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return chunk.Error.Message
		}
		if chunk.Usage != nil && chunk.Usage.CompletionTokens > 0 {
			usageTokens = chunk.Usage.CompletionTokens
		}
		for _, c := range chunk.Choices {
			if len(c.Delta.Content) == 0 {
				continue
			}
			var s string
			if json.Unmarshal(c.Delta.Content, &s) == nil && s != "" {
				gotContent = true
				chars += utf8.RuneCountInString(s)
				if contentAt.IsZero() {
					contentAt = time.Now()
				}
			}
		}
		return ""
	}

	commit := func() {
		if res.committed {
			return
		}
		res.committed = true
		h := w.Header()
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		for _, l := range buf {
			_, _ = w.Write(l)
		}
		buf = nil
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}

	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			isData := bytes.HasPrefix(trimmed, []byte("data:"))
			data := []byte(nil)
			if isData {
				data = bytes.TrimSpace(trimmed[len("data:"):])
			}
			isDone := isData && bytes.Equal(data, []byte("[DONE]"))

			if !res.committed {
				buf = append(buf, line)
				// 上游对 stream 请求返回普通 JSON（如 {"error":...}）时不能当 SSE 透传
				if !sawFirst && len(trimmed) > 0 && trimmed[0] == '{' {
					sawFirst = true
					rest, _ := io.ReadAll(io.LimitReader(reader, maxBodyBytes))
					full := append(append([]byte{}, line...), rest...)
					if msg := jsonErrorMsg(full); msg != "" {
						res.errMsg = msg
					} else {
						res.errMsg = "上游返回了非 SSE 响应"
					}
					res.tokens = usageTokens
					return res
				}
				sawFirst = true
				if isData && !isDone {
					if msg := inspect(data); msg != "" {
						res.errMsg = msg
						res.tokens = usageTokens
						return res
					}
					dataFrames++
				}
				// 只有拿到"带内容"的帧才提交 header：主流上游首帧只有 role，
				// 提前提交会让真正的错误帧无法换渠道。连续 3 帧无内容则兜底提交。
				if gotContent || dataFrames >= 3 {
					commit()
				}
			} else {
				if isData && !isDone {
					_ = inspect(data)
				}
				_, _ = w.Write(line)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}
		}
		if err != nil {
			break
		}
	}
	if !res.committed {
		// 走到这里说明上游一条有效内容都没给（普通 JSON 错误或空响应体），换候选重试
		if res.errMsg == "" {
			res.errMsg = "上游未返回任何内容"
		}
		return res
	}

	res.tokens = usageTokens
	if res.tokens == 0 && chars > 0 {
		res.tokens = int(math.Round(float64(chars) / 3.0))
	}
	elapsed := time.Since(started).Seconds()
	if res.tokens > 0 && elapsed > 0 {
		res.tps = float64(res.tokens) / elapsed
	}
	if !contentAt.IsZero() {
		res.ttftMs = float64(contentAt.Sub(started).Milliseconds())
	} else {
		res.ttftMs = float64(time.Since(started).Milliseconds())
	}
	return res
}

// relayNonStream 非流式：整包读完再提交；TTFB 与 TTFT 分开记
func relayNonStream(w http.ResponseWriter, resp *http.Response, started time.Time) relayResult {
	var res relayResult
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	res.ttfbMs = float64(time.Since(started).Milliseconds())
	if err != nil {
		res.errMsg = "read upstream body: " + err.Error()
		return res
	}

	var probe struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Usage *struct {
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &probe) == nil {
		if probe.Error != nil && probe.Error.Message != "" {
			res.errMsg = probe.Error.Message
			return res
		}
		if probe.Usage != nil {
			res.tokens = probe.Usage.CompletionTokens
		}
	}

	elapsed := time.Since(started).Seconds()
	if res.tokens > 0 && elapsed > 0 {
		res.tps = float64(res.tokens) / elapsed
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
	res.committed = true
	return res
}

// relayUpstreamError 非重试类错误（4xx）原样回传，避免把客户端参数问题误判成渠道故障
func relayUpstreamError(w http.ResponseWriter, resp *http.Response) {
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

func retryableStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable,
		http.StatusGatewayTimeout, 522, 524, 529:
		return true
	}
	return false
}

func drainClose(body io.ReadCloser) string {
	defer body.Close()
	b, _ := io.ReadAll(io.LimitReader(body, 2048))
	return strings.TrimSpace(string(b))
}

func writeErrJSON(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    "freetoken_router_error",
			"code":    status,
		},
	})
}

// ---------- 其他端点 ----------

// authorized 客户端（/v1/*）鉴权：只认 auth_token，未设置则放行
func (s *Server) authorized(r *http.Request) bool {
	token := s.router.Config().AuthToken
	if token == "" {
		return true
	}
	return matchesBearer(r, token)
}

// adminAuthorized 管理接口（/api/*）鉴权：优先 admin_token，未设置时回落到 auth_token。
// 独立口令的意义：把 auth_token 交给客户端软件后，对方拿不到管理员权限。
// 两者都为空时只有本机请求可以通过。
func (s *Server) adminAuthorized(r *http.Request) bool {
	cfg := s.router.Config()
	token := cfg.AdminToken
	if token == "" {
		token = cfg.AuthToken
	}
	if token == "" {
		return isLoopback(r)
	}
	return matchesBearer(r, token)
}

// matchesBearer 校验 Authorization: Bearer <token>
func matchesBearer(r *http.Request, token string) bool {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(h, "Bearer ") {
		h = strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return h == token
}

// isLoopback 判断请求是否来自本机（桌面窗口或本机浏览器）
func isLoopback(r *http.Request) bool {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
		return
	}
	s.router.maybeReload()
	// 对外只暴露一个入口模型：客户端选它，真正走哪家/哪个模型由网关按 route_mode 决定。
	// 上游模型名（含 auto-* 别名）不列出来，避免客户端绕过聚合直接绑死某一家。
	info := ModelInfo{ID: GatewayModelID, Object: "model", OwnedBy: "freetoken-router"}
	// 窗口只报候选里最小的那个（见 ContextRange）：客户端照着它截断，
	// 下一条请求落到 64k 的候选上也不会炸。拿不到信息就不输出这两栏，别编数字。
	info.ContextLength, info.MaxOutput = s.router.ContextRange()
	data := []ModelInfo{info}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(ModelsResponse{Object: "list", Data: data})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/status" {
		http.NotFound(w, r)
		return
	}
	s.router.maybeReload()
	cfg := s.router.Config()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "FreeToken Router 聚合网关 运行中")
	fmt.Fprintf(w, "监听: %s\n", cfg.Address())
	fmt.Fprintf(w, "鉴权: %s\n", onOff(cfg.AuthToken != ""))
	fmt.Fprintf(w, "渠道: %d 个，启用 %d 个\n", len(cfg.Channels), enabledChannels(cfg))
	fmt.Fprintf(w, "热重载: 编辑 config.json 后 1 秒内生效（端口需重启）\n")
	fmt.Fprintf(w, "\n对外模型: %s（客户端只填这一个，内部按 route_mode 选择实际上游）\n", GatewayModelID)
	if minCtx, _ := s.router.ContextRange(); minCtx > 0 {
		fmt.Fprintf(w, "上下文窗口: 候选里最小 %d tokens（客户端按它截断；更大的对话会被跳到装得下的候选）\n", minCtx)
	}
	fmt.Fprintln(w, "路由模式:")
	fmt.Fprintln(w, "  auto-smart   能力优先（同档位摊平流量）")
	fmt.Fprintln(w, "  auto-balance 均衡（规则分类复杂度）")
	fmt.Fprintln(w, "  auto-fast    速度优先（实测 TTFT）")
	fmt.Fprintln(w, "\n配额维度: 每 key 的 RPM / RPD / TPM")
}

func onOff(b bool) string {
	if b {
		return "开启"
	}
	return "关闭"
}

func enabledChannels(cfg *Config) int {
	n := 0
	for _, ch := range cfg.Channels {
		if ch.Enabled {
			n++
		}
	}
	return n
}

// jsonErrorMsg 从"普通 JSON 响应体"里取 error.message（上游对 stream 请求返回 JSON 错误的场景）
func jsonErrorMsg(body []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return ""
}

// isParamMismatch 判断 4xx 是不是"这个渠道不支持该参数"（换渠道可能成功），而不是请求本身非法
func isParamMismatch(status int, body string) bool {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
		return false
	}
	lower := strings.ToLower(body)
	for _, p := range []string{"unsupported", "not support", "not_supported", "invalid parameter",
		"extra fields", "unknown field", "unrecognized", "invalid_request_error", "does not support"} {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}
