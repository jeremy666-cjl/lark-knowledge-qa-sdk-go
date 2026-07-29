package knowledgeqa

import (
	"errors"
	"fmt"
)

// 本文件定义可被 errors.Is 判断的错误体系。
//
// 调用方可以这样区分错误来源：
//
//	if errors.Is(err, knowledgeqa.ErrIncompleteStream) { ... } // 终态前 EOF
//	if errors.Is(err, knowledgeqa.ErrStreamFailed) { ... }     // event=failed
//	if errors.Is(err, knowledgeqa.ErrBusiness) { ... }         // 非零 status_code
//	if errors.Is(err, knowledgeqa.ErrProtocol) { ... }         // 畸形帧
//	if errors.Is(err, knowledgeqa.ErrTransport) { ... }        // HTTP/网络
//	if errors.Is(err, context.Canceled) { ... }                // context 取消（直接透传）
//
// 安全约束：token / app secret 绝不出现在任何错误文本中。

var (
	// ErrIncompleteStream: 流在收到 finished 终态前结束（EOF）。
	ErrIncompleteStream = errors.New("knowledgeqa: stream ended before finished event")
	// ErrTransport: 网络/HTTP 层错误。
	ErrTransport = errors.New("knowledgeqa: transport error")
	// ErrProtocol: 帧解析错误（base64 或 JSON 畸形）。
	ErrProtocol = errors.New("knowledgeqa: protocol error")
	// ErrBusiness: 业务层非零 status_code。
	ErrBusiness = errors.New("knowledgeqa: business error")
	// ErrStreamFailed: 外层 event=failed。
	ErrStreamFailed = errors.New("knowledgeqa: stream failed")
)

// ErrorKind 错误类别。
type ErrorKind int

const (
	KindTransport ErrorKind = iota
	KindProtocol
	KindBusiness
	KindStreamFailed
	KindIncomplete
)

// StreamError 携带上文信息的流错误，实现 Unwrap 以支持 errors.Is。
type StreamError struct {
	Kind          ErrorKind
	StatusCode    int // 业务/失败状态码
	StatusMessage string
	RequestID     string // 取自响应头 x-tt-logid
	Err           error  // 底层错误（如 transport 的原始错误）
}

func (e *StreamError) Error() string {
	msg := e.StatusMessage
	if msg == "" && e.Err != nil {
		msg = e.Err.Error()
	}
	if e.StatusCode != 0 {
		return fmt.Sprintf("knowledgeqa: %s (status_code=%d, message=%q, request_id=%q)",
			kindName(e.Kind), e.StatusCode, msg, e.RequestID)
	}
	return fmt.Sprintf("knowledgeqa: %s (message=%q, request_id=%q)", kindName(e.Kind), msg, e.RequestID)
}

func (e *StreamError) Unwrap() error {
	switch e.Kind {
	case KindTransport:
		if e.Err != nil {
			return errors.Join(ErrTransport, e.Err)
		}
		return ErrTransport
	case KindProtocol:
		return ErrProtocol
	case KindBusiness:
		return ErrBusiness
	case KindStreamFailed:
		return ErrStreamFailed
	case KindIncomplete:
		return ErrIncompleteStream
	default:
		return e.Err
	}
}

func kindName(k ErrorKind) string {
	switch k {
	case KindTransport:
		return "transport error"
	case KindProtocol:
		return "protocol error"
	case KindBusiness:
		return "business error"
	case KindStreamFailed:
		return "stream failed"
	case KindIncomplete:
		return "incomplete stream"
	default:
		return "unknown error"
	}
}

func newTransportErr(err error, requestID string) *StreamError {
	return &StreamError{Kind: KindTransport, Err: err, RequestID: requestID}
}

func newProtocolErr(msg, requestID string) *StreamError {
	return &StreamError{Kind: KindProtocol, StatusMessage: msg, RequestID: requestID}
}

func newBusinessErr(code int, msg, requestID string) *StreamError {
	return &StreamError{Kind: KindBusiness, StatusCode: code, StatusMessage: msg, RequestID: requestID}
}

func newFailedErr(code int, msg, requestID string) *StreamError {
	return &StreamError{Kind: KindStreamFailed, StatusCode: code, StatusMessage: msg, RequestID: requestID}
}

func newIncompleteErr(requestID string) *StreamError {
	return &StreamError{Kind: KindIncomplete, RequestID: requestID}
}
