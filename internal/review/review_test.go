package review_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gameflow/internal/projectstore"
	"gameflow/internal/review"
)

func okReport() *review.Report {
	return &review.Report{
		SchemaVersionValue: 1,
		Stage:              4,
		Round:              1,
		Dimensions: map[string]review.Score{
			"完整性":  {Score: 3},
			"一致性":  {Score: 3},
			"可执行性": {Score: 3},
		},
		Summary: "整体可用",
	}
}

func TestComputeFailOnP0(t *testing.T) {
	rep := okReport()
	rep.Issues = []review.Issue{{ID: "C001", Severity: review.SeverityP0, Title: "数值表缺主键"}}
	v, _ := review.Compute(rep)
	if v != review.VerdictFail {
		t.Fatalf("P0 存在应 fail，实际 %s", v)
	}
}

func TestComputeFailOnLowDimension(t *testing.T) {
	rep := okReport()
	rep.Dimensions["视觉"] = review.Score{Score: 1}
	v, _ := review.Compute(rep)
	if v != review.VerdictFail {
		t.Fatalf("维度 ≤1 应 fail，实际 %s", v)
	}

	rep.Dimensions["视觉"] = review.Score{Score: 2}
	v, warnings := review.Compute(rep)
	if v != review.VerdictPass {
		t.Fatalf("维度 2 分应 pass，实际 %s", v)
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "视觉") {
			found = true
		}
	}
	if !found {
		t.Errorf("2 分维度应进 warnings: %v", warnings)
	}
}

func TestComputeWarningsFromIssues(t *testing.T) {
	rep := okReport()
	rep.Issues = []review.Issue{
		{ID: "C005", Severity: review.SeverityP1, Title: "配色偏离"},
		{ID: "C006", Severity: review.SeverityP2, Title: "注释缺失"},
	}
	v, warnings := review.Compute(rep)
	if v != review.VerdictPass {
		t.Fatalf("P1/P2 不应导致 fail: %s", v)
	}
	if len(warnings) < 2 {
		t.Errorf("warnings = %v", warnings)
	}
}

func TestRereviewCanOverturn(t *testing.T) {
	rep := okReport()
	rep.Issues = []review.Issue{{ID: "C001", Severity: review.SeverityP0, Title: "误判"}}
	rep.Rereview = &review.Rereview{FinalVerdict: review.VerdictPass, Notes: "确认是误判"}
	v, _ := review.Compute(rep)
	if v != review.VerdictPass {
		t.Fatalf("复审翻案后应为 pass，实际 %s", v)
	}
}

func TestValidateRejectsSelfReportedVerdictMismatch(t *testing.T) {
	rep := okReport()
	rep.Verdict = review.VerdictPass // 合法：与计算一致
	rep.Issues = []review.Issue{{ID: "C001", Severity: review.SeverityP0, Title: "严重问题"}}
	// 现在计算结果是 fail，但报告仍写 pass → 必须拒绝
	if err := review.Validate(rep, 4, 1); err == nil {
		t.Fatal("自报 verdict 与引擎判定不一致时应拒绝")
	}
}

func TestValidateErrors(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*review.Report)
	}{
		{"stage 不符", func(r *review.Report) { r.Stage = 5 }},
		{"round 不符", func(r *review.Report) { r.Round = 2 }},
		{"无维度", func(r *review.Report) { r.Dimensions = nil }},
		{"分数越界", func(r *review.Report) { r.Dimensions["完整性"] = review.Score{Score: 9} }},
		{"severity 非法", func(r *review.Report) {
			r.Issues = []review.Issue{{ID: "C1", Severity: "P9", Title: "x"}}
		}},
		{"issue 缺 id", func(r *review.Report) {
			r.Issues = []review.Issue{{Severity: review.SeverityP1, Title: "x"}}
		}},
		{"issue 重复 id", func(r *review.Report) {
			r.Issues = []review.Issue{
				{ID: "C1", Severity: review.SeverityP1, Title: "a"},
				{ID: "C1", Severity: review.SeverityP2, Title: "b"},
			}
		}},
		{"复审结论非法", func(r *review.Report) { r.Rereview = &review.Rereview{FinalVerdict: "maybe"} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rep := okReport()
			c.mut(rep)
			if err := review.Validate(rep, 4, 1); err == nil {
				t.Fatalf("%s 应校验失败", c.name)
			}
		})
	}
}

func TestValidateFillsVerdictWhenEmpty(t *testing.T) {
	rep := okReport()
	if err := review.Validate(rep, 4, 1); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if rep.Verdict != review.VerdictPass {
		t.Fatalf("应自动填入 pass，实际 %q", rep.Verdict)
	}
}

func TestSaveAndReload(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "gameflow"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	rep := okReport()
	if err := review.Validate(rep, 4, 1); err != nil {
		t.Fatal(err)
	}
	out, err := review.Save(ctx, s, rep, "rq-1")
	if err != nil || out.Status != projectstore.StatusOK {
		t.Fatalf("Save: %v %v", out.Status, err)
	}

	path := filepath.Join(root, "gameflow", "reviews", "4", "r1.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("报告未落到约定路径: %v", err)
	}

	loaded, err := projectstore.ReadDoc[*review.Report](s, review.DocID(4, 1))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Verdict != review.VerdictPass || loaded.Stage != 4 || loaded.Round != 1 {
		t.Fatalf("重新读取不一致: %+v", loaded)
	}
}

func TestNextRound(t *testing.T) {
	if got := review.NextRound(0); got != 1 {
		t.Errorf("NextRound(0) = %d", got)
	}
	if got := review.NextRound(2); got != 3 {
		t.Errorf("NextRound(2) = %d", got)
	}
}
