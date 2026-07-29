package knowledgeqa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	lark "github.com/larksuite/oapi-sdk-go/v3"
)

// 飞书 OpenAPI 基础域名（本 SDK 当前仅支持飞书）。
const (
	FeishuBaseURL = "https://open.feishu.cn"

	streamPath = "/open-apis/search/v2/knowledge_qa/stream_answer"
)

// Client 是 Knowledge QA 流式 SDK 客户端。
//
// 流式响应体由本 Client 直接用 http.Client 读取（官方 oapi-sdk-go 的 transport 会把响应体
// 全量读入内存，无法承载流式 body）；token 获取复用官方 *lark.Client（详见 token.go / DESIGN.md）。
type Client struct {
	tokenProvider TokenProvider
	httpClient    *http.Client
	baseURL       string
}

// Option 用于配置 Client。
type Option func(*clientConfig)

type clientConfig struct {
	larkClient      *lark.Client
	tokenProvider   TokenProvider
	httpClient      *http.Client
	baseURL         string
	userAccessToken string
}

// WithHTTPClient 注入用于读取流式响应的 http.Client。
func WithHTTPClient(c *http.Client) Option {
	return func(cfg *clientConfig) { cfg.httpClient = c }
}

// WithBaseURL 设置 Base URL（默认 FeishuBaseURL）。
// 注意：token 获取与流式读取使用同一个 Base URL，保证区域一致。
func WithBaseURL(baseURL string) Option {
	return func(cfg *clientConfig) { cfg.baseURL = baseURL }
}

// WithLarkClient 注入已配置的官方 *lark.Client，用于 token 获取。
// 其 Open Base URL 需与本 Client 的 BaseURL 保持一致。
func WithLarkClient(c *lark.Client) Option {
	return func(cfg *clientConfig) { cfg.larkClient = c }
}

// WithTokenProvider 注入自定义 TokenProvider，覆盖默认的官方 SDK tenant token provider。
func WithTokenProvider(p TokenProvider) Option {
	return func(cfg *clientConfig) { cfg.tokenProvider = p }
}

// WithUserAccessToken 使用静态 user access token 鉴权（高级用法）。
func WithUserAccessToken(token string) Option {
	return func(cfg *clientConfig) { cfg.userAccessToken = token }
}

// NewClient 创建客户端。appID/appSecret 为应用凭据，默认用于获取 tenant access token。
func NewClient(appID, appSecret string, opts ...Option) *Client {
	cfg := &clientConfig{
		httpClient: http.DefaultClient,
		baseURL:    FeishuBaseURL,
	}
	for _, o := range opts {
		o(cfg)
	}
	if cfg.httpClient == nil {
		cfg.httpClient = http.DefaultClient
	}
	if cfg.baseURL == "" {
		cfg.baseURL = FeishuBaseURL
	}

	switch {
	case cfg.tokenProvider != nil:
		// 用户自定义优先
	case cfg.userAccessToken != "":
		cfg.tokenProvider = NewStaticTokenProvider(cfg.userAccessToken)
	default:
		lc := cfg.larkClient
		if lc == nil {
			// token 端点与流式端点使用同一 Base URL，避免区域/域名不一致
			lc = lark.NewClient(appID, appSecret, lark.WithOpenBaseUrl(cfg.baseURL))
		}
		cfg.tokenProvider = NewLarkTokenProvider(lc, appID, appSecret)
	}

	return &Client{
		tokenProvider: cfg.tokenProvider,
		httpClient:    cfg.httpClient,
		baseURL:       cfg.baseURL,
	}
}

// Stream 开启高层流式响应：强制 enable_agentic_output=true + enable_delta_text=true。
// 普通用户只需：for stream.Next() { write(stream.TextDelta()) }，结束后取 FinalResponse()。
// 不会修改调用方传入的 Request。
func (c *Client) Stream(ctx context.Context, req *Request) (*Stream, error) {
	cp := cloneRequest(req)
	cp.EnableAgenticOutput = true
	cp.EnableDeltaText = true
	return c.doStream(ctx, cp, true)
}

// RawStream 开启高级流式响应：尊重 req 自身的 agentic/delta 设置（默认 full 模式），
// 并通过 Stream.Event() 暴露 reasoning/toolcall/reference/heartbeat/原始数据。
// 不会修改调用方传入的 Request。
func (c *Client) RawStream(ctx context.Context, req *Request) (*Stream, error) {
	return c.doStream(ctx, cloneRequest(req), false)
}

// Answer 阻塞获取最终完整结果（内部开 Stream 并消费完所有事件）。
func (c *Client) Answer(ctx context.Context, req *Request) (*Response, error) {
	stream, err := c.Stream(ctx, req)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	for stream.Next() {
	}
	if err := stream.Err(); err != nil {
		return nil, err
	}
	return stream.FinalResponse()
}

func (c *Client) doStream(ctx context.Context, req *Request, highLevel bool) (*Stream, error) {
	if req.Query == "" {
		return nil, errors.New("knowledgeqa: query is required")
	}
	if req.KnowledgeScope == "" {
		req.KnowledgeScope = ScopeEnterprise
	}

	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("knowledgeqa: marshal request: %w", err)
	}

	token, err := c.tokenProvider.Token(ctx)
	if err != nil {
		return nil, err
	}

	// 可取消的 context：Close 时取消，确保不泄漏连接/goroutine
	streamCtx, cancel := context.WithCancel(ctx)
	httpReq, err := http.NewRequestWithContext(streamCtx, http.MethodPost, c.baseURL+streamPath, bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, fmt.Errorf("knowledgeqa: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		cancel()
		return nil, newTransportErr(err, "")
	}
	requestID := resp.Header.Get("X-Tt-Logid")
	if requestID == "" {
		requestID = resp.Header.Get("x-tt-logid")
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := readShortBody(resp.Body)
		resp.Body.Close()
		cancel()
		return nil, newTransportErr(fmt.Errorf("http status %d: %s", resp.StatusCode, msg), requestID)
	}

	frames := newFrameReader(resp.Body)
	return newStream(frames, resp.Body, cancel, requestID, highLevel, req.EnableDeltaText), nil
}

// cloneRequest 返回 Request 的副本，后续仅修改副本，避免影响调用方对象（防 data race）。
func cloneRequest(req *Request) *Request {
	if req == nil {
		return &Request{}
	}
	cp := *req
	return &cp
}

// readShortBody 读取有限长度的响应体用于错误信息（不含 token；token 仅在请求头）。
func readShortBody(r io.Reader) string {
	const limit = 512
	b, _ := io.ReadAll(io.LimitReader(r, limit))
	return string(b)
}
