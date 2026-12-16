package gate_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gameflow/internal/gate"
)

var fixedNow = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// setupProject 创建一个临时项目根，并按 map 写入文件。
func setupProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func stage1Files() map[string]string {
	pitch := strings.Repeat("这是一个两句话就能说清的游戏想法。", 20) // > 200 字
	return map[string]string{
		"context/01_pitch.md":       pitch,
		"context/01_competitors.md": strings.Repeat("竞品拆解：玩法、美术、商业化各三条要点。", 15),
		"context/01_scope.md":       "一页以内的 Demo 范围\n第二行\n",
	}
}

func evaluateStage1(t *testing.T, root string) gate.Report {
	t.Helper()
	reg := gate.DefaultRegistry()
	rep := gate.Evaluate(context.Background(), root, 1, reg.For(1), gate.Options{Now: fixedNow})
	return rep
}

func TestStage1GatePass(t *testing.T) {
	root := setupProject(t, stage1Files())
	rep := evaluateStage1(t, root)

	if rep.Overall != gate.OverallPass {
		t.Fatalf("overall = %s, want pass; blocking=%v reason=%s", rep.Overall, rep.Blocking, rep.Reason)
	}
	if rep.Layers["L0"].Status != "pass" {
		t.Errorf("L0 = %s", rep.Layers["L0"].Status)
	}
	if rep.Layers["L1"].Status != "pass" {
		t.Errorf("L1 = %s", rep.Layers["L1"].Status)
	}
	if rep.Layers["L2"].Status != gate.LayerNotApplicable {
		t.Errorf("阶段 1 无 L2 检查项，应为 not_applicable，实际 %s", rep.Layers["L2"].Status)
	}
	if rep.Layers["L3"].Status != gate.LayerPending {
		t.Errorf("L3 = %s, want pending", rep.Layers["L3"].Status)
	}
	if len(rep.Blocking) != 0 {
		t.Errorf("不应有 blocking: %v", rep.Blocking)
	}

	// 证据与依赖文件必须落盘
	if len(rep.DependsOnFiles) == 0 {
		t.Error("DependsOnFiles 不应为空")
	}
	found := false
	for _, f := range rep.DependsOnFiles {
		if f == "context/01_pitch.md" {
			found = true
		}
	}
	if !found {
		t.Errorf("DependsOnFiles 缺少 pitch: %v", rep.DependsOnFiles)
	}
}

// TestMissingFileShortCircuits 验证 L0 失败后 L1 记为 skipped（不跑、也不算 pass）。
func TestMissingFileShortCircuits(t *testing.T) {
	root := setupProject(t, map[string]string{
		"context/01_pitch.md": strings.Repeat("想法", 150), // 只有 pitch，缺另外两份
	})
	rep := evaluateStage1(t, root)

	if rep.Overall != gate.OverallFail {
		t.Fatalf("overall = %s, want fail", rep.Overall)
	}
	if rep.Layers["L0"].Status != "fail" {
		t.Errorf("L0 = %s", rep.Layers["L0"].Status)
	}
	if rep.Layers["L1"].Status != gate.LayerSkipped {
		t.Errorf("L1 应被短路，实际 %s", rep.Layers["L1"].Status)
	}
	if !strings.Contains(rep.Layers["L1"].Reason, "L0") {
		t.Errorf("短路原因应指明 L0: %q", rep.Layers["L1"].Reason)
	}
	if len(rep.Blocking) == 0 {
		t.Error("应记录 blocking 检查项")
	}
	// 失败项必须有证据（docs/03 §3.5）
	var sawEvidence bool
	for _, c := range rep.Layers["L0"].Checks {
		if c.Status == "fail" && len(c.Evidence) > 0 {
			sawEvidence = true
		}
	}
	if !sawEvidence {
		t.Error("失败检查应带证据")
	}
}

// TestWarningDoesNotBlock 验证 warning 失败只进 warnings，不改变 overall（旧原型缺陷）。
func TestWarningDoesNotBlock(t *testing.T) {
	files := stage1Files()
	files["context/01_scope.md"] = strings.Repeat("很长的范围文档\n", 100) // 超过 60 行
	root := setupProject(t, files)
	rep := evaluateStage1(t, root)

	if rep.Overall != gate.OverallPass {
		t.Fatalf("warning 不应阻塞: overall=%s blocking=%v", rep.Overall, rep.Blocking)
	}
	found := false
	for _, w := range rep.Warnings {
		if w == "s1.scope.one_page" {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings 应包含 s1.scope.one_page: %v", rep.Warnings)
	}
}

// TestNoSpecsIsError 验证 G12：没有检查项且不是 gateMode:none → error，绝不当通过。
func TestNoSpecsIsError(t *testing.T) {
	root := setupProject(t, nil)
	rep := gate.Evaluate(context.Background(), root, 7, nil, gate.Options{Now: fixedNow})

	if rep.Overall != gate.OverallError {
		t.Fatalf("overall = %s, want error", rep.Overall)
	}
	if !strings.Contains(rep.Reason, "gateMode") {
		t.Errorf("原因应提到 gateMode: %q", rep.Reason)
	}
}

// TestGateModeNone 验证模板声明无门禁时记 not_applicable（不是 pass）。
func TestGateModeNone(t *testing.T) {
	root := setupProject(t, nil)
	rep := gate.Evaluate(context.Background(), root, 8, nil, gate.Options{GateModeNone: true, Now: fixedNow})

	if rep.Overall != gate.OverallNotApplicable {
		t.Fatalf("overall = %s, want not_applicable", rep.Overall)
	}
	if rep.Layers["L0"].Status != gate.LayerNotApplicable {
		t.Errorf("L0 = %s", rep.Layers["L0"].Status)
	}
}

// TestL2WithoutProviderIsError 验证"无法检查"必须 error（G3/G8）。
func TestL2WithoutProviderIsError(t *testing.T) {
	root := setupProject(t, nil)
	specs := []gate.Spec{{
		ID: "l2.visual", Layer: 2, Title: "视觉验收",
		Severity: gate.SeverityBlocking, Kind: gate.KindFileExists,
		Paths: []string{"context/x.png"},
	}}
	rep := gate.Evaluate(context.Background(), root, 7, specs, gate.Options{HasL2: false, Now: fixedNow})

	if rep.Overall != gate.OverallError {
		t.Fatalf("overall = %s, want error", rep.Overall)
	}
	if rep.Layers["L2"].Status != "error" {
		t.Errorf("L2 = %s", rep.Layers["L2"].Status)
	}
	if !strings.Contains(rep.Layers["L2"].Reason, "视觉评审") {
		t.Errorf("原因应说明视觉评审未配置: %q", rep.Layers["L2"].Reason)
	}
}

// TestDeterministic 验证同一磁盘内容、同一时刻重跑结果完全一致（docs/03 §3.4）。
func TestDeterministic(t *testing.T) {
	root := setupProject(t, stage1Files())

	a := evaluateStage1(t, root)
	b := evaluateStage1(t, root)

	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Fatalf("两次求值不一致:\n%s\n%s", ja, jb)
	}
}

// TestPathEscapeRejected 验证检查项不能读项目根之外的文件。
func TestPathEscapeRejected(t *testing.T) {
	root := setupProject(t, nil)
	specs := []gate.Spec{{
		ID: "bad.path", Layer: 0, Title: "越界读取",
		Severity: gate.SeverityBlocking, Kind: gate.KindFileMinChars,
		Paths: []string{"../outside.md"}, Min: 1,
	}}
	rep := gate.Evaluate(context.Background(), root, 1, specs, gate.Options{Now: fixedNow})

	if rep.Overall == gate.OverallPass {
		t.Fatal("越界路径不应通过")
	}
	if rep.Layers["L0"].Checks[0].Status != gate.StatusError {
		t.Errorf("越界路径应记 error，实际 %s", rep.Layers["L0"].Checks[0].Status)
	}
}

func TestCSVChecks(t *testing.T) {
	root := setupProject(t, map[string]string{
		"context/02_术语表.csv": "术语,定义\n生命值,当前血量\n攻击力,造成伤害\n",
		"context/02_势力.csv":  "势力,简介\nA,甲\nB,乙\nC,丙\n",
		"context/02_lore.md": "世界观",
	})
	reg := gate.DefaultRegistry()
	rep := gate.Evaluate(context.Background(), root, 2, reg.For(2), gate.Options{Now: fixedNow})
	if rep.Overall != gate.OverallPass {
		t.Fatalf("阶段 2 应通过: overall=%s blocking=%v", rep.Overall, rep.Blocking)
	}

	// 重复术语 → 失败
	root2 := setupProject(t, map[string]string{
		"context/02_术语表.csv": "术语,定义\n生命值,当前血量\n生命值,重复定义\n",
		"context/02_势力.csv":  "势力,简介\nA,甲\nB,乙\nC,丙\n",
		"context/02_lore.md": "世界观",
	})
	rep2 := gate.Evaluate(context.Background(), root2, 2, reg.For(2), gate.Options{Now: fixedNow})
	if rep2.Overall != gate.OverallFail {
		t.Fatalf("重复术语应失败: overall=%s", rep2.Overall)
	}
	found := false
	for _, id := range rep2.Blocking {
		if id == "s2.glossary.unique" {
			found = true
		}
	}
	if !found {
		t.Errorf("blocking 应包含 s2.glossary.unique: %v", rep2.Blocking)
	}
}

func TestUnknownKindIsError(t *testing.T) {
	root := setupProject(t, nil)
	specs := []gate.Spec{{
		ID: "x.unknown", Layer: 0, Title: "未知类型",
		Severity: gate.SeverityBlocking, Kind: gate.Kind("nope"),
	}}
	rep := gate.Evaluate(context.Background(), root, 1, specs, gate.Options{Now: fixedNow})
	if rep.Overall != gate.OverallError {
		t.Fatalf("未知检查类型应 error: %s", rep.Overall)
	}
}
