package gate

import (
	"fmt"
	"gameflow/internal/graph"
	"sort"

	"gameflow/internal/workflow"
)

// SoftDeps 是阶段 → 它"软依赖"的阶段——直接来自 internal/graph（单一事实来源）。
var SoftDeps = graph.SoftDeps

// SoftDepsCheckID 是软依赖检查的固定 ID（每阶段至多一条）。
const SoftDepsCheckID = "softdeps.signed"

// SoftDepsSpec 为某阶段生成软依赖检查项。
//
// 只有存在软依赖的阶段才返回 spec（否则返回 nil，不占检查清单）。
func SoftDepsSpec(stage int) *Spec {
	deps := SoftDeps[stage]
	if len(deps) == 0 {
		return nil
	}
	// 排序保证报告稳定
	sorted := append([]int(nil), deps...)
	sort.Ints(sorted)
	return &Spec{
		ID:       SoftDepsCheckID,
		Layer:    1,
		Title:    fmt.Sprintf("软依赖阶段 %v 已签署", sorted),
		Severity: SeverityWarning, // 软依赖不阻断签署，只出警告
		Kind:     KindStagesAllSigned,
		Stages:   sorted,
	}
}

// SoftDepsProvider 由调用方注入"查阶段状态"的函数（避免 gate 依赖 store）。
type SoftDepsProvider func(stage int) (status string, ok bool)

var _ = workflow.StatusSigned
