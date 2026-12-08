package source_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/solarhell/hot-search-crawler/internal/source"
)

type newSourceFunc func(opts ...source.Option) source.Source

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("读取测试数据 %s 失败: %v", name, err)
	}
	return data
}

// fetchFrom 起一个只返回固定响应的假服务端，经公开的 Fetch 抓取并返回结果。
// check 在服务端收到请求时调用，用于断言实际发出的请求。
func fetchFrom(
	t *testing.T,
	newSource newSourceFunc,
	status int,
	body []byte,
	limit int,
	check func(r *http.Request),
) ([]source.Item, error) {
	t.Helper()
	server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			check(r)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	client := server.Client()

	src := newSource(source.WithEndpoint(server.URL+"/hot"), source.WithHTTPClient(client))
	return src.Fetch(t.Context(), limit)
}

func expectRequest(t *testing.T, headers map[string]string) func(r *http.Request) {
	t.Helper()
	return func(r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/hot" {
			t.Errorf("path = %s, want /hot", r.URL.Path)
		}
		for key, want := range headers {
			if got := r.Header.Get(key); got != want {
				t.Errorf("header %s = %q, want %q", key, got, want)
			}
		}
	}
}

func TestParseHotText(t *testing.T) {
	t.Parallel()

	cases := []struct {
		input string
		want  int64
	}{
		{"947.5w", 9_475_000},
		{"886w", 8_860_000},
		{"934.8W", 9_348_000},
		{"1.2亿", 120_000_000},
		{"3.5万", 35_000},
		{"12,345", 12_345},
		{"2.1k", 2_100},
		{"123", 123},
		{"", 0},
		{"暂无", 0},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			t.Parallel()
			if got := source.ParseHotText(tc.input); got != tc.want {
				t.Errorf("ParseHotText(%q) = %d, want %d", tc.input, got, tc.want)
			}
		})
	}
}

func TestWeiboFetch(t *testing.T) {
	t.Parallel()

	items, err := fetchFrom(t, source.NewWeibo, http.StatusOK, readFixture(t, "weibo.json"), 10,
		expectRequest(t, map[string]string{"Referer": "https://weibo.com/"}))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	// 广告（is_ad=1）必须被过滤。
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	if items[0].Rank != 1 || items[0].Title != "TES战胜BLG" || items[0].Hot != 2066277 {
		t.Errorf("items[0] = %+v", items[0])
	}
	if items[0].Tag != "新" {
		t.Errorf("items[0].Tag = %q, want 新", items[0].Tag)
	}
	if !strings.Contains(items[0].URL, "weibo.com") || !strings.Contains(items[0].URL, "TES") {
		t.Errorf("items[0].URL = %q", items[0].URL)
	}
	if items[1].Rank != 2 {
		t.Errorf("items[1].Rank = %d, want 2", items[1].Rank)
	}
}

func TestWeiboFetchLimit(t *testing.T) {
	t.Parallel()

	items, err := fetchFrom(t, source.NewWeibo, http.StatusOK, readFixture(t, "weibo.json"), 1, nil)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
}

func TestWeiboFetchBadStatus(t *testing.T) {
	t.Parallel()

	if _, err := fetchFrom(t, source.NewWeibo, http.StatusOK, []byte(`{"ok":0}`), 10, nil); err == nil {
		t.Fatal("ok=0 应返回错误")
	}
}

func TestFetchHTTPError(t *testing.T) {
	t.Parallel()

	_, err := fetchFrom(t, source.NewDouyin, http.StatusBadGateway, []byte("bad gateway"), 10, nil)
	if err == nil {
		t.Fatal("非 2xx 状态码应返回错误")
	}
	if !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("err = %v, want HTTP 502", err)
	}
}

func TestDouyinFetch(t *testing.T) {
	t.Parallel()

	items, err := fetchFrom(t, source.NewDouyin, http.StatusOK, readFixture(t, "douyin.json"), 10,
		expectRequest(t, map[string]string{"Referer": "https://www.douyin.com/"}))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	if items[0].Rank != 1 || items[0].Hot != 12159378 {
		t.Errorf("items[0] = %+v", items[0])
	}
	if items[0].Extra["label"] != 3 {
		t.Errorf("items[0].Extra[label] = %v, want 3", items[0].Extra["label"])
	}
	if items[0].Extra["video_count"] != 7 {
		t.Errorf("items[0].Extra[video_count] = %v, want 7", items[0].Extra["video_count"])
	}
	if items[1].Rank != 2 || items[1].Title != "中国U17女足首进世界杯8强" {
		t.Errorf("items[1] = %+v", items[1])
	}
}

func TestXiaohongshuFetch(t *testing.T) {
	t.Parallel()

	items, err := fetchFrom(t, source.NewXiaohongshu, http.StatusOK, readFixture(t, "xiaohongshu.json"), 10,
		expectRequest(t, map[string]string{
			"Referer":      "https://app.xhs.cn/",
			"Xy-Direction": "22",
		}))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	if items[0].Rank != 1 || items[0].Hot != 9_475_000 || items[0].HotText != "947.5w" {
		t.Errorf("items[0] = %+v", items[0])
	}
	if items[0].Tag != "热" {
		t.Errorf("items[0].Tag = %q, want 热", items[0].Tag)
	}
	if items[0].Extra["id"] != "dora_2178732" {
		t.Errorf("items[0].Extra[id] = %v", items[0].Extra["id"])
	}
	if items[1].Tag != "" {
		t.Errorf("items[1].Tag = %q, want empty", items[1].Tag)
	}
	if items[1].Hot != 9_348_000 {
		t.Errorf("items[1].Hot = %d", items[1].Hot)
	}
}

func TestXiaohongshuFetchThrottled(t *testing.T) {
	t.Parallel()

	_, err := fetchFrom(t, source.NewXiaohongshu, http.StatusOK, readFixture(t, "xiaohongshu_throttled.json"), 10, nil)
	if err == nil {
		t.Fatal("限流响应应返回错误")
	}
	if !errors.Is(err, source.ErrThrottled) || !source.IsThrottled(err) {
		t.Fatalf("err = %v, want ErrThrottled", err)
	}

	var throttled *source.ThrottledError
	if !errors.As(err, &throttled) {
		t.Fatalf("err = %T, want *ThrottledError", err)
	}
	if throttled.RetryAfter != 10*time.Minute {
		t.Errorf("RetryAfter = %v, want 10m", throttled.RetryAfter)
	}
}

func TestParseRegistry(t *testing.T) {
	t.Parallel()

	all, err := source.Parse("")
	if err != nil {
		t.Fatalf("Parse(empty): %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("all = %d, want 3", len(all))
	}

	selected, err := source.Parse("weibo, xiaohongshu,weibo")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(selected) != 2 || selected[0].ID() != "weibo" || selected[1].ID() != "xiaohongshu" {
		t.Fatalf("selected = %+v", selected)
	}

	if _, unknownErr := source.Parse("weibo,unknown"); unknownErr == nil {
		t.Fatal("未知平台应返回错误")
	}
}
