package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gameflow/internal/acpclient"
	"gameflow/internal/projectstore"
	"gameflow/internal/workflow"
)

// TestStageDepsGraphMatchesDocs 守护依赖图与 docs/03 §1.1 一致。
func TestStageDepsGraphMatchesDocs(t *testing.T) {
	want := map[int][]int{
		1: {}, 2: {1}, 3: {2}, 4: {3}, 5: {4}, 6: {3}, 7: {6}, 8: {7}, 9: {5, 8}, 10: {9},
	}
	for stage, deps := range want {
		got := stageDeps[stage]
		if len(got) != len(deps) {
			t.Fatalf("阶段 %d 依赖 = %v, want %v", stage, got, deps)
		}
		for i := range deps {
			if got[i] != deps[i] {
				t.Fatalf("阶段 %d 依赖 = %v, want %v", stage, got, deps)
			}
		}
	}
}

// TestCheckDepsBlocksUntilSigned 验证依赖门岗：上游未签署就不放行。
func TestCheckDepsBlocksUntilSigned(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "gameflow"), 0o755)
	store, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	c := &core{store: store, root: store.Root(), stageLocks: newStageLocks(), sessions: map[string]*agentSession{}, agents: map[string]acpclient.AgentHandle{}}
	ctx := context.Background()

	// 阶段 5 依赖 4 依赖 3 依赖 2 依赖 1
	if ok, missing, _ := c.checkDeps(5); ok || len(missing) != 1 || missing[0] != 4 {
		t.Fatalf("阶段 5 应缺阶段 4: ok=%v missing=%v", ok, missing)
	}

	// 把 1..4 都推到 signed
	for _, stage := range []int{1, 2, 3, 4} {
		if _, err := workflow.Save(ctx, store, workflow.NewStage(stage, "s"),
			projectstore.RequestID(fmt.Sprintf("c-%d", stage)), nil); err != nil {
			t.Fatal(err)
		}
		in := workflow.Input{
			StopReason:        "end_turn",
			Gate:              &workflow.GateFacts{Overall: "pass", Revision: 1},
			Review:            &workflow.ReviewFacts{Verdict: "pass"},
			HasSignPermission: true, WarningsAcknowledged: true,
		}
		for _, ev := range []workflow.Event{workflow.EvStart, workflow.EvAgentEnd, workflow.EvEvaluate, workflow.EvReviewEnd, workflow.EvSign} {
			if _, _, err := workflow.ApplyAndSave(ctx, store, stage, ev, in,
				projectstore.RequestID(fmt.Sprintf("r-%d-%s", stage, ev))); err != nil {
				t.Fatalf("阶段 %d %s: %v", stage, ev, err)
			}
		}
		if st, _ := workflow.Load(store, stage); st.Status != workflow.StatusSigned {
			t.Fatalf("阶段 %d 未 signed: %s", stage, st.Status)
		}
	}
	if ok, missing, _ := c.checkDeps(5); !ok {
		t.Fatalf("阶段 5 依赖已满足却被拦: %v", missing)
	}
	// 阶段 5 与 6 不同组，阶段 4/6 才是并行组
	if ok, _, parallel := c.checkDeps(4); ok {
		_ = parallel
	}
}

// TestParallelStagesRunIndependently 验证两个并行阶段能同时 running（不同分锁）。
func TestParallelStagesRunIndependently(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "gameflow"), 0o755)
	store, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	c := &core{store: store, root: store.Root(), stageLocks: newStageLocks()}
	ctx := context.Background()

	// 阶段 4 与 6 同属并行组，都只依赖 3。
	// 直接把 3 设成 signed，然后并行推进 4 和 6。
	if _, err := workflow.Save(ctx, store, workflow.NewStage(3, "玩法"), "c3", nil); err != nil {
		t.Fatal(err)
	}
	in := workflow.Input{StopReason: "end_turn", Gate: &workflow.GateFacts{Overall: "pass", Revision: 1},
		Review: &workflow.ReviewFacts{Verdict: "pass"}, HasSignPermission: true, WarningsAcknowledged: true}
	for _, ev := range []workflow.Event{workflow.EvStart, workflow.EvAgentEnd, workflow.EvEvaluate, workflow.EvReviewEnd, workflow.EvSign} {
		if _, _, err := workflow.ApplyAndSave(ctx, store, 3, ev, in, projectstore.RequestID("r3-"+string(ev))); err != nil {
			t.Fatal(err)
		}
	}

	for _, stage := range []int{4, 6} {
		if _, err := workflow.Save(ctx, store, workflow.NewStage(stage, "s"),
			projectstore.RequestID(fmt.Sprintf("c-%d", stage)), nil); err != nil {
			t.Fatal(err)
		}
	}

	// 并行把 4 和 6 推到 running：如果分锁是全局的，第二个会等第一个；这里只验证
	// 两个阶段都能独立到达 running（互不阻塞、互不影响）。
	done := make(chan int, 2)
	for _, stage := range []int{4, 6} {
		go func(s int) {
			unlock := c.stageLocks.Lock(s)
			defer unlock()
			if _, _, err := workflow.ApplyAndSave(ctx, store, s, workflow.EvStart, workflow.Input{},
				projectstore.RequestID(fmt.Sprintf("start-%d", s))); err != nil {
				t.Errorf("阶段 %d: %v", s, err)
			}
			done <- s
		}(stage)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("并行阶段相互阻塞（分锁失效）")
		}
	}

	for _, stage := range []int{4, 6} {
		st, err := workflow.Load(store, stage)
		if err != nil {
			t.Fatal(err)
		}
		if st.Status != workflow.StatusRunning {
			t.Errorf("阶段 %d 状态 = %s, want running", stage, st.Status)
		}
	}
}

// TestParallelStagesIsolated 验证并行阶段互不干扰：
// 一个阶段失败/取消不影响另一个阶段继续推进。
func TestParallelStagesIsolated(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "gameflow"), 0o755)
	store, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if _, err := workflow.Save(ctx, store, workflow.NewStage(3, "玩法"), "c3", nil); err != nil {
		t.Fatal(err)
	}
	pin := workflow.Input{StopReason: "end_turn", Gate: &workflow.GateFacts{Overall: "pass", Revision: 1},
		Review: &workflow.ReviewFacts{Verdict: "pass"}, HasSignPermission: true, WarningsAcknowledged: true}
	for _, ev := range []workflow.Event{workflow.EvStart, workflow.EvAgentEnd, workflow.EvEvaluate, workflow.EvReviewEnd, workflow.EvSign} {
		if _, _, err := workflow.ApplyAndSave(ctx, store, 3, ev, pin, projectstore.RequestID("p3-"+string(ev))); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []int{4, 6} {
		if _, err := workflow.Save(ctx, store, workflow.NewStage(s, "s"),
			projectstore.RequestID(fmt.Sprintf("iso-create-%d", s)), nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := workflow.ApplyAndSave(ctx, store, s, workflow.EvStart, workflow.Input{},
			projectstore.RequestID(fmt.Sprintf("iso-start-%d", s))); err != nil {
			t.Fatal(err)
		}
	}

	// 阶段 4 被取消（T5 → halted），阶段 6 应不受影响
	if _, _, err := workflow.ApplyAndSave(ctx, store, 4, workflow.EvCancel, workflow.Input{},
		"iso-cancel-4"); err != nil {
		t.Fatal(err)
	}
	st4, _ := workflow.Load(store, 4)
	st6, _ := workflow.Load(store, 6)
	if st4.Status != workflow.StatusHalted {
		t.Fatalf("阶段 4 应 halted: %s", st4.Status)
	}
	if st6.Status != workflow.StatusRunning {
		t.Fatalf("阶段 4 取消不应影响阶段 6: %s", st6.Status)
	}
}
