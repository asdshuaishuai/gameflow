package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"sync"
	"sync/atomic"
)

// Handler 处理一个请求；返回值会被序列化为 result。
type Handler func(ctx context.Context, params json.RawMessage) (any, error)

// Server 是一端（通常是 Core）的 JSON-RPC 服务端：
// 读取 stdin 请求、写 stdout 响应与事件通知。
type Server struct {
	br *bufio.Reader
	bw *bufio.Writer

	mu       sync.RWMutex
	handlers map[string]Handler

	wmu sync.Mutex // 串行化写，避免并发帧交错

	seq atomic.Int64 // 事件序号，单调递增

	// eventSink 是可选的事件落盘钩子（docs/06 §3.7 事件日志）。
	// 装配在 Notify 里而不是各调用点：45 个调用点分别写日志必然漏，
	// 而 Notify 是唯一出口。
	eventSink func(seq int64, payload map[string]any)

	closeOnce sync.Once
	closed    chan struct{}
}

// NewServer 构造服务端。r 通常是 os.Stdin，w 通常是 os.Stdout。
func NewServer(r io.Reader, w io.Writer) *Server {
	return &Server{
		br:       bufio.NewReaderSize(r, 64*1024),
		bw:       bufio.NewWriterSize(w, 64*1024),
		handlers: make(map[string]Handler),
		closed:   make(chan struct{}),
	}
}

// Handle 注册一个方法。
func (s *Server) Handle(method string, h Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[method] = h
}

// Serve 进入读取循环，直到对端关闭 stdin 或 ctx 结束。
//
// 请求在独立 goroutine 中处理（agent 连接等操作可能耗时），
// 但所有写操作由 wmu 串行化，保证帧不交错。
func (s *Server) Serve(ctx context.Context) error {
	defer s.close()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		f, err := ReadFrame(s.br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil // 正常关闭（Wails 关闭 stdin）
			}
			// 单帧错误不应终止整个 Core：回一条错误并继续。
			_ = s.writeFrame(Frame{Error: &RPCError{Code: CodeParseError, Message: err.Error()}})
			continue
		}

		if f.Method == "" {
			// 对端发来的响应（如 core/preview/result）：M0 忽略。
			continue
		}

		// 命令必须按到达顺序串行处理：状态机是单写者，若并发执行，
		// "create 还没落盘、apply 先去读"这类乱序会直接产生错误状态。
		// 其余方法（如 state/get、hello）可以并发。
		if f.Method == MethodCommand {
			s.dispatch(ctx, f)
			continue
		}

		wg.Add(1)
		go func(f Frame) {
			defer wg.Done()
			s.dispatch(ctx, f)
		}(f)
	}
}

// callHandler 调用处理器并捕获 panic（转成 error）。
func (s *Server) callHandler(ctx context.Context, f Frame, h Handler) (res any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &RPCError{
				Code: CodeInternalError,
				Message: fmt.Sprintf("处理器内部错误（已捕获 panic，服务继续运行）: %v\n方法=%s\n栈:\n%s",
					r, f.Method, debug.Stack()),
			}
		}
	}()
	return h(ctx, f.Params)
}

func (s *Server) dispatch(ctx context.Context, f Frame) {
	s.mu.RLock()
	h, ok := s.handlers[f.Method]
	s.mu.RUnlock()

	if !ok {
		s.respondError(f.ID, CodeMethodNotFound, "未知方法: "+f.Method)
		return
	}

	// 处理器 panic 必须转成结构化错误，而不是让整个进程消失。
	//
	// 实测教训（第 68 轮）：`milestone.go` 一处 st.CurrentGate.Revision 的 nil 解引用
	// 让 Core 进程 SIGSEGV 崩溃，表现为 IPC 连接关闭——测试框架报成
	// "输出提前关闭"或"等待超时"，与根因距离极远，排查花了 3 轮。
	//
	// 服务端进程不应该因为单个请求的 bug 就整体消失：
	// 转成 CodeInternalError 后，调用方能拿到明确失败，其他阶段/会话不受影响。
	res, err := s.callHandler(ctx, f, h)
	if err != nil {
		var re *RPCError
		if errors.As(err, &re) {
			s.respondError(f.ID, re.Code, re.Message)
			return
		}
		s.respondError(f.ID, CodeInternalError, err.Error())
		return
	}

	raw, err := json.Marshal(res)
	if err != nil {
		s.respondError(f.ID, CodeInternalError, "序列化结果失败: "+err.Error())
		return
	}
	if f.ID == nil {
		return // 通知不需要响应
	}
	_ = s.writeFrame(Frame{ID: f.ID, Result: raw})
}

func (s *Server) respondError(id *int64, code int, msg string) {
	if id == nil {
		return
	}
	_ = s.writeFrame(Frame{ID: id, Error: &RPCError{Code: code, Message: msg}})
}

// Notify 发送一条事件通知，自动分配单调递增 seq。
// SetEventSink 装配事件落盘钩子。传入 nil 表示关闭。
//
// 钩子的错误**不影响事件发送**：日志是旁路能力，
// 它的故障不应该让主流程（UI 更新）失败。
func (s *Server) SetEventSink(fn func(seq int64, payload map[string]any)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.eventSink = fn
}

func (s *Server) Notify(method string, params any) error {
	// 事件类型封闭性校验（docs/03 §2.3）：未登记的 type 一律拒绝写入。
	// 只有在 method 是 core/event 且 params 里带 type 时才校验，
	// 响应/其他通知不走这条规则。
	if method == MethodEvent {
		if m, ok := params.(map[string]any); ok {
			if typ, has := m["type"].(string); has {
				if verr := ValidateEventType(typ); verr != nil {
					return verr
				}
			}
		}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	seq := s.seq.Add(1)

	// 落盘（仅事件帧，且仅在装配了 sink 时）。
	if method == MethodEvent {
		if m, ok := params.(map[string]any); ok {
			s.mu.RLock()
			sink := s.eventSink
			s.mu.RUnlock()
			if sink != nil {
				// 复制一份再交给 sink：调用方可能在之后改动 map。
				cp := make(map[string]any, len(m))
				for k, v := range m {
					cp[k] = v
				}
				cp["seq"] = seq
				sink(seq, cp)
			}
		}
	}
	return s.writeFrame(Frame{Method: method, Params: raw, Seq: seq})
}

// NotifyWithSeq 用显式 seq 发送（用于重放/补偿），并把内部计数器推进到该值之后。
func (s *Server) NotifyWithSeq(seq int64, method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	for {
		cur := s.seq.Load()
		if cur >= seq {
			break
		}
		if s.seq.CompareAndSwap(cur, seq) {
			break
		}
	}
	return s.writeFrame(Frame{Method: method, Params: raw, Seq: seq})
}

// LastSeq 返回已发送的最大事件序号（重连补偿用）。
func (s *Server) LastSeq() int64 { return s.seq.Load() }

func (s *Server) writeFrame(f Frame) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if err := WriteFrame(s.bw, f); err != nil {
		return err
	}
	// 交互式契约：每一帧立即送达对端。缓冲只在批量场景下有意义，
	// 而壳/UI 需要即时响应，卡缓冲会表现为"Core 没反应"。
	return s.bw.Flush()
}

// Flush 把缓冲的帧刷给对端。Serve 循环外调用方（如测试）可显式使用。
func (s *Server) Flush() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.bw.Flush()
}

// Done 在服务端关闭后关闭。
func (s *Server) Done() <-chan struct{} { return s.closed }

// close 只关闭一次，并把缓冲区刷出去。
func (s *Server) close() {
	s.closeOnce.Do(func() {
		_ = s.Flush()
		close(s.closed)
	})
}
