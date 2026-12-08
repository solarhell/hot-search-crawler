package source

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/enetx/g"
	"github.com/enetx/surf"
)

// defaultTimeout 单次 HTTP 请求的超时。三个平台的接口都在国内，
// 20 秒足够覆盖 TLS 握手和偶发抖动。
const defaultTimeout = 20 * time.Second

// headerReferer 是各平台都要求携带的来源页请求头。
const headerReferer = "Referer"

// Option 调整数据源的请求方式。
type Option func(*sourceConfig)

// sourceConfig 是数据源的请求配置。
type sourceConfig struct {
	endpoint   string
	httpClient *http.Client
}

// WithEndpoint 替换平台接口地址，例如指向自建代理或测试服务器。
func WithEndpoint(endpoint string) Option {
	return func(c *sourceConfig) { c.endpoint = endpoint }
}

// WithHTTPClient 改用标准库 [http.Client] 发起请求。
//
// 默认使用模拟 Chrome TLS/HTTP2 指纹的客户端；设置后不再模拟指纹，
// 适用于测试或由调用方自行控制传输层的场景。
func WithHTTPClient(client *http.Client) Option {
	return func(c *sourceConfig) { c.httpClient = client }
}

func newSourceConfig(endpoint string, opts []Option) sourceConfig {
	cfg := sourceConfig{endpoint: endpoint, httpClient: nil}
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}

type requestOptions struct {
	// impersonate 使用 Chrome 的 TLS/HTTP2 指纹。微博和抖音会对
	// 明显的 Go 客户端特征返回空数据或风控页。
	impersonate bool
	headers     map[string]string
}

// httpStatusError 表示服务端返回了非 2xx 状态码。
type httpStatusError struct {
	StatusCode int
	Body       string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Body)
}

// getBody 发起 GET 请求并返回响应体。统一处理请求错误、读取错误和状态码。
func getBody(ctx context.Context, cfg sourceConfig, opts requestOptions) ([]byte, error) {
	if cfg.httpClient != nil {
		return getBodyStd(ctx, cfg.httpClient, cfg.endpoint, opts)
	}
	return getBodySurf(ctx, cfg.endpoint, opts)
}

func getBodySurf(ctx context.Context, url string, opts requestOptions) ([]byte, error) {
	builder := surf.NewClient().Builder().Timeout(defaultTimeout)
	if opts.impersonate {
		builder = builder.Impersonate().Chrome()
	}

	client := builder.Build().Unwrap()
	defer func() { _ = client.Close() }()

	req := client.Get(g.String(url)).WithContext(ctx)
	for key, value := range opts.headers {
		req = req.AddHeaders(key, value)
	}

	resp := req.Do()
	if resp.IsErr() {
		return nil, fmt.Errorf("请求失败: %w", resp.Err())
	}

	ok := resp.Ok()
	body := ok.Body.String()
	if body.IsErr() {
		return nil, fmt.Errorf("读取响应体失败: %w", body.Err())
	}

	data := []byte(body.Ok())
	return checkStatus(int(ok.StatusCode), data)
}

func getBodyStd(ctx context.Context, client *http.Client, url string, opts requestOptions) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("构造请求失败: %w", err)
	}
	for key, value := range opts.headers {
		req.Header.Add(key, value)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取响应体失败: %w", err)
	}
	return checkStatus(resp.StatusCode, data)
}

func checkStatus(statusCode int, data []byte) ([]byte, error) {
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return nil, &httpStatusError{
			StatusCode: statusCode,
			Body:       truncate(string(data), 512),
		}
	}
	return data, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
