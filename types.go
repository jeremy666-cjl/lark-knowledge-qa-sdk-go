package knowledgeqa

import (
	"encoding/json"
	"strings"
)

// 本文件定义 Knowledge QA OpenAPI 的业务层 Go 类型。
//
// 命名约定（已由真实流量 + 服务端 IDL 四源交叉验证）：
//   - 外层 Envelope.Event 是字符串（pending/finished/failed/heartbeat），见 envelope.go
//   - 本文件中 OutputItem/Annotation 的枚举字段在 JSON 里是【整数】（1/2/3/4），不是字符串
//   - 大多数字段为 snake_case；但 ImageMeta 内部字段为 PascalCase（ImageDriveToken/Width/Height），
//     顶层 Response 的 BaseResp 也是 PascalCase —— 这是服务端真实命名，不可改。
//   - 未知字段与未知 item 类型通过 Raw(json.RawMessage) 保留，保证前向兼容。

// Response 是流式与非流式共用的核心业务响应，由外层 envelope 的 data 字段二次反序列化得到。
type Response struct {
	Answer           string                `json:"answer,omitempty"`            // AI 生成的答案全文（delta 模式下不填充，见 OutputItems）
	ReasoningContent string                `json:"reasoning_content,omitempty"` // 推理/思考过程全文（delta 模式下不填充）
	StatusCode       int                   `json:"status_code,omitempty"`       // 业务状态码（0 = 正常）
	StatusMessage    string                `json:"status_message,omitempty"`    // 业务状态消息
	References       *KnowledgeQaReference `json:"references,omitempty"`        // 汇总引用（企业 + 互联网）
	OutputItems      []*OutputItem         `json:"output_items,omitempty"`      // agentic 结构化输出项
	Extra            map[string]string     `json:"extra,omitempty"`             // 额外信息（如计费相关）
	BaseResp         *BaseResp             `json:"BaseResp,omitempty"`          // 标准 base 响应

	// Raw 保留 data 的原始 JSON 字节，便于访问未来新增的未知字段。
	Raw json.RawMessage `json:"-"`
}

// AnswerText 返回最终回答文本：优先取累积完成的最后一个 Message item 的 text，否则回退到 Answer 字段。
func (r *Response) AnswerText() string {
	if r == nil {
		return ""
	}
	for i := len(r.OutputItems) - 1; i >= 0; i-- {
		if r.OutputItems[i] != nil && r.OutputItems[i].Type == ItemMessage {
			return r.OutputItems[i].Text
		}
	}
	return r.Answer
}

// ReasoningText 返回拼接后的推理过程文本：所有 Reasoning item 的 text 拼接，否则回退到 ReasoningContent。
func (r *Response) ReasoningText() string {
	if r == nil {
		return ""
	}
	var sb strings.Builder
	for _, it := range r.OutputItems {
		if it != nil && it.Type == ItemReasoning {
			sb.WriteString(it.Text)
		}
	}
	if sb.Len() == 0 {
		return r.ReasoningContent
	}
	return sb.String()
}

// BaseResp 对应服务端 base.BaseResp。
type BaseResp struct {
	StatusCode    int               `json:"status_code,omitempty"`
	StatusMessage string            `json:"status_message,omitempty"`
	Extra         map[string]string `json:"extra,omitempty"`
}

// KnowledgeQaReference 为汇总引用（顶层 references 字段）。
type KnowledgeQaReference struct {
	EnterpriseRefs []*EnterpriseReference `json:"enterprise_refs,omitempty"`
	InternetRefs   []*InternetReference   `json:"internet_refs,omitempty"`
}

// EnterpriseReference 企业知识引用（字段名已由真实流量确认）。
type EnterpriseReference struct {
	ID             string            `json:"id,omitempty"`
	SourceType     int               `json:"source_type,omitempty"`
	Title          string            `json:"title,omitempty"`
	Content        string            `json:"content,omitempty"`
	URL            string            `json:"url,omitempty"`
	UpdateTime     int64             `json:"update_time,omitempty"`
	CreateTime     int64             `json:"create_time,omitempty"`
	OwnerName      string            `json:"owner_name,omitempty"`
	SourceTypeName string            `json:"source_type_name,omitempty"`
	Extra          map[string]string `json:"extra,omitempty"`
}

// InternetReference 互联网搜索引用。
type InternetReference struct {
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
	URL     string `json:"url,omitempty"`
}

// OutputItem 是 agentic 结构化输出的核心单元。
type OutputItem struct {
	ItemID       int              `json:"item_id,omitempty"`       // 自增序号（从 1 开始），用于保序
	Event        ItemEvent        `json:"event,omitempty"`         // 生命周期事件（Added/Updated/Done）
	Type         ItemType         `json:"type,omitempty"`          // 输出项类型（Message/Reasoning/ToolCall/Reference）
	Status       ItemStatus       `json:"status,omitempty"`        // 当前状态（InProgress/Completed/Failed）
	Text         string           `json:"text,omitempty"`          // Message/Reasoning 文本，可含 <qa_tag KEY> 内联标签
	Annotations  []*Annotation    `json:"annotations,omitempty"`   // text 中内联标签对应的结构化元数据
	ErrorMessage string           `json:"error_message,omitempty"` // Failed 时的错误信息
	ErrorCode    int              `json:"error_code,omitempty"`    // Failed 时的错误码
	ToolCall     *ToolCallContent `json:"tool_call,omitempty"`     // ToolCall 类型时的工具调用内容
	References   []*QARefProperty `json:"references,omitempty"`    // IDL 扩展字段：当轮搜索引用

	// Raw 保留该 item 的原始 JSON 字节；遇到未知 ItemType 时仍可通过它访问原始内容。
	Raw json.RawMessage `json:"-"`
}

// UnmarshalJSON 解析已知字段并保留原始字节用于前向兼容。
func (o *OutputItem) UnmarshalJSON(data []byte) error {
	type alias OutputItem
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	a.Raw = append(a.Raw[:0], data...)
	*o = OutputItem(a)
	return nil
}

// Annotation 描述 text 中 <qa_tag KEY> 标签对应的结构化元数据。
type Annotation struct {
	Type  AnnotationType   `json:"type,omitempty"` // 标注类型判别器
	Key   string           `json:"key,omitempty"`  // 对应 <qa_tag KEY> 的标识，如 ref_1/img_1/board_1
	Image *QAImageProperty `json:"image,omitempty"`
	Ref   *QARefProperty   `json:"ref,omitempty"`
	Board *QABoardProperty `json:"board,omitempty"`

	Raw json.RawMessage `json:"-"`
}

// UnmarshalJSON 解析已知字段并保留原始字节用于前向兼容。
func (a *Annotation) UnmarshalJSON(data []byte) error {
	type alias Annotation
	var x alias
	if err := json.Unmarshal(data, &x); err != nil {
		return err
	}
	x.Raw = append(x.Raw[:0], data...)
	*a = Annotation(x)
	return nil
}

// QAImageProperty 内联图片属性。
type QAImageProperty struct {
	ImageMeta *ImageMeta `json:"image_meta,omitempty"`
}

// ImageMeta 图片元数据。注意：内部字段为 PascalCase（服务端真实命名）。
type ImageMeta struct {
	ImageDriveToken string `json:"ImageDriveToken,omitempty"`
	Width           int    `json:"Width,omitempty"`
	Height          int    `json:"Height,omitempty"`

	Raw json.RawMessage `json:"-"`
}

// UnmarshalJSON 解析已知字段并保留原始字节用于前向兼容。
func (m *ImageMeta) UnmarshalJSON(data []byte) error {
	type alias ImageMeta
	var x alias
	if err := json.Unmarshal(data, &x); err != nil {
		return err
	}
	x.Raw = append(x.Raw[:0], data...)
	*m = ImageMeta(x)
	return nil
}

// QARefProperty 引用属性（企业/互联网多态）。
type QARefProperty struct {
	RefType    QARefType            `json:"ref_type,omitempty"`
	Enterprise *EnterpriseReference `json:"enterprise,omitempty"`
	Internet   *InternetReference   `json:"internet,omitempty"`
}

// QABoardProperty 内联画板属性。
type QABoardProperty struct {
	Image       *QAImageProperty `json:"image,omitempty"`
	BoardID     string           `json:"board_id,omitempty"`
	BoardType   BoardType        `json:"board_type,omitempty"`
	RawCode     string           `json:"raw_code,omitempty"`
	BoardStatus BoardStatus      `json:"board_status,omitempty"`
}

// ToolCallContent 工具调用内容。
type ToolCallContent struct {
	ToolType ToolType           `json:"tool_type,omitempty"`
	Search   *SearchCallContent `json:"search,omitempty"`
}

// SearchCallContent 知识搜索调用内容。
type SearchCallContent struct {
	Queries    []string         `json:"queries,omitempty"`
	References []*QARefProperty `json:"references,omitempty"`
}

// ===== 枚举（JSON 中为整数）=====

// ItemEvent 描述 item 的生命周期事件。
type ItemEvent int

const (
	ItemEventUnknown ItemEvent = 0
	ItemAdded        ItemEvent = 1 // 新 item 创建，客户端追加
	ItemUpdated      ItemEvent = 2 // 内容更新（文本追加/替换），按 item_id 更新
	ItemDone         ItemEvent = 3 // 到达终态（Completed 或 Failed）
)

func (e ItemEvent) String() string {
	switch e {
	case ItemAdded:
		return "ItemAdded"
	case ItemUpdated:
		return "ItemUpdated"
	case ItemDone:
		return "ItemDone"
	default:
		return "ItemEventUnknown"
	}
}

// ItemType 描述输出项类型。
type ItemType int

const (
	ItemTypeUnknown ItemType = 0
	ItemMessage     ItemType = 1 // 文本回答，可含内联图片/画板/引用标签
	ItemReasoning   ItemType = 2 // 推理 / 思考过程
	ItemToolCall    ItemType = 3 // 工具调用（按 ToolType 区分）
	ItemReference   ItemType = 4 // 引用
)

func (t ItemType) String() string {
	switch t {
	case ItemMessage:
		return "Message"
	case ItemReasoning:
		return "Reasoning"
	case ItemToolCall:
		return "ToolCall"
	case ItemReference:
		return "Reference"
	default:
		return "ItemTypeUnknown"
	}
}

// ItemStatus 描述 item 当前状态。
type ItemStatus int

const (
	ItemStatusUnknown ItemStatus = 0
	ItemInProgress    ItemStatus = 1
	ItemCompleted     ItemStatus = 2
	ItemFailed        ItemStatus = 3
)

func (s ItemStatus) String() string {
	switch s {
	case ItemInProgress:
		return "InProgress"
	case ItemCompleted:
		return "Completed"
	case ItemFailed:
		return "Failed"
	default:
		return "ItemStatusUnknown"
	}
}

// AnnotationType 标注类型。
type AnnotationType int

const (
	AnnotationUnknown AnnotationType = 0
	AnnotationImage   AnnotationType = 1 // 内联图片
	AnnotationRef     AnnotationType = 2 // 引用链接
	AnnotationBoard   AnnotationType = 3 // 内联画板
)

// QARefType 引用类型。
type QARefType int

const (
	QARefTypeUnknown QARefType = 0
	QARefEnterprise  QARefType = 1
	QARefInternet    QARefType = 2
)

// ToolType 工具类型。
type ToolType int

const (
	ToolTypeUnknown   ToolType = 0
	ToolSearch        ToolType = 1 // 知识搜索（企业 + 网络）
	ToolBasicWorkFlow ToolType = 2 // 固定 RAG workflow 搜索
)

// BoardType 画板类型。
type BoardType int

const (
	BoardUnknown   BoardType = 0
	BoardFlowchart BoardType = 1
	BoardMindmap   BoardType = 2
	BoardXYChart   BoardType = 3
	BoardTimeline  BoardType = 4
	BoardSequence  BoardType = 5
	BoardPie       BoardType = 6
	BoardQuadrant  BoardType = 7
)

// BoardStatus 画板状态。
type BoardStatus int

const (
	BoardStatusUnknown    BoardStatus = 0
	BoardStatusGenerating BoardStatus = 1
	BoardStatusDone       BoardStatus = 2
	BoardStatusError      BoardStatus = 3
)
