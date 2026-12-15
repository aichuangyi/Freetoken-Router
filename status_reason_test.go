package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// v1.5.11：/api/status 的 disabled_reason 必须把「为什么不能用」说清楚，
// 否则界面只能显示「禁用」，用户看不出是渠道关了、没填 key，还是 key 被禁/冷却。
func TestStatusDisabledReason(t *testing.T) {
	now := time.Now().UnixMilli()
	cfg := &Config{
		Port: 34567,
		Channels: []Channel{
			{Name: "off", BaseURL: "http://127.0.0.1:9", APIKey: "k", Models: []string{"m"}},
			{Name: "nokey", BaseURL: "http://127.0.0.1:9", Models: []string{"m"}, Enabled: true},
			{Name: "badkey", BaseURL: "http://127.0.0.1:9", APIKey: "k", Models: []string{"m"}, Enabled: true},
			{Name: "cool", BaseURL: "http://127.0.0.1:9", APIKey: "k", Models: []string{"m"}, Enabled: true},
			{Name: "ok", BaseURL: "http://127.0.0.1:9", APIKey: "k", Models: []string{"m"}, Enabled: true},
		},
	}
	stats := &StatsFile{
		Models: map[string]*ModelStats{},
		Keys: map[string]*KeyStats{
			keyIDFor("badkey", "k"): {Disabled: true},
			keyIDFor("cool", "k"):   {CooldownUntil: now + 60_000},
			keyIDFor("ok", "k"):     {},
		},
	}
	rt := NewRouter(cfg, stats, "")
	defer rt.Close()
	srv := &Server{router: rt}

	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	srv.handleAPIStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	var payload struct {
		Channels []struct {
			Name           string `json:"name"`
			DisabledReason string `json:"disabled_reason"`
			Keys           []struct {
				DisabledReason string `json:"disabled_reason"`
			} `json:"keys"`
		} `json:"channels"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解码 /api/status 失败：%v", err)
	}
	chReason := map[string]string{}
	keyReason := map[string]string{}
	for _, ch := range payload.Channels {
		chReason[ch.Name] = ch.DisabledReason
		for _, k := range ch.Keys {
			keyReason[ch.Name] = k.DisabledReason
		}
	}

	want := map[string]string{
		"off":    "渠道已禁用",
		"nokey":  "未配置 key",
		"badkey": "所有 key 均不可用",
		"cool":   "所有 key 均不可用",
		"ok":     "",
	}
	for name, w := range want {
		if chReason[name] != w {
			t.Errorf("渠道 %s 的 disabled_reason：期望 %q，实际 %q", name, w, chReason[name])
		}
	}
	if !strings.Contains(keyReason["badkey"], "已禁用") {
		t.Errorf("badkey 的 key 原因应含「已禁用」，实际 %q", keyReason["badkey"])
	}
	if !strings.Contains(keyReason["cool"], "冷却中") {
		t.Errorf("cool 的 key 原因应含「冷却中」，实际 %q", keyReason["cool"])
	}
	if keyReason["ok"] != "" {
		t.Errorf("可用 key 不该有 disabled_reason，实际 %q", keyReason["ok"])
	}
}
