package project_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"

	"gameflow/internal/project"
	"gameflow/internal/projectstore"
	"gameflow/internal/workflow"
)

func newStore(t *testing.T) *projectstore.Store {
	t.Helper()
	root := t.TempDir()
	s, err := projectstore.Open(root)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

func TestInitCreatesConfigAndStages(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	res, err := project.Init(ctx, s, project.Default("代号 Demo"))
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if len(res.Created) != 10 {
		t.Fatalf("应创建 10 个阶段，实际 %v", res.Created)
	}

	// 配置文件存在且内容正确
	b, err := os.ReadFile(filepath.Join(s.Root(), project.ConfigPath))
	if err != nil {
		t.Fatalf("配置文件未生成: %v", err)
	}
	var cfg project.Config
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		t.Fatalf("配置不是合法 YAML: %v", err)
	}
	if cfg.Project.Name != "代号 Demo" || cfg.Project.Engine.ID != "phaser" {
		t.Fatalf("配置内容不对: %+v", cfg.Project)
	}
	if !cfg.Limits.AutoRunGateAfterAgent {
		t.Error("默认应开启回合结束自动跑门禁")
	}

	// 阶段文档都在，且是 idle
	for i := 1; i <= 10; i++ {
		st, err := workflow.Load(s, i)
		if err != nil {
			t.Fatalf("阶段 %d 未创建: %v", i, err)
		}
		if st.Status != workflow.StatusIdle {
			t.Errorf("阶段 %d 状态 = %s, want idle", i, st.Status)
		}
		if st.Name == "" {
			t.Errorf("阶段 %d 缺名称", i)
		}
	}
}

func TestInitIsIdempotent(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	if _, err := project.Init(ctx, s, nil); err != nil {
		t.Fatal(err)
	}
	// 改一下阶段 1 的状态，再初始化一次：不应被覆盖
	st, err := workflow.Load(s, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := workflow.ApplyAndSave(ctx, s, 1, workflow.EvStart, workflow.Input{}, "r1"); err != nil {
		t.Fatal(err)
	}
	_ = st

	res, err := project.Init(ctx, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 0 {
		t.Errorf("第二次初始化不应创建任何阶段: %v", res.Created)
	}
	if len(res.Existing) != 10 {
		t.Errorf("应识别 10 个已存在阶段: %v", res.Existing)
	}

	after, err := workflow.Load(s, 1)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != workflow.StatusRunning {
		t.Fatalf("初始化不应覆盖已有状态，实际 %s", after.Status)
	}
}

func TestLoadConfig(t *testing.T) {
	s := newStore(t)

	// 没配置 → Default + ok=false
	cfg, ok, err := project.Load(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Error("未初始化时 ok 应为 false")
	}
	if cfg.Project.Engine.Version == "" {
		t.Error("默认配置应有引擎版本")
	}

	if _, err := project.Init(context.Background(), s, project.Default("X")); err != nil {
		t.Fatal(err)
	}
	cfg2, ok2, err := project.Load(s.Root())
	if err != nil || !ok2 {
		t.Fatalf("Load: ok=%v err=%v", ok2, err)
	}
	if cfg2.Project.Name != "X" {
		t.Errorf("名称 = %q", cfg2.Project.Name)
	}
}

func TestInitRejectsFloatingEngineVersion(t *testing.T) {
	s := newStore(t)
	cfg := project.Default("X")
	cfg.Project.Engine.Version = "" // 浮动版本
	if _, err := project.Init(context.Background(), s, cfg); err == nil {
		t.Fatal("缺 engine.version 应被拒绝")
	}
}

// TestAgentForRole 验证角色 → agent 绑定（docs/03 §4.2）。
//
// 规范：三者可以相同也可以不同；默认 reviewer = producer，
// 但 UI 应提示"审查者与产出者相同，建议交叉审查"。
//
// 缺陷（第 82 轮前）：三个角色共用 `defaultAgentID()`——
// **无法配置交叉审查**，同一个 agent 又产出又审查等于自己给自己判分。
func TestAgentForRole(t *testing.T) {
	t.Run("默认 reviewer 跟随 producer", func(t *testing.T) {
		c := project.Default("p")
		c.Roles.Producer.Agent = "claude"
		c.Roles.Reviewer.Agent = "" // 未显式绑定
		if got := c.AgentForRole("reviewer"); got != "claude" {
			t.Errorf("默认 reviewer 应跟随 producer，实际 %q", got)
		}
	})

	t.Run("显式绑定时用绑定的 agent", func(t *testing.T) {
		c := project.Default("p")
		c.Roles.Producer.Agent = "claude"
		c.Roles.Reviewer.Agent = "codex"
		if got := c.AgentForRole("producer"); got != "claude" {
			t.Errorf("producer 应为 claude，实际 %q", got)
		}
		if got := c.AgentForRole("reviewer"); got != "codex" {
			t.Errorf("reviewer 应为 codex（交叉审查），实际 %q", got)
		}
	})

	t.Run("vision 独立绑定", func(t *testing.T) {
		c := project.Default("p")
		c.Roles.Vision.Agent = "gemini"
		if got := c.AgentForRole("vision"); got != "gemini" {
			t.Errorf("vision 应为 gemini，实际 %q", got)
		}
	})

	t.Run("未知角色返回空串", func(t *testing.T) {
		c := project.Default("p")
		if got := c.AgentForRole("unknown"); got != "" {
			t.Errorf("未知角色应返回空串，实际 %q", got)
		}
	})

	t.Run("nil 配置安全", func(t *testing.T) {
		var c *project.Config
		if got := c.AgentForRole("producer"); got != "" {
			t.Errorf("nil 配置应返回空串，实际 %q", got)
		}
	})
}

// TestReviewerSameAsProducer 验证交叉审查提示的依据。
func TestReviewerSameAsProducer(t *testing.T) {
	c := project.Default("p")
	c.Roles.Producer.Agent = "claude"
	c.Roles.Reviewer.Agent = ""
	if !c.ReviewerSameAsProducer() {
		t.Error("reviewer 未绑定时默认跟随 producer，应判定为相同")
	}
	c.Roles.Reviewer.Agent = "codex"
	if c.ReviewerSameAsProducer() {
		t.Error("显式绑定不同 agent 时不应判定为相同")
	}
}
