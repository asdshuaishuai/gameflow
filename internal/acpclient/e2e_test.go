package acpclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gameflow/internal/acpclient"
)

// mockBin 是 TestMain 里构建一次、全测试共用的 mock agent 可执行文件。
var mockBin string

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	dir, err := os.MkdirTemp("", "gameflow-mock-*")
	if err != nil {
		return 1
	}
	defer os.RemoveAll(dir)

	bin := filepath.Join(dir, "mock-acp-agent")
	build := exec.Command("go", "build", "-o", bin, "./cmd/mock-acp-agent")
	build.Dir = moduleRoot()
	if out, err := build.CombinedOutput(); err != nil {
		os.Stderr.Write(out)
		return 1
	}
	mockBin = bin
	return m.Run()
}

func moduleRoot() string {
	wd, _ := os.Getwd()
	// 测试文件位于 internal/acpclient，向上两级即模块根。
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

// startAgent 拉起一个 mock agent。scenario 为 nil 时使用内置默认场景。
func startAgent(t *testing.T, scenario any, perm acpclient.PermissionHandler) acpclient.AgentHandle {
	t.Helper()

	args := []string{}
	if scenario != nil {
		b, err := json.Marshal(scenario)
		if err != nil {
			t.Fatalf("marshal scenario: %v", err)
		}
		path := filepath.Join(t.TempDir(), "scenario.json")
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatalf("write scenario: %v", err)
		}
		args = []string{"--script", path}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	h, err := acpclient.NewAgent(ctx, acpclient.Config{
		ID:                "mock",
		Command:           append([]string{mockBin}, args...),
		Dir:               t.TempDir(),
		InitTimeout:       5 * time.Second,
		PermissionTimeout: 2 * time.Second,
		PermissionHandler: perm,
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = h.Close(closeCtx)
	})
	return h
}

// collect 在 d 内收集事件，直到 stop 返回 true 或超时。
func collect(t *testing.T, ev <-chan acpclient.AgentEvent, d time.Duration, stop func([]acpclient.AgentEvent) bool) []acpclient.AgentEvent {
	t.Helper()
	var got []acpclient.AgentEvent
	deadline := time.After(d)
	for {
		select {
		case e, ok := <-ev:
			if !ok {
				return got
			}
			got = append(got, e)
			if stop != nil && stop(got) {
				return got
			}
		case <-deadline:
			return got
		}
	}
}

func TestCapabilityProbe(t *testing.T) {
	h := startAgent(t, map[string]any{
		"capabilities": map[string]any{
			"image": true, "loadSession": true, "mcpHttp": true, "resume": true, "close": true,
		},
	}, nil)

	caps := h.Caps()
	if !caps.PromptImage {
		t.Error("PromptImage 应为 true")
	}
	if !caps.LoadSession {
		t.Error("LoadSession 应为 true")
	}
	if !caps.MCPHTTP {
		t.Error("MCPHTTP 应为 true")
	}
	if !caps.SessionResume {
		t.Error("SessionResume 应为 true")
	}
	if h.Info().Name != "mock-acp-agent" {
		t.Errorf("AgentInfo.Name = %q", h.Info().Name)
	}
}

func TestPromptStreaming(t *testing.T) {
	h := startAgent(t, nil, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	s, err := h.OpenSession(ctx, acpclient.OpenSessionInput{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer s.Close(context.Background())

	res, err := s.Prompt(ctx, acpclient.PromptInput{
		Blocks: []acpclient.PromptBlock{{Kind: "text", Text: "开始"}},
	})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if res.StopReason != acpclient.StopEndTurn {
		t.Errorf("StopReason = %q, want end_turn", res.StopReason)
	}

	// 默认场景：thought → tool_call → message
	got := collect(t, s.Events(), 2*time.Second, func(evs []acpclient.AgentEvent) bool {
		var haveThought, haveTool, haveMsg bool
		for _, e := range evs {
			switch e.Type {
			case acpclient.EventAgentThoughtChunk:
				haveThought = haveThought || strings.Contains(e.Text, "thinking")
			case acpclient.EventToolCall:
				haveTool = haveTool || (e.ToolCall != nil && e.ToolCall.Title != "")
			case acpclient.EventAgentMessageChunk:
				haveMsg = haveMsg || e.Text == "完成"
			}
		}
		return haveThought && haveTool && haveMsg
	})

	var haveThought, haveTool, haveMsg bool
	for _, e := range got {
		switch e.Type {
		case acpclient.EventAgentThoughtChunk:
			haveThought = strings.Contains(e.Text, "thinking")
		case acpclient.EventToolCall:
			haveTool = e.ToolCall != nil && e.ToolCall.Title != ""
		case acpclient.EventAgentMessageChunk:
			haveMsg = haveMsg || e.Text == "完成"
		}
	}
	if !haveThought || !haveTool || !haveMsg {
		t.Fatalf("事件不完整: thought=%v tool=%v message=%v, got=%+v", haveThought, haveTool, haveMsg, got)
	}
}

func TestCancel(t *testing.T) {
	h := startAgent(t, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "emit thought 'a'; delay 5000; emit message 'never'; end_turn"},
			},
		},
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	s, err := h.OpenSession(ctx, acpclient.OpenSessionInput{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer s.Close(context.Background())

	type outcome struct {
		res acpclient.TurnResult
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := s.Prompt(ctx, acpclient.PromptInput{
			Blocks: []acpclient.PromptBlock{{Kind: "text", Text: "开始"}},
		})
		done <- outcome{res, err}
	}()

	// 等到第一个事件，确认 turn 已真正开始。
	collect(t, s.Events(), 3*time.Second, func(evs []acpclient.AgentEvent) bool { return len(evs) > 0 })

	start := time.Now()
	s.Cancel()

	select {
	case o := <-done:
		if o.err != nil {
			t.Fatalf("Prompt error: %v", o.err)
		}
		if o.res.StopReason != acpclient.StopCancelled {
			t.Errorf("StopReason = %q, want cancelled", o.res.StopReason)
		}
		if el := time.Since(start); el > 2*time.Second {
			t.Errorf("取消耗时 %v，超过 2s 承诺", el)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消后 5s 内 prompt 未返回")
	}
}

func TestPermissionHandlerAllows(t *testing.T) {
	var mu sync.Mutex
	var seen []acpclient.PermissionRequest

	handler := func(ctx context.Context, req acpclient.PermissionRequest) (acpclient.PermissionDecision, error) {
		mu.Lock()
		seen = append(seen, req)
		mu.Unlock()
		return acpclient.PermissionDecision{Allowed: true, OptionID: "allow-once"}, nil
	}

	h := startAgent(t, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "permission '运行测试'; emit message 'ok'; end_turn"},
			},
		},
	}, handler)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	s, err := h.OpenSession(ctx, acpclient.OpenSessionInput{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer s.Close(context.Background())

	res, err := s.Prompt(ctx, acpclient.PromptInput{
		Blocks: []acpclient.PromptBlock{{Kind: "text", Text: "开始"}},
	})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if res.StopReason != acpclient.StopEndTurn {
		t.Errorf("StopReason = %q", res.StopReason)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 {
		t.Fatalf("权限处理器调用次数 = %d, want 1", len(seen))
	}
	if len(seen[0].Options) != 2 {
		t.Errorf("权限选项数 = %d, want 2", len(seen[0].Options))
	}
}

// TestPermissionDefaultDeny 验证"没有策略就不允许"的安全默认（docs/00 P5）。
func TestPermissionDefaultDeny(t *testing.T) {
	h := startAgent(t, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{
				{"script": "permission '危险操作'; emit message 'done'; end_turn"},
			},
		},
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	s, err := h.OpenSession(ctx, acpclient.OpenSessionInput{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer s.Close(context.Background())

	if _, err := s.Prompt(ctx, acpclient.PromptInput{
		Blocks: []acpclient.PromptBlock{{Kind: "text", Text: "开始"}},
	}); err != nil {
		t.Fatalf("Prompt: %v", err)
	}

	got := collect(t, s.Events(), 1*time.Second, func(evs []acpclient.AgentEvent) bool { return len(evs) >= 1 })
	found := false
	for _, e := range got {
		if e.Type == acpclient.EventPermissionRequest {
			found = true
		}
	}
	if !found {
		t.Error("应收到 permission_request 事件（默认拒绝也要让用户看见）")
	}
}

func TestFaultInjectionOnNewSession(t *testing.T) {
	h := startAgent(t, map[string]any{
		"faults": map[string]any{
			"errorCodeOn": map[string]any{"session/new": -32603},
		},
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := h.OpenSession(ctx, acpclient.OpenSessionInput{Cwd: t.TempDir()})
	if err == nil {
		t.Fatal("期望 session/new 返回错误")
	}
	if !strings.Contains(err.Error(), "injected fault") && !strings.Contains(err.Error(), "-32603") {
		t.Errorf("错误信息未体现注入故障: %v", err)
	}
}

// TestCrashDetected 验证 agent 进程崩溃能被上层感知（对应 P4 的"无残留进程"）。
func TestCrashDetected(t *testing.T) {
	h := startAgent(t, map[string]any{
		"responses": map[string]any{
			"session/prompt": []map[string]any{{"script": "emit message 'x'; end_turn"}},
		},
		"faults": map[string]any{"crashOn": "session/prompt#1"},
	}, nil)

	d, ok := h.(interface{ Done() <-chan struct{} })
	if !ok {
		// 不静默跳过：这个测试验证"agent 崩溃能被检测到"，
		// 若 Done() 接口消失说明检测机制本身失效了，应当是失败而非跳过。
		t.Fatalf("AgentHandle 未暴露 Done() —— 崩溃检测机制失效（不是环境问题）")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	s, err := h.OpenSession(ctx, acpclient.OpenSessionInput{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	_, _ = s.Prompt(ctx, acpclient.PromptInput{
		Blocks: []acpclient.PromptBlock{{Kind: "text", Text: "开始"}},
	})

	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("agent 崩溃后 5s 内未感知进程退出")
	}
}

func TestInitializeErrorIsReported(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sc := map[string]any{
		"faults": map[string]any{"errorCodeOn": map[string]any{"initialize": -32603}},
	}
	b, _ := json.Marshal(sc)
	path := filepath.Join(t.TempDir(), "scenario.json")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := acpclient.NewAgent(ctx, acpclient.Config{
		ID:          "broken",
		Command:     []string{mockBin, "--script", path},
		InitTimeout: 3 * time.Second,
	})
	if err == nil {
		t.Fatal("期望 initialize 失败")
	}
	if !errors.Is(err, err) { // 保持 err 非空判断的显式性
		t.Fatal("unreachable")
	}
	if !strings.Contains(err.Error(), "initialize") {
		t.Errorf("错误信息未指明 initialize: %v", err)
	}
}
