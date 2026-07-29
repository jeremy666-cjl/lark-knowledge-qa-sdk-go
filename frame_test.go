package knowledgeqa

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestFrameReader_BasicMultipleFrames(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "hello")),
		mkEnv("2", EventFinished, mkItem(1, ItemDone, ItemMessage, ItemCompleted, "hello")),
	}
	fr := newFrameReader(bytes.NewReader(sseBody(envs...)))
	for i, want := range envs {
		got, err := fr.next()
		if err != nil || got == nil {
			t.Fatalf("frame %d: got=%v err=%v", i, got, err)
		}
		if got.ID != want.ID || got.Event != want.Event {
			t.Fatalf("frame %d: id=%s event=%s, want %s/%s", i, got.ID, got.Event, want.ID, want.Event)
		}
	}
	got, err := fr.next()
	if err != nil || got != nil {
		t.Fatalf("after end: got=%v err=%v", got, err)
	}
}

func TestFrameReader_MultiLineBase64(t *testing.T) {
	env := mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "x"))
	b, _ := json.Marshal(env)
	enc := base64.StdEncoding.EncodeToString(b)
	half := len(enc) / 2
	body := enc[:half] + "\n" + enc[half:] + "\n\n" // base64 被切成两行
	fr := newFrameReader(strings.NewReader(body))
	got, err := fr.next()
	if err != nil || got == nil {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if got.ID != "1" {
		t.Fatalf("id=%s", got.ID)
	}
}

func TestFrameReader_DataPrefixStripped(t *testing.T) {
	env := mkEnv("1", EventHeartbeat, nil)
	b, _ := json.Marshal(env)
	enc := base64.StdEncoding.EncodeToString(b)
	body := "data:" + enc + "\n\n" // 标准 SSE 前缀，应被兼容剥离
	fr := newFrameReader(strings.NewReader(body))
	got, err := fr.next()
	if err != nil || got == nil {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if got.Event != EventHeartbeat {
		t.Fatalf("event=%s", got.Event)
	}
}

func TestFrameReader_CarriageReturn(t *testing.T) {
	env := mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "x"))
	b, _ := json.Marshal(env)
	enc := base64.StdEncoding.EncodeToString(b)
	body := enc + "\r\n\r\n" // CRLF 行尾
	fr := newFrameReader(strings.NewReader(body))
	got, err := fr.next()
	if err != nil || got == nil {
		t.Fatalf("got=%v err=%v", got, err)
	}
}

func TestFrameReader_ChunkedAcrossReads(t *testing.T) {
	envs := []*Envelope{
		mkEnv("1", EventPending, mkItem(1, ItemAdded, ItemMessage, ItemInProgress, "a")),
		mkEnv("2", EventFinished, nil),
	}
	body := sseBody(envs...)
	fr := newFrameReader(&chunkReader{chunks: chunked(body, 3)}) // 每 3 字节一次 Read
	var got []*Envelope
	for {
		e, err := fr.next()
		if err != nil {
			t.Fatalf("err=%v", err)
		}
		if e == nil {
			break
		}
		got = append(got, e)
	}
	if len(got) != 2 {
		t.Fatalf("got %d frames, want 2", len(got))
	}
}

func TestFrameReader_Over64KB(t *testing.T) {
	big := strings.Repeat("飞书知识问答", 8000) // 远超 64 KiB
	if len(big) < 64*1024 {
		t.Fatalf("fixture too small: %d", len(big))
	}
	env := mkEnv("1", EventFinished, mkItem(1, ItemDone, ItemMessage, ItemCompleted, big))
	fr := newFrameReader(bytes.NewReader(sseBody(env)))
	got, err := fr.next()
	if err != nil || got == nil {
		t.Fatalf("got=%v err=%v", got, err)
	}
	resp, err := got.DecodeData()
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.OutputItems[0].Text) != len(big) {
		t.Fatalf("text len=%d want=%d", len(resp.OutputItems[0].Text), len(big))
	}
}

func TestFrameReader_MalformedFrames(t *testing.T) {
	cases := map[string]string{
		"non-base64":      "!!!not-base64!!!\n\n",
		"base64-not-json": base64.StdEncoding.EncodeToString([]byte("{not json")) + "\n\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			fr := newFrameReader(strings.NewReader(body))
			_, err := fr.next()
			if !errors.Is(err, ErrProtocol) {
				t.Fatalf("expected ErrProtocol, got %v", err)
			}
		})
	}
}
