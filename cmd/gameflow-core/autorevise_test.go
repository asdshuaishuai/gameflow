package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gameflow/internal/acpclient"
	"gameflow/internal/ipc"
	"gameflow/internal/projectstore"
	"gameflow/internal/review"
	"gameflow/internal/workflow"
)

// fakeSession 记录收到的 prompt，用于断言"意见被发给产出者"。
// prompt 可能来自异步 goroutine，读写都要加锁（-race 会抓）。
type fakeSession struct {
	mu      sync.Mutex
	prompts []string
	events  chan acpclient.AgentEvent
}

func (f *fakeSession) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.prompts)
}

func (f *fakeSession) first() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prompts) == 0 {
		return ""
	}
	return f.prompts[0]
}

func newFakeSession() *fakeSession {
	ch := make(chan acpclient.AgentEvent, 8)
	close(ch)
	return &fakeSession{events: ch}
}

func (f *fakeSession) SessionID() string                                            { return "fake" }
func (f *fakeSession) Events() <-chan acpclient.AgentEvent                          { return f.events }
func (f *fakeSession) Cancel()                                                      {}
func (f *fakeSession) SetConfig(context.Context, acpclient.ConfigOptionInput) error { return nil }
func (f *fakeSession) Close(context.Context) error                                  { return nil }
func (f *fakeSession) Prompt(_ context.Context, in acpclient.PromptInput) (acpclient.TurnResult, error) {
	f.mu.Lock()
	for _, b := range in.Blocks {
		f.prompts = append(f.prompts, b.Text)
	}
	f.mu.Unlock()
	return acpclient.TurnResult{StopReason: "end_turn"}, nil
}

// TestConsumeReviewOutcomeAutoRevises 验证核心逻辑：审查者（MCP，独立进程）把阶段
// 推进到 running（T10）后，Core 的 review/request 收尾会补上"带意见返工"。
func TestConsumeReviewOutcomeAutoRevises(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "gameflow"), 0o755)
	store, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	// 白盒构造：需要一个真实 ipc server 来发事件（nil 会 panic）。
	var evOut strings.Builder
	srv := ipc.NewServer(strings.NewReader(""), &evOut)
	c := &core{
		srv:        srv,
		store:      store,
		root:       store.Root(),
		sessions:   map[string]*agentSession{},
		agents:     map[string]acpclient.AgentHandle{},
		perms:      newPermissionBroker(PolicyAsk),
		stageLocks: newStageLocks(),
	}
	ctx := context.Background()

	// 造一个阶段：走完 T1/T3/T7 到 reviewing
	if _, err := workflow.Save(ctx, store, workflow.NewStage(1, "立项"), "c1", nil); err != nil {
		t.Fatal(err)
	}
	in := workflow.Input{StopReason: "end_turn", Gate: &workflow.GateFacts{Overall: "pass", Revision: 1}}
	for _, ev := range []workflow.Event{workflow.EvStart, workflow.EvAgentEnd, workflow.EvEvaluate} {
		if _, _, err := workflow.ApplyAndSave(ctx, store, 1, ev, in, projectstore.RequestID("r-"+string(ev))); err != nil {
			t.Fatal(err)
		}
	}

	// 写一份 FAIL 审查报告（模拟审查者已通过 MCP 提交）
	rep := &review.Report{
		SchemaVersionValue: 1, Stage: 1, Round: 1,
		Dimensions: map[string]review.Score{"完整性": {Score: 0}},
		Issues:     []review.Issue{{ID: "S1-P0", Severity: "P0", Title: "缺少核心玩法", Suggestion: "补充核心循环"}},
	}
	if err := review.Validate(rep, 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := review.Save(ctx, store, rep, "rv1"); err != nil {
		t.Fatal(err)
	}
	// 模拟 MCP 工具在另一进程推进 T10
	if _, _, err := workflow.ApplyAndSave(ctx, store, 1, workflow.EvReviewEnd,
		workflow.Input{Review: &workflow.ReviewFacts{Verdict: "fail"}, MaxReviewRounds: 3}, "re1"); err != nil {
		t.Fatal(err)
	}

	// 挂一个 fake producer 会话
	fs := newFakeSession()
	c.sessions[sessionKey(1, RoleProducer)] = &agentSession{
		stageID: 1, role: RoleProducer, agentID: "fake", handle: fs,
	}

	out, waiting, err := c.consumeReviewOutcome(ctx, 1, c.sessions[sessionKey(1, RoleProducer)])
	if err != nil {
		t.Fatalf("consumeReviewOutcome: %v", err)
	}
	if waiting {
		t.Error("T10 后不应仍停在 reviewing")
	}
	if out["autoRevise"] != true {
		t.Fatalf("应触发自动返工: %+v", out)
	}

	// 异步 prompt：稍等
	for i := 0; i < 200 && fs.count() == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	feedback := fs.first()
	if feedback == "" {
		t.Fatal("产出者没有收到意见")
	}
	for _, want := range []string{"S1-P0", "缺少核心玩法", "补充核心循环"} {
		if !strings.Contains(feedback, want) {
			t.Errorf("反馈缺 %q:\n%s", want, feedback)
		}
	}
}
