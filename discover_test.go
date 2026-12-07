package main

// discover_test.go 覆盖「拉取模型清单」：响应形态解析、排序、鉴权记账、缺 key 不发请求。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func discoverCfg(baseURL string, keys ...string) *Config {
	return &Config{Channels: []Channel{{
		Name: "a", BaseURL: baseURL, APIKeys: keys,
		Models: []string{"m1"}, Enabled: true,
	}}}
}

// 各家 /v1/models 的返回形状并不统一，解析必须都能吃下
func TestParseModelIDs(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"标准 OpenAI", `{"object":"list","data":[{"id":"gpt-4o","object":"model"}]}`, []string{"gpt-4o"}},
		{"data 里直接是字符串", `{"data":["a","b"]}`, []string{"a", "b"}},
		{"models 字段", `{"models":[{"id":"x"}]}`, []string{"x"}},
		{"裸数组", `["k1","k2"]`, []string{"k1", "k2"}},
		{"去重", `{"data":[{"id":"a"},{"id":"a"}]}`, []string{"a"}},
		{"空清单", `{"object":"list","data":[]}`, nil},
		{"只有错误对象", `{"error":{"message":"no such route"}}`, nil},
	}
	for _, c := range cases {
		got, err := parseModelIDs([]byte(c.body))
		if err != nil {
			t.Fatalf("%s: 不该报错：%v", c.name, err)
		}
		if len(got) != len(c.want) {
			t.Fatalf("%s: 解析出 %v，想要 %v", c.name, got, c.want)
		}
		for i := range c.want {
			if got[i] != c.want[i] {
				t.Fatalf("%s: 解析出 %v，想要 %v", c.name, got, c.want)
			}
		}
	}

	// 不是 JSON 要说清「上游返回的不是 JSON」，不能静默当成空清单
	if _, err := parseModelIDs([]byte("<html>502</html>")); err == nil {
		t.Fatal("非 JSON 响应应该报错")
	}
}

// 一次正常的拉取：带对 Bearer、按字母序返回、不碰 ModelStats、不占日额度
func TestFetchModelsOK(t *testing.T) {
	var auth atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("路径 = %q，想要 /models", r.URL.Path)
		}
		auth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"zeta"},{"id":"alpha"}]}`))
	}))
	defer up.Close()

	r := newProbeRouter(t, discoverCfg(up.URL, "k1"))
	cat, err := r.FetchModelCatalog(context.Background(), "a")
	if err != nil {
		t.Fatalf("拉取失败：%v", err)
	}
	if len(cat.IDs) != 2 || cat.IDs[0] != "alpha" || cat.IDs[1] != "zeta" {
		t.Fatalf("清单没按字母序：%v", cat.IDs)
	}
	if got := auth.Load(); got != "Bearer k1" {
		t.Fatalf("Authorization = %v，想要 Bearer k1", got)
	}

	snap := r.snapshot()
	if n := len(snap.Models); n != 0 {
		t.Fatalf("拉清单污染了模型统计：%d 条", n)
	}
	if ks := snap.Keys[keyIDFor("a", "k1")]; ks != nil && ks.DayReqs != 0 {
		t.Fatalf("拉清单不该占用日请求额度：%+v", ks)
	}
}

// 401 是确定性事实：key 要立即禁用，否则后面每个真实请求都白撞一次
func TestFetchModelsAuthDisablesKey(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
	}))
	defer up.Close()

	r := newProbeRouter(t, discoverCfg(up.URL, "k1"))
	if _, err := r.FetchModelCatalog(context.Background(), "a"); err == nil {
		t.Fatal("401 应该报错")
	}
	ks := r.snapshot().Keys[keyIDFor("a", "k1")]
	if ks == nil || !ks.Disabled {
		t.Fatalf("401 之后 key 应被禁用，实际 %+v", ks)
	}
}

// 没有 key 时直接报错，不能白发一次请求
func TestFetchModelsNoKey(t *testing.T) {
	var calls int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
	}))
	defer up.Close()

	r := newProbeRouter(t, discoverCfg(up.URL))
	if _, err := r.FetchModelCatalog(context.Background(), "a"); err == nil {
		t.Fatal("没有 key 应该报错")
	}
	if n := atomic.LoadInt32(&calls); n != 0 {
		t.Fatalf("没有 key 却发了 %d 次请求", n)
	}
}

// ${ENV} 占位符要在发请求时才展开
func TestFetchModelsExpandsEnv(t *testing.T) {
	t.Setenv("FTR_DISCOVER_KEY", "sk-real")
	var bad int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-real" {
			atomic.StoreInt32(&bad, 1)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	defer up.Close()

	r := newProbeRouter(t, discoverCfg(up.URL, "${FTR_DISCOVER_KEY}"))
	if _, err := r.FetchModelCatalog(context.Background(), "a"); err != nil {
		t.Fatalf("拉取失败：%v", err)
	}
	if atomic.LoadInt32(&bad) == 1 {
		t.Fatal("没有展开 ${ENV}，把占位符当 Bearer 发了")
	}
}
