// Package graph 是阶段依赖图的**单一事实来源**（docs/03 §1.1）。
//
// 之前这份图散在三处：internal/impact.Deps、cmd/gameflow-core.stageDeps、
// internal/mcpserver.StageDeps。三份手工维护的副本——正是漂移的温床
// （上一轮就发现过文档依赖表与代码不一致）。
//
// 现在只有这里一份；其余位置返回它，且有测试保证 docs/03 的表格与它一致。
package graph

import "sort"

// HardDeps 是硬依赖：阶段启动前，这些上游必须已签署。
//
//	1→2→3；3→4、3→6；4→5；6→7→8；5+8→9；9→10
//
// 注意 8→7 是"重做回路"，不是依赖边，不参与影响传播。
var HardDeps = map[int][]int{
	1:  {},
	2:  {1},
	3:  {2},
	4:  {3},
	5:  {4},
	6:  {3},
	7:  {6},
	8:  {7},
	9:  {5, 8},
	10: {9},
}

// SoftDeps 是软依赖：不阻止开工，但门禁时检查并给出警告。
//
// 典型是阶段 10（Demo 验收）——硬依赖只有 9，但验收绕不开
// 7（素材）和 8（动画）。软依赖用来抓这种漏检。
var SoftDeps = map[int][]int{
	1:  {},
	2:  {},
	3:  {1},
	4:  {},
	5:  {3},
	6:  {2},
	7:  {2},
	8:  {},
	9:  {3, 4},
	10: {7, 8},
}

// Hard 返回某阶段的硬依赖（有序副本，调用方修改不影响本表）。
func Hard(stage int) []int {
	d := HardDeps[stage]
	out := make([]int, len(d))
	copy(out, d)
	sort.Ints(out)
	return out
}

// Soft 返回某阶段的软依赖（有序副本）。
func Soft(stage int) []int {
	d := SoftDeps[stage]
	out := make([]int, len(d))
	copy(out, d)
	sort.Ints(out)
	return out
}

// Downstream 返回直接依赖 stage 的后续阶段（用于影响分析传播）。
func Downstream(stage int) []int {
	var out []int
	for s, deps := range HardDeps {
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

// Closure 返回 stage 的全部下游（含间接），不含自身。
func Closure(stage int) []int {
	seen := map[int]bool{}
	var walk func(int)
	walk = func(s int) {
		for _, d := range Downstream(s) {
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

// AllHard 返回整张硬依赖图（供文档生成与校验）。
func AllHard() map[int][]int {
	out := make(map[int][]int, len(HardDeps))
	for k, v := range HardDeps {
		c := make([]int, len(v))
		copy(c, v)
		sort.Ints(c)
		out[k] = c
	}
	return out
}

// AllSoft 返回整张软依赖图。
func AllSoft() map[int][]int {
	out := make(map[int][]int, len(SoftDeps))
	for k, v := range SoftDeps {
		c := make([]int, len(v))
		copy(c, v)
		sort.Ints(c)
		out[k] = c
	}
	return out
}
