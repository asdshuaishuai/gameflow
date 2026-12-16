package workflow_test

import (
	"context"
	"testing"

	"gameflow/internal/workflow"
)

// TestRecheckSignedStageMarksReconfirm 验证 G10（docs/03 §3.6）：
// 已签署阶段重跑门禁时，签署**不撤销**，但要更新 gateRevision 并标记待确认。
//
// 区分依据是 baselineHash（内容指纹）：
//   - 内容变 → T17 撤销签署（不走这里）
//   - 仅重跑检查 → 签署仍有效，gateRevision 更新 + needsReconfirm
//
// 缺失时后果：签署绑定的 gateRevision 会与最新门禁脱节，
// 且没有人知道"验收依据已经变了"。
func TestRecheckSignedStageMarksReconfirm(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	st := workflow.NewStage(1, "立项")
	st.Status = workflow.StatusSigned
	st.CurrentGate = &workflow.GateRef{Revision: 1, Overall: "pass"}
	st.CurrentReview = &workflow.ReviewRef{Round: 1, Verdict: "pass"}
	st.Signoff = &workflow.Signoff{
		SignedAt: "2026-01-01T00:00:00Z", GateRevision: 1,
		BaselineHash: "sha256:abc", SignedBy: "user:local",
	}
	if _, err := workflow.Save(ctx, s, st, "init", nil); err != nil {
		t.Fatal(err)
	}

	cleared, changed, got, err := workflow.Recheck(ctx, s, 1,
		workflow.GateRef{Revision: 2, Overall: "pass", Path: "gates/1/2.json"}, "rc1")
	if err != nil {
		t.Fatal(err)
	}
	if cleared {
		t.Error("已签署阶段不应清除 stale（那是 signable 的语义）")
	}
	if !changed {
		t.Fatal("重跑门禁后应报告 changed=true（上层据此写 reconfirmed 记录）")
	}
	if got.Status != workflow.StatusSigned {
		t.Errorf("签署不应被撤销，实际状态 %s", got.Status)
	}
	if got.Signoff == nil {
		t.Fatal("签署不应被清空")
	}
	if got.Signoff.GateRevision != 2 {
		t.Errorf("gateRevision 应更新为 2，实际 %d", got.Signoff.GateRevision)
	}
	if !got.Signoff.NeedsReconfirm {
		t.Error("应标记 needsReconfirm=true（人要重新确认验收依据）")
	}
	// 内容基线不变 → 保留原值（变了的场景由 T17 处理）
	if got.Signoff.BaselineHash != "sha256:abc" {
		t.Errorf("baselineHash 不应被改动，实际 %q", got.Signoff.BaselineHash)
	}
	if got.CurrentGate.Revision != 2 {
		t.Errorf("currentGate.revision 应为 2，实际 %d", got.CurrentGate.Revision)
	}
}

// TestRecheckSignedSameRevisionNoop 验证修订号未变时不产生变更。
func TestRecheckSignedSameRevisionNoop(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	st := workflow.NewStage(1, "立项")
	st.Status = workflow.StatusSigned
	st.CurrentGate = &workflow.GateRef{Revision: 2, Overall: "pass"}
	st.Signoff = &workflow.Signoff{GateRevision: 2, BaselineHash: "sha256:x"}
	if _, err := workflow.Save(ctx, s, st, "i", nil); err != nil {
		t.Fatal(err)
	}
	_, changed, _, err := workflow.Recheck(ctx, s, 1,
		workflow.GateRef{Revision: 2, Overall: "pass"}, "rc2")
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Error("同一 gateRevision 重跑不应产生变更（避免噪音 reconfirmed 记录）")
	}
}
