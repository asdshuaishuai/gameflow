// Package eventlog 实现 docs/06 §3.7 的事件日志（events/*.jsonl）。
//
// 为什么需要它：docs/03 §3.6 G10 要求"所有门禁事件进事件日志"——
// 没有持久化日志时，**事后无法追溯"这个阶段当时为什么被判 pass"**。
// 阶段文档只有最终状态，门禁报告只保留逐项结果，缺少"谁在什么时候做了什么"。
//
// 与内存事件流的区别：
//   - 内存流（ipc.Notify）是一次性的，UI 断开就丢了
//   - 事件日志落盘、单调 seq、可重放，是审计与诊断的依据
//
// 明确**不记录**的内容（docs/06 §3.7）：
//   - 流式文本（agent_message_chunk / agent_thought_chunk）——
//     量大且对审计无意义，写进去会把日志淹没
package eventlog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Entry 是事件日志的一行（docs/06 §3.7）。
type Entry struct {
	TS         string         `json:"ts"`
	Seq        int64          `json:"seq"`
	Level      string         `json:"level"`
	Type       string         `json:"type"`
	Stage      int            `json:"stage,omitempty"`
	From       string         `json:"from,omitempty"`
	To         string         `json:"to,omitempty"`
	Transition string         `json:"transition,omitempty"`
	Actor      string         `json:"actor,omitempty"`
	Detail     map[string]any `json:"detail,omitempty"`
}

// Level 按事件类型推导（docs/03 §2.3 的分层）。
//
// 推导而非让调用方传：45 个调用点各传一次容易漏，
// 而类型本身已经决定了层级（前缀就是分层）。
func Level(typ string) string {
	switch {
	case hasPrefix(typ, "check."):
		return "L-check"
	case hasPrefix(typ, "gate."):
		return "L-gate"
	case hasPrefix(typ, "review."), hasPrefix(typ, "revise."):
		return "L-review"
	case hasPrefix(typ, "signoff."):
		return "L-signoff"
	case hasPrefix(typ, "stale."):
		return "L-stale"
	case hasPrefix(typ, "stage."), hasPrefix(typ, "orchestrator."), hasPrefix(typ, "milestone."):
		return "L-stage"
	case hasPrefix(typ, "agent."), hasPrefix(typ, "session."):
		return "L-agent"
	default:
		return "L-system"
	}
}

func hasPrefix(s, p string) bool {
	return len(s) >= len(p) && s[:len(p)] == p
}

// skipTypes 是不写入日志的事件类型（docs/06 §3.7："流式文本不写入"）。
//
// 也包括高频的进度类事件：它们对 UI 有用，但对"事后审计发生了什么"无意义，
// 写进去会让日志从"可读的决策记录"变成"流量记录"。
var skipTypes = map[string]bool{
	"agent.event":        true, // 流式文本与工具调用的载体
	"agent.turn.started": true, // 高频心跳
	"agent.usage":        true, // 用量，属统计不属决策
	"stage.diagnosed":    true, // 只读诊断，不改变任何状态
	"milestone.stopped":  false,
}

// ShouldLog 判断某事件类型是否写入日志。
func ShouldLog(typ string) bool {
	if skipTypes[typ] {
		return false
	}
	return true
}

// Writer 是追加式事件日志（events/<yyyy-mm>.jsonl 按月分片，避免单文件无限增长）。
type Writer struct {
	dir string
	mu  sync.Mutex
	f   *os.File
	cur string // 当前文件名（月份）
	seq int64
}

// Open 打开（或创建）事件日志目录。
func Open(root string) (*Writer, error) {
	dir := filepath.Join(root, "gameflow", "events")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("eventlog: 创建目录: %w", err)
	}
	return &Writer{dir: dir}, nil
}

// Append 追加一条事件。seq 由调用方提供（与内存流一致，便于对照）。
//
// 写入失败不 panic：事件日志是**旁路能力**，它的故障不应影响主流程。
// 调用方可以选择记录该错误。
func (w *Writer) Append(e Entry) error {
	if !ShouldLog(e.Type) {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	if e.TS == "" {
		e.TS = time.Now().UTC().Format(time.RFC3339)
	}
	if e.Level == "" {
		e.Level = Level(e.Type)
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}

	name := e.TS[:7] + ".jsonl" // yyyy-mm
	if w.f == nil || w.cur != name {
		if w.f != nil {
			_ = w.f.Close()
		}
		f, oerr := os.OpenFile(filepath.Join(w.dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if oerr != nil {
			return fmt.Errorf("eventlog: 打开 %s: %w", name, oerr)
		}
		w.f, w.cur = f, name
	}
	if _, werr := w.f.Write(append(line, '\n')); werr != nil {
		return fmt.Errorf("eventlog: 写入: %w", werr)
	}
	return nil
}

// Close 关闭文件句柄。
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// Read 读取全部日志（测试与诊断用）。
func Read(root string) ([]Entry, error) {
	dir := filepath.Join(root, "gameflow", "events")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".jsonl" {
			continue
		}
		b, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			return nil, rerr
		}
		for _, line := range splitLines(b) {
			if len(line) == 0 {
				continue
			}
			var en Entry
			if json.Unmarshal(line, &en) == nil {
				out = append(out, en)
			}
		}
	}
	return out, nil
}

func splitLines(b []byte) [][]byte {
	var out [][]byte
	start := 0
	for i, c := range b {
		if c == '\n' {
			out = append(out, b[start:i])
			start = i + 1
		}
	}
	if start < len(b) {
		out = append(out, b[start:])
	}
	return out
}
