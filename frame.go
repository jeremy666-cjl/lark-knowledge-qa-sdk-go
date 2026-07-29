package knowledgeqa

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
)

// 本文件实现流式响应的帧解析器。
//
// 真实 wire format（已由真实流量确认）：
//   - Content-Type: text/event-stream
//   - 每帧 = base64(整个 envelope JSON)；帧之间用空行分隔；无 "data:" 前缀
//
// 解析策略：
//   - 用 bufio.Reader 逐行 ReadString('\n')（不用 bufio.Scanner，规避其 64KB 行长上限）
//   - 空行 = 帧边界；帧内多行（base64 可能被切多行）拼接后一次性 base64 解码
//   - 容错：剥离可选 "data:" 前缀与 "\r"，兼容未来可能的标准 SSE 变体
//   - 天然支持：frame 拆分到多次 Read / 一次 Read 含多个 frame / 单帧 > 64KB
//   - 畸形帧（base64 或 JSON 解析失败）→ ErrProtocol，不静默吞

// frameReader 从 io.Reader 逐帧解析 base64 envelope。
type frameReader struct {
	r       *bufio.Reader
	buf     bytes.Buffer // 当前帧的 base64 片段累积
	eofSeen bool         // 底层读到 EOF
}

func newFrameReader(r io.Reader) *frameReader {
	return &frameReader{r: bufio.NewReaderSize(r, 64*1024)}
}

// next 读取并解析下一帧。返回 (envelope, nil)；流正常结束时返回 (nil, nil)。
// 协议错误包装为 *StreamError(KindProtocol)；传输错误（含 context 取消）原样返回。
func (f *frameReader) next() (*Envelope, error) {
	for {
		if f.eofSeen {
			return nil, nil
		}
		line, err := f.r.ReadString('\n')
		content := stripDataPrefix(bytes.TrimSpace([]byte(line)))

		if len(content) > 0 {
			f.buf.Write(content)
		} else if f.buf.Len() > 0 {
			// 空行 = 一帧结束
			return f.finishFrame()
		}
		// content 为空且 buf 也为空：连续空行/头部空行，跳过

		if err != nil {
			if err == io.EOF {
				f.eofSeen = true
				if f.buf.Len() > 0 {
					// 流末尾未以空行收尾的最后一帧
					return f.finishFrame()
				}
				return nil, nil
			}
			// 其他读取错误（可能由 context 取消引起），原样上抛
			return nil, err
		}
	}
}

// finishFrame 解码当前 buf 中的 base64 帧为 envelope。
func (f *frameReader) finishFrame() (*Envelope, error) {
	raw := f.buf.String()
	f.buf.Reset()
	if raw == "" {
		return nil, nil
	}
	dec, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, newProtocolErr("decode base64 frame failed: "+err.Error(), "")
	}
	env := &Envelope{}
	if err := json.Unmarshal(dec, env); err != nil {
		return nil, newProtocolErr("decode envelope json failed: "+err.Error(), "")
	}
	return env, nil
}

// stripDataPrefix 剥离可选的 "data:" / "data: " 前缀，前向兼容标准 SSE 变体（飞书默认无前缀）。
func stripDataPrefix(b []byte) []byte {
	const prefix = "data:"
	if bytes.HasPrefix(b, []byte(prefix)) {
		b = b[len(prefix):]
		b = bytes.TrimLeft(b, " ")
		return b
	}
	return b
}
