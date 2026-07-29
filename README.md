# Lark Knowledge QA SDK for Go

一个对飞书 / Lark Knowledge QA 流式 OpenAPI 的业务封装：调用方无需理解流式外层 envelope、heartbeat、`pending`/`finished`/`failed`、`output_items`、full/delta 两种模式、annotation 去重与 EOF 终态校验——只需消费答案文本，结束后取得最终结构化结果。

> 本 SDK 是 [Knowledge QA Stream Answer OpenAPI](https://open.larkoffice.com/document/search-v2/knowledge_qa/stream_answer) 的非官方业务封装。

## 安装

> module path 中的 owner `lark-search` 当前为占位名,正式发布前会替换为最终 GitHub owner。

```bash
go get github.com/lark-search/lark-knowledge-qa-sdk-go
```

要求 Go ≥ 1.20。

## 最短流式示例

```go
package main

import (
	"context"
	"fmt"
	"log"

	knowledgeqa "github.com/lark-search/lark-knowledge-qa-sdk-go"
)

func main() {
	client := knowledgeqa.NewClient("cli_xxx", "app_secret_xxx")
	ctx := context.Background()

	stream, err := client.Stream(ctx, &knowledgeqa.Request{
		Query: "飞书知识问答是什么？",
	})
	if err != nil {
		log.Fatal(err)
	}
	defer stream.Close()

	for stream.Next() {
		fmt.Print(stream.TextDelta()) // 只追加最终回答文本，不含 reasoning
	}
	if err := stream.Err(); err != nil {
		log.Fatal(err)
	}

	result, err := stream.FinalResponse()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.AnswerText())
}
```

`Stream` 默认强制开启 agentic + delta 文本模式，`TextDelta()` 返回可直接追加的最终回答文本。

## 三层 API

| 入口 | 适用 | 说明 |
|---|---|---|
| `Answer(ctx, req)` | 只要最终结果 | 阻塞拿完整 `*Response`，内部开 Stream 并消费完所有事件 |
| `Stream(ctx, req)` | 流式打字机效果 | 消费 `TextDelta()`，结束后取 `FinalResponse()` |
| `RawStream(ctx, req)` + `Event()` | 高级 | 读 reasoning / toolcall / reference / heartbeat / 原始 envelope |

```go
// 1. 只要最终答案
resp, err := client.Answer(ctx, &knowledgeqa.Request{Query: "什么是 GPT？"})
fmt.Println(resp.AnswerText())
```

高级事件（reasoning、工具调用、引用、heartbeat、原始数据）的完整用法见 [`examples/events`](examples/events/main.go)。

## 错误处理

所有错误都可通过 `errors.Is` 判断来源：

```go
stream, err := client.Stream(ctx, req)
if err != nil { /* 建立连接/token 失败 */ }

for stream.Next() { /* ... */ }

if err := stream.Err(); err != nil {
	switch {
	case errors.Is(err, knowledgeqa.ErrIncompleteStream): // 流在 finished 前结束
	case errors.Is(err, knowledgeqa.ErrStreamFailed):     // 外层 event=failed
	case errors.Is(err, knowledgeqa.ErrBusiness):         // 非零业务 status_code
	case errors.Is(err, knowledgeqa.ErrProtocol):         // 帧/base64/JSON 畸形
	case errors.Is(err, knowledgeqa.ErrTransport):        // HTTP 非 2xx / 网络
	case errors.Is(err, context.Canceled):                // context 取消
	}
}
```

携带上下文的 `*knowledgeqa.StreamError` 提供 `StatusCode` / `StatusMessage` / `RequestID`（取自响应头 `x-tt-logid`）。token 与 app secret 绝不会出现在任何错误文本中。

## 配置

```go
client := knowledgeqa.NewClient(appID, appSecret,
	knowledgeqa.WithHTTPClient(myHTTPClient), // 自定义读流客户端
	knowledgeqa.WithUserAccessToken("u-xxx"),  // 高级：静态 user access token
)
```

- `WithBaseURL`：自定义 Base URL（默认飞书 `FeishuBaseURL`；token 获取与流式读取使用同一域名）。当前仅支持飞书。
- `WithHTTPClient`：注入自定义 `*http.Client`（用于读取流式响应）。
- `WithLarkClient` / `WithTokenProvider` / `WithUserAccessToken`：自定义鉴权（详见 DESIGN.md）。

## License

待确认（发布前确认版权主体）。
