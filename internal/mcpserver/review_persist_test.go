package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gameflow/internal/gate"
	"gameflow/internal/projectstore"
	"gameflow/internal/workflow"
)

// TestReviewSubmitWritesReportBeforeAdvancing 是回归测试：
// 审查提交必须**先落盘报告，再推进状态**。
//
// 真实场景里曾出现"阶段已 signable、但 reviews/ 目录为空"——
// 状态声称审查通过，证据却不存在（违反 P2 文件即真相）。
func TestReviewSubmitWritesReportBeforeAdvancing(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "context"), 0o755)
	st, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	tl := &Tools{Root: st.Root(), Store: st, Registry: gate.DefaultRegistry()}
	ctx := context.Background()

	if _, err := workflow.Save(ctx, st, workflow.NewStage(1, "立项"), "c1", nil); err != nil {
		t.Fatal(err)
	}
	in := workflow.Input{StopReason: "end_turn", Gate: &workflow.GateFacts{Overall: "pass", Revision: 1}}
	for _, ev := range []workflow.Event{workflow.EvStart, workflow.EvAgentEnd, workflow.EvEvaluate} {
		if _, _, err := workflow.ApplyAndSave(ctx, st, 1, ev, in, projectstore.RequestID("r"+string(ev))); err != nil {
			t.Fatal(err)
		}
	}

	out, err := tl.ReviewSubmit(ctx, reviewSubmitIn{
		Stage:      1,
		Dimensions: map[string]scoreIn{"完整性": {Score: 3}, "一致性": {Score: 3}},
		Summary:    "ok",
	})
	if err != nil {
		t.Fatalf("review submit: %v", err)
	}
	t.Logf("verdict=%s transition=%s status=%s path=%s", out.Verdict, out.Transition, out.StageState, out.Path)

	if _, err := os.Stat(filepath.Join(root, "gameflow", "reviews", "1", "r1.json")); err != nil {
		t.Fatalf("审查报告未落盘: %v", err)
	}
}
