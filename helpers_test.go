package knowledgeqa

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
)

// ===== 测试辅助：构造 envelope / item / SSE body / httptest server =====

func mkEnv(id string, event StreamEvent, data any) *Envelope {
	s := ""
	if data != nil {
		b, _ := json.Marshal(data)
		s = string(b)
	}
	return &Envelope{ID: id, Event: event, Data: s}
}

func mkItem(id int, ev ItemEvent, typ ItemType, st ItemStatus, text string, anns ...*Annotation) *Response {
	return &Response{OutputItems: []*OutputItem{{
		ItemID: id, Event: ev, Type: typ, Status: st, Text: text, Annotations: anns,
	}}}
}

func mkAnn(typ AnnotationType, key string) *Annotation {
	return &Annotation{Type: typ, Key: key}
}

// sseBody 将若干 envelope 编码为飞书 SSE 响应体：每帧 base64(envelope JSON) + 空行分隔。
func sseBody(envs ...*Envelope) []byte {
	var buf bytes.Buffer
	for _, e := range envs {
		b, _ := json.Marshal(e)
		buf.WriteString(base64.StdEncoding.EncodeToString(b))
		buf.WriteString("\n\n")
	}
	return buf.Bytes()
}

// newSSEServer 启动一个返回给定 SSE body 的 httptest.Server。
func newSSEServer(status int, body []byte) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("X-Tt-Logid", "logid-test")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
}

// newTestClient 构造指向 httptest.Server 的 Client（静态 token，避免真实鉴权）。
func newTestClient(server *httptest.Server) *Client {
	return NewClient("", "", WithBaseURL(server.URL), WithTokenProvider(NewStaticTokenProvider("t-test-token")))
}

// chunkReader 把一段字节按预设 chunk 逐块返回，用于模拟"frame 被拆到多次 Read"。
type chunkReader struct {
	chunks [][]byte
	i      int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if c.i >= len(c.chunks) {
		return 0, io.EOF
	}
	n := copy(p, c.chunks[c.i])
	c.i++
	return n, nil
}

func chunked(b []byte, size int) [][]byte {
	var out [][]byte
	for i := 0; i < len(b); i += size {
		end := i + size
		if end > len(b) {
			end = len(b)
		}
		out = append(out, b[i:end])
	}
	return out
}
