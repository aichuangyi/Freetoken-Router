package main

import (
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// guardHandler 抵挡「任意网页静默调用本机网关」这一类跨站请求（CSRF 式利用）。
//
// 背景：v1.5.6 把 /v1/* 与 /api/* 做成「本机来源免口令」，因为本机客户端经常不带
// Authorization。但服务端只看 RemoteAddr 分不出「本机真客户端」和「浏览器里的第三方
// 页面」——后者 mode:'no-cors' 发一个 POST，Host 依然是 127.0.0.1，一样被当成自己人：
// 能改配置（把 base_url 换成攻击者的服务器，此后真实 API Key 会被发过去）、能打开
// 钓鱼页、能写开机自启、能白刷免费额度。
//
// 浏览器无法伪造下面这些指纹，于是用它们区分：
//   - Sec-Fetch-Site: cross-site → 跨站，直接拒绝（same-site 放行：它仍受 Origin
//     校验约束，而经局域网 IP / 非默认端口访问时浏览器发的就是 same-site）
//   - Origin 存在但不等于本服务同源 → 拒绝（沙箱 iframe 的 "null" 也拒绝）
//   - 带请求体的写请求不允许是「简单」Content-Type（跨站 no-cors 只能发那几种）
//
// 本机命令行客户端（curl、Codex、Alma）不带 Origin；桌面 WebView 的 same-origin
// fetch 带同源 Origin 或 Sec-Fetch-Site: same-origin → 全部照常放行。
func guardHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reason := crossSiteReason(r); reason != "" {
			log.Printf("[guard] 403 来源=%s %s %s 原因=%s Origin=%q Sec-Fetch-Site=%q Content-Type=%q",
				r.RemoteAddr, r.Method, r.URL.Path, reason,
				r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Content-Type"))
			writeErrJSON(w, http.StatusForbidden, "cross-site request blocked: 请在桌面窗口（http://127.0.0.1:"+
				portOf(r.Host)+"/）里操作，浏览器里的其它网页不能直接调用本网关")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// guardedPath 只有数据接口需要这套检查；静态资源与 /status 不涉及写操作。
func guardedPath(p string) bool {
	return strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/v1/")
}

// crossSiteReason 返回拦截原因；空字符串表示放行。
func crossSiteReason(r *http.Request) string {
	if !guardedPath(r.URL.Path) {
		return ""
	}
	// 1) 浏览器自己声明的跨站请求。桌面 WebView 与命令行客户端分别是
	//    same-origin / none，不会命中这里。
	// same-site 不拦：经局域网 IP 或非默认端口访问时浏览器发的就是 same-site
	//（端口/scheme 不同仍算 same-site），拦它会把合法访问打死；它仍受下面第 2 条
	// Origin 同源校验约束，跨站请求带的 Origin 照样拦。
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) {
	case "cross-site":
		return "sec-fetch-site"
	}
	// 2) 带了 Origin 就必须同源。跨站 fetch/XHR（含 no-cors）一定会带。
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !sameOrigin(origin, r.Host) {
			return "origin"
		}
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return ""
	}
	// 3) 只读拦截不到的残余路径：「简单」Content-Type 的 POST。跨站 no-cors 只能发
	//    text/plain / urlencoded / multipart，且不能带自定义头，所以挡掉它们就断了
	//    静默写配置这条链。真正的客户端一律 application/json。
	if r.ContentLength != 0 {
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.HasPrefix(ct, "text/plain") ||
			strings.HasPrefix(ct, "application/x-www-form-urlencoded") ||
			strings.HasPrefix(ct, "multipart/form-data") {
			return "content-type"
		}
	}
	return ""
}

// sameOrigin Origin 头必须与本服务同源（scheme 是 http/https，host:port 完全一致）。
func sameOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

// portOf 从 Host 头里取端口，供错误提示拼出桌面窗口地址。
func portOf(host string) string {
	if _, port, err := net.SplitHostPort(host); err == nil && port != "" {
		return port
	}
	return "34567"
}
