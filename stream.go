package knowledgeqa

import (
	"context"
	"errors"
	"io"
	"sync"
)

// 本文件实现 Stream 对象，对外暴露高层与高级两套消费语义。
//
// 高层（由 Client.Stream / Client.Answer 创建，highLevel=true）：
//   - 强制 agentic + delta
//   - Next() 仅在「最终 Message 的可追加文本」有更新时返回 true
//   - TextDelta() 返回当前帧 Message item 的 delta 文本（不含 reasoning）
//
// 高级（由 Client.RawStream 创建，highLevel=false）：
//   - Next() 在每个业务 item / heartbeat / 终态帧返回 true
//   - Event() 暴露 reasoning / toolcall / reference / heartbeat / 原始 envelope 与 raw item
//
// 并发约束（重要）：
//   - Next() 为单读者接口，不可在多个 goroutine 并发调用（它驱动底层流读取）。
//   - TextDelta / Event / Err / FinalResponse / Close 可与 Next 并发调用，也可相互并发。
//   - Close() 可中断一个阻塞中的 Next()：阻塞读期间不持有 s.mu，Close 能立即取消 context。

// EventKind 高级事件的语义类别。
type EventKind int

const (
	KindItem      EventKind = iota // 业务 item 帧（reasoning/toolcall/message/reference）
	KindHeartbeat                  // 保活包
	KindTerminal                   // finished/failed 终态
)

// Event 是供高级用户消费的 typed 事件。
type Event struct {
	Kind       EventKind
	Item       *OutputItem // 当前帧的 item（KindItem 时；可能为 nil）
	Envelope   *Envelope   // 原始外层 envelope
	Data       *Response   // 解析后的 data（heartbeat 时为空 Response）
	IsTerminal bool        // 是否终态帧
	Success    bool        // 终态时是否真正成功（已校验 status_code）
}

// Stream 是流式响应句柄。务必调用 Close 释放资源（幂等）。
type Stream struct {
	frames    *frameReader
	acc       *itemAccumulator
	body      io.Closer
	cancel    context.CancelFunc
	requestID string
	highLevel bool

	mu           sync.Mutex
	closed       bool
	terminal     bool
	success      bool
	err          error
	current      *Event
	lastData     *Response
	finalEnv     *Envelope
	msgDeltaText string
}

func newStream(frames *frameReader, body io.Closer, cancel context.CancelFunc, requestID string, highLevel, deltaMode bool) *Stream {
	return &Stream{
		frames:    frames,
		acc:       newItemAccumulator(deltaMode),
		body:      body,
		cancel:    cancel,
		requestID: requestID,
		highLevel: highLevel,
		lastData:  &Response{},
	}
}

// Next 推进到下一个对调用方有意义的事件。返回 false 表示流结束（随后用 Err() 取错误、FinalResponse() 取结果）。
//
// 阻塞读取期间不持有内部状态锁，因此 Close 可并发中断正在进行的 Next。
func (s *Stream) Next() bool {
	s.mu.Lock()
	if s.closed || s.terminal || s.err != nil {
		s.mu.Unlock()
		return false
	}
	s.mu.Unlock()

	for {
		// 关键：阻塞读不持锁，Close 可在此期间取消 context 并立即返回
		env, err := s.frames.next()

		s.mu.Lock()
		if s.closed {
			// Close 已被调用，丢弃本次结果
			s.mu.Unlock()
			return false
		}
		if err != nil {
			s.recordReadErr(err)
			s.mu.Unlock()
			return false
		}
		if env == nil {
			// EOF 但未见终态 → 不完整
			if s.err == nil {
				s.err = newIncompleteErr(s.requestID)
			}
			s.mu.Unlock()
			return false
		}
		yield := s.processEnvelope(env) // 调用者已持锁
		stopped := s.terminal || s.err != nil
		s.mu.Unlock()
		if yield {
			return true
		}
		if stopped {
			// 终态已到达（高层可能无 Message 文本可 yield）或已产生错误：停止推进，避免误读 EOF
			return false
		}
	}
}

// processEnvelope 处理一个 envelope（调用者必须已持有 s.mu）。返回是否向调用方 yield。
func (s *Stream) processEnvelope(env *Envelope) bool {
	switch env.Event {
	case EventHeartbeat:
		if s.highLevel {
			return false
		}
		s.current = &Event{Kind: KindHeartbeat, Envelope: env, Data: &Response{}}
		return true
	case EventFinished, EventFailed:
		return s.handleTerminal(env)
	default:
		return s.applyBusiness(env)
	}
}

// applyBusiness 解析业务包 data、累积 item；返回是否向调用方 yield。
func (s *Stream) applyBusiness(env *Envelope) bool {
	resp, err := env.DecodeData()
	if err != nil {
		s.err = newProtocolErr("decode data failed: "+err.Error(), s.requestID)
		return false
	}
	s.lastData = resp

	// 任意帧的非零 status_code（envelope/response/baseResp）都视为致命（DESIGN.md 不变量）
	if code, msg := extractStatus(env, resp); code != 0 {
		s.err = newBusinessErr(code, msg, s.requestID)
		return false
	}

	if len(resp.OutputItems) == 0 {
		return false // 空 pending 包：跳过
	}
	item := resp.OutputItems[0]
	if item == nil {
		s.err = newProtocolErr("output_items contains nil entry", s.requestID)
		return false
	}
	s.acc.apply(item)

	if s.highLevel {
		if item.Type != ItemMessage {
			return false // 高层只关心 Message 文本
		}
		s.msgDeltaText = item.Text
	}
	s.current = &Event{Kind: KindItem, Item: item, Envelope: env, Data: resp}
	return true
}

// handleTerminal 处理 finished/failed 终态帧。
func (s *Stream) handleTerminal(env *Envelope) bool {
	s.terminal = true
	s.finalEnv = env

	resp, err := env.DecodeData()
	if err != nil {
		s.err = newProtocolErr("decode terminal data failed: "+err.Error(), s.requestID)
		return false
	}
	s.lastData = resp
	if len(resp.OutputItems) > 0 && resp.OutputItems[0] != nil {
		s.acc.apply(resp.OutputItems[0])
	}

	code, msg := extractStatus(env, resp)
	// 先校验状态，再决定 Success；failed 或任意非零码都视为失败
	if env.Event == EventFailed {
		s.success = false
		s.err = newFailedErr(code, msg, s.requestID)
	} else if code != 0 {
		s.success = false
		s.err = newBusinessErr(code, msg, s.requestID)
	} else {
		s.success = true
	}

	if s.highLevel {
		// 终态帧常携带最终 Message（一次性 ItemDone，无单独 Added/Updated）。
		// 成功时向高层 yield 一次其文本，避免漏掉最终回答。
		if s.err == nil {
			for _, it := range resp.OutputItems {
				if it != nil && it.Type == ItemMessage && it.Text != "" {
					s.msgDeltaText = it.Text
					s.current = &Event{Kind: KindItem, Item: it, Envelope: env, Data: resp}
					return true
				}
			}
		}
		return false
	}
	s.current = &Event{Kind: KindTerminal, Envelope: env, Data: resp, IsTerminal: true, Success: s.success}
	return true
}

func (s *Stream) recordReadErr(err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		s.err = err // context 取消：直接透传，支持 errors.Is(err, context.Canceled)
		return
	}
	// 已分类错误（如 frameReader 产生的 protocol 错误）保留原 Kind，仅补 requestID
	var se *StreamError
	if errors.As(err, &se) {
		if se.RequestID == "" {
			se.RequestID = s.requestID
		}
		s.err = se
		return
	}
	s.err = newTransportErr(err, s.requestID)
}

// TextDelta 返回当前帧最终 Message 的可直接追加文本（高层语义；不含 reasoning）。
func (s *Stream) TextDelta() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.msgDeltaText
}

// Event 返回当前 typed 事件，供高级用户读取 reasoning/toolcall/reference/heartbeat/原始数据。
func (s *Stream) Event() *Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// Err 返回流结束后的错误（transport/protocol/business/incomplete/failed/canceled）。
func (s *Stream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// FinalResponse 返回累积完成的最终结果。仅在完整 finished（且无非零 status_code）后成功；否则返回相应错误。
func (s *Stream) FinalResponse() (*Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.err != nil {
		return nil, s.err
	}
	if !s.terminal {
		return nil, newIncompleteErr(s.requestID)
	}

	resp := s.lastData
	if resp == nil {
		resp = &Response{}
	}
	out := *resp // 浅拷贝以避免修改缓存对象
	out.OutputItems = s.acc.build()
	return &out, nil
}

// Close 幂等地释放响应体并取消上下文。
// 取消 context 会中断正在进行的阻塞 Next，从而保证不泄漏连接/goroutine。
func (s *Stream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	cancel := s.cancel
	body := s.body
	s.mu.Unlock() // 先释放锁，避免与 Next 互相阻塞

	if cancel != nil {
		cancel()
	}
	if body != nil {
		_ = body.Close()
	}
	return nil
}

// extractStatus 从 envelope / response / baseResp 中提取首个非零状态码及其消息。
func extractStatus(env *Envelope, resp *Response) (int, string) {
	if env != nil && env.StatusCode != 0 {
		return env.StatusCode, env.StatusMessage
	}
	if resp != nil {
		if resp.StatusCode != 0 {
			return resp.StatusCode, resp.StatusMessage
		}
		if resp.BaseResp != nil && resp.BaseResp.StatusCode != 0 {
			return resp.BaseResp.StatusCode, resp.BaseResp.StatusMessage
		}
	}
	return 0, ""
}
