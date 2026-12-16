package main

import (
	"fmt"
	"sync"

	"gameflow/internal/graph"
	"gameflow/internal/ipc"
	"gameflow/internal/workflow"
)

// stageLocks 是**按阶段**的分锁。
//
// 早期用一把全局 stageMu，导致任意两个阶段的操作互相串行——文档要求的
// 并行组 {4,6} 与 {7,8,9}（docs/03 §7.3）根本并行不起来。
//
// 正确的不变式是"**同一阶段**单写者"，而不是"整个项目单写者"：
// 阶段文档彼此独立，跨阶段的原子性由 Project Store 的每文档写锁保证。
type stageLocks struct {
	mu    sync.Mutex
	locks map[int]*sync.Mutex
}

func newStageLocks() *stageLocks {
	return &stageLocks{locks: make(map[int]*sync.Mutex)}
}

// Lock 锁住某个阶段，返回解锁函数。
func (s *stageLocks) Lock(stageID int) func() {
	s.mu.Lock()
	l, ok := s.locks[stageID]
	if !ok {
		l = &sync.Mutex{}
		s.locks[stageID] = l
	}
	s.mu.Unlock()

	l.Lock()
	return l.Unlock
}

// stageDeps 是阶段硬依赖图——直接来自 internal/graph（单一事实来源）。
var stageDeps = graph.HardDeps

// sameGroup 报告两个阶段是否属于同一个并行组（组内可同时运行）。
//
// 并行组来自 docs/03 §7.3：{4,6} 与 {7,8,9}。
// 注意 7→8 是硬依赖（8 依赖 7），所以 {7,8,9} 组内实际只有 9 能与 7 并行；
// 这里只用于"能否同时跑"的提示，真正的硬约束由 checkDeps 保证。
func sameGroup(a, b int) bool {
	groups := [][]int{{4, 6}, {7, 8, 9}}
	for _, g := range groups {
		hasA, hasB := false, false
		for _, s := range g {
			if s == a {
				hasA = true
			}
			if s == b {
				hasB = true
			}
		}
		if hasA && hasB {
			return true
		}
	}
	return false
}

// checkDeps 校验阶段的硬依赖是否都已 signed（docs/03 §1.1）。
//
// 返回 (ok, 未满足的依赖, 可并行提示)。
// 这是编排器层的强制门岗：UI 的锁只是提示，真正的拦截在这里。
func (c *core) checkDeps(stageID int) (bool, []int, []int) {
	deps := stageDeps[stageID]
	if len(deps) == 0 {
		return true, nil, nil
	}
	var missing []int
	for _, d := range deps {
		st, err := workflow.Load(c.store, d)
		if err != nil || st.Status != workflow.StatusSigned {
			missing = append(missing, d)
		}
	}
	if len(missing) > 0 {
		return false, missing, nil
	}

	// 依赖都满足：找出"同组里可以同时跑"的阶段（仅供参考）。
	var parallel []int
	for other := 1; other <= 10; other++ {
		if other == stageID || !sameGroup(stageID, other) {
			continue
		}
		if ost, err := workflow.Load(c.store, other); err == nil {
			if ost.Status != workflow.StatusSigned {
				parallel = append(parallel, other)
			}
		}
	}
	return true, nil, parallel
}

// requireDeps 是 checkDeps 的错误化包装，供命令层直接使用。
func (c *core) requireDeps(stageID int) error {
	ok, missing, _ := c.checkDeps(stageID)
	if ok {
		return nil
	}
	return &ipc.RPCError{
		Code:    ipc.CodeInvalidParams,
		Message: fmt.Sprintf("阶段 %d 的硬依赖尚未签署: %v（先完成这些阶段）", stageID, missing),
	}
}
