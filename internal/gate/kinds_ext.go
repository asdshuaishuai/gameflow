package gate

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// 第二阶段扩展的检查类型（阶段 3–10 用）。
const (
	KindSectionCount    Kind = "md.section_count"  // 统计以某前缀开头的行数（如"设计支柱"）
	KindFileNoPatterns  Kind = "file.no_patterns"  // 文件里不得出现某些空话片段
	KindCSVMonotonic    Kind = "csv.monotonic"     // 数值列单调（inc|dec）
	KindCSVMaxRun       Kind = "csv.max_run"       // 同值连续段不得超过 N（节奏检查）
	KindCSVNumericRatio Kind = "csv.numeric_ratio" // 两列求和比在容差内（经济平衡）
	KindJSONFields      Kind = "json.fields"       // JSON 必须含这些字段
	KindJSONThresholds  Kind = "json.thresholds"   // JSON 数值字段满足阈值（QC 指标）
	KindDirMinFiles     Kind = "dir.min_files"     // 目录下文件数 ≥ N
	KindStagesAllSigned Kind = "stages.all_signed" // 指定阶段全部 signed（阶段 10 用）
)

// Threshold 是一条数值阈值（QC 指标等）。
type Threshold struct {
	// Key 支持点号路径，如 "worst_bg_purity" 或 "metrics.loop_diff"。
	Key string `json:"key"`
	// Op 取 ge | le | gt | lt | eq。
	Op    string  `json:"op"`
	Value float64 `json:"value"`
}

// 运行扩展检查。由 Spec.Run 的 switch 调用。
func runExtended(ctx *CheckContext) (string, string, []Evidence) {
	switch ctx.Spec.Kind {
	case KindSectionCount:
		return checkSectionCount(ctx)
	case KindFileNoPatterns:
		return checkFileNoPatterns(ctx)
	case KindCSVMonotonic:
		return checkCSVMonotonic(ctx)
	case KindCSVMaxRun:
		return checkCSVMaxRun(ctx)
	case KindCSVNumericRatio:
		return checkCSVNumericRatio(ctx)
	case KindJSONFields:
		return checkJSONFields(ctx)
	case KindJSONThresholds:
		return checkJSONThresholds(ctx)
	case KindDirMinFiles:
		return checkDirMinFiles(ctx)
	case KindStagesAllSigned:
		return checkStagesAllSigned(ctx)
	}
	return StatusError, "未知的检查类型（未注册实现）: " + string(ctx.Spec.Kind), nil
}

func checkSectionCount(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	b, err := cc.read(rel)
	if err != nil {
		return readFailure(rel, err)
	}
	prefix := cc.Spec.SectionPrefix
	if prefix == "" {
		return StatusError, "检查项未声明 sectionPrefix", nil
	}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		// 剥掉 Markdown 标题标记再匹配。
		//
		// 为什么：`## 设计支柱 1` 是文档最自然的写法，但早期实现直接
		// `HasPrefix(line, "设计支柱")`，行首的 `## ` 让它永远匹配不上——
		// 导致 agent 按常识写的 GDD 被判 fail（实测：e2e 阶段 3 卡住）。
		// 检查语义是"有这个条目"，不该因为是不是标题而区别对待。
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimLeft(trimmed, "#")
		trimmed = strings.TrimSpace(trimmed)
		if strings.HasPrefix(trimmed, prefix) {
			n++
		}
	}
	ev := []Evidence{{Kind: "metric", Label: "条目数", Value: n, Path: rel}}
	if cc.Spec.Min > 0 && n < cc.Spec.Min {
		return StatusFail, fmt.Sprintf("%s 中「%s」条目 %d，要求 ≥ %d", rel, prefix, n, cc.Spec.Min), ev
	}
	if cc.Spec.Max > 0 && n > cc.Spec.Max {
		return StatusFail, fmt.Sprintf("%s 中「%s」条目 %d，要求 ≤ %d", rel, prefix, n, cc.Spec.Max), ev
	}
	return StatusPass, fmt.Sprintf("「%s」条目 %d 条", prefix, n), ev
}

func checkFileNoPatterns(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	b, err := cc.read(rel)
	if err != nil {
		return readFailure(rel, err)
	}
	text := string(b)
	var hits []string
	for _, p := range cc.Spec.Forbid {
		if p == "" {
			continue
		}
		if strings.Contains(text, p) {
			hits = append(hits, p)
		}
	}
	if len(hits) > 0 {
		return StatusFail, fmt.Sprintf("%s 含空话/禁用表述: %s", rel, strings.Join(hits, "、")), nil
	}
	return StatusPass, rel + " 未发现空话表述", []Evidence{{Kind: "file", Path: rel}}
}

func checkCSVMonotonic(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	rows, err := cc.readCSV(rel)
	if err != nil {
		if os.IsNotExist(err) {
			return StatusFail, "缺少文件: " + rel, []Evidence{{Kind: "file", Label: "缺失", Path: rel}}
		}
		return StatusFail, fmt.Sprintf("%s 不是合法 CSV: %v", rel, err), nil
	}
	idx := columnIndex(rows, cc.Spec.Column)
	if idx < 0 {
		return StatusError, fmt.Sprintf("%s 找不到列 %q", rel, cc.Spec.Column), nil
	}
	dir := cc.Spec.Direction
	if dir == "" {
		dir = "inc"
	}
	var prev float64
	var started bool
	for i, r := range rows[1:] {
		if idx >= len(r) {
			return StatusFail, fmt.Sprintf("%s 第 %d 行列数不足", rel, i+2), nil
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(r[idx]), 64)
		if err != nil {
			return StatusFail, fmt.Sprintf("%s 第 %d 行 %q 不是数字", rel, i+2, r[idx]), nil
		}
		if started {
			if dir == "inc" && v < prev {
				return StatusFail, fmt.Sprintf("%s 第 %d 行 %.3f < 上一行 %.3f（应递增）", rel, i+2, v, prev), nil
			}
			if dir == "dec" && v > prev {
				return StatusFail, fmt.Sprintf("%s 第 %d 行 %.3f > 上一行 %.3f（应递减）", rel, i+2, v, prev), nil
			}
		}
		prev, started = v, true
	}
	return StatusPass, fmt.Sprintf("%s 列 %q 单调%s", rel, cc.Spec.Column, map[string]string{"inc": "递增", "dec": "递减"}[dir]),
		[]Evidence{{Kind: "table", Path: rel, Label: "行数", Value: len(rows) - 1}}
}

func checkCSVMaxRun(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	rows, err := cc.readCSV(rel)
	if err != nil {
		if os.IsNotExist(err) {
			return StatusFail, "缺少文件: " + rel, nil
		}
		return StatusFail, fmt.Sprintf("%s 不是合法 CSV: %v", rel, err), nil
	}
	idx := columnIndex(rows, cc.Spec.Column)
	if idx < 0 {
		return StatusError, fmt.Sprintf("%s 找不到列 %q", rel, cc.Spec.Column), nil
	}
	limit := cc.Spec.Max
	if limit <= 0 {
		limit = 2
	}
	run, maxRun := 1, 1
	for i := 1; i < len(rows); i++ {
		if idx >= len(rows[i]) || idx >= len(rows[i-1]) {
			continue
		}
		if strings.TrimSpace(rows[i][idx]) == strings.TrimSpace(rows[i-1][idx]) {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 1
		}
	}
	ev := []Evidence{{Kind: "metric", Label: "最长连续同值段", Value: maxRun, Path: rel}}
	if maxRun > limit {
		return StatusFail, fmt.Sprintf("%s 列 %q 有连续 %d 段相同，上限 %d", rel, cc.Spec.Column, maxRun, limit), ev
	}
	return StatusPass, fmt.Sprintf("%s 最长连续同值段 %d（上限 %d）", rel, maxRun, limit), ev
}

func checkCSVNumericRatio(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	rows, err := cc.readCSV(rel)
	if err != nil {
		if os.IsNotExist(err) {
			return StatusFail, "缺少文件: " + rel, nil
		}
		return StatusFail, fmt.Sprintf("%s 不是合法 CSV: %v", rel, err), nil
	}
	if len(cc.Spec.Columns) != 2 {
		return StatusError, "csv.numeric_ratio 需要恰好两列", nil
	}
	a := columnIndex(rows, cc.Spec.Columns[0])
	b := columnIndex(rows, cc.Spec.Columns[1])
	if a < 0 || b < 0 {
		return StatusError, fmt.Sprintf("%s 找不到列 %q/%q", rel, cc.Spec.Columns[0], cc.Spec.Columns[1]), nil
	}
	var sumA, sumB float64
	for _, r := range rows[1:] {
		if a < len(r) {
			if v, err := strconv.ParseFloat(strings.TrimSpace(r[a]), 64); err == nil {
				sumA += v
			}
		}
		if b < len(r) {
			if v, err := strconv.ParseFloat(strings.TrimSpace(r[b]), 64); err == nil {
				sumB += v
			}
		}
	}
	if sumB == 0 {
		return StatusError, fmt.Sprintf("%s 列 %q 合计为 0，无法计算比值", rel, cc.Spec.Columns[1]), nil
	}
	ratio := sumA / sumB
	ev := []Evidence{{Kind: "metric", Label: "比值 " + cc.Spec.Columns[0] + "/" + cc.Spec.Columns[1], Value: ratio, Path: rel}}
	// Min/Max 复用为比值下界/上界（百分数不方便表达）。
	lo, hi := cc.Spec.MinRatio, cc.Spec.MaxRatio
	if lo == 0 && hi == 0 {
		lo, hi = 0.8, 1.2
	}
	if ratio < lo || ratio > hi {
		return StatusFail, fmt.Sprintf("%s 经济比值 %.3f 超出 [%.2f, %.2f]", rel, ratio, lo, hi), ev
	}
	return StatusPass, fmt.Sprintf("%s 经济比值 %.3f 在 [%.2f, %.2f]", rel, ratio, lo, hi), ev
}

func checkJSONFields(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	b, err := cc.read(rel)
	if err != nil {
		return readFailure(rel, err)
	}
	var obj map[string]any
	if err := json.Unmarshal(b, &obj); err != nil {
		return StatusFail, fmt.Sprintf("%s 不是合法 JSON 对象: %v", rel, err), nil
	}
	var missing []string
	for _, f := range cc.Spec.Fields {
		if _, ok := obj[f]; !ok {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return StatusFail, fmt.Sprintf("%s 缺少字段: %s", rel, strings.Join(missing, ", ")), nil
	}
	return StatusPass, fmt.Sprintf("%s 含全部必需字段（%d 个）", rel, len(cc.Spec.Fields)),
		[]Evidence{{Kind: "file", Path: rel}}
}

// checkJSONThresholds 校验 QC 指标阈值（阶段 8 的 report.json）。
func checkJSONThresholds(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	b, err := cc.read(rel)
	if err != nil {
		return readFailure(rel, err)
	}
	var obj map[string]any
	if err := json.Unmarshal(b, &obj); err != nil {
		return StatusFail, fmt.Sprintf("%s 不是合法 JSON: %v", rel, err), nil
	}
	var ev []Evidence
	fails := 0
	for _, t := range cc.Spec.Thresholds {
		v, ok := lookupNumber(obj, t.Key)
		if !ok {
			return StatusFail, fmt.Sprintf("%s 缺少指标 %q", rel, t.Key), ev
		}
		ev = append(ev, Evidence{Kind: "metric", Label: t.Key, Value: v, Path: rel})
		if !compare(v, t.Op, t.Value) {
			fails++
		}
	}
	if fails > 0 {
		return StatusFail, fmt.Sprintf("%s 有 %d 项指标未达标", rel, fails), ev
	}
	return StatusPass, fmt.Sprintf("%s 的 %d 项指标全部达标", rel, len(cc.Spec.Thresholds)), ev
}

func lookupNumber(obj map[string]any, key string) (float64, bool) {
	parts := strings.Split(key, ".")
	var cur any = obj
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return 0, false
		}
		cur, ok = m[p]
		if !ok {
			return 0, false
		}
	}
	switch v := cur.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

func compare(v float64, op string, want float64) bool {
	switch op {
	case "ge", ">=":
		return v >= want
	case "le", "<=":
		return v <= want
	case "gt", ">":
		return v > want
	case "lt", "<":
		return v < want
	case "eq", "==":
		return v == want
	}
	return false
}

func checkDirMinFiles(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	full, err := cc.safePath(rel)
	if err != nil {
		return StatusError, err.Error(), nil
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		if os.IsNotExist(err) {
			return StatusFail, "目录不存在: " + rel, []Evidence{{Kind: "file", Label: "缺失", Path: rel}}
		}
		return StatusError, fmt.Sprintf("读取目录 %s: %v", rel, err), nil
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() {
			n++
		}
	}
	ev := []Evidence{{Kind: "metric", Label: "文件数", Value: n, Path: rel}}
	if n < cc.Spec.Min {
		return StatusFail, fmt.Sprintf("%s 下只有 %d 个文件，要求 ≥ %d", rel, n, cc.Spec.Min), ev
	}
	return StatusPass, fmt.Sprintf("%s 下 %d 个文件", rel, n), ev
}

// checkStagesAllSigned 校验"上游阶段全部已签署"（阶段 10 的最终验收）。
//
// 阶段状态由调用方通过 Options.StageStatus 注入——gate 包不依赖 workflow，
// 保持求值层只做纯函数判断（docs/02 A5）。
func checkStagesAllSigned(cc *CheckContext) (string, string, []Evidence) {
	if cc.StageStatus == nil {
		return StatusError, "缺少阶段状态提供者（无法校验上游签署）", nil
	}
	var missing []string
	var disabled []int
	checked := 0
	for _, st := range cc.Spec.Stages {
		// G9（docs/03 §3.6）：被**显式禁用**的阶段记为 n/a 并留痕，
		// 不参与阻塞——否则禁用阶段后最终验收永远无法通过。
		if cc.IsStageDisabled != nil && cc.IsStageDisabled(st) {
			disabled = append(disabled, st)
			continue
		}
		checked++
		status, ok := cc.StageStatus(st)
		if !ok {
			missing = append(missing, fmt.Sprintf("阶段 %d 不存在", st))
			continue
		}
		if status != "signed" {
			missing = append(missing, fmt.Sprintf("阶段 %d = %s", st, status))
		}
	}
	if len(missing) > 0 {
		return StatusFail, "上游未全部签署: " + strings.Join(missing, "；"), nil
	}
	detail := fmt.Sprintf("上游 %d 个启用阶段全部已签署", checked)
	if len(disabled) > 0 {
		detail += fmt.Sprintf("；%d 个阶段被禁用记为 n/a: %v", len(disabled), disabled)
	}
	return StatusPass, detail, nil
}

// columnIndex 找列号（-1 表示没有）。
func columnIndex(rows [][]string, name string) int {
	if len(rows) == 0 {
		return -1
	}
	for i, h := range rows[0] {
		if strings.TrimSpace(h) == name {
			return i
		}
	}
	return -1
}

// 保证 sort 被使用（部分检查用不到时会编译失败）。
