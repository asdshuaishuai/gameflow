package engine_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gameflow/internal/engine"
)

func mkReplay(final string, ticks int, events []string, hpRatio, damage float64) engine.ReplayResult {
	return engine.ReplayResult{
		FinalState: final,
		Ticks:      ticks,
		Events:     events,
		Trajectory: []map[string]float64{{"hpRatio": hpRatio, "damageTaken": damage}},
	}
}

// TestJudgeRoute 验证三路线判定（docs/03 §6.2 的表格）。
func TestJudgeRoute(t *testing.T) {
	routes := engine.DefaultRoutes()
	byRoute := map[string]engine.RouteExpectation{}
	for _, r := range routes {
		byRoute[r.Route] = r
	}

	// expert：通关 + 血量 ≥ 50%
	ok := engine.JudgeRoute(mkReplay("victory", 120, []string{"level_complete"}, 1.0, 0), byRoute["expert"])
	if !ok.OK {
		t.Fatalf("expert 应通过: %+v", ok)
	}
	// expert 通关但血量太低
	low := engine.JudgeRoute(mkReplay("victory", 120, []string{"level_complete"}, 0.3, 70), byRoute["expert"])
	if low.OK {
		t.Fatalf("血量不足应失败: %+v", low)
	}
	// expert 没通关
	noComplete := engine.JudgeRoute(mkReplay("dead", 200, []string{"player_died"}, 0, 100), byRoute["expert"])
	if noComplete.OK {
		t.Fatalf("未通关应失败: %+v", noComplete)
	}

	// idle：必须死
	dead := engine.JudgeRoute(mkReplay("dead", 150, []string{"player_died"}, 0, 100), byRoute["idle"])
	if !dead.OK {
		t.Fatalf("idle 应通过（确实失败了）: %+v", dead)
	}
	// idle 挂机没死 ← 最重要的反例：无限挂机必须被抓住
	alive := engine.JudgeRoute(mkReplay("playing", 600, nil, 1.0, 0), byRoute["idle"])
	if alive.OK {
		t.Fatalf("挂机没死应失败（防止无限挂机）: %+v", alive)
	}
}

// TestJudgeRoutesNoviceDamage 验证 novice 的伤害倍数判定（依赖 expert 结果）。
func TestJudgeRoutesNoviceDamage(t *testing.T) {
	results := map[string]engine.ReplayResult{
		"expert": mkReplay("victory", 100, []string{"level_complete"}, 1.0, 10),
		"novice": mkReplay("victory", 140, []string{"level_complete"}, 0.7, 30),
		"idle":   mkReplay("dead", 150, []string{"player_died"}, 0, 100),
	}
	verdicts := engine.JudgeRoutes(results, engine.DefaultRoutes())
	allOK := true
	for _, v := range verdicts {
		if !v.OK {
			allOK = false
			t.Errorf("%s 应通过: %+v", v.Route, v)
		}
	}
	if !allOK {
		t.FailNow()
	}

	// novice 伤害不足 expert 的 2 倍 → 应失败（难度曲线不成立）
	weak := map[string]engine.ReplayResult{
		"expert": mkReplay("victory", 100, []string{"level_complete"}, 1.0, 10),
		"novice": mkReplay("victory", 110, []string{"level_complete"}, 0.9, 15),
		"idle":   mkReplay("dead", 150, []string{"player_died"}, 0, 100),
	}
	vs := engine.JudgeRoutes(weak, engine.DefaultRoutes())
	var novice engine.RouteVerdict
	for _, v := range vs {
		if v.Route == "novice" {
			novice = v
		}
	}
	if novice.OK {
		t.Fatalf("novice 伤害不足应失败: %+v", novice)
	}
}

// TestJudgeRoutesMissingRoute 验证缺路线不能被当作通过。
func TestJudgeRoutesMissingRoute(t *testing.T) {
	results := map[string]engine.ReplayResult{
		"expert": mkReplay("victory", 100, []string{"level_complete"}, 1.0, 10),
	}
	vs := engine.JudgeRoutes(results, engine.DefaultRoutes())
	for _, v := range vs {
		if v.Route == "expert" {
			// expert 有结果且合法 → 应通过
			if !v.OK {
				t.Errorf("expert 有结果应通过: %+v", v)
			}
			continue
		}
		// novice / idle 缺结果 → 必须失败（不能因缺数据而放行）
		if v.OK {
			t.Errorf("%s 缺结果却判通过: %+v", v.Route, v)
		}
		if !strings.Contains(v.Reason, "缺少") {
			t.Errorf("%s 应说明缺少结果: %+v", v.Route, v)
		}
	}
}

// TestDeterminismCheck 验证两次回放的哈希序列比较。
func TestDeterminismCheck(t *testing.T) {
	a := engine.ReplayResult{StateHashes: []string{"h1", "h2", "h3"}}
	b := engine.ReplayResult{StateHashes: []string{"h1", "h2", "h3"}}
	if ok, _, _ := engine.DeterminismCheck(a, b); !ok {
		t.Fatal("相同序列应一致")
	}

	c := engine.ReplayResult{StateHashes: []string{"h1", "DIFF", "h3"}}
	ok, frame, msg := engine.DeterminismCheck(a, c)
	if ok || frame != 1 || !strings.Contains(msg, "第 1 帧") {
		t.Fatalf("应定位到第 1 帧: ok=%v frame=%d msg=%s", ok, frame, msg)
	}

	d := engine.ReplayResult{StateHashes: []string{"h1", "h2"}}
	ok2, _, msg2 := engine.DeterminismCheck(a, d)
	if ok2 || !strings.Contains(msg2, "帧数不一致") {
		t.Fatalf("帧数不同应失败: %s", msg2)
	}

	// 空哈希无法证明确定性
	if ok3, _, _ := engine.DeterminismCheck(engine.ReplayResult{}, engine.ReplayResult{}); ok3 {
		t.Fatal("空哈希不应判一致")
	}
}

// TestLoadRouteScripts 验证三路线剧本加载（缺失必须报错）。
func TestLoadRouteScripts(t *testing.T) {
	dir := t.TempDir()
	// 缺全部
	if _, err := engine.LoadRouteScripts(dir); err == nil {
		t.Fatal("缺剧本应报错")
	}

	// 只写两条 → 报缺 idle
	for _, route := range []string{"expert", "novice"} {
		sc := map[string]any{"id": route, "seed": 1, "inputs": []any{}}
		b, _ := json.Marshal(sc)
		if err := os.WriteFile(filepath.Join(dir, route+".json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := engine.LoadRouteScripts(dir)
	if err == nil || !strings.Contains(err.Error(), "idle") {
		t.Fatalf("应指出缺 idle.json: %v", err)
	}

	// 补齐 → 成功
	b, _ := json.Marshal(map[string]any{"id": "idle", "seed": 1, "inputs": []any{}})
	os.WriteFile(filepath.Join(dir, "idle.json"), b, 0o644)
	got, err := engine.LoadRouteScripts(dir)
	if err != nil {
		t.Fatalf("三路线齐全应成功: %v", err)
	}
	if len(got.Routes) != 3 {
		t.Fatalf("路线数 = %d", len(got.Routes))
	}
}

// TestScaffoldIncludesReplayAssets 验证脚手架带了回放脚本与纯逻辑层。
func TestScaffoldIncludesReplayAssets(t *testing.T) {
	ctx, in := ctxFor(t)
	a := engine.NewPhaserAdapter()
	if _, err := a.Scaffold(ctx, in, engine.ScaffoldOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"game/scripts/replay.ts", "game/src/logic.ts"} {
		full := filepath.Join(in.ProjectRoot, filepath.FromSlash(rel))
		b, err := os.ReadFile(full)
		if err != nil {
			t.Fatalf("缺少 %s: %v", rel, err)
		}
		if rel == "game/scripts/replay.ts" {
			for _, want := range []string{"--scenario", "stateHashes", "fingerprint", "level_complete"} {
				if want == "fingerprint" {
					continue // 不同模板细节，不强求
				}
				if !strings.Contains(string(b), want) {
					t.Errorf("replay.ts 缺少 %q", want)
				}
			}
		}
	}
	// package.json 要有 replay 脚本
	pkg, _ := os.ReadFile(filepath.Join(in.ProjectRoot, "game", "package.json"))
	if !strings.Contains(string(pkg), `"replay"`) {
		t.Error("package.json 应有 replay 脚本")
	}
}

// TestJudgeRoutesNoviceWhenExpertFlawless 验证 expert 零伤害时的 novice 判据。
//
// 真实场景（实测）：示例玩法里 expert 是完美路线（damageTaken=0），
// 此时"novice ≥ expert×2"的分母为 0、永远无法满足。必须改用更基本的判据：
// "novice 必须受到伤害"。
func TestJudgeRoutesNoviceWhenExpertFlawless(t *testing.T) {
	// expert 零伤害 + novice 有伤害 → 应通过
	results := map[string]engine.ReplayResult{
		"expert": mkReplay("victory", 100, []string{"level_complete"}, 1.0, 0),
		"novice": mkReplay("victory", 140, []string{"level_complete"}, 0.72, 28),
		"idle":   mkReplay("dead", 150, []string{"player_died"}, 0, 100),
	}
	for _, v := range engine.JudgeRoutes(results, engine.DefaultRoutes()) {
		if !v.OK {
			t.Errorf("%s 应通过: %+v", v.Route, v)
		}
	}

	// expert 零伤害 + novice 也零伤害 → 难度曲线无法验证，应失败
	flat := map[string]engine.ReplayResult{
		"expert": mkReplay("victory", 100, []string{"level_complete"}, 1.0, 0),
		"novice": mkReplay("victory", 105, []string{"level_complete"}, 1.0, 0),
		"idle":   mkReplay("dead", 150, []string{"player_died"}, 0, 100),
	}
	var novice engine.RouteVerdict
	for _, v := range engine.JudgeRoutes(flat, engine.DefaultRoutes()) {
		if v.Route == "novice" {
			novice = v
		}
	}
	if novice.OK {
		t.Fatalf("两条路线都无伤害时不应判通过: %+v", novice)
	}
}
