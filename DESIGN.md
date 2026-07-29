# 设计说明（DESIGN）

本文件记录真实 wire format、鉴权集成、状态机与兼容策略，以及关键取舍。协议事实已通过**真实 PPE 流量 + 协议设计文档 + 服务端 EQA IDL + 官方 oapi-sdk-go 源码**四源交叉验证。

## 1. 真实 wire format（已由真实流量确认）

- HTTP：`POST /open-apis/search/v2/knowledge_qa/stream_answer`，响应 `Content-Type: text/event-stream`
- 鉴权：`Authorization: Bearer <tenant_access_token>`（公开 OpenAPI）
- **每帧 = `base64(整个 envelope JSON)`，帧之间用空行分隔，无 `data:` 前缀**。这是飞书自定义 SSE（base64 规避数据内换行干扰分隔），**不是**教科书式标准 SSE（无 `event:`/`id:`/`data:` 多行文本）。
- 解析策略：`bufio.Reader` 逐行 `ReadString('\n')`（不用 `bufio.Scanner`，规避其 64KB 行长上限）；空行 = 帧边界；帧内多行（base64 可能被切多行）拼接后一次性 base64 解码为 envelope。

## 2. 协议结构

```
外层 Envelope: {id, event, data, status_code?, status_message?}
  event ∈ {"pending","finished","failed","heartbeat"}  // 字符串
  data   = JSON 字符串，需二次反序列化为 Response

Response: {answer, reasoning_content, status_code, status_message,
           references, output_items[], extra, BaseResp}

OutputItem: {item_id, event, type, status, text, annotations[],
             error_message, error_code, tool_call, references}
  event ∈ {1=Added, 2=Updated, 3=Done}   // JSON 中为整数
  type  ∈ {1=Message, 2=Reasoning, 3=ToolCall, 4=Reference}
  status ∈ {1=InProgress, 2=Completed, 3=Failed}
```

**关键易错点（命名真实混用，不可改）**：
- 外层 `event` 是字符串；`OutputItem` 的 `event`/`type`/`status` 是**整数**。
- `ImageMeta` 内部字段为 PascalCase（`ImageDriveToken`/`Width`/`Height`）；顶层 `Response.BaseResp` 为 PascalCase；其余多为 snake_case。

## 3. 鉴权集成

官方 `oapi-sdk-go/v3` 的 transport（`core/httptransport.go` → `doSend` → `readResponse`）会把响应体**全量读入内存**，无法承载流式 body；且其 `TokenManager`（含缓存）为包级私有，公开的 `GetTenantAccessTokenBySelfBuiltApp` 每次都请求 token 端点、不带缓存。

因此：
- **流式 body 由本 SDK 用注入的 `http.Client` 直接读取**（不走官方 transport）。
- **token 获取复用官方 `*lark.Client`**（`GetTenantAccessTokenBySelfBuiltApp`），并在其之上**自管一层过期缓存**（`expire - 5min`，`sync.Mutex`），对外抽象为 `TokenProvider` 接口。
- 默认 `NewClient(appID, appSecret)` 创建官方 `*lark.Client` + 默认 provider；也支持 `WithLarkClient` / `WithTokenProvider` / `WithUserAccessToken`。
- 安全：token / app secret 绝不出现在日志或错误文本（仅含 code/msg/request_id，已覆盖测试）。

## 4. 状态机与累积

- **envelope 终态**：`finished`（+ `status_code==0`）= 完整成功；`failed` 或任何非零 `status_code` = 失败；**EOF ≠ 成功**（终态前 EOF → `ErrIncompleteStream`）。
- **item 累积**（`accumulate.go`，参考协议文档官方消费示例）：
  - 每包 ≤ 1 item；按 `item_id` 首次出现顺序保序、不交叉。
  - **full 模式**：`text` 与 `annotations` 整体快照替换。
  - **delta 模式**：`text` 追加；`annotations` 按 `key` 去重后追加；**`ItemDone` 携带的仍可能只是最后一段 delta，按追加处理，绝不覆盖**。
  - 兜底：`Updated`/`Done` 在缺失 `Added` 时按 `Added` 初始化。
- **高层语义**：`Stream`/`Answer` 强制 `enable_agentic_output=true` + `enable_delta_text=true`，`TextDelta()` 只返回最终 Message 的可追加文本（不含 reasoning）。最终 Message 经常只在 `finished` 帧以一次性 `ItemDone` 下发——高层会在此时 yield 一次其文本，避免漏答。
- **高级语义**：`RawStream` 尊重 req 自身设置，`Next()` 在每个业务 item / heartbeat / 终态帧 yield，`Event()` 暴露 reasoning/toolcall/reference/heartbeat/原始数据。

## 5. 前向兼容策略

- `OutputItem`/`Annotation`/`ImageMeta`/`Envelope`/`Response` 自定义 `UnmarshalJSON`，用 `json.RawMessage` 保留原始字节；未知 `ItemType` 的 item 仍可通过 `Raw` 访问，不丢弃。
- 帧解析器剥离可选 `data:` 前缀与 `\r`，兼容未来可能的标准 SSE 变体（飞书默认无前缀）。
- `bufio.Reader` 无行长上限，支持单帧 > 64KB。

## 6. 待确认项（发布前）

- GitHub owner / module path（当前 `github.com/lark-search/...` 占位）。
- License / 版权主体。
- HTTP 请求体个别次要字段名（核心字段已由真实请求体确认；如多轮 `history_messages` 的内部结构以 HTTP 层为准，首联调验证）。
