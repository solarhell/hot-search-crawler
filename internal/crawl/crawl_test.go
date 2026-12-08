package crawl_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/solarhell/hot-search-crawler/internal/crawl"
	"github.com/solarhell/hot-search-crawler/internal/source"
)

// fakeSource 是按配置返回结果的数据源，并记录每次 Fetch 的时间。
type fakeSource struct {
	id        string
	name      string
	items     []source.Item
	err       error
	failures  int
	calls     int
	callTimes []time.Time
}

func newFakeSource(id, name string, items ...source.Item) *fakeSource {
	return &fakeSource{
		id:        id,
		name:      name,
		items:     items,
		err:       nil,
		failures:  0,
		calls:     0,
		callTimes: nil,
	}
}

func (f *fakeSource) ID() string   { return f.id }
func (f *fakeSource) Name() string { return f.name }
func (f *fakeSource) Fetch(context.Context, int) ([]source.Item, error) {
	f.calls++
	f.callTimes = append(f.callTimes, time.Now())
	if f.err != nil {
		return nil, f.err
	}
	if f.calls <= f.failures {
		return nil, errors.New("temporary failure")
	}
	return f.items, nil
}

func item(title string, hot int64) source.Item {
	return source.Item{
		Rank:    0,
		Title:   title,
		URL:     "",
		Hot:     hot,
		HotText: "",
		Tag:     "",
		Extra:   nil,
	}
}

func testOptions(now time.Time) crawl.Options {
	return crawl.Options{
		Top:      10,
		Timeout:  time.Second,
		Retries:  0,
		Location: time.FixedZone("Asia/Shanghai", 8*3600),
		Logger:   slog.New(slog.DiscardHandler),
		Now:      func() time.Time { return now },
	}
}

func testNow() time.Time {
	return time.Date(2026, 10, 30, 9, 5, 0, 0, time.UTC)
}

func TestRunKeepsSourceOrderAndRanks(t *testing.T) {
	t.Parallel()

	sources := []source.Source{
		newFakeSource("weibo", "微博", item("a", 100), item("b", 90)),
		newFakeSource("douyin", "抖音", item("c", 80)),
	}

	snapshot := crawl.Run(t.Context(), sources, testOptions(testNow()))

	if len(snapshot.Boards) != 2 {
		t.Fatalf("boards = %d, want 2", len(snapshot.Boards))
	}
	if snapshot.Boards[0].Platform != "weibo" || snapshot.Boards[1].Platform != "douyin" {
		t.Fatalf("board order = %s, %s", snapshot.Boards[0].Platform, snapshot.Boards[1].Platform)
	}
	if !snapshot.Boards[0].OK || len(snapshot.Boards[0].Items) != 2 {
		t.Fatalf("weibo board = %+v", snapshot.Boards[0])
	}
	if snapshot.Boards[0].Items[1].Rank != 2 {
		t.Errorf("rank = %d, want 2", snapshot.Boards[0].Items[1].Rank)
	}
	if got := snapshot.GeneratedAt.In(time.FixedZone("Asia/Shanghai", 8*3600)).Hour(); got != 17 {
		t.Errorf("generated hour = %d, want 17 (UTC+8)", got)
	}
}

func TestRunTopLimit(t *testing.T) {
	t.Parallel()

	src := newFakeSource("weibo", "微博", item("a", 0), item("b", 0), item("c", 0))
	opts := testOptions(testNow())
	opts.Top = 2

	snapshot := crawl.Run(t.Context(), []source.Source{src}, opts)
	if len(snapshot.Boards[0].Items) != 2 {
		t.Fatalf("items = %d, want 2", len(snapshot.Boards[0].Items))
	}
}

func TestRunPartialFailure(t *testing.T) {
	t.Parallel()

	failing := newFakeSource("douyin", "抖音")
	failing.err = errors.New("boom")
	sources := []source.Source{
		newFakeSource("weibo", "微博", item("a", 0)),
		failing,
	}

	snapshot := crawl.Run(t.Context(), sources, testOptions(testNow()))

	if !snapshot.Boards[0].OK {
		t.Error("weibo 应成功")
	}
	if snapshot.Boards[1].OK || snapshot.Boards[1].Error != "boom" {
		t.Errorf("douyin board = %+v", snapshot.Boards[1])
	}
	if snapshot.Boards[1].Items == nil {
		t.Error("失败榜单的 Items 应为空数组而不是 nil")
	}
}

func TestRunEmptyItemsIsFailure(t *testing.T) {
	t.Parallel()

	src := newFakeSource("weibo", "微博")

	snapshot := crawl.Run(t.Context(), []source.Source{src}, testOptions(testNow()))
	if snapshot.Boards[0].OK {
		t.Fatal("空结果应视为失败")
	}
}

func TestRunRetriesTemporaryFailure(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		src := newFakeSource("weibo", "微博", item("a", 0))
		src.failures = 1
		opts := testOptions(testNow())
		opts.Retries = 1

		snapshot := crawl.Run(t.Context(), []source.Source{src}, opts)
		if !snapshot.Boards[0].OK {
			t.Fatalf("重试后应成功: %+v", snapshot.Boards[0])
		}
		if src.calls != 2 {
			t.Errorf("calls = %d, want 2", src.calls)
		}
	})
}

// TestRunRetryBackoff 验证重试间隔从 2 秒起指数增长，封顶 10 秒。
func TestRunRetryBackoff(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		src := newFakeSource("weibo", "微博", item("a", 0))
		src.failures = 5
		opts := testOptions(testNow())
		opts.Retries = 5

		snapshot := crawl.Run(t.Context(), []source.Source{src}, opts)
		if !snapshot.Boards[0].OK {
			t.Fatalf("重试后应成功: %+v", snapshot.Boards[0])
		}

		want := []time.Duration{
			2 * time.Second,
			4 * time.Second,
			8 * time.Second,
			10 * time.Second,
			10 * time.Second,
		}
		if len(src.callTimes) != len(want)+1 {
			t.Fatalf("calls = %d, want %d", len(src.callTimes), len(want)+1)
		}
		for i, w := range want {
			if got := src.callTimes[i+1].Sub(src.callTimes[i]); got != w {
				t.Errorf("第 %d 次重试间隔 = %v, want %v", i+1, got, w)
			}
		}
	})
}

func TestRunDoesNotRetryThrottle(t *testing.T) {
	t.Parallel()

	src := newFakeSource("xiaohongshu", "小红书")
	src.err = &source.ThrottledError{
		Platform:   "小红书",
		Code:       300013,
		Message:    "访问频繁",
		RetryAfter: 10 * time.Minute,
	}
	opts := testOptions(testNow())
	opts.Retries = 3

	snapshot := crawl.Run(t.Context(), []source.Source{src}, opts)
	if snapshot.Boards[0].OK {
		t.Fatal("限流应失败")
	}
	if src.calls != 1 {
		t.Errorf("calls = %d, want 1（限流不应重试）", src.calls)
	}
}
