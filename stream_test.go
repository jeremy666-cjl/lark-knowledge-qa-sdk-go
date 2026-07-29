package knowledgeqa

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// 1. 正常 delta 流：Added→Updated→Done→finished，TextDelta 拼接得到完整文本。
func TestStream_DeltaTextAccumulates(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "Hello")),
		mkEnv("2", EventPending, mkItem(1, ItemUpdated, ItemMessage, ItemInProgress, ", ")),
		mkEnv("3", EventPending, mkItem(1, ItemDone, ItemMessage, ItemCompleted, "world!")),
		mkEnv("4", EventFinished, mkItem(1, ItemDone, ItemMessage, ItemCompleted, "")),
	}
	srv := newSSEServer(200, sseBody(envs...))
	defer srv.Close()
	st, err := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var sb strings.Builder
	for st.Next() {
		sb.WriteString(st.TextDelta())
	}
	if err := st.Err(); err != nil {
		t.Fatalf("err: %v", err)
	}
	if got := sb.String(); got != "Hello, world!" {
		t.Fatalf("delta text got %q", got)
	}
	resp, err := st.FinalResponse()
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.AnswerText(); got != "Hello, world!" {
		t.Fatalf("answer got %q", got)
	}
}

// 2,3. 多 item 顺序保持；reasoning/toolcall 不进 TextDelta，但进入 FinalResponse。
func TestStream_MultiItemsTextDeltaIsMessageOnly(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemReasoning, ItemInProgress, "thinking")),
		mkEnv("2", EventPending, mkItem(1, ItemDone, ItemReasoning, ItemCompleted, "")),
		mkEnv("3", EventPending, &Response{OutputItems: []*OutputItem{{
			ItemID: 2, Event: ItemAdded, Type: ItemToolCall, Status: ItemInProgress,
			ToolCall: &ToolCallContent{ToolType: ToolSearch, Search: &SearchCallContent{Queries: []string{"q"}}},
		}}}),
		mkEnv("4", EventPending, mkItem(3, ItemAdded, ItemMessage, ItemInProgress, "ans")),
		mkEnv("5", EventFinished, mkItem(3, ItemDone, ItemMessage, ItemCompleted, "")),
	}
	srv := newSSEServer(200, sseBody(envs...))
	defer srv.Close()
	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	defer st.Close()

	var sb strings.Builder
	for st.Next() {
		sb.WriteString(st.TextDelta())
	}
	if got := sb.String(); got != "ans" {
		t.Fatalf("TextDelta must be message-only, got %q", got)
	}
	resp, err := st.FinalResponse()
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.OutputItems) != 3 {
		t.Fatalf("want 3 items, got %d", len(resp.OutputItems))
	}
	if resp.OutputItems[0].Type != ItemReasoning || resp.OutputItems[1].Type != ItemToolCall || resp.OutputItems[2].Type != ItemMessage {
		t.Fatalf("item order/type wrong")
	}
	if resp.ReasoningText() != "thinking" {
		t.Fatalf("reasoning got %q", resp.ReasoningText())
	}
}

// 4. annotations 端到端：按 key 去重并保持首次顺序，进入 FinalResponse。
func TestStream_AnnotationsDedupInFinalResponse(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "x", mkAnn(AnnotationRef, "ref_1"))),
		mkEnv("2", EventPending, mkItem(1, ItemUpdated, ItemMessage, ItemInProgress, "y",
			mkAnn(AnnotationRef, "ref_1"), mkAnn(AnnotationImage, "img_1"))),
		mkEnv("3", EventFinished, mkItem(1, ItemDone, ItemMessage, ItemCompleted, "z")),
	}
	srv := newSSEServer(200, sseBody(envs...))
	defer srv.Close()
	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	defer st.Close()
	for st.Next() {
	}
	resp, err := st.FinalResponse()
	if err != nil {
		t.Fatal(err)
	}
	anns := resp.OutputItems[0].Annotations
	if len(anns) != 2 || anns[0].Key != "ref_1" || anns[1].Key != "img_1" {
		t.Fatalf("annotations dedup/order wrong: %+v", anns)
	}
}

// 5. full 模式快照替换（RawStream，delta 关闭）。
func TestStream_FullModeReplaceViaRawStream(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "a")),
		mkEnv("2", EventPending, mkItem(1, ItemUpdated, ItemMessage, ItemInProgress, "ab")),
		mkEnv("3", EventFinished, mkItem(1, ItemDone, ItemMessage, ItemCompleted, "abc")),
	}
	srv := newSSEServer(200, sseBody(envs...))
	defer srv.Close()
	st, _ := newTestClient(srv).RawStream(context.Background(), &Request{Query: "q"})
	defer st.Close()
	for st.Next() {
	}
	resp, err := st.FinalResponse()
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.AnswerText(); got != "abc" {
		t.Fatalf("full replace got %q", got)
	}
}

// 8. heartbeat：高层忽略；RawStream 作为高级事件暴露。
func TestStream_HeartbeatHighLevelIgnoredAndRawExposed(t *testing.T) {
	hb1 := mkEnv("1", EventHeartbeat, nil)
	hb1.Data = "{}"
	hb2 := mkEnv("3", EventHeartbeat, nil)
	hb2.Data = "{}"
	envs := []*Envelope{
		hb1,
		mkEnv("2", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "a")),
		hb2,
		mkEnv("4", EventFinished, mkItem(1, ItemDone, ItemMessage, ItemCompleted, "")),
	}
	body := sseBody(envs...)

	// 高层：TextDelta 只见 "a"，heartbeat 不 yield
	srv := newSSEServer(200, body)
	defer srv.Close()
	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	var sb strings.Builder
	for st.Next() {
		sb.WriteString(st.TextDelta())
	}
	st.Close()
	if got := sb.String(); got != "a" {
		t.Fatalf("high-level text got %q", got)
	}

	// 高级 RawStream：能看到 heartbeat 事件
	srv2 := newSSEServer(200, body)
	defer srv2.Close()
	st2, _ := newTestClient(srv2).RawStream(context.Background(), &Request{Query: "q"})
	defer st2.Close()
	var kinds []EventKind
	for st2.Next() {
		kinds = append(kinds, st2.Event().Kind)
	}
	// 期望序列：Heartbeat, Item, Heartbeat, Terminal
	if len(kinds) != 4 || kinds[0] != KindHeartbeat || kinds[2] != KindHeartbeat || kinds[3] != KindTerminal {
		t.Fatalf("raw kinds: %v", kinds)
	}
}

// 9. pending 空包（data 无 output_items）被正确跳过。
func TestStream_PendingEmptyPackageSkipped(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, &Response{}), // data="{}"
		mkEnv("2", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "a")),
		mkEnv("3", EventFinished, mkItem(1, ItemDone, ItemMessage, ItemCompleted, "")),
	}
	srv := newSSEServer(200, sseBody(envs...))
	defer srv.Close()
	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	defer st.Close()
	var sb strings.Builder
	for st.Next() {
		sb.WriteString(st.TextDelta())
	}
	if got := sb.String(); got != "a" {
		t.Fatalf("got %q", got)
	}
}

// 10. failed 终态 → ErrStreamFailed；非零 status_code finished → ErrBusiness。
func TestStream_FailedAndBusinessErrors(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		env := mkEnv("1", EventFailed, nil)
		env.StatusCode = 500
		env.StatusMessage = "internal error"
		srv := newSSEServer(200, sseBody(env))
		defer srv.Close()
		st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
		defer st.Close()
		for st.Next() {
		}
		if !errors.Is(st.Err(), ErrStreamFailed) {
			t.Fatalf("want ErrStreamFailed, got %v", st.Err())
		}
		if _, err := st.FinalResponse(); err == nil {
			t.Fatalf("FinalResponse should fail on failed")
		}
	})

	t.Run("non-zero status_code", func(t *testing.T) {
		resp := &Response{StatusCode: 100010, StatusMessage: "invalid param"}
		env := mkEnv("1", EventFinished, resp)
		srv := newSSEServer(200, sseBody(env))
		defer srv.Close()
		st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
		defer st.Close()
		for st.Next() {
		}
		if !errors.Is(st.Err(), ErrBusiness) {
			t.Fatalf("want ErrBusiness, got %v", st.Err())
		}
	})
}

// 12. 终态前 EOF → ErrIncompleteStream。
func TestStream_IncompleteOnEOFBeforeTerminal(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "a")),
		mkEnv("2", EventPending, mkItem(1, ItemUpdated, ItemMessage, ItemInProgress, "b")),
		// 故意没有 finished
	}
	srv := newSSEServer(200, sseBody(envs...))
	defer srv.Close()
	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	defer st.Close()
	for st.Next() {
	}
	if !errors.Is(st.Err(), ErrIncompleteStream) {
		t.Fatalf("want ErrIncompleteStream, got %v", st.Err())
	}
}

// 13. 畸形内层 data → ErrProtocol。
func TestStream_MalformedInnerData(t *testing.T) {
	env := &Envelope{ID: "1", Event: EventPending, Data: "{not valid json"}
	srv := newSSEServer(200, sseBody(env))
	defer srv.Close()
	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	defer st.Close()
	for st.Next() {
	}
	if !errors.Is(st.Err(), ErrProtocol) {
		t.Fatalf("want ErrProtocol, got %v", st.Err())
	}
}

// 18. Answer 阻塞拿最终结果 + AnswerText 便捷视图。
func TestAnswer_BlockingFinalResponse(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "Hello ")),
		mkEnv("2", EventPending, mkItem(1, ItemUpdated, ItemMessage, ItemInProgress, "World")),
		mkEnv("3", EventFinished, mkItem(1, ItemDone, ItemMessage, ItemCompleted, "")),
	}
	srv := newSSEServer(200, sseBody(envs...))
	defer srv.Close()
	resp, err := newTestClient(srv).Answer(context.Background(), &Request{Query: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.AnswerText() != "Hello World" {
		t.Fatalf("got %q", resp.AnswerText())
	}
}
