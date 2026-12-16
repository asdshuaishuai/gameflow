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

var fixedNow2 = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func file(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRegistryCoversAllStages 是"十阶段全覆盖"的守护测试。
//
// 每个阶段都必须有 L0 与 L1 检查项，否则该阶段永远无法通过门禁
// （零检查项按 G12 记 error），项目就卡死在 3/10。
func TestRegistryCoversAllStages(t *testing.T) {
	reg := gate.DefaultRegistry()
	for _, stage := range gate.AllStages() {
		specs := reg.For(stage)
		if len(specs) == 0 {
			t.Errorf("阶段 %d 没有任何检查项", stage)
			continue
		}
		layers := map[int]int{}
		for _, s := range specs {
			layers[s.Layer]++
			if s.ID == "" || s.Title == "" {
				t.Errorf("阶段 %d 有检查项缺 id/title: %+v", stage, s)
			}
		}
		if layers[0] == 0 {
			t.Errorf("阶段 %d 缺少 L0 检查项", stage)
		}
		if layers[1] == 0 {
			t.Errorf("阶段 %d 缺少 L1 检查项", stage)
		}
		if layers[2] != 0 && !reg.HasL2(stage) {
			t.Errorf("阶段 %d 有 L2 检查项但 HasL2=false", stage)
		}
	}
}

// TestVisionDisabledByDefault 验证 L2 默认不进入清单（M1/M2 无视觉评审）。
func TestVisionDisabledByDefault(t *testing.T) {
	reg := gate.DefaultRegistry()
	for _, stage := range gate.AllStages() {
		for _, s := range reg.For(stage) {
			if s.Layer == 2 {
				t.Fatalf("默认注册表不应包含 L2 检查项（阶段 %d: %s）", stage, s.ID)
			}
		}
	}

	// 打开视觉后：阶段 5–10 应出现 L2 检查项，且 HasL2 为真
	withVision := reg.WithVision()
	for _, stage := range []int{5, 6, 7, 8, 9, 10} {
		if !withVision.HasL2(stage) {
			t.Errorf("WithVision 后阶段 %d 应有 L2", stage)
		}
		found := false
		for _, s := range withVision.For(stage) {
			if s.Layer == 2 {
				found = true
			}
		}
		if !found {
			t.Errorf("WithVision 后阶段 %d 缺少 L2 检查项", stage)
		}
	}
}

// stage4Fixtures 是一套能通过阶段 4 门禁的数值表。
func stage4Fixtures() map[string]string {
	return map[string]string{
		"context/04_属性表.csv":   "属性ID,名称,基础值\nATK,攻击,10\nHP,生命,100\n",
		"context/04_实体表.csv":   "实体ID,类型\nE1,enemy\n",
		"context/04_公式表.csv":   "公式ID,表达式\nF1,ATK*2\n",
		"context/04_成长曲线.csv":  "等级,所需经验\n1,100\n2,200\n3,350\n",
		"context/04_掉落经济表.csv": "关卡,产出,消耗\n1,100,100\n",
	}
}

func evalStage(t *testing.T, root string, stage int, reg *gate.Registry) gate.Report {
	t.Helper()
	return gate.Evaluate(context.Background(), root, stage, reg.For(stage), gate.Options{Now: fixedNow2})
}

func TestStage4Gate(t *testing.T) {
	root := t.TempDir()
	for rel, c := range stage4Fixtures() {
		file(t, root, rel, c)
	}
	reg := gate.DefaultRegistry()
	rep := evalStage(t, root, 4, reg)
	if rep.Overall != gate.OverallPass {
		t.Fatalf("阶段 4 应通过: overall=%s blocking=%v", rep.Overall, rep.Blocking)
	}

	// 经济失衡 → 失败
	bad := t.TempDir()
	badFix := stage4Fixtures()
	badFix["context/04_掉落经济表.csv"] = "关卡,产出,消耗\n1,500,100\n"
	for rel, c := range badFix {
		file(t, bad, rel, c)
	}
	rep2 := evalStage(t, bad, 4, reg)
	if rep2.Overall != gate.OverallFail {
		t.Fatalf("经济失衡应失败: %s", rep2.Overall)
	}
	if !contains(rep2.Blocking, "s4.economy.balance") {
		t.Errorf("blocking 应含 s4.economy.balance: %v", rep2.Blocking)
	}

	// 成长曲线下降 → 失败
	bad2 := t.TempDir()
	fix2 := stage4Fixtures()
	fix2["context/04_成长曲线.csv"] = "等级,所需经验\n1,300\n2,200\n"
	for rel, c := range fix2 {
		file(t, bad2, rel, c)
	}
	rep3 := evalStage(t, bad2, 4, reg)
	if !contains(rep3.Blocking, "s4.growth.monotonic") {
		t.Errorf("成长倒退应被拦下: %v", rep3.Blocking)
	}
}

func TestStage5Gate(t *testing.T) {
	root := t.TempDir()
	file(t, root, "context/05_关卡设计文档.md", "关卡 1-3 说明")
	file(t, root, "context/05_难度曲线.csv", "关卡,难度\n1,1\n2,2\n3,3\n")
	file(t, root, "context/05_节奏曲线.csv", "关卡,强度\n1,1\n2,2\n3,1\n")
	reg := gate.DefaultRegistry()
	if rep := evalStage(t, root, 5, reg); rep.Overall != gate.OverallPass {
		t.Fatalf("阶段 5 应通过: %s %v", rep.Overall, rep.Blocking)
	}

	// 难度下降
	bad := t.TempDir()
	file(t, bad, "context/05_关卡设计文档.md", "x")
	file(t, bad, "context/05_难度曲线.csv", "关卡,难度\n1,3\n2,2\n3,1\n")
	file(t, bad, "context/05_节奏曲线.csv", "关卡,强度\n1,1\n2,2\n3,1\n")
	rep := evalStage(t, bad, 5, reg)
	if !contains(rep.Blocking, "s5.difficulty.monotonic") {
		t.Errorf("难度下降应被拦下: %v", rep.Blocking)
	}

	// 节奏连续 3 段同强度
	bad2 := t.TempDir()
	file(t, bad2, "context/05_关卡设计文档.md", "x")
	file(t, bad2, "context/05_难度曲线.csv", "关卡,难度\n1,1\n2,2\n3,3\n")
	file(t, bad2, "context/05_节奏曲线.csv", "关卡,强度\n1,1\n2,1\n3,1\n")
	rep2 := evalStage(t, bad2, 5, reg)
	if !contains(rep2.Blocking, "s5.rhythm.no_plateau") {
		t.Errorf("节奏平板应被拦下: %v", rep2.Blocking)
	}
}

func TestStage6Gate(t *testing.T) {
	root := t.TempDir()
	file(t, root, "context/06_角色设计.md", "主角：红发少女")
	file(t, root, "context/06_怪物设计.md", "史莱姆：绿色")
	file(t, root, "context/06_角色表.csv", "角色ID,名称\nC001,主角\nC002,反派\n")
	reg := gate.DefaultRegistry()
	if rep := evalStage(t, root, 6, reg); rep.Overall != gate.OverallPass {
		t.Fatalf("阶段 6 应通过: %s %v", rep.Overall, rep.Blocking)
	}

	// 空话 → warning，不阻塞
	root2 := t.TempDir()
	file(t, root2, "context/06_角色设计.md", "主角：看起来很酷")
	file(t, root2, "context/06_怪物设计.md", "史莱姆")
	file(t, root2, "context/06_角色表.csv", "角色ID,名称\nC001,主角\n")
	rep := evalStage(t, root2, 6, reg)
	if rep.Overall != gate.OverallPass {
		t.Fatalf("空话应为 warning 不阻塞: %s %v", rep.Overall, rep.Blocking)
	}
	if !contains(rep.Warnings, "s6.no_empty_words") {
		t.Errorf("warnings 应含 s6.no_empty_words: %v", rep.Warnings)
	}

	// 编号重复 → 失败
	root3 := t.TempDir()
	file(t, root3, "context/06_角色设计.md", "x")
	file(t, root3, "context/06_怪物设计.md", "y")
	file(t, root3, "context/06_角色表.csv", "角色ID,名称\nC001,主角\nC001,反派\n")
	rep3 := evalStage(t, root3, 6, reg)
	if !contains(rep3.Blocking, "s6.characters.unique") {
		t.Errorf("重复编号应被拦下: %v", rep3.Blocking)
	}
}

func TestStage7And8Gates(t *testing.T) {
	root := t.TempDir()
	file(t, root, "context/07_素材/a.png", "fake-png")
	file(t, root, "context/07_配方库.json", `{"items":[{"id":"a","prompt":"x"}]}`)
	file(t, root, "context/08_sprites/f1.png", "frame")
	file(t, root, "context/08_动画配置表.json", `{"clips":[{"id":"walk","frames":4}]}`)
	file(t, root, "context/08_reports/report.json",
		`{"worst_bg_purity":0.95,"loop_diff":0.05,"baseline_drift_px":1.0}`)

	reg := gate.DefaultRegistry()
	if rep := evalStage(t, root, 7, reg); rep.Overall != gate.OverallPass {
		t.Fatalf("阶段 7 应通过: %s %v", rep.Overall, rep.Blocking)
	}
	if rep := evalStage(t, root, 8, reg); rep.Overall != gate.OverallPass {
		t.Fatalf("阶段 8 应通过: %s %v", rep.Overall, rep.Blocking)
	}

	// QC 不达标 → 失败
	bad := t.TempDir()
	file(t, bad, "context/08_sprites/f1.png", "frame")
	file(t, bad, "context/08_动画配置表.json", `{"clips":[]}`)
	file(t, bad, "context/08_reports/report.json",
		`{"worst_bg_purity":0.5,"loop_diff":0.5,"baseline_drift_px":9.0}`)
	rep := evalStage(t, bad, 8, reg)
	if rep.Overall != gate.OverallFail {
		t.Fatalf("QC 不达标应失败: %s", rep.Overall)
	}
	if !contains(rep.Blocking, "s8.qc.thresholds") {
		t.Errorf("blocking 应含 s8.qc.thresholds: %v", rep.Blocking)
	}
}

func TestStage9Gate(t *testing.T) {
	root := t.TempDir()
	file(t, root, "game/package.json", `{"name":"demo"}`)
	file(t, root, "game/src/main.ts", "// entry")
	reg := gate.DefaultRegistry()
	if rep := evalStage(t, root, 9, reg); rep.Overall != gate.OverallPass {
		t.Fatalf("阶段 9 应通过: %s %v", rep.Overall, rep.Blocking)
	}
}

// TestStage10RequiresAllUpstreamSigned 验证最终验收的门槛：上游未签署就不能过。
func TestStage10RequiresAllUpstreamSigned(t *testing.T) {
	root := t.TempDir()
	report := strings.Repeat("维度 1 结论：通过\n", 10)
	file(t, root, "context/10_验收报告.md", report)

	reg := gate.DefaultRegistry()

	// 没有阶段状态提供者 → error（无法检查，不能当通过）
	specs := reg.For(10)
	rep := gate.Evaluate(context.Background(), root, 10, specs, gate.Options{Now: fixedNow2})
	if rep.Overall != gate.OverallError {
		t.Fatalf("缺 StageStatus 应 error: %s", rep.Overall)
	}

	// 全部签署 → pass
	allSigned := func(stage int) (string, bool) { return "signed", true }
	rep2 := gate.Evaluate(context.Background(), root, 10, specs, gate.Options{
		Now: fixedNow2, StageStatus: allSigned,
	})
	if rep2.Overall != gate.OverallPass {
		t.Fatalf("上游全签署应通过: %s %v", rep2.Overall, rep2.Blocking)
	}

	// 有一个未签署 → fail
	partial := func(stage int) (string, bool) {
		if stage == 8 {
			return "running", true
		}
		return "signed", true
	}
	rep3 := gate.Evaluate(context.Background(), root, 10, specs, gate.Options{
		Now: fixedNow2, StageStatus: partial,
	})
	if rep3.Overall != gate.OverallFail {
		t.Fatalf("有阶段未签署应失败: %s", rep3.Overall)
	}
	if !contains(rep3.Blocking, "s10.upstream.signed") {
		t.Errorf("blocking 应含 s10.upstream.signed: %v", rep3.Blocking)
	}
}

// TestAllStageFixturesPass 用"合格形态"的产出把 1–10 全跑一遍，确保没有阶段
// 因检查项写错而永久失败。
func TestAllStageFixturesPass(t *testing.T) {
	root := t.TempDir()
	fixtures := map[string]string{
		"context/01_pitch.md":            strings.Repeat("想法", 150),
		"context/01_competitors.md":      strings.Repeat("竞品", 200),
		"context/01_scope.md":            "范围\n",
		"context/02_lore.md":             "世界观",
		"context/02_术语表.csv":             "术语,定义\n生命值,血量\n",
		"context/02_势力.csv":              "势力\nA\nB\nC\n",
		"context/03_GDD.md":              "设计支柱一\n设计支柱二\n设计支柱三\n循环层1\n循环层2\n循环层3\n",
		"context/05_关卡设计文档.md":           "关卡",
		"context/05_难度曲线.csv":            "关卡,难度\n1,1\n2,2\n3,3\n",
		"context/05_节奏曲线.csv":            "关卡,强度\n1,1\n2,2\n3,3\n",
		"context/06_角色设计.md":             "主角",
		"context/06_怪物设计.md":             "史莱姆",
		"context/06_角色表.csv":             "角色ID\nC1\nC2\n",
		"context/07_素材/a.png":            "x",
		"context/07_配方库.json":            `{"items":[]}`,
		"context/08_sprites/f.png":       "x",
		"context/08_动画配置表.json":          `{"clips":[]}`,
		"context/08_reports/report.json": `{"worst_bg_purity":0.95,"loop_diff":0.05,"baseline_drift_px":1}`,
		"context/10_验收报告.md":             strings.Repeat("维度 x：通过\n", 10),
		"game/package.json":              `{"name":"d"}`,
		"game/src/main.ts":               "//",
	}
	for rel, c := range fixtures {
		file(t, root, rel, c)
	}
	for rel, c := range stage4Fixtures() {
		file(t, root, rel, c)
	}

	reg := gate.DefaultRegistry()
	allSigned := func(stage int) (string, bool) { return "signed", true }
	for _, stage := range gate.AllStages() {
		rep := gate.Evaluate(context.Background(), root, stage, reg.For(stage), gate.Options{
			Now: fixedNow2, StageStatus: allSigned,
		})
		if rep.Overall != gate.OverallPass {
			b, _ := json.Marshal(rep.Blocking)
			t.Fatalf("阶段 %d 未通过: overall=%s blocking=%s", stage, rep.Overall, b)
		}
	}
}

func contains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}
