package knowledgeqa

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 11. HTTP 非 2xx → ErrTransport。
func TestClient_HTTPNon2xx(t *testing.T) {
	srv := newSSEServer(500, []byte(`{"code":500,"msg":"server error"}`))
	defer srv.Close()
	_, err := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	if !errors.Is(err, ErrTransport) {
		t.Fatalf("want ErrTransport, got %v", err)
	}
}

// 16a. context 取消：流读取返回 context.Canceled，且不泄漏 goroutine。
func TestClient_ContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		env := mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "a"))
		_, _ = w.Write(sseBody(env))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done() // client 断开后退出，避免 goroutine 泄漏
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	st, err := newTestClient(srv).Stream(ctx, &Request{Query: "q"})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	for st.Next() {
	}
	if !errors.Is(st.Err(), context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", st.Err())
	}
	st.Close()
}

// 16b. 主动 Close + 重复 Close 幂等，不 panic。
func TestStream_CloseIdempotent(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "a")),
		mkEnv("2", EventFinished, mkItem(1, ItemDone, ItemMessage, ItemCompleted, "")),
	}
	srv := newSSEServer(200, sseBody(envs...))
	defer srv.Close()
	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "q"})
	st.Close()
	st.Close()
	st.Close()
}

// 17. token provider 失败 + token/secret 不泄漏进错误。
func TestClient_TokenNotLeakedInError(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("server error body"))
	}))
	defer srv.Close()

	c := NewClient("", "app-secret-value",
		WithBaseURL(srv.URL),
		WithTokenProvider(NewStaticTokenProvider("t-secret-token-value")))
	_, err := c.Stream(context.Background(), &Request{Query: "q"})
	if err == nil {
		t.Fatal("want error")
	}
	if gotAuth != "Bearer t-secret-token-value" {
		t.Fatalf("Authorization header not sent correctly: %q", gotAuth)
	}
	if strings.Contains(err.Error(), "t-secret-token-value") {
		t.Fatalf("token leaked into error: %v", err)
	}
	if strings.Contains(err.Error(), "app-secret-value") {
		t.Fatalf("app secret leaked into error: %v", err)
	}
}

type failTokenProvider struct{}

func (failTokenProvider) Token(context.Context) (string, error) {
	return "", errors.New("token endpoint unavailable")
}

func TestClient_TokenProviderFailure(t *testing.T) {
	srv := newSSEServer(200, nil)
	defer srv.Close()
	c := NewClient("app-id", "app-secret-value",
		WithBaseURL(srv.URL),
		WithTokenProvider(failTokenProvider{}))
	_, err := c.Stream(context.Background(), &Request{Query: "q"})
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "app-secret-value") {
		t.Fatalf("secret leaked: %v", err)
	}
}

// 真实流量脱敏回放：toolcall(search) → 空 pending → message done(含 ref 标注)。
func TestStream_RealWorldReplayDesensitized(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, &Response{OutputItems: []*OutputItem{{
			ItemID: 1, Event: ItemAdded, Type: ItemToolCall, Status: ItemInProgress,
			ToolCall: &ToolCallContent{ToolType: ToolBasicWorkFlow,
				Search: &SearchCallContent{Queries: []string{"什么是GPT"}}},
		}}}),
		mkEnv("2", EventPending, &Response{}),
		mkEnv("3", EventPending, &Response{OutputItems: []*OutputItem{{
			ItemID: 1, Event: ItemDone, Type: ItemToolCall, Status: ItemCompleted,
		}}}),
		mkEnv("4", EventFinished, &Response{OutputItems: []*OutputItem{{
			ItemID: 2, Event: ItemDone, Type: ItemMessage, Status: ItemCompleted,
			Text: "GPT 是生成式预训练 Transformer<qa_tag ref_1>。",
			Annotations: []*Annotation{
				{Type: AnnotationRef, Key: "ref_1",
					Ref: &QARefProperty{RefType: QARefEnterprise,
						Enterprise: &EnterpriseReference{
							ID: "fake-id-001", Title: "GPT 简介（虚构）",
							URL: "https://example.com/doc/fake",
						}}},
			},
		}}}),
	}
	srv := newSSEServer(200, sseBody(envs...))
	defer srv.Close()
	st, _ := newTestClient(srv).Stream(context.Background(), &Request{Query: "什么是GPT"})
	defer st.Close()

	var sb strings.Builder
	for st.Next() {
		sb.WriteString(st.TextDelta())
	}
	if err := st.Err(); err != nil {
		t.Fatalf("err: %v", err)
	}
	if !strings.HasPrefix(sb.String(), "GPT 是生成式") {
		t.Fatalf("text got %q", sb.String())
	}
	resp, err := st.FinalResponse()
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.OutputItems) != 2 {
		t.Fatalf("want 2 items, got %d", len(resp.OutputItems))
	}
	if resp.OutputItems[0].Type != ItemToolCall || resp.OutputItems[1].Type != ItemMessage {
		t.Fatalf("item order/type wrong")
	}
	if len(resp.OutputItems[1].Annotations) != 1 {
		t.Fatalf("annotations: %d", len(resp.OutputItems[1].Annotations))
	}
}
