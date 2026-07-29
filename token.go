package knowledgeqa

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
)

// 本文件实现鉴权抽象与默认 token provider。
//
// 设计原因（详见 DESIGN.md）：官方 oapi-sdk-go/v3 没有公开的「带缓存的 tenant token」API
// （TokenManager 为包级私有；公开的 GetTenantAccessTokenBySelfBuiltApp 每次都会请求 token 端点）。
// 因此本 SDK 复用官方 *lark.Client 的 token 获取能力，并在其之上自管一层过期缓存。
//
// 安全约束：token / app secret 绝不出现在任何错误文本中（错误仅含 code/msg/request_id）。

const tokenExpiryDelta = 5 * time.Minute // 提前刷新，规避边界过期

// TokenProvider 提供 access token，用于 HTTP 请求的 Authorization 头。
type TokenProvider interface {
	Token(ctx context.Context) (string, error)
}

// larkTokenProvider 基于官方 *lark.Client 获取并缓存 tenant access token。
type larkTokenProvider struct {
	client    *lark.Client
	appID     string
	appSecret string

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// NewLarkTokenProvider 用官方 *lark.Client 与应用凭据构造带缓存的 tenant token provider。
// appID/appSecret 为调用官方 GetTenantAccessTokenBySelfBuiltApp 所需（官方 API 要求显式传入）。
func NewLarkTokenProvider(client *lark.Client, appID, appSecret string) TokenProvider {
	return &larkTokenProvider{client: client, appID: appID, appSecret: appSecret}
}

func (p *larkTokenProvider) Token(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := time.Now()
	if p.token != "" && now.Before(p.expiresAt) {
		return p.token, nil
	}

	resp, err := p.client.GetTenantAccessTokenBySelfBuiltApp(ctx, &larkcore.SelfBuiltTenantAccessTokenReq{
		AppID:     p.appID,
		AppSecret: p.appSecret,
	})
	if err != nil {
		// err 为网络/传输错误，不含 appSecret/token。
		return "", fmt.Errorf("knowledgeqa: get tenant access token failed: %w", err)
	}
	if !resp.Success() {
		// resp.Code/Msg 为业务错误码与描述，不含 token/secret。
		return "", fmt.Errorf("knowledgeqa: get tenant access token failed: code=%d msg=%q request_id=%q",
			resp.Code, resp.Msg, resp.RequestId())
	}
	if resp.TenantAccessToken == "" {
		return "", errors.New("knowledgeqa: tenant access token is empty")
	}

	expire := time.Duration(resp.Expire) * time.Second
	if expire > tokenExpiryDelta {
		expire -= tokenExpiryDelta
	}
	p.token = resp.TenantAccessToken
	p.expiresAt = now.Add(expire)
	return p.token, nil
}

// staticTokenProvider 返回固定 token（适用于已持有 user access token 等场景）。
type staticTokenProvider struct {
	token string
}

// NewStaticTokenProvider 用固定 token 构造 provider。
func NewStaticTokenProvider(token string) TokenProvider {
	return &staticTokenProvider{token: token}
}

func (s *staticTokenProvider) Token(_ context.Context) (string, error) {
	if s.token == "" {
		return "", errors.New("knowledgeqa: static access token is empty")
	}
	return s.token, nil
}
