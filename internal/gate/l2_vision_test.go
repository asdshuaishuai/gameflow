package gate_test

import (
	"context"
	"testing"
	"time"

	"gameflow/internal/gate"
	"gameflow/internal/vision"
)

// TestEvaluateL2WithCards 验证 L2 层在有评分卡时的判定。
func TestEvaluateL2WithCards(t *testing.T) {
	root := t.TempDir()
	specs := []gate.Spec{
		{ID: "s8.frame.continuity", Layer: 2, Title: "帧连续性", Severity: gate.SeverityBlocking,
			Kind: gate.KindFileExists, Paths: []string{"x.png"}},
	}
	opts := gate.Options{
		Now: time.Now(),
		Vision: &gate.VisionOptions{
			CheckIDs: []string{"s8.frame.continuity"},
			Cards: map[string]*vision.Scorecard{
				"s8.frame.continuity": {
					CheckID: "s8.frame.continuity", Verdict: vision.VerdictPass,
					Dimensions: map[string]int{"帧连续性": 3},
				},
			},
		},
	}
	rep := gate.Evaluate(context.Background(), root, 8, specs, opts)
	if rep.Layers["L2"].Status != "pass" {
		t.Fatalf("L2 = %s, want pass（%+v）", rep.Layers["L2"].Status, rep.Layers["L2"])
	}
	if rep.Overall == gate.OverallError {
		t.Fatalf("有评分卡时不应 error: %s", rep.Overall)
	}

	// fail 卡 → L2 fail
	opts.Vision.Cards["s8.frame.continuity"] = &vision.Scorecard{
		CheckID: "s8.frame.continuity", Verdict: vision.VerdictFail,
		Dimensions: map[string]int{"帧连续性": 0},
	}
	rep2 := gate.Evaluate(context.Background(), root, 8, specs, opts)
	if rep2.Layers["L2"].Status != "fail" {
		t.Fatalf("L2 = %s, want fail", rep2.Layers["L2"].Status)
	}

	// 没有评分卡 → error（不是 pass）
	opts.Vision.Cards = map[string]*vision.Scorecard{}
	rep3 := gate.Evaluate(context.Background(), root, 8, specs, opts)
	if rep3.Layers["L2"].Status != "error" {
		t.Fatalf("缺卡应 error: %s", rep3.Layers["L2"].Status)
	}

	// 没有 Vision 上下文 → error
	rep4 := gate.Evaluate(context.Background(), root, 8, specs, gate.Options{Now: time.Now()})
	if rep4.Layers["L2"].Status != "error" {
		t.Fatalf("无视觉能力应 error: %s", rep4.Layers["L2"].Status)
	}
}
