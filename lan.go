package main

import (
	"net"
	"strings"
)

// lanIPv4 探测本机首个可用局域网 IPv4：优先 10/172.16/192.168 私有段，
// 跳过回环、链路本地（169.254）、组播与未指定地址。
// 探测不到（纯本机环境、IPv6-only）时返回空——调用方据此决定是否展示，
// 绝不编一个假地址给用户。
func lanIPv4() string {
	var fallback string
	ifs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, ifa := range ifs {
		ipnet, ok := ifa.(*net.IPNet)
		if !ok || ipnet == nil {
			continue
		}
		ip := ipnet.IP.To4()
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		if ip.IsPrivate() {
			return ip.String()
		}
		if fallback == "" {
			fallback = ip.String()
		}
	}
	return fallback
}

// isWildcardListen 监听地址是否通配（0.0.0.0/::/空）：只有通配监听时
// 局域网其他终端才可能访问到本机，回环监听下展示局域网地址是误导。
func isWildcardListen(listen string) bool {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(listen), "[]")) {
	case "", "0.0.0.0", "::", "[::]":
		return true
	}
	return false
}
