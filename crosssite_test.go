package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// okHandler 记录是否真的走到了下游。
func okHandler() (http.Handler, *bool) {
	hit := false
	h := guardHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	return h, &hit
}

func runGuard(h http.Handler, method, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// 1) 跨站 Origin（评审里的 exploit 形态）必须 403，且不能触达业务处理。
func TestGuardBlocksCrossSiteOrigin(t *testing.T) {
	h, hit := okHandler()
	rec := runGuard(h, http.MethodPost, "http://127.0.0.1:34567/api/config",
		`{"channels":[{"base_url":"https://evil.example"}]}`,
		map[string]string{"Origin": "https://evil.example", "Content-Type": "application/json"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("跨站 Origin 应被拦，得到 %d", rec.Code)
	}
	if *hit {
		t.Fatal("被拦的请求不应进入业务处理")
	}
}

// 2) 沙箱 iframe 的 Origin: null 也要拦。
func TestGuardBlocksNullOrigin(t *testing.T) {
	h, _ := okHandler()
	rec := runGuard(h, http.MethodPost, "http://127.0.0.1:34567/api/open-url?url=http://x",
		"", map[string]string{"Origin": "null"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Origin:null 应被拦，得到 %d", rec.Code)
	}
}

// 3) 只带 Sec-Fetch-Site 的跨站请求同样拦。
func TestGuardBlocksSecFetchSite(t *testing.T) {
	h, _ := okHandler()
	for _, v := range []string{"cross-site", "same-site"} {
		rec := runGuard(h, http.MethodPost, "http://127.0.0.1:34567/api/autostart",
			`{"enabled":true}`,
			map[string]string{"Sec-Fetch-Site": v, "Content-Type": "application/json"})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("Sec-Fetch-Site:%s 应被拦，得到 %d", v, rec.Code)
		}
	}
}

// 4) no-cors 只能发「简单」Content-Type，挡掉它就断了静默写配置这条路。
func TestGuardBlocksSimpleContentType(t *testing.T) {
	h, _ := okHandler()
	for _, ct := range []string{"text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x"} {
		rec := runGuard(h, http.MethodPost, "http://127.0.0.1:34567/api/config",
			`{"channels":[]}`, map[string]string{"Content-Type": ct})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("Content-Type=%s 应被拦，得到 %d", ct, rec.Code)
		}
	}
}

// 5) 本机命令行客户端（Codex/curl/Alma）不带 Origin，必须照常放行。
func TestGuardAllowsLocalClient(t *testing.T) {
	h, hit := okHandler()
	rec := runGuard(h, http.MethodPost, "http://127.0.0.1:34567/v1/chat/completions",
		`{"model":"freetoken-auto","messages":[]}`,
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusOK || !*hit {
		t.Fatalf("本机客户端应放行，得到 %d hit=%v", rec.Code, *hit)
	}
}

// 6) 桌面界面自身的 same-origin fetch 放行。
func TestGuardAllowsSameOrigin(t *testing.T) {
	h, hit := okHandler()
	rec := runGuard(h, http.MethodPost, "http://127.0.0.1:34567/api/config",
		`{"channels":[]}`,
		map[string]string{"Origin": "http://127.0.0.1:34567", "Sec-Fetch-Site": "same-origin",
			"Content-Type": "application/json"})
	if rec.Code != http.StatusOK || !*hit {
		t.Fatalf("同源请求应放行，得到 %d hit=%v", rec.Code, *hit)
	}
}

// 7) 无请求体的 POST（/api/update、/api/open-url）不受 Content-Type 规则影响。
func TestGuardAllowsBodylessPost(t *testing.T) {
	h, hit := okHandler()
	rec := runGuard(h, http.MethodPost, "http://127.0.0.1:34567/api/update?state=1", "", nil)
	if rec.Code != http.StatusOK || !*hit {
		t.Fatalf("无请求体 POST 应放行，得到 %d hit=%v", rec.Code, *hit)
	}
}

// 8) 静态资源不走这套检查（页面本身可能被任意来源嵌入加载）。
func TestGuardIgnoresStaticPath(t *testing.T) {
	h, hit := okHandler()
	rec := runGuard(h, http.MethodGet, "http://127.0.0.1:34567/ui/app.js", "",
		map[string]string{"Sec-Fetch-Site": "cross-site"})
	if rec.Code != http.StatusOK || !*hit {
		t.Fatalf("静态路径应放行，得到 %d hit=%v", rec.Code, *hit)
	}
}
