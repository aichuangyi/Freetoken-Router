package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxBackoffTries       = 2                // 429 原地退避重试次数（独立预算，不挤占候选切换）
	retryAfterBackoffMax  = 3                // Retry-After ≤ 3s 才值得原地等；更久就切走
	keyCoolBase           = 30 * time.Second // 429 key 冷却基准，对齐免费层分钟窗口
	keyCoolMax            = 60 * time.Second // 有 Retry-After 时冷却取 min(RetryAfter, 60s)
	maxCallsPerCandidate  = 5                // 单候选上游调用硬上限（退避 2 + 5xx 重试 1 + 余量）
	maxCandidates         = 4                // 一次请求最多尝试的候选数（跨渠道同族会占两个名额）
	maxPerFamily          = 2                // 同族最多试 2 个渠道：族优先不等于押宝单个模型
	failoverBudget        = 45 * time.Second // 候选遍历整体截止：超时不再切换，直接回最后一个错误
	modelNotFoundCooldown = 10 * time.Minute // 404：channel:model 拉黑时长（渠道没这个模型，不是模型坏了）
	familyCoolDuration    = 2 * time.Minute  // 族级冷却：整族候选全 429 时把该族排到最后 2 分钟
)

// familyTryBudget 单次请求里某个族允许尝试的候选上限：min(该族候选数, maxPerFamily)。
// 族候选数为 0 时预算也是 0（没有可试的），负数按 0 处理，别让它变成"已试满"。
func familyTryBudget(total int) int {
	if total <= 0 {
		return 0
	}
	if total > maxPerFamily {
		return maxPerFamily
	}
	return total
}

// familyStat 一次请求内的族级尝试统计（v1.5.0 族级冷却用）
type familyStat struct {
	total  int // 候选列表里该族共有几个候选
	tried  int // 实际尝试了几个（受 maxPerFamily 限制）
	got429 int // 其中几个回了 429
}

// coolExhaustedFamilies 请求结束时判定「整族被限流」并冷却该族 2 分钟。
// 判据（§6.4）：该族试过的候选全是 429，且已经试到预算允许的上限
// （min(该族候选数, maxPerFamily)）——只试了 1 个就说整族不行是冤枉。
// 只冷却不删候选：删了整族会让客户端拿到 503。
func (s *Server) coolExhaustedFamilies(stats map[string]*familyStat) {
	for fam, st := range stats {
		if fam == "" || st.tried == 0 || st.got429 < st.tried {
			continue
		}
		want := familyTryBudget(st.total)
		if st.tried < want {
			continue
		}
		s.router.CoolFamily(fam, familyCoolDuration)
		log.Printf("[route] 族 %s 的 %d 个候选全部 429，整族冷却 %s", fam, st.tried, familyCoolDuration)
	}
}

const maxBodyBytes = 32 << 20

// upstreamClient 单例，复用连接。
// ResponseHeaderTimeout（搭子复审 Fix 4）：45s 预算只约束「建连 + 等响应头」——
// 卡死的上游（一直不出响应头）在 45s 内被打断换候选；正文阶段不受它管，
// 长流式回答（响应头 1s 到、正文流 60s）不会被掐断，正文由请求 ctx + 协议超时兜底。
var upstreamClient = &http.Client{
	Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		// DialContext（搭子复审小意见）：ResponseHeaderTimeout 不含 TCP 建连，
		// 黑洞 IP 会让连接挂到系统 TCP 超时（一两分钟）；5s 建连上限兜住这条。
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
		ResponseHeaderTimeout: failoverBudget,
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
	// 与 /v1/models 同一策略：本机（桌面窗口、本机客户端）免口令——口令是给
	// 局域网/远程客户端准备的；远程来源仍然必须带 auth_token，否则同网段任何人都能无声消耗额度。
	if !isLoopback(r) && !s.authorized(r) {
		s.router.countClient(false)
		// 401 的含义是「key 不对」，客户端一般把这句原样显示给用户，而用户不知道该去哪儿
		// 找正确的 key。把下一步写进错误体：本程序「概览 → 客户端入口」卡片上就有。
		log.Printf("[chat] 401 来源=%s 带了 Authorization=%v（口令不匹配）", r.RemoteAddr, r.Header.Get("Authorization") != "")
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
	s.dispatchChat(w, r, body, &chatReq, wireChat)
}

// serveWithFailover 依次尝试候选；只有在上游响应未提交给客户端时才允许换下一个
func (s *Server) serveWithFailover(w http.ResponseWriter, r *http.Request, body []byte, chatReq *ChatRequest, cands []Candidate, sessKey string, strong bool, wire wireKind) {
	lastErr := ""
	// 候选遍历总预算：最多 maxCandidates 个候选、整体 failoverBudget。删掉 maxAttempts=3 后
	// 这是唯一兜底——否则 8 家全 429 的强连贯请求会串行睡满约 32s，客户端 60s 超时被打穿。
	failoverDeadline := time.Now().Add(failoverBudget)
	// 族级统计（v1.5.0 §6.4）：请求结束时据此判断「整族被限流」，只冷却整族、不删候选。
	famStats := make(map[string]*familyStat, 4)
	for _, c := range cands {
		fs := famStats[c.Family]
		if fs == nil {
			fs = &familyStat{}
			famStats[c.Family] = fs
		}
		fs.total++
	}
	defer s.coolExhaustedFamilies(famStats)
	attempts := 0

	for _, cand := range cands {
		// 候选层也要看剩余预算：否则剩余候选会各自空转一轮才返回 lastErr
		if attempts >= maxCandidates || !time.Now().Before(failoverDeadline) {
			break
		}
		// 同族预算：同族最多试 maxPerFamily 个渠道，名额留给别的模型族
		fs := famStats[cand.Family]
		if fs == nil {
			fs = &familyStat{total: 1}
			famStats[cand.Family] = fs
		}
		if fs.tried >= maxPerFamily {
			continue
		}
		fs.tried++
		attempts++
		// 每个服务商只有一把 key：这层循环只为处理 ${ENV} 占位符没配好的情况（视为失效后自然退出）
		// 429 退避与 5xx 重试各自独立计数，不与候选切换共用预算：否则退避会把切换机会挤掉。
		backoffTries := 0
		retried5xx := false
		calls := 0
		for calls < maxCallsPerCandidate && time.Now().Before(failoverDeadline) {
			calls++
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
			cand.KeyID = keyID

			payload := shapePayload(body, cand)

			ctx := r.Context()
			// 正文阶段的超时：协议默认（流式 20min / 非流式 10min），客户端断开由
			// r.Context() 兜底。「建连 + 等响应头」的 45s 预算在 Transport 层的
			// ResponseHeaderTimeout 上（见 upstreamClient），不套在整条请求上——
			// 套整条会把长流式回答掐断（搭子复审 Fix 4 指出的回归）。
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
				// key 失效：该渠道的这个模型不能再承接本会话，释放粘性
				s.router.sticky.Forget(sessKey)
				lastErr = fmt.Sprintf("upstream %d: %s", status, snippet)
				log.Printf("[route] %s 返回 %d，禁用该 key", cand.Key, status)
				if s.router.anyKeyAvailable(cand.Channel, cand.Model, time.Now().UnixMilli()) {
					continue
				}
				break
			}
			if status == http.StatusTooManyRequests {
				fs.got429++
				// 429 是暂时性限流（key 级），不是模型坏了：不记模型失败，
				// 否则一次 429 就把模型打进 30s+ 冷却，「切走反而更糟」。
				ra := retryAfterSeconds(resp)
				snippet := drainClose(resp.Body)
				if strong && (ra == 0 || ra <= retryAfterBackoffMax) && backoffTries < maxBackoffTries {
					// 强连贯：Retry-After 缺失或很短时原地短退避重试，覆盖 sensenova 这类
					// 「调几次后窗口重置」的场景；总等待 ≤ 6s，交互式可接受。
					// 注意不能在这里 CoolKey：冷却中的 key 会被 pickKey 跳过，
					// 单 key 渠道的「原地重试」会退化成换候选；退避睡眠本身就是限速。
					// cancel 放在退避之后：ctx 活着才能被客户端断开打断，白睡的 1~3s 省掉。
					if !time.Now().Before(failoverDeadline) {
						cancel()
						break
					}
					backoffTries++
					sleepBackoff(ctx, backoffTries)
					cancel()
					log.Printf("[route] %s 返回 429，%s 后原地重试（第 %d/%d 次）", cand.Key, backoffLabel(backoffTries), backoffTries, maxBackoffTries)
					continue
				}
				cancel()
				// 换候选：弱连贯（纯文本）没有风格/工具连贯性要保，直接走这里；
				// 强连贯则是退避用尽或上游明说等不起（Retry-After > 3s）。
				// key 按 Retry-After 冷却（缺失按基准 30s，封顶 60s）。
				s.router.quota.CoolKey(cand.KeyID, coolForRetryAfter(ra))
				lastErr = fmt.Sprintf("upstream %d: %s", status, snippet)
				log.Printf("[route] %s 返回 429（Retry-After=%ds），key 冷却 %s 后换候选", cand.Key, ra, coolForRetryAfter(ra))
				break
			}

			if retryableStatus(status) {
				snippet := drainClose(resp.Body)
				cancel()
				s.router.reportFailure(cand.Key)
				lastErr = fmt.Sprintf("upstream %d: %s", status, snippet)
				if !retried5xx {
					// 模糊错误（5xx/超时/网络）：同候选先重试一次再切
					retried5xx = true
					time.Sleep(1 * time.Second)
					log.Printf("[route] %s 返回 %d，1s 后同候选重试", cand.Key, status)
					continue
				}
				log.Printf("[route] %s 返回 %d，尝试下一个候选", cand.Key, status)
				// 连续两次 5xx：该模型不稳定，释放粘性让下次重新选
				s.router.sticky.Forget(sessKey)
				break
			}
			if status != http.StatusOK {
				body := drainClose(resp.Body)
				cancel()
				// 404：渠道没有这个模型（配置错误 / 渠道下架）——确定性错误。
				// 拉黑 channel:model 10 分钟，不记模型失败（模型本身没坏，是渠道没这个货），
				// 立即换候选；粘性也释放：这条链路确认不可用。
				if status == http.StatusNotFound {
					s.router.BlacklistModel(cand.Key, modelNotFoundCooldown)
					s.router.sticky.Forget(sessKey)
					lastErr = fmt.Sprintf("upstream %d: %s", status, body)
					log.Printf("[route] %s 返回 404，拉黑该模型 %s 后换候选: %s", cand.Key, modelNotFoundCooldown, body)
					break
				}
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
					// 上游明确说不支持 tools：标记渠道级 no_tools，强连贯请求不再选中它
					if status == http.StatusBadRequest && strings.Contains(strings.ToLower(body), "tool") {
						s.router.LearnNoTools(cand.Channel.Name)
					}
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
			if wire == wireResponses {
				if chatReq.Stream {
					rr = relayResponsesStream(w, resp, started)
				} else {
					rr = relayResponsesNonStream(w, resp, started)
				}
			} else if chatReq.Stream {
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
			if rr.brokeStream {
				// 流已提交后中断（错误帧或上游断开）：无法换渠道，记失败不记成功
				s.router.reportFailure(cand.Key)
				// 流已中断：模型这条链路不可靠，释放粘性
				s.router.sticky.Forget(sessKey)
				s.router.countClient(false)
				return
			}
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
			// 会话粘性：成功且该 key 额度还剩 ≥20% 才记住这条链路；
			// 快用完的 key 不值得钉住会话（否则会话后半段全撞 429）。
			if sessKey != "" {
				if s.router.dayQuotaRemaining(cand.Channel, cand.KeyID, time.Now().UnixMilli()) >= 0.2 {
					ttl := stickyWeakTTL
					if strong {
						ttl = stickyTTL
					}
					s.router.sticky.RememberWithTTL(sessKey, cand.Family, time.Now().UnixMilli(), ttl)
				} else {
					s.router.sticky.Forget(sessKey)
				}
			}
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
	ttftMs      float64
	ttfbMs      float64
	tps         float64
	tokens      int
	errMsg      string // 响应体里的上游错误
	committed   bool   // 是否已向客户端写过 header
	brokeStream bool   // 流已提交后中断（错误帧或上游断开）：无法换渠道，记失败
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
				// 提交前缓冲必须有上限：上游 200 之后只发空行/注释，或持续发不含
				// choices[].delta.content 的帧（只发 role / reasoning_content 的渠道不少），
				// buf 会随流长度无限增长，慢速上游能让单个请求吃掉越来越多内存。
				// 超限就按错误处理，交给上层换渠道，而不是一直等下去。
				if len(buf) > 256<<10 {
					res.errMsg = "上游流式响应超过 256KB 仍无可用内容"
					res.tokens = usageTokens
					return res
				}
				// 上游对 stream 请求返回普通 JSON（如 {"error":...}）时不能当 SSE 透传
				if !sawFirst && len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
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
					// 已提交后遇到错误帧：无法换渠道，发错误帧中断并记失败
					if msg := inspect(data); msg != "" {
						writeSSEError(w, msg)
						res.errMsg = msg
						res.brokeStream = true
						return res
					}
				}
				_, _ = w.Write(line)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}
		}
		if err != nil {
			if res.committed && err != io.EOF {
				// 上游中途断开（非干净 EOF）：客户端已收到半截内容，
				// 发错误帧后中断并记失败，不能当成功记
				msg := "upstream stream ended unexpectedly"
				writeSSEError(w, msg)
				res.errMsg = msg
				res.brokeStream = true
			}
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

func retryableStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable,
		http.StatusGatewayTimeout, 522, 524, 529:
		return true
	}
	return false
}

// retryAfterSeconds 解析 Retry-After（delta-seconds 或 HTTP-date）；缺失/非法返回 0。
// 上游不说就按「很短」处理走退避重试；异常值不猜。
func retryAfterSeconds(resp *http.Response) int {
	v := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil {
		if n < 0 {
			return 0
		}
		return n
	}
	if t, err := http.ParseTime(v); err == nil {
		d := time.Until(t)
		if d < 0 || d > 24*time.Hour {
			return 0
		}
		return int(d.Seconds())
	}
	return 0
}

// coolForRetryAfter 429 换候选时的 key 冷却：min(RetryAfter, 60s)，缺失按基准 30s
func coolForRetryAfter(ra int) time.Duration {
	if ra <= 0 {
		return keyCoolBase
	}
	d := time.Duration(ra) * time.Second
	if d < keyCoolBase {
		return keyCoolBase
	}
	if d > keyCoolMax {
		return keyCoolMax
	}
	return d
}

// sleepBackoff 429 原地退避：1s、3s，各加 0~500ms 抖动；ctx 取消（客户端断开）立即返回
func sleepBackoff(ctx context.Context, n int) {
	base := 3 * time.Second
	if n < 2 {
		base = 1 * time.Second
	}
	t := time.NewTimer(base + time.Duration(rand.Intn(500))*time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func backoffLabel(n int) string {
	if n < 2 {
		return "约 1s"
	}
	return "约 3s"
}

// writeSSEError 向已提交的 SSE 流写一帧错误后中断：换不了渠道，至少让客户端
// 拿到明确错误而不是半截内容静默结束。
func writeSSEError(w http.ResponseWriter, msg string) {
	payload, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg}})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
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
	// 常量时间比较：普通的 == 会在首个不同字节提前返回，理论上可用响应时间逐字节猜口令。
	return subtle.ConstantTimeCompare([]byte(h), []byte(token)) == 1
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
	// 模型清单不含任何密钥信息，而客户端「拉取模型列表」这一步经常不带 Authorization
	// （或者还留着已经改掉的旧口令）。这里一 401，用户在自己客户端里看到的只是
	// 「列不出模型」，完全联想不到真正要改的是聊天用的 key —— 于是同一个报错反复出现。
	// 本机（桌面窗口、本机客户端）直接放行；远程仍然必须带口令。
	if !isLoopback(r) && !s.authorized(r) {
		log.Printf("[models] 401 来源=%s 带了 Authorization=%v（口令不匹配）", r.RemoteAddr, r.Header.Get("Authorization") != "")
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
		return
	}
	s.router.maybeReload()
	// 对外只暴露一个入口模型：客户端选它，真正走哪家/哪个模型由网关按服务商顺序决定。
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
	fmt.Fprintf(w, "\n对外模型: %s（客户端只填这一个，内部按服务商顺序选择实际上游）\n", GatewayModelID)
	if minCtx, _ := s.router.ContextRange(); minCtx > 0 {
		fmt.Fprintf(w, "上下文窗口: 候选里最小 %d tokens（客户端按它截断；更大的对话会被跳到装得下的候选）\n", minCtx)
	}
	fmt.Fprintf(w, "路由: 按服务商顺序选择（额度用完/故障自动降级到下一个）\n")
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

// requestNeedsTools 判断请求是否需要工具连贯性（tools/functions 非空，或
// response_format 指定 json_schema）：轻量 map 解析，不改 ChatRequest 结构——
// ChatRequest 只关心路由必需字段，tools 的内容不参与路由决策。
func requestNeedsTools(body []byte) bool {
	// 流式只扫顶层键：大 body（多模态 32MB）不整包 Unmarshal，也不建整张 map
	dec := json.NewDecoder(bytes.NewReader(body))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false // 不是 JSON 对象（或解析失败）：按不需要工具处理
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return false
		}
		key, _ := keyTok.(string)
		switch key {
		case "tools", "functions":
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return false
			}
			t := bytes.TrimSpace(raw)
			if len(t) > 0 && string(t) != "null" && string(t) != "[]" {
				return true
			}
		case "response_format":
			var rf struct {
				Type string `json:"type"`
			}
			if err := dec.Decode(&rf); err == nil && rf.Type == "json_schema" {
				return true
			}
		default:
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return false
			}
		}
	}
	return false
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

// dispatchChat 是 handleChat / handleResponses 的公共后半段：模型选择 + 路由 + 转发。
// wire 决定上游回复怎么翻回客户端：Chat 原样透传，Responses 转成 Responses 事件流。
func (s *Server) dispatchChat(w http.ResponseWriter, r *http.Request, body []byte, chatReq *ChatRequest, wire wireKind) {
	chatReq.Model = strings.TrimSpace(chatReq.Model)
	// freetoken-auto / 空模型名 / auto 都走顺序路由：网关按服务商顺序选实际上游
	isAlias := chatReq.Model == "" || chatReq.Model == "auto" || chatReq.Model == "default" || chatReq.Model == GatewayModelID
	// 会话粘性只对 freetoken-auto（顺序路由）生效：显式模型名是客户端自己的选择，不覆盖
	var sessKey string
	if isAlias {
		lan := ""
		if cfg := s.router.Config(); cfg != nil {
			lan = lanSessionPrefix(cfg.Listen, r.RemoteAddr)
		}
		sessKey = sessionKey(chatReq, lan)
	}
	// 请求特征分级（v1.3 P2）：tools/functions/json_schema → 强连贯（粘性 30min、
	// 429 原地退避）；纯文本 → 弱连贯（粘性 5min、429 立即换候选）。只有顺序路由才分级。
	strong := false
	if isAlias {
		strong = requestNeedsTools(body)
	}
	var cands []Candidate
	if isAlias {
		cands = s.router.selectModel(chatReq, sessKey, strong)
	} else {
		cands = s.router.directCandidates(chatReq.Model, chatReq)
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

	s.serveWithFailover(w, r, body, chatReq, cands, sessKey, strong, wire)
}
