package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gameflow/internal/acpclient"
	"gameflow/internal/ipc"
	"gameflow/internal/projectstore"
	"gameflow/internal/workflow"
)

// captureWriter 记录发出去的事件（用于断言 review.auto）。
type captureWriter struct {
	mu   sync.Mutex
	seen []string
}

func (w *captureWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, line := range strings.Split(strings.TrimSpace(string(p)), "\n") {
		if line != "" {
			w.seen = append(w.seen, line)
		}
	}
	return len(p), nil
}

func (w *captureWriter) has(substr string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, s := range w.seen {
		if strings.Contains(s, substr) {
			return true
		}
	}
	return false
}

func (w *captureWriter) reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seen = nil
}

// TestCameFromFailedReview 验证判据：最近一次审查是 fail 才算"刚返工回来"。
func TestCameFromFailedReview(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "gameflow"), 0o755)
	store, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	c := &core{
		store: store, root: store.Root(), stageLocks: newStageLocks(),
		sessions: map[string]*agentSession{}, agents: map[string]acpclient.AgentHandle{},
	}
	ctx := context.Background()

	st := workflow.NewStage(1, "立项")
	st.CurrentReview = nil
	if _, err := workflow.Save(ctx, store, st, "c1", nil); err != nil {
		t.Fatal(err)
	}
	if c.cameFromFailedReview(1) {
		t.Error("没有审查记录时不应判为返工")
	}

	// 有 fail 记录 → true
	st2, _ := workflow.Load(store, 1)
	st2.Rounds.Review = 1
	st2.CurrentReview = &workflow.ReviewRef{Round: 1, Verdict: "fail", Path: "r1.json"}
	if _, err := workflow.Save(ctx, store, st2, "c2", nil); err != nil {
		t.Fatal(err)
	}
	if !c.cameFromFailedReview(1) {
		t.Error("fail 记录应判为返工")
	}

	// 改成 pass → false
	st3, _ := workflow.Load(store, 1)
	st3.CurrentReview = &workflow.ReviewRef{Round: 1, Verdict: "pass", Path: "r1.json"}
	if _, err := workflow.Save(ctx, store, st3, "c3", nil); err != nil {
		t.Fatal(err)
	}
	if c.cameFromFailedReview(1) {
		t.Error("pass 记录不应判为返工")
	}
}

// TestAdvanceAfterTurnTriggersAutoReview 验证：返工后门禁通过进入 reviewing 时，
// 会自动发起新一轮审查（而不是停在 reviewing 等人手动点）。
//
// 白盒：直接调用 advanceAfterTurn，注入一个假阶段状态与假 gate 结果。
func TestAdvanceAfterTurnTriggersAutoReview(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "gameflow"), 0o755)
	store, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var out captureWriter
	srv := ipc.NewServer(strings.NewReader(""), &out)
	c := &core{
		srv: srv, store: store, root: store.Root(),
		sessions: map[string]*agentSession{}, agents: map[string]acpclient.AgentHandle{},
		perms: newPermissionBroker(PolicyAsk), stageLocks: newStageLocks(),
	}
	ctx := context.Background()

	// 造一个"返工中"的阶段：running + 已有 fail 审查记录
	st := workflow.NewStage(1, "立项")
	st.Status = workflow.StatusRunning
	st.Rounds.Production = 1
	st.Rounds.Review = 1
	st.CurrentReview = &workflow.ReviewRef{Round: 1, Verdict: "fail", Path: "gameflow/reviews/1/r1.json"}
	st.CurrentGate = &workflow.GateRef{Revision: 1, Overall: "pass"}
	if _, err := workflow.Save(ctx, store, st, "c1", nil); err != nil {
		t.Fatal(err)
	}

	// 写齐阶段 1 的产出，让门禁能过
	writeStage1Outputs(t, root)

	out.reset()
	c.advanceAfterTurn(ctx, 1, "end_turn")

	// 应发出 review.auto（在解锁之后）
	if !out.has("review.auto") {
		// 打印 ing 实际状态帮助定位
		after, _ := workflow.Load(store, 1)
		t.Fatalf("返工后应自动发起复审；阶段状态=%s rounds=%+v 事件=%v",
			after.Status, after.Rounds, out.seen)
	}

	// 等 return 之后的 defer 是否真的推进了（发了事件即可，串行执行）
	after, _ := workflow.Load(store, 1)
	if after.Status != workflow.StatusReviewing {
		t.Errorf("返工后门禁通过应进入 reviewing，实际 %s", after.Status)
	}
	_ = json.Marshal
}
