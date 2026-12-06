package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func configPath() string { return filepath.Join(".", "config.json") }
func statsPath() string  { return filepath.Join(".", "stats.json") }

// loadConfigFile 读取并校验配置；空地址的渠道直接禁用
func loadConfigFile(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// 记事本等 Windows 编辑器常给 UTF-8 加 BOM，json.Unmarshal 会直接报错；这里先剥掉
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	cfg := &Config{Port: 34567}
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	if cfg.Port == 0 {
		cfg.Port = 34567
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]ModelProfile{}
	}
	if cfg.Language != "en" {
		cfg.Language = "zh"
	}
	if cfg.Theme != "light" {
		cfg.Theme = "dark"
	}
	switch cfg.RouteMode {
	case "auto-smart", "auto-balance", "auto-fast":
	default:
		cfg.RouteMode = "auto-smart"
	}
	for i := range cfg.Channels {
		ch := &cfg.Channels[i]
		// key 原样保留：${ENV_VAR} 只在发请求时展开，否则界面保存一次就把明文写回 config.json
		ch.APIKeys = dropPlaceholderKeys(ch.APIKeys)
		if isPlaceholderKey(ch.APIKey) {
			ch.APIKey = ""
		}
		// 模板自带的厂商：界面可停用、可改 key，但不允许删除
		ch.Builtin = isBuiltinProvider(ch.Name)
		if ch.BaseURL == "" || len(ch.Keys()) == 0 || len(ch.Models) == 0 {
			ch.Enabled = false
		}
	}
	return cfg, nil
}

// builtinProviders 是 config.json 模板自带的厂商。界面上可以停用、可以改 key，
// 但不允许删除，避免误删后找不回来；自己添加的服务商可随时删除。
var builtinProviders = []string{"gemini", "groq", "siliconflow", "openrouter", "sensenova", "agnes", "tokenrouter", "qiniu"}

func isBuiltinProvider(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, b := range builtinProviders {
		if n == b {
			return true
		}
	}
	return false
}

// expandEnv 只替换 ${VAR} 形式，普通 $ 字符保持原样，避免误伤
func expandEnv(s string) string {
	if !strings.Contains(s, "${") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			if end := strings.IndexByte(s[i+2:], '}'); end >= 0 {
				name := s[i+2 : i+2+end]
				if v, ok := os.LookupEnv(name); ok {
					b.WriteString(v)
				} else {
					b.WriteString(s[i : i+3+end])
				}
				i += 3 + end
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func loadStats() *StatsFile {
	sf := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}
	data, err := os.ReadFile(statsPath())
	if err != nil {
		return sf
	}
	if err := json.Unmarshal(data, sf); err != nil {
		// 半截文件不要静默归零：挪到 .bad 便于排查
		_ = os.Rename(statsPath(), statsPath()+".bad")
		return sf
	}
	if sf.Models == nil {
		sf.Models = map[string]*ModelStats{}
	}
	if sf.Keys == nil {
		sf.Keys = map[string]*KeyStats{}
	}
	return sf
}

// saveStatsAtomic 先写临时文件再 rename，避免进程被杀留下半截 JSON
func saveStatsAtomic(sf *StatsFile) error {
	data, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return err
	}
	tmp := statsPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, statsPath())
}

// checkExposure 监听非回环地址却没有任何口令时拒绝启动：
// 否则同网段任何人都能 GET /api/config 读到上游 key 明文、POST 改配置。
func (c *Config) checkExposure() error {
	if c.AuthToken != "" || c.AdminToken != "" {
		return nil
	}
	host := strings.Trim(strings.TrimSpace(c.Listen), "[]")
	switch strings.ToLower(host) {
	case "", "127.0.0.1", "localhost", "::1":
		return nil
	}
	return fmt.Errorf("监听地址是 %s，但 auth_token 与 admin_token 都为空。"+
		"这样同网段的任何程序都能读到上游 key 明文，已拒绝启动。请在 config.json 里设置 auth_token 或 admin_token", host)
}

// isPlaceholderKey 判断是否是模板里的占位 key（如「你的_Google_AI_Studio_Key」）。
// ${ENV_VAR} 形式不算占位：它要保留到发请求时再展开。
func isPlaceholderKey(k string) bool {
	k = strings.TrimSpace(k)
	if k == "" {
		return false
	}
	if strings.HasPrefix(k, "${") && strings.HasSuffix(k, "}") {
		return false
	}
	lower := strings.ToLower(k)
	for _, p := range []string{"你的", "your_", "your-", "yourkey", "placeholder", "在此填", "填写", "填入", "<", ">"} {
		if strings.Contains(lower, p) {
			return true
		}
	}
	// 明确的 xxx / xxxxxx 占位，但不要误伤含 xxx 的真实长 key：只在整体很短时判定
	if len(k) <= 12 && strings.Contains(lower, "xxx") {
		return true
	}
	return false
}

// dropPlaceholderKeys 过滤掉占位 key；不可变返回，避免改动调用方的切片
func dropPlaceholderKeys(in []string) []string {
	if len(in) == 0 {
		return in
	}
	out := make([]string, 0, len(in))
	for _, k := range in {
		if !isPlaceholderKey(k) {
			out = append(out, k)
		}
	}
	return out
}
