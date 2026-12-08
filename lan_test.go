package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIsWildcardListen(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", true},
		{"0.0.0.0", true},
		{"0.0.0.0 ", true},
		{" :: ", true},
		{"[::]", true},
		{"127.0.0.1", false},
		{"localhost", false},
		{"::1", false},
		{"192.168.1.5", false},
	}
	for _, c := range cases {
		if got := isWildcardListen(c.in); got != c.want {
			t.Errorf("isWildcardListen(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

// lanIPv4 在本机跑：要么探到非回环 IPv4，要么探不到返回空——
// 关键是绝不返回回环/链路本地这类不能给局域网终端用的地址。
func TestLanIPv4Honest(t *testing.T) {
	ip := lanIPv4()
	if ip == "" {
		return
	}
	parsed := net.ParseIP(ip)
	if parsed == nil {
		t.Fatalf("lanIPv4 返回了非法 IP %q", ip)
	}
	if parsed.IsLoopback() || parsed.IsLinkLocalUnicast() || parsed.IsUnspecified() {
		t.Fatalf("lanIPv4 返回了不可用的地址 %q", ip)
	}
	if strings.HasPrefix(ip, "169.254.") {
		t.Fatalf("lanIPv4 返回了链路本地地址 %q", ip)
	}
}

// GET /api/config：回环监听绝不能带 lan_ip（局域网访问不通，展示即误导）；
// 通配监听时若探到本机 IPv4 则带上，且不影响原有字段。
func TestConfigGETLanIP(t *testing.T) {
	stats := &StatsFile{Models: map[string]*ModelStats{}, Keys: map[string]*KeyStats{}}

	loop := NewRouter(&Config{Port: 34567, Listen: "127.0.0.1"}, stats, "")
	t.Cleanup(loop.Close)
	if body := loop.ConfigJSON(); strings.Contains(string(body), "lan_ip") {
		t.Fatal("回环监听不应出现 lan_ip")
	}

	// 通配监听：lan_ip 要么没有（本机确实探不到），要么是合法的非回环 IPv4
	wild := NewRouter(&Config{Port: 34567, Listen: "0.0.0.0"}, stats, "")
	t.Cleanup(wild.Close)
	srv := &Server{router: wild}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", srv.handleAPIConfig)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/config")
	if err != nil {
		t.Fatalf("GET /api/config 失败: %v", err)
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if _, ok := body["lan_ip"]; ok {
		ip, _ := body["lan_ip"].(string)
		if net.ParseIP(ip) == nil || net.ParseIP(ip).IsLoopback() {
			t.Fatalf("lan_ip 不可用: %q", ip)
		}
	}
	if _, ok := body["channels"]; !ok {
		t.Fatal("原有字段 channels 不应丢失")
	}
}
