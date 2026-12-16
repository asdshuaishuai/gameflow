package gate_test

import (
	"strings"
	"testing"

	"gameflow/internal/gate"
)

// TestSoftDepsSpec 验证软依赖检查按阶段生成（docs/03 §1.1）。
func TestSoftDepsSpec(t *testing.T) {
	// 无软依赖的阶段不占清单
	for _, stage := range []int{1, 2, 4, 8} {
		if sp := gate.SoftDepsSpec(stage); sp != nil {
			t.Errorf("阶段 %d 无软依赖，不应生成检查项", stage)
		}
	}

	// 有软依赖的阶段要有检查项，且为 warning（不阻断签署）
	cases := map[int][]int{
		3:  {1},
		5:  {3},
		6:  {2},
		7:  {2},
		9:  {3, 4},
		10: {7, 8},
	}
	for stage, wantDeps := range cases {
		sp := gate.SoftDepsSpec(stage)
		if sp == nil {
			t.Errorf("阶段 %d 应有软依赖检查", stage)
			continue
		}
		if sp.Severity != gate.SeverityWarning {
			t.Errorf("阶段 %d 软依赖应为 warning（不阻断签署），实际 %s", stage, sp.Severity)
		}
		if len(sp.Stages) != len(wantDeps) {
			t.Errorf("阶段 %d 软依赖数 %d，want %d", stage, len(sp.Stages), len(wantDeps))
			continue
		}
		for i, d := range wantDeps {
			if sp.Stages[i] != d {
				t.Errorf("阶段 %d 软依赖[%d] = %d，want %d", stage, i, sp.Stages[i], d)
			}
		}
	}
}

// TestSoftDepsNotSubsetOfHardDeps 验证软依赖与硬依赖不重复
// （重复意味着同一条约束检查两次，产生噪音警告）。
func TestSoftDepsNotSubsetOfHardDeps(t *testing.T) {
	// 硬依赖（与 cmd/gameflow-core/parallel.go 的 stageDeps 一致）
	hard := map[int][]int{
		1: {}, 2: {1}, 3: {2}, 4: {3}, 5: {4}, 6: {3}, 7: {6}, 8: {7}, 9: {5, 8}, 10: {9},
	}
	for stage, softs := range gate.SoftDeps {
		hardSet := map[int]bool{}
		for _, d := range hard[stage] {
			hardSet[d] = true
		}
		for _, s := range softs {
			if hardSet[s] {
				t.Errorf("阶段 %d 的软依赖 %d 同时也是硬依赖（会重复警告）", stage, s)
			}
		}
	}
}

// TestSoftDepsSpecSeverityOrdering 验证软依赖检查的判断逻辑：
// 上游未签署时礼貌地报告为"软依赖未满足"，而不是伪装成硬错误。
func TestSoftDepsSpecSeverityOrdering(t *testing.T) {
	sp := gate.SoftDepsSpec(10)
	if sp == nil {
		t.Fatal("阶段 10 应有软依赖检查")
	}
	if sp.Kind != gate.KindStagesAllSigned {
		t.Errorf("应复用 stages.all_signed 检查类型，实际 %s", sp.Kind)
	}
	// 标题应点明是软依赖，便于人区分"必须先做"和"应当先做"
	if !strings.Contains(sp.Title, "软依赖") {
		t.Errorf("标题应说明是软依赖: %q", sp.Title)
	}
}
