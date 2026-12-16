package gate

import (
	"fmt"
	"sort"

	"gameflow/internal/vision"
)

// LayerL2 是视觉验收层的名字（docs/03 §3.1）。
const LayerL2Name = LayerL2

// L2Results 把视觉评分卡转成 L2 层的检查结果。
//
// 语义（docs/03 §6.4 + §3.6 G8）：
//   - 有评分卡且 verdict=pass → 该检查 pass
//   - 有评分卡且 verdict=fail → fail（blocking）
//   - 声明了 L2 检查但没有评分卡 → error（"无法检查"≠"通过"）
func L2Results(cards map[string]*vision.Scorecard, checkIDs []string) []CheckResult {
	ids := append([]string(nil), checkIDs...)
	sort.Strings(ids)

	out := make([]CheckResult, 0, len(ids))
	for _, id := range ids {
		card, ok := cards[id]
		if !ok || card == nil {
			out = append(out, CheckResult{
				CheckID: id, Layer: 2, Title: "视觉验收", Severity: SeverityBlocking,
				Status: StatusError, Detail: "缺少视觉评分卡（视觉评审会话未提交）",
			})
			continue
		}
		res := CheckResult{
			CheckID: id, Layer: 2, Title: "视觉验收", Severity: SeverityBlocking,
			Detail: fmt.Sprintf("维度分 %v；异常 %d 条", card.Dimensions, len(card.Anomalies)),
		}
		if card.Verdict == vision.VerdictPass {
			res.Status = StatusPass
		} else {
			res.Status = StatusFail
		}
		// 把 P0/P1 异常作为证据暴露出来，便于 UI 展示"哪里不对"。
		for _, a := range card.Anomalies {
			res.Evidence = append(res.Evidence, Evidence{
				Kind: "metric", Label: a.Severity + " " + a.Region, Value: a.Description,
			})
		}
		if card.Sheet != "" {
			res.Evidence = append(res.Evidence, Evidence{Kind: "contact_sheet", Label: "拼图", Path: card.Sheet})
		}
		out = append(out, res)
	}
	return out
}
