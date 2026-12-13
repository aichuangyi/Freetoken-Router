package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
)

// TestUIRoutesExistInMux 守住一个容易被静默破坏的契约：
// 界面（ui/app.js）里调用的每一个 /api/... 后端都必须真的有路由接住。
//
// 反面教材：v1.4.0 加开机自启动时，/api/autostart 那行是「替换」而非「新增」，
// 把 /api/models 的注册覆盖掉了。请求落到兜底路由，只拿到一句纯文本的
// 404 page not found，界面上每个「拉取模型清单」都失败；但程序本身照常
// 启动、启动体检照常通过，所以谁都没发现——一直坏到 v1.4.3。
//
// 以前端实际代码为准，不维护第二份路径清单，避免测试和界面一起过时。
func TestUIRoutesExistInMux(t *testing.T) {
	js, err := uiFS.ReadFile("ui/app.js")
	if err != nil {
		t.Fatalf("读取 ui/app.js: %v", err)
	}

	re := regexp.MustCompile(`/api/[a-z0-9-]+`)
	found := re.FindAllString(string(js), -1)
	if len(found) == 0 {
		t.Fatal("没从 ui/app.js 里扫到任何 /api/ 路径，扫描规则失效了")
	}

	mux := newMux(&Server{})
	seen := make(map[string]bool, len(found))
	for _, path := range found {
		if seen[path] {
			continue
		}
		seen[path] = true
		req := httptest.NewRequest(http.MethodGet, path, nil)
		// 第二个返回值是命中的 pattern；落到 "/" 说明只有兜底路由接住了它。
		if _, pattern := mux.Handler(req); pattern == "/" {
			t.Errorf("界面调用 %s，但路由表里没有它（请求只会拿到 404 page not found）", path)
		}
	}
	t.Logf("已核对 %d 条界面调用的 /api 路径", len(seen))
}

// TestAPIModelsRoute 单独钉住 /api/models 自身：它没有生僻依赖，
// 唯一会坏的方式就是从路由表里消失（见上）。
func TestAPIModelsRoute(t *testing.T) {
	mux := newMux(&Server{})
	req := httptest.NewRequest(http.MethodGet, "/api/models?channel=tokenrouter", nil)
	_, pattern := mux.Handler(req)
	if pattern != "/api/models" {
		t.Fatalf("/api/models 未注册，实际命中 pattern=%q", pattern)
	}
}
