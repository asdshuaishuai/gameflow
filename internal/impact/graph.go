// Package impact 实现变更影响分析（docs/03 §5）。
//
// 回归的定义不是"重跑所有检查"，而是：**上游产出的变更是否使下游阶段的证据失效**。
//
// 流程：定位产出所属阶段 → 依赖图传递闭包 → 下游 signed 阶段撤销签署（T17）/
// 其余标 stale（T16）→ 列出只依赖变更文件的检查项。
package impact

import (
	"fmt"
	"gameflow/internal/graph"
	"sort"
)

// Deps 是阶段依赖图（数据，不是代码）：stage → 它直接依赖的阶段。
//
// 与 docs/03 §1.1 的图一致：
//
//	1→2→3；3→4、3→6；4→5；6→7→8；5+8→9；9→10
//
// 8→7 是"重做回路"，不是依赖边，不参与影响传播。
// Deps 是阶段依赖图——直接来自 internal/graph（单一事实来源）。
var Deps = graph.HardDeps

// Dependents 返回直接消费 stage 的下游阶段（依赖图的反向边），按阶段号排序。
func Dependents(stage int) []int {
	var out []int
	for s, deps := range Deps {
		for _, d := range deps {
			if d == stage {
				out = append(out, s)
				break
			}
		}
	}
	sort.Ints(out)
	return out
}

// Downstream 返回 stage 的全部传递下游（不含自身），按阶段号排序。
func Downstream(stage int) []int {
	seen := map[int]bool{}
	var walk func(int)
	walk = func(s int) {
		for _, d := range Dependents(s) {
			if seen[d] {
				continue
			}
			seen[d] = true
			walk(d)
		}
	}
	walk(stage)

	out := make([]int, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Ints(out)
	return out
}

// Upstream 返回 stage 的全部传递上游（不含自身）。
func Upstream(stage int) []int {
	seen := map[int]bool{}
	var walk func(int)
	walk = func(s int) {
		for _, d := range Deps[s] {
			if seen[d] {
				continue
			}
			seen[d] = true
			walk(d)
		}
	}
	walk(stage)

	out := make([]int, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Ints(out)
	return out
}

// OwnerStage 根据产出文件路径判断它属于哪个阶段（约定 context/0N_*）。
//
// 返回 0 表示无法归属（例如用户在 context/ 之外改了文件）。
func OwnerStage(rel string) int {
	// context/01_pitch.md → 1
	var stage int
	if _, err := fmt.Sscanf(rel, "context/%02d", &stage); err == nil {
		if stage >= 1 && stage <= 10 {
			return stage
		}
	}
	return 0
}

// OwnOutputPrefix 返回某阶段产出的路径前缀（context/0N）。
func OwnOutputPrefix(stage int) string {
	return fmt.Sprintf("context/%02d", stage)
}
