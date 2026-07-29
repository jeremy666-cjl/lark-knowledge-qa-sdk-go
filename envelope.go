package knowledgeqa

import "encoding/json"

// StreamEvent 是外层 envelope 的 event 字段取值（字符串，区别于 item 枚举的整数）。
type StreamEvent string

const (
	EventPending   StreamEvent = "pending"   // 中间业务包，流仍在进行
	EventFinished  StreamEvent = "finished"  // 正常终态
	EventFailed    StreamEvent = "failed"    // 异常终态
	EventHeartbeat StreamEvent = "heartbeat" // 保活包，data 通常为 "{}"
)

// Envelope 是流式响应的外层包装。流式响应体由若干个 base64 编码的 Envelope JSON 帧组成（见 frame.go）。
type Envelope struct {
	ID            string      `json:"id"`                    // 包序列号
	Event         StreamEvent `json:"event"`                 // pending/finished/failed/heartbeat
	Data          string      `json:"data"`                  // JSON 序列化的 Response（需二次反序列化）
	StatusCode    int         `json:"status_code,omitempty"` // 外层状态码（成功流常 omitempty）
	StatusMessage string      `json:"status_message,omitempty"`

	// Raw 保留整个 envelope 的原始 JSON 字节。
	Raw json.RawMessage `json:"-"`
}

// UnmarshalJSON 解析已知字段并保留原始字节用于前向兼容。
func (e *Envelope) UnmarshalJSON(data []byte) error {
	type alias Envelope
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	a.Raw = append(a.Raw[:0], data...)
	*e = Envelope(a)
	return nil
}

// IsTerminal 返回该事件是否为终态（finished/failed）。
func (e *Envelope) IsTerminal() bool {
	return e != nil && (e.Event == EventFinished || e.Event == EventFailed)
}

// DecodeData 将 Data 二次反序列化为 Response，并保留原始字节。
// 当 data 内未携带 status_code 而 envelope 外层携带时，以外层为准（失败包常见）。
func (e *Envelope) DecodeData() (*Response, error) {
	resp := &Response{}
	if e == nil || e.Data == "" || e.Data == "{}" {
		if e != nil && resp.StatusCode == 0 && e.StatusCode != 0 {
			resp.StatusCode = e.StatusCode
			resp.StatusMessage = e.StatusMessage
		}
		return resp, nil
	}
	if err := json.Unmarshal([]byte(e.Data), resp); err != nil {
		return nil, err
	}
	resp.Raw = append(resp.Raw[:0], []byte(e.Data)...)
	if resp.StatusCode == 0 && e.StatusCode != 0 {
		resp.StatusCode = e.StatusCode
		resp.StatusMessage = e.StatusMessage
	}
	return resp, nil
}
