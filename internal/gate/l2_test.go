package gate_test

import (
	"testing"

	"gameflow/internal/gate"
	"gameflow/internal/vision"
)

// TestL2ResultsMapping 验证评分卡→层结果的映射（含"缺卡=error"这条硬规定）。
func TestL2ResultsMapping(t *testing.T) {
	cards := map[string]*vision.Scorecard{
		"s7.character.consistency": {
			CheckID: "s7.character.consistency", Verdict: vision.VerdictPass,
			Dimensions: map[string]int{"角色一致性": 3},
			Sheet:      "evidence/stage-7/x.png",
		},
		"s7.style.consistency": {
			CheckID: "s7.style.consistency", Verdict: vision.VerdictFail,
			Dimensions: map[string]int{"风格一致性": 1},
			Anomalies:  []vision.Anomaly{{Region: "C002", Description: "配色偏离", Severity: "P0"}},
		},
	}
	ids := []string{"s7.character.consistency", "s7.style.consistency", "s7.missing.card"}

	got := gate.L2Results(cards, ids)
	if len(got) != 3 {
		t.Fatalf("结果数 = %d", len(got))
	}
	byID := map[string]gate.CheckResult{}
	for _, r := range got {
		byID[r.CheckID] = r
	}

	if byID["s7.character.consistency"].Status != gate.StatusPass {
		t.Errorf("pass 卡应为 pass: %+v", byID["s7.character.consistency"])
	}
	if byID["s7.style.consistency"].Status != gate.StatusFail {
		t.Errorf("fail 卡应为 fail: %+v", byID["s7.style.consistency"])
	}
	// 关键：没有评分卡 = error，不是 pass
	if byID["s7.missing.card"].Status != gate.StatusError {
		t.Errorf("缺评分卡必须 error（不能当通过）: %+v", byID["s7.missing.card"])
	}
	// P0 异常应作为证据
	if len(byID["s7.style.consistency"].Evidence) == 0 {
		t.Error("失败卡应带异常证据")
	}
}
