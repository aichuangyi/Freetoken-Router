package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed all:ui
var uiFS embed.FS

// handleRoot 根路径分发：界面页面、界面静态资源、文本状态页
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case p == "/" || p == "/ui":
		serveUIFile(w, r, "ui/index.html")
	case strings.HasPrefix(p, "/ui/"):
		serveUIFile(w, r, "ui/"+strings.TrimPrefix(p, "/ui/"))
	case p == "/status":
		s.handleStatus(w, r)
	default:
		http.NotFound(w, r)
	}
}

func serveUIFile(w http.ResponseWriter, r *http.Request, name string) {
	if strings.Contains(name, "..") {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	data, err := uiFS.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", uiMime(name))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func uiMime(name string) string {
	switch path.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js":
		return "application/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	}
	return "application/octet-stream"
}

// ---------- /api/status（本机免鉴权，远程需 auth_token；供界面初始化） ----------

func (s *Server) handleAPIStatus(w http.ResponseWriter, r *http.Request) {
	// 非本机来源必须带 auth_token：该接口会暴露渠道地址、模型与 key 指纹
	if !isLoopback(r) && !s.adminAuthorized(r) {
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
		return
	}
	s.router.maybeReload()
	cfg := s.router.Config()
	snap := s.router.snapshot()

	type keyView struct {
		ID             string `json:"id"`
		Disabled       bool   `json:"disabled"`
		DayReqs        int    `json:"day_reqs"`
		DayTokens      int    `json:"day_tokens"`
		Cooldown       bool   `json:"cooldown"`
		CooldownSec    int64  `json:"cooldown_sec"`
		RPD            int    `json:"rpd"`
		RPM            int    `json:"rpm"`
		TPM            int    `json:"tpm"`
		TPD            int    `json:"tpd"`
		RPMUsed        int    `json:"rpm_used"`
		TPMUsed        int    `json:"tpm_used"`
		DisabledReason string `json:"disabled_reason,omitempty"`
	}
	type channelView struct {
		Name           string    `json:"name"`
		BaseURL        string    `json:"base_url"`
		Models         []string  `json:"models"`
		Enabled        bool      `json:"enabled"`
		DisabledReason string    `json:"disabled_reason,omitempty"`
		Builtin        bool      `json:"builtin"`
		KeyCount       int       `json:"key_count"`
		Keys           []keyView `json:"keys"`
		Reqs           int64     `json:"reqs"`
		Errs           int64     `json:"errs"`
		Tokens         int64     `json:"tokens"`
		TTFT           float64   `json:"ttft"`
	}
	type modelView struct {
		Name      string   `json:"name"`
		TTFT      float64  `json:"ttft"`
		TTFB      float64  `json:"ttfb"`
		TPS       float64  `json:"tps"`
		Reqs      int64    `json:"reqs"`
		Errs      int64    `json:"errs"`
		Consec    int      `json:"consec"`
		Cooldown  bool     `json:"cooldown"`
		Cold      bool     `json:"cold"`      // 样本不足：实测数据还没参与排序，界面如实标注「数据积累中」
		Family    string   `json:"family"`    // 模型族 ID（v1.5.0 L1）
		Providers []string `json:"providers"` // 提供该模型名的启用渠道名，按渠道顺序（§9）
	}

	now := time.Now().UnixMilli()

	// 按渠道聚合模型实测数据（总请求 / 错误 / token / 最快首 token）
	type chAgg struct {
		reqs, errs, tokens int64
		ttft               float64
	}
	chAggs := map[string]*chAgg{}
	for key, st := range snap.Models {
		chName, _ := splitModelKey(cfg, key)
		a := chAggs[chName]
		if a == nil {
			a = &chAgg{}
			chAggs[chName] = a
		}
		a.reqs += st.ReqTotal
		a.errs += st.ErrCount
		a.tokens += st.TokenTotal
		if st.StreamTTFT > 0 && (a.ttft == 0 || st.StreamTTFT < a.ttft) {
			a.ttft = st.StreamTTFT
		}
	}

	channels := make([]channelView, 0, len(cfg.Channels))
	for _, ch := range cfg.Channels {
		// 每个服务商只有一把 key：有就是 1，没有就是 0
		keyCount := 0
		if ch.Key() != "" {
			keyCount = 1
		}
		cv := channelView{Name: ch.Name, BaseURL: ch.BaseURL, Models: ch.Models, Enabled: ch.Enabled, Builtin: ch.Builtin, KeyCount: keyCount, Keys: []keyView{}}
		if a := chAggs[ch.Name]; a != nil {
			cv.Reqs = a.reqs
			cv.Errs = a.errs
			cv.Tokens = a.tokens
			cv.TTFT = a.ttft
		}
		for id, ks := range snap.Keys {
			chName := strings.SplitN(id, "#", 2)[0]
			if chName != ch.Name {
				continue
			}
			rpmUsed, tpmUsed := s.router.quota.MinuteUsage(id, now)
			var coolSec int64
			if ks.CooldownUntil > now {
				coolSec = (ks.CooldownUntil - now) / 1000
			}
			// 单把 key 不可用的原因（v1.5.11）
			reason := ""
			if ks.Disabled {
				reason = "key 已禁用"
			} else if coolSec > 0 {
				reason = fmt.Sprintf("冷却中，剩 %d 秒", coolSec)
			}
			cv.Keys = append(cv.Keys, keyView{
				ID:             id,
				Disabled:       ks.Disabled,
				DayReqs:        ks.DayReqs,
				DayTokens:      ks.DayTokens,
				Cooldown:       coolSec > 0,
				CooldownSec:    coolSec,
				RPD:            ch.RPD,
				RPM:            ch.RPM,
				TPM:            ch.TPM,
				TPD:            ch.TPD,
				RPMUsed:        rpmUsed,
				TPMUsed:        tpmUsed,
				DisabledReason: reason,
			})
		}
		// key 存在 map 里，遍历顺序随机：按 id 排一下，界面刷新时行不会乱跳
		sort.Slice(cv.Keys, func(i, j int) bool { return cv.Keys[i].ID < cv.Keys[j].ID })
		// 渠道不可用的原因（v1.5.11）：/api/status 直接给出结论，界面和排障都不必再猜
		if !cv.Enabled {
			cv.DisabledReason = "渠道已禁用"
		} else if keyCount == 0 {
			cv.DisabledReason = "未配置 key"
		} else if len(cv.Keys) > 0 {
			blocked := true
			for _, k := range cv.Keys {
				if !k.Disabled && !k.Cooldown {
					blocked = false
					break
				}
			}
			if blocked {
				cv.DisabledReason = "所有 key 均不可用"
			}
		}
		channels = append(channels, cv)
	}

	// 模型按名字聚合各渠道的实测数据
	agg := map[string]*ModelStats{}
	for key, st := range snap.Models {
		_, modelName := splitModelKey(cfg, key)
		a := agg[modelName]
		if a == nil {
			a = &ModelStats{}
			agg[modelName] = a
		}
		// 请求数必须累加进 ReqTotal：下面 modelView 读的就是 ReqTotal，
		// 累加进 ReqCount 会让界面每个模型恒显示「0 请求 / 未使用」。
		a.ReqCount += st.ReqCount
		a.ReqTotal += st.ReqTotal
		a.ErrCount += st.ErrCount
		a.ConsecFails += st.ConsecFails
		if a.StreamTTFT == 0 || (st.StreamTTFT > 0 && st.StreamTTFT < a.StreamTTFT) {
			a.StreamTTFT = st.StreamTTFT
		}
		if a.NonStreamTTFB == 0 || (st.NonStreamTTFB > 0 && st.NonStreamTTFB < a.NonStreamTTFB) {
			a.NonStreamTTFB = st.NonStreamTTFB
		}
		if a.TPSAvg == 0 || (st.TPSAvg > 0 && st.TPSAvg > a.TPSAvg) {
			a.TPSAvg = st.TPSAvg
		}
		if st.CooldownUntil > a.CooldownUntil {
			a.CooldownUntil = st.CooldownUntil
		}
	}

	// 配置里出现的模型都要展示，即使还没有实测数据
	nameSet := map[string]bool{}
	for _, ch := range cfg.Channels {
		for _, m := range ch.Models {
			nameSet[m] = true
		}
	}
	for name := range agg {
		nameSet[name] = true
	}

	// 每个模型名出现在哪些「启用」渠道里（§8.2 展开行显示渠道与原始模型名，按渠道顺序）
	nameProviders := map[string][]string{}
	for _, ch := range cfg.Channels {
		if !ch.Enabled {
			continue
		}
		for _, m := range ch.Models {
			nameProviders[m] = append(nameProviders[m], ch.Name)
		}
	}

	models := make([]modelView, 0, len(nameSet))
	for name := range nameSet {
		fam := familyOf(name)
		mv := modelView{Name: name, Family: fam, Providers: nameProviders[name]}
		if st := agg[name]; st != nil {
			mv.TTFT = st.StreamTTFT
			mv.TTFB = st.NonStreamTTFB
			mv.TPS = st.TPSAvg
			mv.Reqs = st.ReqTotal
			mv.Errs = st.ErrCount
			mv.Consec = st.ConsecFails
			mv.Cooldown = st.CooldownUntil > now
			mv.Cold = st.ReqTotal < modelScoreMinSamples
		}
		models = append(models, mv)
	}
	sort.Slice(models, func(i, j int) bool { return models[i].Name < models[j].Name })

	// 客户端请求口径：当日成功/失败 + 全时段累计（与上游尝试次数无关）
	var daySuccess, dayFail int64
	today := time.Now().UTC().Format("2006-01-02")
	if snap.Daily != nil && snap.Daily.Date == today {
		daySuccess = snap.Daily.Success
		dayFail = snap.Daily.Fail
	}

	resp := map[string]any{
		"address":         cfg.Address(),
		"auth":            cfg.AuthToken != "",
		"version":         Version,
		"day_success":     daySuccess,
		"day_fail":        dayFail,
		"total_reqs":      snap.Totals.Reqs,
		"total_ok":        snap.Totals.OK,
		"total_fail":      snap.Totals.Fail,
		"quota_reset_sec": untilUTCReset(time.Now()),
		"channels":        channels,
		"models":          models,
	}
	writeJSON(w, resp)
}

// ---------- /api/stats（需鉴权） ----------

func (s *Server) handleAPIStats(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuthorized(r) {
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
		return
	}
	writeJSON(w, s.router.snapshot())
}

// ---------- /api/logs（需鉴权） ----------

func (s *Server) handleAPILogs(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuthorized(r) {
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
		return
	}
	lines := 200
	if v := r.URL.Query().Get("lines"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 500 {
			lines = n
		}
	}
	all := tailLines(logFileName, lines)
	writeJSON(w, map[string]any{"lines": all})
}

// tailLines 只读日志末尾 64KB 再切行，避免大日志整读
func tailLines(path string, n int) []string {
	f, err := os.Open(path)
	if err != nil {
		return []string{}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return []string{}
	}
	const block = 64 * 1024
	start := info.Size() - block
	if start < 0 {
		start = 0
	}
	buf := make([]byte, info.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
		return []string{}
	}
	lines := strings.Split(strings.TrimRight(string(buf), "\r\n"), "\n")
	if start > 0 && len(lines) <= n {
		// 文件很大但块里行数不够（首行被截断或单行超长）：整读一次兜底
		if all, err := os.ReadFile(path); err == nil {
			lines = strings.Split(strings.TrimRight(string(all), "\r\n"), "\n")
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// ---------- /api/probe 体检探针（需鉴权） ----------

// handleAPIProbe GET 看最近一次体检结果，POST 立即体检（?channel=x 只测这家）
func (s *Server) handleAPIProbe(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) && !s.adminAuthorized(r) {
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
		return
	}
	s.router.maybeReload()
	switch r.Method {
	case http.MethodGet:
		pc := s.router.Config().probeCfg()
		writeJSON(w, map[string]any{
			"report":  s.router.ProbeReport(),
			"running": s.router.ProbeRunning(),
			"enabled": !pc.disabled(),
		})
	case http.MethodPost:
		only := strings.TrimSpace(r.URL.Query().Get("channel"))
		// 用请求自身的 ctx：用户关窗即取消，不留 90 秒挂起请求
		rep, ok := s.router.ProbeAll(r.Context(), "manual", only)
		writeJSON(w, map[string]any{"report": rep, "running": !ok})
	default:
		w.Header().Set("Allow", "GET, POST")
		writeErrJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// ---------- /api/models 拉取上游模型清单（需鉴权） ----------

// handleAPIModels GET ?channel=名字：向上游 /v1/models 要一份模型清单供界面勾选。
// 只读元数据，不改配置；勾选结果仍走 /api/config 写回。
func (s *Server) handleAPIModels(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) && !s.adminAuthorized(r) {
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeErrJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.router.maybeReload()
	name := strings.TrimSpace(r.URL.Query().Get("channel"))
	if name == "" {
		writeErrJSON(w, http.StatusBadRequest, "channel is required")
		return
	}
	cat, err := s.router.FetchModelCatalog(r.Context(), name)
	if err != nil {
		writeErrJSON(w, http.StatusBadGateway, err.Error())
		return
	}
	resp := map[string]any{"channel": name, "models": cat.IDs, "count": len(cat.IDs)}
	// limits 是上游自己报的窗口（有的站没有）：界面勾选时顺手写进 channel.model_limits，
	// 路由才能按候选预过滤，不用用户去手填「上下文 128k」。
	if len(cat.Limits) > 0 {
		resp["limits"] = cat.Limits
	}
	writeJSON(w, resp)
}

// ---------- /api/config 读写（写需鉴权） ----------

func (s *Server) handleAPIConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// 配置里含明文 key 与 auth_token：非本机来源必须带鉴权
		if !isLoopback(r) && !s.adminAuthorized(r) {
			writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
			return
		}
		s.router.maybeReload()
		data := s.router.ConfigJSON()
		// v1.5.0 §7.3：附上解析后的族顺序（priority_resolved），界面据此渲染优先级面板，
		// 不必在前端再实现一遍族归一化。探测/解析失败就不加该字段，不给假数据。
		var m map[string]json.RawMessage
		if err := json.Unmarshal(data, &m); err != nil {
			writeErrJSON(w, http.StatusInternalServerError, "config parse failed")
			return
		}
		// v1.5.3：priority_resolved 用展示序（未知族置顶），路由内部仍用路由序（未知族垫底）
		pl := s.router.priorityDisplayList()
		if b, err := json.Marshal(pl); err == nil {
			m["priority_resolved"] = b
		}
		// v1.5.0 §8.2：档位徽标数据（族 → 内置档位）；探测不到就不加该字段
		tiers := make(map[string]int, len(pl))
		for _, f := range pl {
			tiers[f] = familyTier(f)
		}
		if b, err := json.Marshal(tiers); err == nil {
			m["family_tiers"] = b
		}
		// v1.5.3 修9：模型名 → 族的查找表。界面靠它给每行标族（L3 箭头按「族内 ≥2 支」判定），
		// 不必再去 /api/status 的 models 里逐个 find；探测不到就不加该字段，前端自然回退。
		// 含未启用渠道的模型：这张表只用于显示，不参与调度，不按启用状态裁剪。
		famCfg := s.router.Config()
		idx := make(map[string]string, 64)
		for _, ch := range famCfg.Channels {
			for _, name := range ch.Models {
				if name != "" {
					idx[name] = familyOf(name)
				}
			}
		}
		if b, err := json.Marshal(idx); err == nil {
			m["family_index"] = b
		}
		// 附加本机局域网地址：仅当监听通配地址时才有意义（回环监听下
		// 局域网访问根本不通，展示假地址是误导）。探测不到就不加该字段。
		if isWildcardListen(s.router.Config().Listen) {
			if ip := lanIPv4(); ip != "" {
				m["lan_ip"] = json.RawMessage(`"` + ip + `"`)
			}
		}
		if b, err := json.Marshal(m); err == nil {
			data = b
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	case http.MethodPost:
		if !s.adminAuthorized(r) {
			writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
			return
		}
		// v1.5.0 §7.2 三态：model_priority 键缺失 = 保留旧值，null/[] = 恢复默认，有值 = 整体覆盖。
		// 整对象 Decode 会把缺失字段解析成 nil，又被 omitempty 从磁盘删掉——
		// 用户只改「开机自启」就会丢掉已排好的顺序，所以先摘出来单独判定。
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes+1)).Decode(&raw); err != nil {
			writeErrJSON(w, http.StatusBadRequest, "invalid config: "+err.Error())
			return
		}
		if b, ok := raw["config"]; ok {
			// 兼容 { "config": {...} } 包装的老格式
			var inner map[string]json.RawMessage
			if err := json.Unmarshal(b, &inner); err != nil {
				writeErrJSON(w, http.StatusBadRequest, "invalid config: "+err.Error())
				return
			}
			raw = inner
		}
		prioRaw, hasPrio := raw["model_priority"]
		if hasPrio {
			delete(raw, "model_priority")
		}
		var cfg Config
		if b, err := json.Marshal(raw); err != nil {
			writeErrJSON(w, http.StatusInternalServerError, err.Error())
			return
		} else if err := json.Unmarshal(b, &cfg); err != nil {
			writeErrJSON(w, http.StatusBadRequest, "invalid config: "+err.Error())
			return
		}
		switch {
		case !hasPrio:
			cfg.ModelPriority = s.router.Config().ModelPriority // 键缺失 = 保留旧值
		case string(prioRaw) == "null" || string(prioRaw) == "[]":
			cfg.ModelPriority = nil // 显式恢复默认
		default:
			if err := json.Unmarshal(prioRaw, &cfg.ModelPriority); err != nil {
				writeErrJSON(w, http.StatusBadRequest, "invalid model_priority: "+err.Error())
				return
			}
			if err := validateModelPriority(cfg.ModelPriority); err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			// 归一化成规范族 ID 并去重（v1.5.3 修5）：用户写原始模型名也认，落盘只存规范 ID
			cfg.ModelPriority = normalizeModelPriority(cfg.ModelPriority)
		}
		if cfg.Port <= 0 || cfg.Port > 65535 {
			writeErrJSON(w, http.StatusBadRequest, "port must be 1-65535")
			return
		}
		if cfg.Language != "en" {
			cfg.Language = "zh"
		}
		if cfg.Theme != "light" {
			cfg.Theme = "dark"
		}
		for i := range cfg.Channels {
			ch := &cfg.Channels[i]
			if ch.BaseURL == "" {
				writeErrJSON(w, http.StatusBadRequest, "channel "+ch.Name+" needs base_url")
				return
			}
		}
		// 学习到的上下文上限只存在于内存（LearnContextLimit 不落盘）：
		// 界面回传的 model_limits 只是 GET 的原样回显，不能让它覆盖内存值。
		cur := s.router.Config()
		byName := make(map[string]map[string]ModelLimits, len(cur.Channels))
		for i := range cur.Channels {
			byName[cur.Channels[i].Name] = cur.Channels[i].ModelLimits
		}
		for i := range cfg.Channels {
			if ml, ok := byName[cfg.Channels[i].Name]; ok {
				cfg.Channels[i].ModelLimits = ml
			} else {
				cfg.Channels[i].ModelLimits = nil
			}
		}
		// 保存前复检暴露面：别让用户把 listen 改成 0.0.0.0 又清空口令，
		// 保存成功、立即生效，要等到下次重启才被拒绝。
		if err := cfg.checkExposure(); err != nil {
			writeErrJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		// 原子写（v1.5.3 修3）：先写 config.json.tmp 再 rename，断电不会留下半截配置
		if err := saveConfigAtomic(&cfg); err != nil {
			writeErrJSON(w, http.StatusInternalServerError, "write config failed: "+err.Error())
			return
		}
		if err := s.router.ReloadNow(); err != nil {
			writeErrJSON(w, http.StatusInternalServerError, "reload failed: "+err.Error())
			return
		}
		writeJSON(w, map[string]string{"status": "saved"})
	default:
		writeErrJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// maxModelPriorityEntries / maxModelPriorityEntryLen（§7.3 上限与裁剪）
const (
	maxModelPriorityEntries  = 4000
	maxModelPriorityEntryLen = 64
)

// validateModelPriority 校验用户提交的模型族顺序（§7.3）。
// 只保存原样：服务端不排序、不补全、不去重（去重在 6.1 读取时做）。
func validateModelPriority(list []string) error {
	if len(list) > maxModelPriorityEntries {
		return fmt.Errorf("model_priority has %d entries, max %d", len(list), maxModelPriorityEntries)
	}
	for _, f := range list {
		if n := utf8.RuneCountInString(f); n == 0 || n > maxModelPriorityEntryLen {
			return fmt.Errorf("model_priority entry %q is %d runes, must be 1-%d", f, n, maxModelPriorityEntryLen)
		}
	}
	return nil
}

// normalizeModelPriority 把用户提交的条目归一化成规范族 ID 并去重（v1.5.3 修5）。
// 用户写 deepseek-v4-1 / DeepSeek-V4.1 / deepseek-chat 都该落成同一个规范 ID，
// 否则下次读取时排序表里对不上 familyOf 的结果，用户排的顺序等于白排。
// 用 familyOf 而不是 resolveFamily(rawFamilyKey(...))：后者对 -chat 这类别名会落成另一个键
// （deepseek），与路由实际比较的族 ID 不一致。
// 4000 条与 64 rune 的上限校验在前（对原始字符串），归一化在后——归一化只会让列表变短。
func normalizeModelPriority(list []string) []string {
	out := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, f := range list {
		fam := familyOf(strings.TrimSpace(f))
		if fam == "" || seen[fam] {
			continue
		}
		seen[fam] = true
		out = append(out, fam)
	}
	return out
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// ---------- /api/autostart 开机启动开关（Windows：注册表 Run 键） ----------

// handleAPIAutoStart GET 读注册表真实状态；POST {enabled} 写入注册表。
// 返回的是系统真实状态，不是「请求的值」——界面据此如实显示勾选结果。
func (s *Server) handleAPIAutoStart(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if !isLoopback(r) && !s.adminAuthorized(r) {
			writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
			return
		}
		enabled, err := autoStartEnabled()
		if err != nil {
			writeJSON(w, map[string]any{"enabled": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"enabled": enabled})
	case http.MethodPost:
		if !s.adminAuthorized(r) {
			writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
			return
		}
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes+1)).Decode(&body); err != nil {
			writeErrJSON(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		if body.Enabled == nil {
			writeErrJSON(w, http.StatusBadRequest, "enabled is required")
			return
		}
		if err := applyAutoStart(*body.Enabled); err != nil {
			writeErrJSON(w, http.StatusBadRequest, "开机启动设置失败："+err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		w.Header().Set("Allow", "GET, POST")
		writeErrJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// ---------- /api/open-config（需鉴权） ----------

// handleAPIOpenConfig 用系统默认程序打开 config.json。
// 绿色版解压到哪个目录都行，用户经常找不到配置文件，这里给界面一个直接打开的入口。
func (s *Server) handleAPIOpenConfig(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuthorized(r) {
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
		return
	}
	abs, err := filepath.Abs(configPath())
	if err != nil {
		writeErrJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// rundll32 不经过 shell：解压目录名带 & 或 | 时 cmd /c start 会拆错命令
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", abs)
	case "darwin":
		cmd = exec.Command("open", abs)
	default:
		cmd = exec.Command("xdg-open", abs)
	}
	if err := cmd.Start(); err != nil {
		writeErrJSON(w, http.StatusInternalServerError, "打不开 config.json："+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "path": abs})
}

// ---------- /api/open-url（需鉴权） ----------

// handleAPIOpenURL 用系统默认浏览器打开 URL（注册页面等），不依赖 WebView2。
// 安全：仅 POST；URL 严格校验（scheme∈{http,https}、host 非空、无控制字符）；
// Windows 用 rundll32（不经过 cmd，杜绝 & | ^ 命令注入）。
func (s *Server) handleAPIOpenURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErrJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.adminAuthorized(r) {
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
		return
	}
	raw := r.URL.Query().Get("url")
	if raw == "" {
		writeErrJSON(w, http.StatusBadRequest, "invalid url")
		return
	}
	// 严格校验：只允许 http/https，拒绝含控制字符或空白的 URL
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		writeErrJSON(w, http.StatusBadRequest, "invalid url")
		return
	}
	for _, c := range raw {
		if c < 0x20 || c == 0x7f {
			writeErrJSON(w, http.StatusBadRequest, "invalid url")
			return
		}
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// rundll32 不经过 cmd：& | ^ 等字符原样传给浏览器，不会被 shell 解释
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", raw)
	case "darwin":
		cmd = exec.Command("open", raw)
	default:
		cmd = exec.Command("xdg-open", raw)
	}
	if err := cmd.Start(); err != nil {
		writeErrJSON(w, http.StatusInternalServerError, "打不开页面："+err.Error())
		return
	}
	log.Printf("[open-url] opened %s", raw)
	writeJSON(w, map[string]any{"ok": true})
}

// ---------- /api/update 自更新（GET 看状态，POST 立即更新） ----------

// handleAPIUpdate GET 返回更新状态（必要时顺带触发一次检查）；POST 下载并自替换，
// 成功后进程会带着新 exe 重启，config.json / stats.json 不动。
func (s *Server) handleAPIUpdate(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) && !s.adminAuthorized(r) {
		writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
		return
	}
	s.router.maybeReload()
	switch r.Method {
	case http.MethodGet:
		// state=1：界面后台轮询用的轻量查询（判断升级是否在进行），只读本地状态、
		// 绝不触发 GitHub 检查——4 秒一次轮询会把匿名额度（60 次/小时）打光。
		if r.URL.Query().Get("state") == "" &&
			(r.URL.Query().Get("force") != "" || time.Since(globalUpdater.checkedAt()) > time.Minute) {
			// 每次进设置页都会问一次：1 分钟内复用上次结果
			globalUpdater.CheckAsync()
		}
		st := globalUpdater.State()
		st.Auto = s.router.Config().AutoUpdateEnabled()
		writeJSON(w, st)
	case http.MethodPost:
		if !s.adminAuthorized(r) {
			writeErrJSON(w, http.StatusUnauthorized, "invalid api key")
			return
		}
		if err := globalUpdater.ApplyAsync(); err != nil {
			writeErrJSON(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		w.Header().Set("Allow", "GET, POST")
		writeErrJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
