package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func configPath() string { return dataPath("config.json") }
func statsPath() string  { return dataPath("stats.json") }

// dataPath 把配置/统计文件锚定到 exe 所在目录（v1.5.9 修）。
// 从任务计划、快捷方式、右键「以管理员身份运行」启动时，cwd 未必是 exe 目录；
// 原来用 "." 会读到别的 config.json 或把统计写到别处去。
// 兼容旧布局：exe 目录没有该文件、而当前目录有时，仍用当前目录。
func dataPath(name string) string {
	dir := ""
	if exe, err := os.Executable(); err == nil {
		dir = filepath.Dir(exe)
	}
	if dir == "" || dir == "." {
		return filepath.Join(".", name)
	}
	if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
		if _, err2 := os.Stat(filepath.Join(".", name)); err2 == nil {
			return filepath.Join(".", name)
		}
	}
	return filepath.Join(dir, name)
}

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
	if cfg.Language != "en" {
		cfg.Language = "zh"
	}
	if cfg.Theme != "light" {
		cfg.Theme = "dark"
	}
	for i := range cfg.Channels {
		ch := &cfg.Channels[i]
		// 每个服务商只用一把 key：把旧配置里的 api_keys 收敛成第一把，其余丢弃
		//（同一账号的多把 key 共享同一份额度，多填不会多出额度，只会让调度变复杂）。
		if k := ch.Key(); k != "" {
			ch.APIKey = k
		}
		ch.APIKeys = nil
		// key 原样保留：${ENV_VAR} 只在发请求时展开，否则界面保存一次就把明文写回 config.json
		if isPlaceholderKey(ch.APIKey) {
			ch.APIKey = ""
		}
		// 模板自带的厂商：界面可停用、可改 key，但不允许删除
		ch.Builtin = isBuiltinProvider(ch.Name)
		if ch.BaseURL == "" || ch.Key() == "" || len(ch.Models) == 0 {
			ch.Enabled = false
		}
	}
	return cfg, nil
}

// builtinProviders 是 config.json 模板自带的厂商（顺序即默认调用顺序）。界面上可以停用、可以改 key，
// 但不允许删除，避免误删后找不回来；自己添加的服务商可随时删除。
var builtinProviders = []string{"sensenova", "qiniu", "tokenrouter", "agnes", "openrouter"}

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

// saveConfigAtomic 先写临时文件再 rename：断电/崩溃不会留下半截 config.json。
// 半截配置文件比没有更糟——下次启动直接读失败、拒绝运行，用户只能重新下载。
func saveConfigAtomic(cfg *Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	p := configPath()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// checkExposure 监听非回环地址时的暴露面检查：
// auth_token 管客户端面（/v1/*），admin_token 只管管理面（/api/*）——
// admin_token 顶替不了 auth_token，否则同网段任何人都能无声消耗额度。
// 非回环监听必须 auth_token，否则拒绝启动。
func (c *Config) checkExposure() error {
	host := strings.Trim(strings.TrimSpace(c.Listen), "[]")
	switch strings.ToLower(host) {
	case "", "127.0.0.1", "localhost", "::1":
		return nil
	}
	if c.AuthToken == "" {
		return fmt.Errorf("监听地址是 %s，但 auth_token 为空：客户端面（/v1/*）会对同网段完全开放，"+
			"任何人都能无声消耗你的额度。admin_token 只管 /api/*，顶替不了 auth_token。"+
			"请在 config.json 里设置 auth_token（或把 listen 改回 127.0.0.1）", host)
	}
	return nil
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
