// Package review 实现结构化审查协议（docs/03 §4.3–§4.5）。
//
// 核心立场：**verdict 由引擎计算，不信任 agent 自报**。
//
//	fail ⇔ 存在 P0 issue 或任一维度 score ≤ 1
//
// 其余为 pass，P1/P2 作为警告进入证据卡。
//
// agent 提交的报告只提供"事实"（issues、dimension 分数、summary）；
// 如果它自己写了 verdict 且与引擎计算不一致，直接拒绝（协议违规），
// 而不是把错误的结论落盘。
package review

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"gameflow/internal/projectstore"
)

// 合法严重度。
const (
	SeverityP0 = "P0"
	SeverityP1 = "P1"
	SeverityP2 = "P2"
)

// 判定结果。
const (
	VerdictPass = "pass"
	VerdictFail = "fail"
)

// 支持的 schema 版本。
const supportedSchemaVersion int64 = 1

// Score 是单维度评分（0..3）。
type Score struct {
	Score int    `json:"score"`
	Notes string `json:"notes"`
}

// Issue 是一条审查意见。
type Issue struct {
	ID         string `json:"id"`
	Severity   string `json:"severity"` // P0 | P1 | P2
	Title      string `json:"title"`
	Evidence   string `json:"evidence"`
	Suggestion string `json:"suggestion"`
}

// Rereview 是复审结论（同一 session 的下一 turn，docs/03 §4.4）。
type Rereview struct {
	FinalVerdict string `json:"finalVerdict"` // pass | fail
	Notes        string `json:"notes"`
}

// Report 是一份审查报告（docs/03 §4.3 + docs/06 §3.4）。
type Report struct {
	SchemaVersionValue int64            `json:"schemaVersion"`
	RevisionValue      int64            `json:"revision"`
	Stage              int              `json:"stage"`
	Round              int              `json:"round"`
	Verdict            string           `json:"verdict"`
	Dimensions         map[string]Score `json:"dimensions"`
	Issues             []Issue          `json:"issues"`
	Summary            string           `json:"summary"`
	Rereview           *Rereview        `json:"rereview,omitempty"`
	// Warnings 是引擎计算出的 P1/P2 列表（供证据卡展示），不由 agent 提供。
	Warnings []string `json:"warnings,omitempty"`
}

func (r *Report) SchemaVersion() int64 { return r.SchemaVersionValue }
func (r *Report) Revision() int64      { return r.RevisionValue }
func (r *Report) SetRevision(v int64)  { r.RevisionValue = v }

// Compute 计算权威 verdict 与警告列表。
//
// 规则（确定性，不需要 LLM）：
//   - 任一 P0 → fail
//   - 任一维度 score ≤ 1 → fail
//   - 否则 pass；P1/P2 进 warnings
//
// 复审存在时，最终 verdict 取复审结论（允许翻案），但首轮结论同时保留在
// Rereview 之前的字段里，便于审计"为什么翻案"。
func Compute(rep *Report) (verdict string, warnings []string) {
	warnings = append(warnings, dimensionWarnings(rep)...)
	warnings = append(warnings, issueWarnings(rep)...)

	first := VerdictPass
	for _, is := range rep.Issues {
		if is.Severity == SeverityP0 {
			first = VerdictFail
		}
	}
	for _, s := range rep.Dimensions {
		if s.Score <= 1 {
			first = VerdictFail
		}
	}

	if rep.Rereview != nil && rep.Rereview.FinalVerdict != "" {
		return rep.Rereview.FinalVerdict, warnings
	}
	return first, warnings
}

// dimensionWarnings 把低分维度（2 分）作为提示，不算失败。
func dimensionWarnings(rep *Report) []string {
	var out []string
	names := make([]string, 0, len(rep.Dimensions))
	for k := range rep.Dimensions {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if rep.Dimensions[k].Score == 2 {
			out = append(out, "维度 "+k+" 得分偏低（2/3）")
		}
	}
	return out
}

func issueWarnings(rep *Report) []string {
	var out []string
	for _, is := range rep.Issues {
		if is.Severity == SeverityP1 || is.Severity == SeverityP2 {
			out = append(out, fmt.Sprintf("%s %s：%s", is.Severity, is.ID, is.Title))
		}
	}
	return out
}

// Validate 校验报告结构，并确认 agent 自报的 verdict 与引擎计算一致。
//
// 不一致 → 返回错误（协议违规），不落盘。
func Validate(rep *Report, expectStage, expectRound int) error {
	if rep == nil {
		return fmt.Errorf("缺少审查报告")
	}
	if rep.SchemaVersionValue != supportedSchemaVersion {
		return fmt.Errorf("不支持的 schemaVersion: %d", rep.SchemaVersionValue)
	}
	if rep.Stage != expectStage {
		return fmt.Errorf("报告 stage=%d 与期望 %d 不一致", rep.Stage, expectStage)
	}
	if rep.Round != expectRound {
		return fmt.Errorf("报告 round=%d 与期望 %d 不一致（轮次由引擎决定）", rep.Round, expectRound)
	}
	if len(rep.Dimensions) == 0 {
		return fmt.Errorf("报告缺少评分维度")
	}
	for name, s := range rep.Dimensions {
		if s.Score < 0 || s.Score > 3 {
			return fmt.Errorf("维度 %s 的分数 %d 超出 0..3", name, s.Score)
		}
	}
	seen := map[string]bool{}
	for i, is := range rep.Issues {
		if is.ID == "" {
			return fmt.Errorf("第 %d 条 issue 缺少 id", i+1)
		}
		if seen[is.ID] {
			return fmt.Errorf("issue id 重复: %s", is.ID)
		}
		seen[is.ID] = true
		switch is.Severity {
		case SeverityP0, SeverityP1, SeverityP2:
		default:
			return fmt.Errorf("issue %s 的 severity 非法: %q", is.ID, is.Severity)
		}
		if is.Title == "" {
			return fmt.Errorf("issue %s 缺少 title", is.ID)
		}
	}
	if rep.Rereview != nil && rep.Rereview.FinalVerdict != VerdictPass && rep.Rereview.FinalVerdict != VerdictFail {
		return fmt.Errorf("复审结论非法: %q", rep.Rereview.FinalVerdict)
	}

	computed, warnings := Compute(rep)
	// 警告列表由引擎计算并写回报告：它是签署前"必须逐条确认"的依据，
	// 不能让 agent 通过不填而绕过（docs/03 §6.5）。
	rep.Warnings = warnings
	if rep.Verdict == "" {
		rep.Verdict = computed
	} else if rep.Verdict != computed {
		return fmt.Errorf("报告 verdict=%q 与引擎判定 %q 不一致（判定由引擎计算，不接受自报）",
			rep.Verdict, computed)
	}
	return nil
}

// DocID 返回审查报告路径：gameflow/reviews/<stage>/r<round>.json（docs/06 §3.4）。
func DocID(stage, round int) projectstore.DocID {
	return projectstore.DocID(fmt.Sprintf("gameflow/reviews/%d/r%d.json", stage, round))
}

// RelPath 返回写入阶段文档 currentReview.path 的相对路径（相对 gameflow/）。
// 见 gate.RelPath 的说明：存储路径与文档字段的路径形式不同。
func RelPath(stage, round int) string {
	return fmt.Sprintf("reviews/%d/r%d.json", stage, round)
}

// Save 落盘审查报告。同一轮已存在时走更新（复审追加到同一份报告）。
func Save(ctx context.Context, s *projectstore.Store, rep *Report,
	requestID projectstore.RequestID,
) (projectstore.Outcome[*Report], error) {
	var expected *int64
	if existing, err := projectstore.ReadDoc[*Report](s, DocID(rep.Stage, rep.Round)); err == nil {
		rev := existing.RevisionValue
		expected = &rev
	}
	return projectstore.Write(ctx, s, projectstore.WriteInput{
		DocID:            DocID(rep.Stage, rep.Round),
		RequestID:        requestID,
		InputHash:        fmt.Sprintf("review:%d:%d:%s:%d", rep.Stage, rep.Round, rep.Verdict, len(rep.Issues)),
		ExpectedRevision: expected,
	}, &Report{SchemaVersionValue: 1, Stage: rep.Stage, Round: rep.Round}, func(next *Report) error {
		rev := next.RevisionValue
		*next = *rep
		next.RevisionValue = rev
		return nil
	})
}

// NextRound 返回下一轮审查编号（阶段当前已完成轮次 + 1）。
func NextRound(completedRounds int) int { return completedRounds + 1 }

// HasBlockingIssue 判断是否必须进入修改轮（供 orchestrator 使用）。
func HasBlockingIssue(rep *Report) bool {
	v, _ := Compute(rep)
	return v == VerdictFail
}

// P0Summary 汇总全部 P0，便于在错误信息里直接指出问题。
func P0Summary(rep *Report) string {
	var out []string
	for _, is := range rep.Issues {
		if is.Severity == SeverityP0 {
			out = append(out, is.ID+": "+is.Title)
		}
	}
	return strings.Join(out, "; ")
}
