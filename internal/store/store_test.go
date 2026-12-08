package store_test

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/solarhell/hot-search-crawler/internal/crawl"
	"github.com/solarhell/hot-search-crawler/internal/source"
	"github.com/solarhell/hot-search-crawler/internal/store"
)

const (
	beginMarker = "<!-- BEGIN HOTSEARCH -->"
	endMarker   = "<!-- END HOTSEARCH -->"
)

func shanghai() *time.Location {
	return time.FixedZone("Asia/Shanghai", 8*3600)
}

func snapshotAt(t *testing.T, hour int, boards ...crawl.Board) crawl.Snapshot {
	t.Helper()
	loc := shanghai()
	return crawl.Snapshot{
		SchemaVersion: crawl.SchemaVersion,
		GeneratedAt:   time.Date(2026, 10, 30, hour, 5, 0, 0, loc),
		Timezone:      loc.String(),
		Boards:        boards,
	}
}

func board(platform, name string, items ...source.Item) crawl.Board {
	return crawl.Board{
		Platform:  platform,
		Name:      name,
		OK:        true,
		FetchedAt: time.Time{},
		ElapsedMS: 0,
		Error:     "",
		Items:     items,
	}
}

func item(title string, rank int, hot int64) source.Item {
	return source.Item{
		Rank:    rank,
		Title:   title,
		URL:     "",
		Hot:     hot,
		HotText: "",
		Tag:     "",
		Extra:   nil,
	}
}

func summaryItem(title, url string, hot int64) store.SummaryItem {
	return store.SummaryItem{
		Title:       title,
		URL:         url,
		Hot:         hot,
		HotText:     "",
		Tag:         "",
		BestRank:    0,
		FirstSeen:   time.Time{},
		LastSeen:    time.Time{},
		Appearances: 0,
	}
}

func testSummary(boards ...store.SummaryBoard) store.Summary {
	return store.Summary{
		SchemaVersion: store.SchemaVersion,
		Date:          "2026-10-30",
		Timezone:      shanghai().String(),
		UpdatedAt:     time.Date(2026, 10, 30, 12, 0, 0, 0, shanghai()),
		Boards:        boards,
	}
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	root := t.TempDir()
	loc := shanghai()
	return &store.Store{
		DataDir:    filepath.Join(root, "data"),
		ArchiveDir: filepath.Join(root, "archives"),
		Location:   loc,
		Now:        func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, loc) },
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile %s: %v", path, err)
	}
	return string(data)
}

func TestWriteSnapshotAndLatest(t *testing.T) {
	t.Parallel()

	st := newTestStore(t)
	snap := snapshotAt(t, 9, board("weibo", "微博", item("a", 1, 0)))

	path, err := st.WriteSnapshot(snap)
	if err != nil {
		t.Fatalf("WriteSnapshot: %v", err)
	}
	want := filepath.Join(st.DataDir, "2026-10-30", "09.json")
	if path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	if _, statErr := os.Stat(want); statErr != nil {
		t.Errorf("stat: %v", statErr)
	}

	latest, err := st.WriteLatest(snap)
	if err != nil {
		t.Fatalf("WriteLatest: %v", err)
	}
	if latest != filepath.Join(st.DataDir, "latest.json") {
		t.Errorf("latest = %q", latest)
	}
}

// TestWriteLatestHourly 验证归档快照写入独立文件，且不影响实时 latest.json。
func TestWriteLatestHourly(t *testing.T) {
	t.Parallel()

	st := newTestStore(t)
	snap := snapshotAt(t, 9, board("weibo", "微博", item("a", 1, 0)))

	if err := os.MkdirAll(st.DataDir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	livePath := filepath.Join(st.DataDir, "latest.json")
	if err := os.WriteFile(livePath, []byte("live"), 0o600); err != nil {
		t.Fatalf("seed latest.json: %v", err)
	}

	path, err := st.WriteLatestHourly(snap)
	if err != nil {
		t.Fatalf("WriteLatestHourly: %v", err)
	}
	want := filepath.Join(st.DataDir, "latest-hourly.json")
	if path != want {
		t.Errorf("path = %q, want %q", path, want)
	}

	var decoded crawl.Snapshot
	if decodeErr := json.Unmarshal([]byte(readFile(t, want)), &decoded); decodeErr != nil {
		t.Fatalf("JSON 无法解析: %v", decodeErr)
	}
	if len(decoded.Boards) != 1 || len(decoded.Boards[0].Items) != 1 || decoded.Boards[0].Items[0].Title != "a" {
		t.Errorf("decoded = %+v", decoded)
	}

	if got := readFile(t, livePath); got != "live" {
		t.Errorf("WriteLatestHourly 修改了 latest.json: %q", got)
	}
}

func TestBuildSummaryMergesHours(t *testing.T) {
	t.Parallel()

	st := newTestStore(t)

	morning := snapshotAt(t, 9,
		board("weibo", "微博",
			item("A", 1, 100),
			item("B", 2, 80),
		),
		board("douyin", "抖音",
			item("D", 1, 50),
		),
	)
	noon := snapshotAt(t, 12,
		board("weibo", "微博",
			item("A", 2, 120),
			item("C", 1, 90),
		),
	)

	for _, snap := range []crawl.Snapshot{morning, noon} {
		if _, err := st.WriteSnapshot(snap); err != nil {
			t.Fatalf("WriteSnapshot: %v", err)
		}
	}

	summary, err := st.BuildSummary("2026-10-30")
	if err != nil {
		t.Fatalf("BuildSummary: %v", err)
	}

	if len(summary.Boards) != 2 {
		t.Fatalf("boards = %d, want 2", len(summary.Boards))
	}
	weibo := summary.Boards[0]
	if weibo.Platform != "weibo" {
		t.Fatalf("board[0] = %+v", weibo)
	}
	if len(weibo.Items) != 3 {
		t.Fatalf("weibo items = %d, want 3", len(weibo.Items))
	}

	// A 出现两次，取最高热度、最好名次。
	a := weibo.Items[0]
	if a.Title != "A" || a.Hot != 120 || a.BestRank != 1 || a.Appearances != 2 {
		t.Errorf("A = %+v", a)
	}
	// 其余按热度排序。
	if weibo.Items[1].Title != "C" || weibo.Items[2].Title != "B" {
		t.Errorf("order = %s, %s", weibo.Items[1].Title, weibo.Items[2].Title)
	}
	if summary.UpdatedAt.Location() != st.Location {
		t.Errorf("UpdatedAt location = %v", summary.UpdatedAt.Location())
	}
}

func TestBuildSummaryMissingDate(t *testing.T) {
	t.Parallel()

	st := newTestStore(t)
	summary, err := st.BuildSummary("2026-10-31")
	if err != nil {
		t.Fatalf("BuildSummary: %v", err)
	}
	if len(summary.Boards) != 0 {
		t.Errorf("boards = %d, want 0", len(summary.Boards))
	}
}

func TestBuildSummarySkipsFailedBoards(t *testing.T) {
	t.Parallel()

	st := newTestStore(t)
	failed := board("weibo", "微博")
	failed.OK = false
	failed.Error = "boom"
	failed.Items = []source.Item{}
	snap := snapshotAt(t, 9,
		failed,
		board("douyin", "抖音", item("D", 1, 10)),
	)
	if _, err := st.WriteSnapshot(snap); err != nil {
		t.Fatalf("WriteSnapshot: %v", err)
	}

	summary, err := st.BuildSummary("2026-10-30")
	if err != nil {
		t.Fatalf("BuildSummary: %v", err)
	}
	if len(summary.Boards) != 1 || summary.Boards[0].Platform != "douyin" {
		t.Fatalf("boards = %+v", summary.Boards)
	}
}

// TestBuildSummaryOnlyReadsHourFiles 验证聚合只读取两位小时文件名的快照，
// 忽略 summary.json、latest*.json 等同目录文件。
func TestBuildSummaryOnlyReadsHourFiles(t *testing.T) {
	t.Parallel()

	st := newTestStore(t)
	for _, hour := range []int{0, 9, 23} {
		title := fmt.Sprintf("h%02d", hour)
		if _, err := st.WriteSnapshot(snapshotAt(t, hour, board("weibo", "微博", item(title, 1, 0)))); err != nil {
			t.Fatalf("WriteSnapshot: %v", err)
		}
	}

	dir := filepath.Join(st.DataDir, "2026-10-30")
	decoy, err := json.Marshal(snapshotAt(t, 9, board("weibo", "微博", item("decoy", 1, 0))))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for _, name := range []string{"summary.json", "9.json", "24.txt", "latest.json", "latest-hourly.json", "a9.json"} {
		if writeErr := os.WriteFile(filepath.Join(dir, name), decoy, 0o600); writeErr != nil {
			t.Fatalf("WriteFile %s: %v", name, writeErr)
		}
	}

	summary, err := st.BuildSummary("2026-10-30")
	if err != nil {
		t.Fatalf("BuildSummary: %v", err)
	}
	if len(summary.Boards) != 1 {
		t.Fatalf("boards = %+v", summary.Boards)
	}
	var titles []string
	for _, it := range summary.Boards[0].Items {
		titles = append(titles, it.Title)
	}
	slices.Sort(titles)
	if want := []string{"h00", "h09", "h23"}; !slices.Equal(titles, want) {
		t.Errorf("titles = %v, want %v", titles, want)
	}
}

func TestWriteSummaryAndArchive(t *testing.T) {
	t.Parallel()

	st := newTestStore(t)
	it := summaryItem("A|B", "https://example.com/search?q=a%20b", 12_345)
	it.BestRank = 1
	it.Appearances = 2
	summary := testSummary(store.SummaryBoard{
		Platform: "weibo",
		Name:     "微博",
		Items:    []store.SummaryItem{it},
	})

	path, err := st.WriteSummary(summary)
	if err != nil {
		t.Fatalf("WriteSummary: %v", err)
	}
	if path != filepath.Join(st.DataDir, "2026-10-30", "summary.json") {
		t.Errorf("path = %q", path)
	}

	archivePath, err := st.WriteArchive(summary)
	if err != nil {
		t.Fatalf("WriteArchive: %v", err)
	}
	text := readFile(t, archivePath)
	if !strings.Contains(text, "# 2026-10-30 热搜归档") {
		t.Errorf("archive = %s", text)
	}
	if !strings.Contains(text, `A\|B`) {
		t.Errorf("标题中的竖线未转义: %s", text)
	}
	if !strings.Contains(text, "1.2万") {
		t.Errorf("热度格式 = %s", text)
	}
}

// TestArchiveHotFormat 验证归档里的热度按万、亿换算。
func TestArchiveHotFormat(t *testing.T) {
	t.Parallel()

	cases := map[int64]string{
		999:         "999",
		10_000:      "1万",
		12_345:      "1.2万",
		9_475_000:   "947.5万",
		120_000_000: "1.2亿",
	}
	for value, want := range cases {
		t.Run(want, func(t *testing.T) {
			t.Parallel()

			st := newTestStore(t)
			summary := testSummary(store.SummaryBoard{
				Platform: "weibo",
				Name:     "微博",
				Items:    []store.SummaryItem{summaryItem("A", "", value)},
			})
			path, err := st.WriteArchive(summary)
			if err != nil {
				t.Fatalf("WriteArchive: %v", err)
			}
			if text := readFile(t, path); !strings.Contains(text, "| "+want+" |") {
				t.Errorf("热度 %d 应显示为 %q: %s", value, want, text)
			}
		})
	}
}

// TestUpdateReadmeReplacesSection 验证 README 标记区间被替换，且区间外内容保持不变。
func TestUpdateReadmeReplacesSection(t *testing.T) {
	t.Parallel()

	st := newTestStore(t)
	path := filepath.Join(t.TempDir(), "README.md")
	initial := "# Demo\n\nintro\n\n" + beginMarker + "\nold\n" + endMarker + "\n\nfooter\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	summary := testSummary(store.SummaryBoard{
		Platform: "weibo",
		Name:     "微博",
		Items:    []store.SummaryItem{summaryItem("A", "https://example.com/a", 100_000)},
	})

	if err := st.UpdateReadme(path, summary); err != nil {
		t.Fatalf("UpdateReadme: %v", err)
	}
	text := readFile(t, path)

	if !strings.Contains(text, "# Demo") || !strings.Contains(text, "footer") {
		t.Error("标记区间外的内容被破坏")
	}
	if strings.Contains(text, "\nold\n") {
		t.Error("旧热榜内容未被替换")
	}
	if !strings.Contains(text, "### 微博") || !strings.Contains(text, "10万") {
		t.Errorf("新内容缺失: %s", text)
	}
	if !strings.Contains(text, "data/latest-hourly.json") {
		t.Error("归档快照链接缺失")
	}
	if strings.Count(text, beginMarker) != 1 || strings.Count(text, endMarker) != 1 {
		t.Error("标记数量异常")
	}
}

func TestUpdateReadmeAppendsWhenMissing(t *testing.T) {
	t.Parallel()

	st := newTestStore(t)
	path := filepath.Join(t.TempDir(), "README.md")
	if err := os.WriteFile(path, []byte("# Demo"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := st.UpdateReadme(path, testSummary()); err != nil {
		t.Fatalf("UpdateReadme: %v", err)
	}
	text := readFile(t, path)
	if !strings.Contains(text, beginMarker) || !strings.Contains(text, endMarker) {
		t.Errorf("未追加标记: %s", text)
	}
}

func TestSnapshotJSONRoundTrip(t *testing.T) {
	t.Parallel()

	st := newTestStore(t)
	snap := snapshotAt(t, 9, board("weibo", "微博", item("A", 1, 0)))
	path, err := st.WriteSnapshot(snap)
	if err != nil {
		t.Fatal(err)
	}
	var decoded crawl.Snapshot
	if decodeErr := json.Unmarshal([]byte(readFile(t, path)), &decoded); decodeErr != nil {
		t.Fatalf("JSON 无法解析: %v", decodeErr)
	}
	if decoded.Boards[0].Items[0].Title != "A" {
		t.Errorf("decoded = %+v", decoded)
	}
}
