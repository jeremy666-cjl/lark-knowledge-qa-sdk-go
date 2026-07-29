package knowledgeqa

// 本文件定义 Knowledge QA 请求结构。
//
// 字段命名以 HTTP OAPI 层为准（snake_case），核心字段（query/knowledge_scope/
// enable_agentic_output/enable_delta_text/enterprise_knowledge_source 等）已由真实请求体确认。
// 个别次要字段（如 history_messages 的内部结构）以 HTTP 层为准，首联调时验证。

// 知识范围取值。
const (
	ScopeEnterprise = "enterprise"
	ScopeInternet   = "internet"
	ScopeHybrid     = "hybrid"
	ScopeLLM        = "llm"
)

// Request 描述一次 Knowledge QA 请求。
type Request struct {
	// 基础参数
	Query          string `json:"query"`                     // 查询问题（必填）
	KnowledgeScope string `json:"knowledge_scope,omitempty"` // enterprise/internet/hybrid/llm
	ModelType      string `json:"model_type,omitempty"`      // 模型类型
	SessionID      string `json:"session_id,omitempty"`      // 会话 ID（多轮上下文）

	// 知识源
	EnterpriseKnowledgeSource *EnterpriseKnowledgeSource `json:"enterprise_knowledge_source,omitempty"`

	// 开关
	EnableImage         bool             `json:"enable_image,omitempty"`          // 图文混排答案
	EnableSmall2Big     bool             `json:"enable_small2big,omitempty"`      // small2big 开关
	EnableProcessStatus bool             `json:"enable_process_status,omitempty"` // 返回思考过程事件
	HistoryMessages     []HistoryMessage `json:"history_messages,omitempty"`      // 历史对话（多轮）

	// Agentic 结构化输出（高层 Stream/Answer 会强制开启，调用方无需手动设置）
	EnableAgenticOutput bool `json:"enable_agentic_output,omitempty"` // true 时响应含 output_items
	EnableDeltaText     bool `json:"enable_delta_text,omitempty"`     // 增量文本模式（需同时开启 agentic）

	// 高级
	SkipFinalAnswer bool `json:"skip_final_answer,omitempty"` // 跳过最终答案生成（仅用于高级场景）
}

// EnterpriseKnowledgeSource 企业知识源配置。
type EnterpriseKnowledgeSource struct {
	Space       *KnowledgeSourceEntry `json:"space,omitempty"`
	Wiki        *KnowledgeSourceEntry `json:"wiki,omitempty"`
	Message     *KnowledgeSourceEntry `json:"message,omitempty"`
	HelpdeskFAQ *KnowledgeSourceEntry `json:"helpdesk_faq,omitempty"`
	Lingo       *KnowledgeSourceEntry `json:"lingo,omitempty"`
	Mail        *KnowledgeSourceEntry `json:"mail,omitempty"`
	Approval    *KnowledgeSourceEntry `json:"approval,omitempty"`
}

// KnowledgeSourceEntry 单个知识源开关。
// 注意：DisableSearchLink 在真实请求体中为 PascalCase。
type KnowledgeSourceEntry struct {
	Searchable        bool `json:"searchable"`
	DisableSearchLink bool `json:"DisableSearchLink,omitempty"`
}

// HistoryMessage 历史对话消息（多轮上下文）。
// 字段名以 HTTP 层为准（首联调时验证）。
type HistoryMessage struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
}
