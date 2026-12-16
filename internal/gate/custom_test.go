package gate_test

import (
	"strings"
	"testing"

	"gameflow/internal/gate"
)

func baselineSpecs() []gate.Spec {
	return gate.DefaultRegistry().For(1) // 阶段 1 的基线检查项
}

// TestCustomSpecPrefixRequired 验证 ID 必须以 custom. 开头（docs/03 §8）。
//
// 不加这个前缀的自定义项会被误认为基线检查项——审计时无法区分
// "模板要求的"和"项目加的"。
func TestCustomSpecPrefixRequired(t *testing.T) {
	err := gate.ValidateCustomSpecs([]gate.CustomSpec{{
		ID: "s1.my_extra", Stage: 1, Layer: 1, Title: "x",
		Severity: "blocking", Kind: string(gate.KindFileExists),
	}}, baselineSpecs())
	if err == nil {
		t.Fatal("缺少 custom. 前缀应被拒绝")
	}
	if !strings.Contains(err.Error(), "custom.") {
		t.Errorf("错误信息应说明前缀要求，实际 %v", err)
	}
}

// TestCustomSpecCannotShadowBaseline 是最重要的守护：
// 自定义检查项**不得与基线同名**。
//
// 为什么关键：同名即等于"覆盖"。若允许 `custom` 用低 severity 覆盖基线，
// 用户就能把 blocking 降为 warning——这正是 §8 明确禁止的绕过路径。
func TestCustomSpecCannotShadowBaseline(t *testing.T) {
	base := baselineSpecs()
	if len(base) == 0 {
		t.Fatal("基线为空，测试前提不成立")
	}
	// 用基线真实 ID 构造一个"同名覆盖"企图
	shadow := gate.CustomSpec{
		ID: base[0].ID, Stage: 1, Layer: 1, Title: "伪装的低severity",
		Severity: "warning", Kind: string(gate.KindFileExists),
	}
	err := gate.ValidateCustomSpecs([]gate.CustomSpec{shadow}, base)
	if err == nil {
		t.Fatal("与基线同名必须被拒绝（否则'追加'就等于'降级覆盖'）")
	}
	if !strings.Contains(err.Error(), "同名") {
		t.Errorf("错误信息应点明同名问题，实际 %v", err)
	}
}

// TestCustomSpecWithCustomPrefixOk 验证合法的自定义项通过。
func TestCustomSpecWithCustomPrefixOk(t *testing.T) {
	err := gate.ValidateCustomSpecs([]gate.CustomSpec{{
		ID: "custom.s1.pitch_has_hook", Stage: 1, Layer: 1,
		Title: "pitch 必须有钩子段", Severity: "blocking",
		Kind: string(gate.KindSectionCount), SectionPrefix: "钩子", Min: 1,
		Paths: []string{"context/01_pitch.md"},
	}}, baselineSpecs())
	if err != nil {
		t.Fatalf("合法的自定义项不应被拒: %v", err)
	}
}

// TestCustomSpecRejectsDisableSeverity 验证没有"关闭检查项"这个选项。
func TestCustomSpecRejectsDisableSeverity(t *testing.T) {
	for _, sev := range []string{"off", "none", "disabled", "skip", ""} {
		err := gate.ValidateCustomSpecs([]gate.CustomSpec{{
			ID: "custom.s1.x", Stage: 1, Layer: 1, Title: "x",
			Severity: sev, Kind: string(gate.KindFileExists),
		}}, nil)
		if err == nil {
			t.Errorf("severity=%q 应被拒绝（没有'关闭检查项'的选项）", sev)
		}
	}
}

// TestCustomSpecRejectsScriptKind 验证不引入脚本式自定义检查。
//
// 允许项目自带执行逻辑会让安全边界失控——检查项变成可编程的，
// "门禁不可绕过"就无从保证。
func TestCustomSpecRejectsScriptKind(t *testing.T) {
	err := gate.ValidateCustomSpecs([]gate.CustomSpec{{
		ID: "custom.s1.script", Stage: 1, Layer: 1, Title: "跑我的脚本",
		Severity: "blocking", Kind: "custom.script",
	}}, nil)
	if err == nil {
		t.Fatal("未知/脚本式检查类型应被拒绝")
	}
	if !strings.Contains(err.Error(), "未知检查类型") {
		t.Errorf("错误信息应说明类型未知，实际 %v", err)
	}
}

// TestCustomSpecRejectsL3 验证不能自定义 L3（人工签署）。
func TestCustomSpecRejectsL3(t *testing.T) {
	err := gate.ValidateCustomSpecs([]gate.CustomSpec{{
		ID: "custom.s1.sign", Stage: 1, Layer: 3, Title: "自动签署",
		Severity: "blocking", Kind: string(gate.KindFileExists),
	}}, nil)
	if err == nil {
		t.Fatal("L3 是人工签署，不能自定义（否则可伪造签署）")
	}
}

// TestCustomSpecsForStage 验证按阶段过滤。
func TestCustomSpecsForStage(t *testing.T) {
	specs := []gate.CustomSpec{
		{ID: "custom.s1.a", Stage: 1, Layer: 1, Title: "A", Severity: "blocking", Kind: string(gate.KindFileExists)},
		{ID: "custom.s4.b", Stage: 4, Layer: 1, Title: "B", Severity: "blocking", Kind: string(gate.KindFileExists)},
	}
	if got := gate.SpecsFor(specs, 1); len(got) != 1 || got[0].ID != "custom.s1.a" {
		t.Errorf("阶段 1 应只得 1 项，实际 %+v", got)
	}
	if got := gate.SpecsFor(specs, 4); len(got) != 1 || got[0].ID != "custom.s4.b" {
		t.Errorf("阶段 4 应只得 1 项，实际 %+v", got)
	}
	if got := gate.SpecsFor(specs, 2); len(got) != 0 {
		t.Errorf("阶段 2 应无自定义项，实际 %+v", got)
	}
}
