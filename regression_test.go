package knowledgeqa

// 本文件为 Codex 对抗性审查发现的回归用例，锁定以下不变量：
//   - Close 可中断一个阻塞中的 Next，不死锁、不泄漏（high: shutdown deadlock）
//   - output_items 中的 nil 元素归类为 ErrProtocol，不 panic（high: nil item panic）
//   - 任意帧（含 pending）的非零 status_code 都是致命，终态 Success 仅在状态校验后置真（high: false success）
//   - Stream/RawStream 不修改调用方传入的 Request（medium: request mutation）
//   - 协议错误（畸形帧）保留 KindProtocol，不被重分类为 transport（medium: error misclassification）
//
// 说明：Codex 另两项 high —— 国际版 token 路由、模块路径占位 —— 已分别通过「移除 Lark 支持、token/流共用
// 同一 Base URL」与「等待 GitHub 仓库名后再定 module path（用户明确要求保留占位）」处理，不在本文件覆盖。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// high: Close 必须能中断一个正在阻塞读的 Next。
func TestRegression_CloseInterruptsBlockedNext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		// 发一帧后永久阻塞，直到 client 断开连接
		env := mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "a"))
		_, _ = w.Write(sseBody(env))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	st, err := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	firstNext := make(chan struct{})
	nextDone := make(chan bool, 1)
	go func() {
		if !st.Next() {
			nextDone <- false
			return
		}
		close(firstNext)      // 第一次 Next 成功（读到 pending 帧）
		nextDone <- st.Next() // 第二次 Next 进入阻塞读，应被 Close 中断
	}()

	<-firstNext // 等第一次 Next 完成，确保第二次已开始阻塞
	st.Close()  // 此时必须能立即获取锁并取消 context

	select {
	case r := <-nextDone:
		if r {
			t.Fatal("Next after Close must return false")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close deadlocked: could not interrupt blocked Next")
	}
}

// high: output_items 含 nil 元素 → ErrProtocol，不 panic。
func TestRegression_NullOutputItemIsProtocolError(t *testing.T) {
	env := mkEnv("1", EventPending, &Response{OutputItems: []*OutputItem{nil}})
	srv := newSSEServer(200, sseBody(env))
	defer srv.Close()

	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	defer st.Close()
	for st.Next() {
	}
	if !errors.Is(st.Err(), ErrProtocol) {
		t.Fatalf("want ErrProtocol for nil output item, got %v", st.Err())
	}
}

// high: 终态帧（finished）带非零 status_code → ErrBusiness，且 RawStream 的 Event.Success=false。
func TestRegression_TerminalNonZeroStatusIsFailure(t *testing.T) {
	resp := &Response{StatusCode: 100010, StatusMessage: "invalid param"}
	env := mkEnv("1", EventFinished, resp) // finished 但业务码非零
	srv := newSSEServer(200, sseBody(env))
	defer srv.Close()

	st, _ := newTestClient(srv).RawStream(context.Background(), &Request{Query: "q"})
	defer st.Close()

	var terminal *Event
	for st.Next() {
		if ev := st.Event(); ev != nil && ev.Kind == KindTerminal {
			terminal = ev
		}
	}
	if !errors.Is(st.Err(), ErrBusiness) {
		t.Fatalf("want ErrBusiness for terminal nonzero status, got %v", st.Err())
	}
	if terminal == nil {
		t.Fatal("no terminal event yielded")
	}
	if terminal.Success {
		t.Fatal("terminal Success must be false when status_code != 0")
	}
}

// high: pending 帧的非零 status_code 也是致命，且后续零码 finished 不会把流「救回」成功。
func TestRegression_PendingNonZeroStatusIsBusinessError(t *testing.T) {
	pending := mkEnv("1", EventPending, &Response{StatusCode: 999, StatusMessage: "mid failure"})
	finished := mkEnv("2", EventFinished, &Response{}) // 随后到达的零码 finished
	srv := newSSEServer(200, sseBody(pending, finished))
	defer srv.Close()

	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	defer st.Close()
	for st.Next() {
	}
	if !errors.Is(st.Err(), ErrBusiness) {
		t.Fatalf("want ErrBusiness from pending nonzero status, got %v", st.Err())
	}
}

// medium: Stream 不得修改调用方传入的 Request（强制 flag / 默认 scope 只作用于副本）。
func TestRegression_StreamDoesNotMutateRequest(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "a")),
		mkEnv("2", EventFinished, mkItem(1, ItemDone, ItemMessage, ItemCompleted, "")),
	}
	srv := newSSEServer(200, sseBody(envs...))
	defer srv.Close()

	req := &Request{Query: "q"}
	_, err := newTestClient(srv).Stream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if req.EnableAgenticOutput || req.EnableDeltaText || req.KnowledgeScope != "" {
		t.Fatalf("Stream must not mutate caller Request: agentic=%v delta=%v scope=%q",
			req.EnableAgenticOutput, req.EnableDeltaText, req.KnowledgeScope)
	}
}

// medium: 畸形帧（非法 base64）→ ErrProtocol，且不得同时匹配 ErrTransport。
func TestRegression_ProtocolErrorNotTransport(t *testing.T) {
	srv := newSSEServer(200, []byte("!!!not-base64!!!\n\n"))
	defer srv.Close()

	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	defer st.Close()
	for st.Next() {
	}
	err := st.Err()
	if !errors.Is(err, ErrProtocol) {
		t.Fatalf("want ErrProtocol for malformed frame, got %v", err)
	}
	if errors.Is(err, ErrTransport) {
		t.Fatalf("protocol error must not match ErrTransport: %v", err)
	}
}
