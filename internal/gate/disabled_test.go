package gate_test

import (
	"context"
	"strings"
	"testing"

	"gameflow/internal/gate"
)

// TestDisabledStagesNotBlockingFinalAcceptance 验证 G9（docs/03 §3.6）：
// 被显式禁用的阶段在跨阶段验收中记 n/a，不参与阻塞。
//
// 缺失时后果：项目一旦禁用某阶段，"阶段 10 要求全部上游 signed"
// 就会永远失败——禁用能力与最终验收直接冲突。
func TestDisabledStagesNotBlockingFinalAcceptance(t *testing.T) {
	specs := []gate.Spec{{
		ID: "s10.upstream.signed", Layer: 1, Severity: gate.SeverityBlocking,
		Kind:   gate.KindStagesAllSigned,
		Stages: []int{1, 2, 3, 4, 5, 6, 7, 8, 9},
	}}

	statusOf := func(m map[int]string) func(int) (string, bool) {
		return func(s int) (string, bool) {
			v, ok := m[s]
			return v, ok
		}
	}

	t.Run("全部启用时必须全部签署", func(t *testing.T) {
		all := map[int]string{1: "signed", 2: "signed", 3: "signed", 4: "signed",
			5: "signed", 6: "signed", 7: "signed", 8: "signed", 9: "signed"}
		rep := gate.Evaluate(context.Background(), t.TempDir(), 10, specs, gate.Options{
			StageStatus: statusOf(all),
		})
		if rep.Overall != gate.OverallPass {
			t.Fatalf("全部签署应 pass，实际 %s（blocking=%v）", rep.Overall, rep.Blocking)
		}
	})

	t.Run("缺一个未签署必须 fail", func(t *testing.T) {
		m := map[int]string{1: "signed", 2: "signed", 3: "signed", 4: "signed",
			5: "signed", 6: "signed", 7: "signed", 8: "idle", 9: "signed"}
		rep := gate.Evaluate(context.Background(), t.TempDir(), 10, specs, gate.Options{
			StageStatus: statusOf(m),
		})
		if rep.Overall != gate.OverallFail {
			t.Fatalf("有未签署应 fail，实际 %s", rep.Overall)
		}
	})

	t.Run("被禁用的阶段不阻塞", func(t *testing.T) {
		// 阶段 8 被禁用且未签署 → 不应阻塞
		m := map[int]string{1: "signed", 2: "signed", 3: "signed", 4: "signed",
			5: "signed", 6: "signed", 7: "signed", 8: "idle", 9: "signed"}
		rep := gate.Evaluate(context.Background(), t.TempDir(), 10, specs, gate.Options{
			StageStatus:     statusOf(m),
			IsStageDisabled: func(s int) bool { return s == 8 },
		})
		if rep.Overall != gate.OverallPass {
			t.Fatalf("禁用阶段不应阻塞最终验收，实际 %s（blocking=%v）", rep.Overall, rep.Blocking)
		}
		// 必须留痕：说明哪些被记为 n/a
		detail := layerDetail(rep, "L1", "s10.upstream.signed")
		if !strings.Contains(detail, "n/a") {
			t.Errorf("应留痕说明禁用阶段记为 n/a，实际 detail=%q", detail)
		}
		if !strings.Contains(detail, "禁用") {
			t.Errorf("应说明有禁用阶段，实际 detail=%q", detail)
		}
	})

	t.Run("禁用多个阶段也不阻塞", func(t *testing.T) {
		m := map[int]string{1: "signed"}
		rep := gate.Evaluate(context.Background(), t.TempDir(), 10, specs, gate.Options{
			StageStatus:     statusOf(m),
			IsStageDisabled: func(s int) bool { return s >= 2 },
		})
		if rep.Overall != gate.OverallPass {
			t.Fatalf("只签署 1、其余禁用应 pass，实际 %s", rep.Overall)
		}
	})
}

// layerDetail 取某层某检查项的 detail 文本。
func layerDetail(rep gate.Report, layer, checkID string) string {
	l, ok := rep.Layers[layer]
	if !ok {
		return ""
	}
	for _, c := range l.Checks {
		if c.CheckID == checkID {
			return c.Detail
		}
	}
	return ""
}
