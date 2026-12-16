package project_test

import (
	"strings"
	"testing"

	"gameflow/internal/project"
	"gameflow/internal/workflow"
)

// TestTemplateFrozenAfterFirstSigned 验证模板冻结条件（docs/03 §8）。
//
// 规范：「阶段集合 / 阶段禁用 只能在**新建项目时**通过 stageTemplate 预声明；
// 模板产生首个 signed 后冻结，运行时不得增删阶段」。
//
// 为什么这是产品不变量而非"待做功能"：
// 允许运行中禁用/删除已签署阶段，等于抹掉它的验收证据——
// 这是一条不需要任何 skip 开关的绕过链。
func TestTemplateFrozenAfterFirstSigned(t *testing.T) {
	mk := func(id int, status workflow.Status) *workflow.Stage {
		st := workflow.NewStage(id, "阶段")
		st.Status = status
		return st
	}

	t.Run("没有已签署阶段时不冻结", func(t *testing.T) {
		stages := []*workflow.Stage{
			mk(1, workflow.StatusRunning), mk(2, workflow.StatusIdle),
		}
		frozen, _ := project.TemplateFrozen(stages)
		if frozen {
			t.Error("无 signed 阶段时不应冻结")
		}
	})

	t.Run("任一阶段已签署即冻结", func(t *testing.T) {
		stages := []*workflow.Stage{
			mk(1, workflow.StatusSigned), mk(2, workflow.StatusIdle),
		}
		frozen, at := project.TemplateFrozen(stages)
		if !frozen {
			t.Fatal("有 signed 阶段时应冻结")
		}
		if at != 1 {
			t.Errorf("应报告冻结于阶段 1，实际 %d", at)
		}
	})

	t.Run("空列表不冻结", func(t *testing.T) {
		if frozen, _ := project.TemplateFrozen(nil); frozen {
			t.Error("空阶段列表不应冻结")
		}
	})
}

// TestValidateStageSetChange 验证冻结后拒绝增删阶段。
func TestValidateStageSetChange(t *testing.T) {
	signed := workflow.NewStage(1, "立项")
	signed.Status = workflow.StatusSigned
	stages := []*workflow.Stage{signed}

	t.Run("未冻结时允许", func(t *testing.T) {
		idle := workflow.NewStage(1, "立项")
		for _, adding := range []bool{true, false} {
			if err := project.ValidateStageSetChange([]*workflow.Stage{idle}, adding); err != nil {
				t.Errorf("未冻结时 adding=%v 不应拒绝: %v", adding, err)
			}
		}
	})

	t.Run("冻结后新增被拒", func(t *testing.T) {
		err := project.ValidateStageSetChange(stages, true)
		if err == nil {
			t.Fatal("冻结后新增阶段应被拒绝")
		}
		if !strings.Contains(err.Error(), "冻结") {
			t.Errorf("错误信息应说明冻结，实际 %v", err)
		}
	})

	t.Run("冻结后删除/禁用被拒", func(t *testing.T) {
		err := project.ValidateStageSetChange(stages, false)
		if err == nil {
			t.Fatal("冻结后禁用阶段应被拒绝（等于抹掉验收证据）")
		}
		if !strings.Contains(err.Error(), "禁用") {
			t.Errorf("错误信息应提到禁用，实际 %v", err)
		}
	})
}

// TestTemplateSummary 验证模板状态摘要（供诊断输出）。
func TestTemplateSummary(t *testing.T) {
	cfg := project.Default("p")
	cfg.StageTemplate = "custom-template"
	cfg.Project.DisabledStages = []int{8}

	// 未冻结
	s := project.TemplateSummary(cfg, []*workflow.Stage{workflow.NewStage(1, "x")})
	if s["template"] != "custom-template" {
		t.Errorf("应带模板名，实际 %v", s["template"])
	}
	if s["frozen"] != false {
		t.Errorf("未冻结时 frozen 应为 false，实际 %v", s["frozen"])
	}
	if _, ok := s["disabledStages"]; !ok {
		t.Error("应带 disabledStages")
	}

	// 已冻结
	signed := workflow.NewStage(2, "y")
	signed.Status = workflow.StatusSigned
	s2 := project.TemplateSummary(cfg, []*workflow.Stage{signed})
	if s2["frozen"] != true {
		t.Errorf("已冻结时 frozen 应为 true，实际 %v", s2["frozen"])
	}
	if s2["frozenAtStage"] != 2 {
		t.Errorf("应报告冻结阶段 2，实际 %v", s2["frozenAtStage"])
	}
}

// TestTemplateSummaryNilConfig 验证 nil 配置安全。
func TestTemplateSummaryNilConfig(t *testing.T) {
	s := project.TemplateSummary(nil, nil)
	if s["template"] != "unknown" {
		t.Errorf("nil 配置应返回 unknown，实际 %v", s["template"])
	}
}
