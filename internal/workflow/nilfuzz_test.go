package workflow_test

import (
	"math/rand"
	"testing"

	"gameflow/internal/workflow"
)

// TestApplyNeverPanicsOnNilFacts 是主动防御：随机给 Input 的指针字段置 nil，
// 验证状态机永不 panic。
//
// 起因（第 68 轮）：一处 nil 解引用让整个 Core 进程 SIGSEGV。
// 与其等它在生产里发生，不如穷举"Input 各字段为 nil"的组合。
func TestApplyNeverPanicsOnNilFacts(t *testing.T) {
	r := rand.New(rand.NewSource(20261204))
	events := []workflow.Event{
		workflow.EvStart, workflow.EvAgentEnd, workflow.EvEvaluate,
		workflow.EvReviewEnd, workflow.EvSign, workflow.EvRedo,
		workflow.EvReopen, workflow.EvCancel, workflow.EvPause,
		workflow.EvResume, workflow.EvUpstreamChange,
	}
	statuses := []workflow.Status{
		workflow.StatusIdle, workflow.StatusRunning, workflow.StatusGatable,
		workflow.StatusReviewing, workflow.StatusSignable,
		workflow.StatusSigned, workflow.StatusHalted,
	}

	for _, st := range statuses {
		for _, ev := range events {
			// 组合：Gate/Review 为 nil 或非 nil 的全部 4 种
			for mask := 0; mask < 4; mask++ {
				stage := workflow.NewStage(4, "数值设计")
				stage.Status = st
				in := workflow.Input{MaxReviewRounds: 3}
				if mask&1 != 0 {
					in.Gate = &workflow.GateFacts{Overall: "pass", Revision: 1}
					stage.CurrentGate = &workflow.GateRef{Overall: "pass", Revision: 1}
				}
				if mask&2 != 0 {
					in.Review = &workflow.ReviewFacts{Verdict: "fail"}
					stage.CurrentReview = &workflow.ReviewRef{Verdict: "fail", Round: 1}
				}
				func() {
					defer func() {
						if p := recover(); p != nil {
							t.Fatalf("状态=%s 事件=%s mask=%d 时 panic: %v", st, ev, mask, p)
						}
					}()
					_ = workflow.Apply(stage, ev, in)
				}()
			}
		}
	}
	_ = r
}
