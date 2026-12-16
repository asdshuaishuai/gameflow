package workflow_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gameflow/internal/projectstore"
	"gameflow/internal/workflow"
)

func newStore(t *testing.T) *projectstore.Store {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "gameflow", "stages"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := projectstore.Open(root)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

func okIn() workflow.Input {
	return workflow.Input{
		StopReason:           "end_turn",
		Gate:                 &workflow.GateFacts{Overall: "pass", Revision: 7, Path: "gates/4/7.json"},
		Review:               &workflow.ReviewFacts{Verdict: "pass", Path: "reviews/4/r1.json"},
		HasSignPermission:    true,
		WarningsAcknowledged: true,
		MaxReviewRounds:      3,
	}
}

func TestSaveLoadAndApplyPersist(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	st := workflow.NewStage(4, "数值设计")
	out, err := workflow.Save(ctx, s, st, "req-create", nil)
	if err != nil || out.Status != projectstore.StatusOK {
		t.Fatalf("首次保存: %v %v", out.Status, err)
	}
	if out.Revision != 1 {
		t.Fatalf("revision = %d, want 1", out.Revision)
	}

	// 文件落在约定的路径 gameflow/stages/04.json
	if _, err := os.Stat(filepath.Join(s.Root(), "gameflow", "stages", "04.json")); err != nil {
		t.Fatalf("阶段文件未落在约定路径: %v", err)
	}

	// 应用 T1 并落盘
	res, saved, err := workflow.ApplyAndSave(ctx, s, 4, workflow.EvStart, okIn(), "req-start")
	if err != nil {
		t.Fatalf("ApplyAndSave: %v", err)
	}
	if !res.Applied || res.Transition != "T1" {
		t.Fatalf("T1: %+v", res)
	}
	if saved == nil || saved.Status != workflow.StatusRunning {
		t.Fatalf("落盘状态 = %+v", saved)
	}
	if saved.RevisionValue != 2 {
		t.Fatalf("revision = %d, want 2", saved.RevisionValue)
	}

	// 重新从磁盘读，状态必须一致（文件即真相）
	loaded, err := workflow.Load(s, 4)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Status != workflow.StatusRunning {
		t.Fatalf("重新读取状态 = %s, want running", loaded.Status)
	}
}

func TestApplyAndSaveRejectsIllegalWithoutWriting(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	if _, err := workflow.Save(ctx, s, workflow.NewStage(4, "数值"), "req-create", nil); err != nil {
		t.Fatal(err)
	}

	// idle 上 SIGN 非法：不应写盘，revision 保持 1。
	res, _, err := workflow.ApplyAndSave(ctx, s, 4, workflow.EvSign, okIn(), "req-sign")
	if err != nil {
		t.Fatalf("非法转移不应返回错误: %v", err)
	}
	if !res.Rejected {
		t.Fatalf("应被拒绝: %+v", res)
	}

	loaded, err := workflow.Load(s, 4)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.RevisionValue != 1 || loaded.Status != workflow.StatusIdle {
		t.Fatalf("非法转移后磁盘被改动: rev=%d status=%s", loaded.RevisionValue, loaded.Status)
	}
}

func TestSaveIsIdempotentByRequestID(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	st := workflow.NewStage(4, "数值")
	first, err := workflow.Save(ctx, s, st, "req-1", nil)
	if err != nil || first.Status != projectstore.StatusOK || first.Replayed {
		t.Fatalf("首次: %+v %v", first, err)
	}

	second, err := workflow.Save(ctx, s, st, "req-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.Status != projectstore.StatusOK || !second.Replayed {
		t.Fatalf("同 requestId 应重放: %+v", second)
	}
	if second.Revision != first.Revision {
		t.Fatalf("重放 revision = %d, want %d", second.Revision, first.Revision)
	}
}

func TestSaveRevisionConflict(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	if _, err := workflow.Save(ctx, s, workflow.NewStage(4, "数值"), "req-1", nil); err != nil {
		t.Fatal(err)
	}

	stale := int64(0)
	out, err := workflow.Save(ctx, s, workflow.NewStage(4, "数值"), "req-2", &stale)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != projectstore.StatusRevisionConflict {
		t.Fatalf("status = %v, want conflict:revision", out.Status)
	}
}

// TestFullLifecycleOnDisk 端到端：磁盘上的阶段走完到 signed。
func TestFullLifecycleOnDisk(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	if _, err := workflow.Save(ctx, s, workflow.NewStage(4, "数值设计"), "r0", nil); err != nil {
		t.Fatal(err)
	}

	steps := []struct {
		ev  workflow.Event
		req projectstore.RequestID
	}{
		{workflow.EvStart, "r1"},
		{workflow.EvAgentEnd, "r2"},
		{workflow.EvEvaluate, "r3"},
		{workflow.EvReviewEnd, "r4"},
		{workflow.EvSign, "r5"},
	}
	for _, sp := range steps {
		res, _, err := workflow.ApplyAndSave(ctx, s, 4, sp.ev, okIn(), sp.req)
		if err != nil {
			t.Fatalf("%s: %v", sp.ev, err)
		}
		if !res.Applied {
			t.Fatalf("%s 未应用: %s", sp.ev, res.Reason)
		}
	}

	final, err := workflow.Load(s, 4)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != workflow.StatusSigned || final.Signoff == nil {
		t.Fatalf("最终状态 = %s, signoff=%v", final.Status, final.Signoff)
	}
	if final.RevisionValue != 6 {
		t.Fatalf("revision = %d, want 6（1 次创建 + 5 次转移）", final.RevisionValue)
	}
}
