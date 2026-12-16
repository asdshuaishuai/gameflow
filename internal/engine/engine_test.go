package engine_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gameflow/internal/engine"
)

func ctxFor(t *testing.T) (context.Context, engine.EngineContext) {
	t.Helper()
	root := t.TempDir()
	return context.Background(), engine.EngineContext{ProjectRoot: root}
}

// TestRegistryCoversAllEngines 验证四个引擎都在注册表里，且支持级别正确。
func TestRegistryCoversAllEngines(t *testing.T) {
	reg := engine.DefaultRegistry()
	ids := reg.IDs()
	if len(ids) != 4 {
		t.Fatalf("引擎数 = %d: %v", len(ids), ids)
	}
	want := map[engine.EngineID]engine.EngineSupport{
		engine.EnginePhaser:  engine.EnginePriority,
		engine.EngineMelonJS: engine.EnginePriority,
		engine.EngineGodot:   engine.EngineDeferred,
		engine.EngineFlame:   engine.EngineDeferred,
	}
	for id, support := range want {
		a, ok := reg.Get(id)
		if !ok {
			t.Fatalf("缺少引擎 %s", id)
		}
		if a.Support() != support {
			t.Errorf("%s 支持级别 = %s, want %s", id, a.Support(), support)
		}
	}
}

// TestDeferredEnginesNeverPretendSuccess 是重要守卫：
// 暂缓引擎的每个方法都必须返回 ErrDeferred，**绝不假装成功**。
func TestDeferredEnginesNeverPretendSuccess(t *testing.T) {
	reg := engine.DefaultRegistry()
	ctx, in := ctxFor(t)
	for _, id := range []engine.EngineID{engine.EngineGodot, engine.EngineFlame} {
		a, _ := reg.Get(id)
		if res, err := a.Scaffold(ctx, in, engine.ScaffoldOptions{}); !errors.Is(err, engine.ErrDeferred) || res.OK {
			t.Errorf("%s.Scaffold 应返回 ErrDeferred 且 OK=false: res=%+v err=%v", id, res, err)
		}
		if res, err := a.Build(ctx, in, engine.BuildOptions{}); !errors.Is(err, engine.ErrDeferred) || res.OK {
			t.Errorf("%s.Build 应返回 ErrDeferred: %v", id, err)
		}
		if _, err := a.StartDevServer(ctx, in, engine.DevOptions{}); !errors.Is(err, engine.ErrDeferred) {
			t.Errorf("%s.StartDevServer 应返回 ErrDeferred: %v", id, err)
		}
		if _, err := a.RunScenario(ctx, in, engine.ScenarioScript{}); !errors.Is(err, engine.ErrDeferred) {
			t.Errorf("%s.RunScenario 应返回 ErrDeferred: %v", id, err)
		}
		if _, err := a.Capture(ctx, in, 0); !errors.Is(err, engine.ErrDeferred) {
			t.Errorf("%s.Capture 应返回 ErrDeferred: %v", id, err)
		}
		// Describe 可以返回（UI 要显示"暂缓"），但 support 必须是 deferred
		desc, err := a.Describe(ctx, in)
		if err != nil || desc.Support != engine.EngineDeferred {
			t.Errorf("%s.Describe 应标 deferred: %+v %v", id, desc, err)
		}
	}
}

// TestScaffoldPhaser 验证脚手架生成的工程满足 ProjectFiles，且版本锁定。
func TestScaffoldPhaser(t *testing.T) {
	ctx, in := ctxFor(t)
	a := engine.NewPhaserAdapter()

	res, err := a.Scaffold(ctx, in, engine.ScaffoldOptions{Template: engine.TemplatePhaser4})
	if err != nil {
		t.Fatalf("Scaffold: %v", err)
	}
	if !res.OK {
		t.Fatalf("应成功: %+v", res)
	}

	// 关键文件都在
	for _, rel := range a.ProjectFiles() {
		if _, err := os.Stat(filepath.Join(in.ProjectRoot, filepath.FromSlash(rel))); err != nil {
			t.Errorf("缺少 %s: %v", rel, err)
		}
	}

	// 版本必须精确（无 ^ ~ *）
	pkg, err := os.ReadFile(filepath.Join(in.ProjectRoot, "game", "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(pkg)
	if strings.Contains(s, `"^`) || strings.Contains(s, `"~`) {
		t.Errorf("依赖版本不应 floating:\n%s", s)
	}
	if !strings.Contains(s, `"phaser": "4.2.1"`) {
		t.Errorf("应锁定 phaser 4.2.1:\n%s", s)
	}

	// 主代码里有确定性回放桥
	main, err := os.ReadFile(filepath.Join(in.ProjectRoot, "game", "src", "main.ts"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"__GAMEFLOW_BRIDGE__", "stateHash", "TICK_MS"} {
		if !strings.Contains(string(main), want) {
			t.Errorf("回放桥缺少 %q", want)
		}
	}
}

// TestScaffoldRejectsFloatingVersion 验证浮动版本被拒绝。
func TestScaffoldRejectsFloatingVersion(t *testing.T) {
	ctx, in := ctxFor(t)
	a := engine.NewPhaserAdapter()
	in.EngineVersion = "^4.2.1"
	if _, err := a.Scaffold(ctx, in, engine.ScaffoldOptions{}); err == nil {
		t.Fatal("浮动版本应被拒绝")
	}
}

// TestScaffoldDoesNotOverwrite 验证脚手架不覆盖已有文件（agent 的产出）。
func TestScaffoldDoesNotOverwrite(t *testing.T) {
	ctx, in := ctxFor(t)
	a := engine.NewPhaserAdapter()
	if _, err := a.Scaffold(ctx, in, engine.ScaffoldOptions{}); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(in.ProjectRoot, "game", "src", "main.ts")
	if err := os.WriteFile(mainPath, []byte("// agent 写的代码"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := a.Scaffold(ctx, in, engine.ScaffoldOptions{})
	if err != nil {
		t.Fatalf("重复脚手架不应失败: %v", err)
	}
	after, _ := os.ReadFile(mainPath)
	if string(after) != "// agent 写的代码" {
		t.Fatal("不应覆盖 agent 已写的代码")
	}
	// 应有 warning 说明跳过了
	found := false
	for _, d := range res.Diagnostics {
		if strings.Contains(d.Message, "未覆盖") {
			found = true
		}
	}
	if !found {
		t.Errorf("跳过覆盖时应给 warning: %+v", res.Diagnostics)
	}
}

// TestContractParityBetweenEngines 是"EngineAdapter 可替换"的核心证明：
// 两个优先引擎跑同一套契约断言。
func TestContractParityBetweenEngines(t *testing.T) {
	ctx, in := ctxFor(t)
	adapters := []engine.EngineAdapter{engine.NewPhaserAdapter(), engine.NewMelonJSAdapter()}

	for _, a := range adapters {
		t.Run(string(a.ID()), func(t *testing.T) {
			// 1) Describe 的能力矩阵一致
			desc, err := a.Describe(ctx, in)
			if err != nil {
				t.Fatalf("Describe: %v", err)
			}
			if !desc.CanScaffold || !desc.CanBuild || !desc.CanDevServer || !desc.CanReplay || !desc.CanCapture {
				t.Errorf("优先引擎应全能力: %+v", desc)
			}
			if desc.Support != engine.EnginePriority {
				t.Errorf("support = %s", desc.Support)
			}

			// 2) ProjectFiles 一致（阶段 9 的 L0 用同一套）
			if len(a.ProjectFiles()) != 3 {
				t.Errorf("ProjectFiles = %v", a.ProjectFiles())
			}

			// 3) 脚手架产出同样的三件套
			if _, err := a.Scaffold(ctx, in, engine.ScaffoldOptions{}); err != nil {
				t.Fatalf("Scaffold: %v", err)
			}
			for _, rel := range a.ProjectFiles() {
				if _, err := os.Stat(filepath.Join(in.ProjectRoot, filepath.FromSlash(rel))); err != nil {
					t.Errorf("缺少 %s", rel)
				}
			}

			// 4) Diagnostics 在工程就绪时无 error
			diags, err := a.Diagnostics(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range diags {
				if d.Severity == "error" {
					t.Errorf("工程就绪时不应有 error: %+v", d)
				}
			}
		})
	}
}

// TestDiagnosticsReportsMissingFiles 验证工程不完整时诊断报缺失。
func TestDiagnosticsReportsMissingFiles(t *testing.T) {
	ctx, in := ctxFor(t)
	a := engine.NewPhaserAdapter()
	diags, err := a.Diagnostics(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) == 0 {
		t.Fatal("空工程应报缺失文件")
	}
	errorsCount := 0
	for _, d := range diags {
		if d.Severity == "error" {
			errorsCount++
		}
	}
	if errorsCount != len(a.ProjectFiles()) {
		t.Errorf("应报 %d 个缺失文件，实际 %d", len(a.ProjectFiles()), errorsCount)
	}
}

// TestBuildFailsGracefully 验证构建失败被归一成 EngineResult（不 panic、不假成功）。
func TestBuildFailsGracefully(t *testing.T) {
	ctx, in := ctxFor(t)
	a := engine.NewPhaserAdapter()
	res, err := a.Build(ctx, in, engine.BuildOptions{
		Command: []string{"sh", "-c", "echo 'boom' >&2; exit 3"},
	})
	if err != nil {
		t.Fatalf("Build 不应返回 error（失败是结果不是异常）: %v", err)
	}
	if res.OK || res.ExitCode != 3 {
		t.Fatalf("应记录退出码 3 且 OK=false: %+v", res)
	}
	if len(res.Diagnostics) == 0 {
		t.Error("失败应带诊断")
	}
	if res.DurationMS < 0 {
		t.Error("应记录耗时")
	}
}

func TestBuildSuccess(t *testing.T) {
	ctx, in := ctxFor(t)
	a := engine.NewPhaserAdapter()
	res, err := a.Build(ctx, in, engine.BuildOptions{Command: []string{"sh", "-c", "echo built"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.ExitCode != 0 {
		t.Fatalf("应成功: %+v", res)
	}
	if !strings.Contains(res.Output, "built") {
		t.Errorf("应捕获输出: %q", res.Output)
	}
}

func TestEvalAssertions(t *testing.T) {
	res := engine.ReplayResult{
		StateHashes: []string{"a", "b"},
		FinalState:  "dead",
		Ticks:       120,
		Trajectory:  []map[string]float64{{"x": 1}},
	}
	failed := engine.EvalAssertions(res, []engine.ScenarioAssertion{
		{Kind: "final_state", Value: "dead"},    // 通过
		{Kind: "final_state", Value: "victory"}, // 失败
		{Kind: "no_errors"},                     // 通过
		{Kind: "terminated", Value: "true"},     // 通过
	})
	if len(failed) != 1 || !strings.Contains(failed[0], "victory") {
		t.Fatalf("断言结果不对: %v", failed)
	}
}

func TestScenarioMaxTicksDefault(t *testing.T) {
	// 没有 npm 环境时回放会失败，但 MaxTicks 应被补成默认值——
	// 这里只验证不 panic 且返回归一的失败结果。
	ctx, in := ctxFor(t)
	a := engine.NewPhaserAdapter()
	res, err := a.RunScenario(ctx, in, engine.ScenarioScript{ID: "expert", Seed: 1})
	if err != nil {
		t.Fatalf("RunScenario 不应返回 error: %v", err)
	}
	if res.Engine != engine.EnginePhaser {
		t.Errorf("engine = %s", res.Engine)
	}
	// 没有 game 工程 → 应失败但不 panic
	if res.OK {
		t.Errorf("空工程不应回放成功: %+v", res)
	}
}
