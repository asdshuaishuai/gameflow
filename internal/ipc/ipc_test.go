package ipc_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"gameflow/internal/ipc"
)

func TestCodecRoundTrip(t *testing.T) {
	var buf strings.Builder
	id := int64(7)
	req := ipc.Frame{ID: &id, Method: "core/hello", Params: json.RawMessage(`{"protocolVersion":1}`)}
	if err := ipc.WriteFrame(&buf, req); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if !strings.HasSuffix(buf.String(), "\n") {
		t.Fatal("帧必须以 \\n 结尾")
	}
	if strings.Count(buf.String(), "\n") != 1 {
		t.Fatalf("一帧必须只有一行: %q", buf.String())
	}

	got, err := ipc.ReadFrame(bufio.NewReader(strings.NewReader(buf.String())))
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if got.Method != "core/hello" || got.ID == nil || *got.ID != 7 {
		t.Fatalf("round-trip 不一致: %+v", got)
	}
	if got.JSONRPC != "2.0" {
		t.Errorf("jsonrpc = %q, want 2.0", got.JSONRPC)
	}
}

func TestReadFrameRejectsOversize(t *testing.T) {
	huge := strings.Repeat("x", ipc.MaxFrameSize+10)
	if _, err := ipc.ReadFrame(bufio.NewReader(strings.NewReader(huge + "\n"))); err == nil {
		t.Fatal("超大帧应被拒绝")
	}
}

// TestServerHandlesRequestAndUnknownMethod 验证请求/响应与错误码。
func TestServerHandlesRequestAndUnknownMethod(t *testing.T) {
	out := &safeBuffer{}

	srv := ipc.NewServer(strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}`+"\n"+
			`{"jsonrpc":"2.0","id":2,"method":"core/nope"}`+"\n",
	), out)

	srv.Handle(ipc.MethodHello, func(ctx context.Context, raw json.RawMessage) (any, error) {
		return map[string]any{"ok": true}, nil
	})

	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background()) }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve 未在输入 EOF 后返回")
	}

	frames := decodeFrames(t, out.String())
	if len(frames) != 2 {
		t.Fatalf("响应帧数 = %d, want 2: %s", len(frames), out.String())
	}
	var hello, unknown ipc.Frame
	for _, f := range frames {
		if f.ID != nil && *f.ID == 1 {
			hello = f
		}
		if f.ID != nil && *f.ID == 2 {
			unknown = f
		}
	}
	if hello.Error != nil || len(hello.Result) == 0 {
		t.Fatalf("hello 响应异常: %+v", hello)
	}
	if unknown.Error == nil || unknown.Error.Code != ipc.CodeMethodNotFound {
		t.Fatalf("未知方法应返回 -32601: %+v", unknown)
	}
}

// TestServerSurvivesMalformedFrame：一条坏行不能弄死 Core。
func TestServerSurvivesMalformedFrame(t *testing.T) {
	out := &safeBuffer{}
	srv := ipc.NewServer(strings.NewReader(
		"not json\n"+
			`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n",
	), out)
	srv.Handle("ping", func(ctx context.Context, raw json.RawMessage) (any, error) {
		return map[string]any{"pong": true}, nil
	})

	if err := srv.Serve(context.Background()); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	frames := decodeFrames(t, out.String())
	var haveParseErr, havePong bool
	for _, f := range frames {
		if f.Error != nil && f.Error.Code == ipc.CodeParseError {
			haveParseErr = true
		}
		if f.ID != nil && *f.ID == 1 && len(f.Result) > 0 {
			havePong = true
		}
	}
	if !haveParseErr {
		t.Error("坏行应产生 -32700 解析错误帧")
	}
	if !havePong {
		t.Error("坏行之后仍应正常处理后续请求")
	}
}

// TestEventSeqMonotonic 验证事件 seq 单调递增（断线补偿的基础）。
func TestEventSeqMonotonic(t *testing.T) {
	out := &safeBuffer{}
	srv := ipc.NewServer(strings.NewReader(""), out)

	for i := 0; i < 3; i++ {
		if err := srv.Notify(ipc.MethodEvent, map[string]any{"type": string(ipc.EventCheckEvaluated), "i": i}); err != nil {
			t.Fatalf("Notify: %v", err)
		}
	}
	if srv.LastSeq() != 3 {
		t.Fatalf("LastSeq = %d, want 3", srv.LastSeq())
	}
	frames := decodeFrames(t, out.String())
	for i, f := range frames {
		if f.Seq != int64(i+1) {
			t.Errorf("第 %d 帧 seq = %d, want %d", i, f.Seq, i+1)
		}
		if f.Method != ipc.MethodEvent {
			t.Errorf("事件方法 = %q", f.Method)
		}
	}
}

func decodeFrames(t *testing.T, raw string) []ipc.Frame {
	t.Helper()
	br := bufio.NewReader(strings.NewReader(raw))
	var out []ipc.Frame
	for {
		f, err := ipc.ReadFrame(br)
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("解析响应帧: %v (raw=%q)", err, raw)
		}
		out = append(out, f)
	}
}

// safeBuffer 是带互斥锁的字符串缓冲（服务端可能从多个 handler goroutine 写）。
type safeBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestCommandsDispatchInOrder 是回归测试：core/command 必须按到达顺序执行。
//
// 曾经每个请求都起 goroutine，导致"create 还没落盘、apply 先去读"的乱序，
// 在没有等待响应的连续命令场景下直接产生错误状态。
func TestCommandsDispatchInOrder(t *testing.T) {
	out := &safeBuffer{}
	srv := ipc.NewServer(strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"core/command","params":{"n":1}}`+"\n"+
			`{"jsonrpc":"2.0","id":2,"method":"core/command","params":{"n":2}}`+"\n"+
			`{"jsonrpc":"2.0","id":3,"method":"core/command","params":{"n":3}}`+"\n",
	), out)

	var mu sync.Mutex
	var order []int
	srv.Handle(ipc.MethodCommand, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p struct {
			N int `json:"n"`
		}
		_ = json.Unmarshal(raw, &p)
		if p.N == 1 {
			// 第一个命令故意慢：如果并发执行，后两个会先完成。
			time.Sleep(20 * time.Millisecond)
		}
		mu.Lock()
		order = append(order, p.N)
		mu.Unlock()
		return map[string]any{"n": p.N}, nil
	})

	if err := srv.Serve(context.Background()); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []int{1, 2, 3}
	if len(order) != len(want) {
		t.Fatalf("处理顺序 = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("处理顺序 = %v, want %v", order, want)
		}
	}
}
