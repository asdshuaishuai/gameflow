// Package ipc 实现 Wails Go 壳 ↔ 独立 Go Core 之间的 stdio NDJSON 契约
// （docs/02 §2.3）。
//
// 契约要点：
//   - 每行一个 UTF-8 JSON 对象，`\n` 分隔；禁止 JSON-RPC batch。
//   - Wails → Core：core/hello、core/command、core/state/get、core/preview/result
//   - Core → Wails：core/event、core/state、core/preview/request
//   - 事件带单调递增 seq；断线重连带最后 seq 请求补偿。
package ipc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ProtocolVersion 是壳与 Core 的契约版本。双方必须一致。
const ProtocolVersion = 1

// 方法名（docs/02 §2.3）。
const (
	MethodHello       = "core/hello"
	MethodCommand     = "core/command"
	MethodStateGet    = "core/state/get"
	MethodEvent       = "core/event"
	MethodState       = "core/state"
	MethodPreviewReq  = "core/preview/request"
	MethodPreviewRslt = "core/preview/result"
)

// 标准 JSON-RPC 2.0 错误码。
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// MaxFrameSize 是单帧上限。超限视为协议错误，防止一条坏行吃光内存。
const MaxFrameSize = 8 << 20 // 8 MiB

// Frame 是线上的一行。请求/响应/通知共用同一结构。
type Frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
	// Seq 仅用于 Core → Wails 的事件通知。
	Seq int64 `json:"seq,omitempty"`
}

// RPCError 是 JSON-RPC 错误对象。
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return "<nil>"
	}
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// ErrFrameTooLarge 表示单帧超过 MaxFrameSize。
var ErrFrameTooLarge = errors.New("ipc: 帧超过大小上限")

// ReadFrame 读取一行并解析。返回 io.EOF 表示对端关闭。
func ReadFrame(r *bufio.Reader) (Frame, error) {
	line, err := r.ReadBytes('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && len(line) > 0 {
			// 容忍最后一行没有换行符（对端直接关闭）。
			return parseFrame(line)
		}
		return Frame{}, err
	}
	if len(line) > MaxFrameSize {
		return Frame{}, ErrFrameTooLarge
	}
	return parseFrame(line)
}

func parseFrame(line []byte) (Frame, error) {
	var f Frame
	if err := json.Unmarshal(line, &f); err != nil {
		return Frame{}, fmt.Errorf("ipc: 解析帧: %w", err)
	}
	if f.JSONRPC == "" {
		f.JSONRPC = "2.0"
	}
	return f, nil
}

// WriteFrame 写一行（自动补 `\n`）。
func WriteFrame(w io.Writer, f Frame) error {
	if f.JSONRPC == "" {
		f.JSONRPC = "2.0"
	}
	b, err := json.Marshal(f)
	if err != nil {
		return fmt.Errorf("ipc: 序列化帧: %w", err)
	}
	b = append(b, '\n')
	if _, err := w.Write(b); err != nil {
		return fmt.Errorf("ipc: 写帧: %w", err)
	}
	return nil
}
