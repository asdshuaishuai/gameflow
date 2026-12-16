package ipc_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"gameflow/internal/ipc"
)

// TestHandlerPanicBecomesError 验证处理器 panic 不会让服务进程消失。
//
// 设计取向：**单个请求的 bug 不应导致整个编排器崩溃**。
// 实测过的真实场景（第 68 轮）：一处 nil 解引用让 Core SIGSEGV，
// 表现为 IPC 断连，排查 3 轮才发现。
func TestHandlerPanicBecomesError(t *testing.T) {
	var out strings.Builder
	srv := ipc.NewServer(strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"test/panic","params":{}}`+"\n"+
			`{"jsonrpc":"2.0","id":2,"method":"test/ok","params":{}}`+"\n"), &out)
	srv.Handle("test/panic", func(ctx context.Context, params json.RawMessage) (any, error) {
		// 必须真正触发运行时 panic。注意 `_ = p.X` 这类写法会被编译器优化掉
		// （实测：加了 recover 也不触发，测试假通过），这里用 map 写入确认真实 panic。
		var m map[string]int
		m["boom"] = 1 // 向 nil map 写入 → panic
		return nil, nil
	})
	srv.Handle("test/ok", func(ctx context.Context, params json.RawMessage) (any, error) {
		return map[string]any{"ok": true}, nil
	})

	err := srv.Serve(context.Background())
	if err != nil {
		t.Fatalf("Serve 不应因 panic 返回错误: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("应收到 2 条响应，实际 %d 条:\n%s", len(lines), out.String())
	}
	// 响应顺序不保证（dispatcher 并发），按 id 归类。
	byID := map[float64]map[string]any{}
	for _, ln := range lines {
		var m map[string]any
		if json.Unmarshal([]byte(ln), &m) != nil {
			continue
		}
		id, _ := m["id"].(float64)
		byID[id] = m
	}

	// 第一条：panic 转成结构化错误。
	// 用 map 解析（Frame 的字段布局由 ipc 包定义，硬编码 struct 容易出错）。
	resp1, ok1 := byID[1]
	if !ok1 {
		t.Fatalf("缺 id=1 的响应:\n%s", out.String())
	}
	rawErr, ok := resp1["error"]
	if !ok {
		t.Fatalf("panic 应转成错误响应，实际：%v", resp1)
	}
	errObj, ok := rawErr.(map[string]any)
	if !ok {
		t.Fatalf("error 字段不是对象：%v", rawErr)
	}
	code, _ := errObj["code"].(float64)
	if int(code) != ipc.CodeInternalError {
		t.Errorf("错误码应为 %d（内部错误），实际 %v", ipc.CodeInternalError, code)
	}
	msg, _ := errObj["message"].(string)
	if !strings.Contains(msg, "已捕获 panic") {
		t.Errorf("错误信息应说明已捕获 panic，实际 %q", msg)
	}

	// 第二条：后续请求仍被正常处理（这才是关键——服务没死）
	resp2, ok2 := byID[2]
	if !ok2 {
		t.Fatalf("缺 id=2 的响应:\n%s", out.String())
	}
	result, ok := resp2["result"].(map[string]any)
	if !ok {
		t.Fatalf("响应 2 缺 result：%v", resp2)
	}
	if result["ok"] != true {
		t.Errorf("panic 之后的服务仍应正常响应后续请求，实际 %+v", resp2)
	}
}
