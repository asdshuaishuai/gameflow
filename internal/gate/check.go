// Package gate 实现门禁求值（docs/03 §3）。
//
// 设计约束（来自 docs/03 §3.4 与 §3.6）：
//   - L0/L1 是纯函数：同样的磁盘内容，任意时刻重跑结果一致（不读时钟/环境）
//   - 逐层短路：L0 失败不跑 L1；L1 失败不跑 L2；L2 失败不进入签署
//   - 检查项之间独立求值：一条的 warn 不能覆盖另一条的 fail
//   - "无法检查"记 error 并阻塞，绝不当作通过（G3/G8）
package gate

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// Severity 是检查项的严重度。
type Severity string

const (
	SeverityBlocking Severity = "blocking"
	SeverityWarning  Severity = "warning"
)

// Kind 是检查项的执行类型（数据驱动，禁止在检查项里写任意代码）。
type Kind string

const (
	KindFileExists      Kind = "file.exists"
	KindFileMinChars    Kind = "file.min_chars"
	KindFileMaxLines    Kind = "file.max_lines"
	KindFilesMinCount   Kind = "files.min_count"
	KindCSVParse        Kind = "csv.parse"
	KindCSVRows         Kind = "csv.rows"
	KindCSVUniqueColumn Kind = "csv.unique_column"
	KindJSONParse       Kind = "json.parse"
)

// 检查结果状态。skip 不在此列：skip 只表示"上层短路导致本层未执行"，
// 属于 Layer 级状态，不属于单个检查（docs/03 §3.6 G3/G8）。
const (
	StatusPass  = "pass"
	StatusFail  = "fail"
	StatusError = "error"
)

// Evidence 是检查证据。
type Evidence struct {
	Kind  string `json:"kind"` // metric | file | table
	Label string `json:"label"`
	Value any    `json:"value,omitempty"`
	Path  string `json:"path,omitempty"`
}

// CheckResult 是单条检查的结果。
type CheckResult struct {
	CheckID    string     `json:"checkId"`
	Layer      int        `json:"layer"`
	Title      string     `json:"title"`
	Severity   Severity   `json:"severity"`
	Status     string     `json:"status"`
	Detail     string     `json:"detail"`
	Evidence   []Evidence `json:"evidence,omitempty"`
	DurationMS int64      `json:"durationMs"`
}

// Spec 是一条检查项的定义（数据，不是代码）。
type Spec struct {
	ID       string   `json:"id"`
	Layer    int      `json:"layer"`
	Title    string   `json:"title"`
	Severity Severity `json:"severity"`
	Kind     Kind     `json:"kind"`
	// Paths 是相对项目根的路径（单文件类检查取第一个）。
	Paths []string `json:"paths,omitempty"`
	// Pattern 是 files.min_count 的 glob（相对项目根）。
	Pattern string `json:"pattern,omitempty"`
	Min     int    `json:"min,omitempty"`
	Max     int    `json:"max,omitempty"`
	Column  string `json:"column,omitempty"`

	// —— 阶段 3–10 的扩展参数 ——
	// SectionPrefix 是 md.section_count 统计的行前缀（如 "设计支柱"）。
	SectionPrefix string `json:"sectionPrefix,omitempty"`
	// Forbid 是 file.no_patterns 的禁用表述列表。
	Forbid []string `json:"forbid,omitempty"`
	// Direction 是 csv.monotonic 的方向：inc | dec。
	Direction string `json:"direction,omitempty"`
	// Columns 是多列检查（如 csv.numeric_ratio 的两列）用的列名。
	Columns []string `json:"columns,omitempty"`
	// MinRatio / MaxRatio 是 csv.numeric_ratio 的比值区间。
	MinRatio float64 `json:"minRatio,omitempty"`
	MaxRatio float64 `json:"maxRatio,omitempty"`
	// Fields 是 json.fields 的必需字段。
	Fields []string `json:"fields,omitempty"`
	// Thresholds 是 json.thresholds 的阈值列表。
	Thresholds []Threshold `json:"thresholds,omitempty"`
	// Stages 是 stages.all_signed 要检查的阶段号。
	Stages []int `json:"stages,omitempty"`
	// engineRun 是引擎检查的实现（由 Core 注入，gate 不依赖具体引擎）。
	engineRun func(ctx context.Context, root string) CheckResult
}

// CheckContext 是求值上下文。root 是项目根（规范化后的绝对路径）。
type CheckContext struct {
	Root string
	Spec Spec
	// Loaded 是同一轮求值内的文件缓存（同一文件只读一次）。
	Loaded map[string][]byte
	// StageStatus 由求值调用方注入，供 stages.all_signed 这类跨阶段检查使用。
	// gate 包不依赖 workflow，保持求值层纯函数（docs/02 A5）。
	StageStatus func(stage int) (status string, ok bool)
	// IsStageDisabled 判断某阶段是否被项目显式禁用（docs/03 §3.6 G9）。
	// 禁用阶段在跨阶段检查中记为 n/a，不参与阻塞。
	IsStageDisabled func(stage int) bool
}

// Run 执行一条检查。返回值不用于短路——短路由 Evaluate 按层处理。
func (s Spec) Run(ctx context.Context, cc *CheckContext) CheckResult {
	// 检查实现统一从 cc.Spec 读取参数；同一轮求值内按顺序执行，复用上下文即可。
	cc.Spec = s
	res := CheckResult{
		CheckID:  s.ID,
		Layer:    s.Layer,
		Title:    s.Title,
		Severity: s.Severity,
	}

	run := func() (string, string, []Evidence) {
		switch s.Kind {
		case KindFileExists:
			return checkFileExists(cc)
		case KindFileMinChars:
			return checkFileMinChars(cc)
		case KindFileMaxLines:
			return checkFileMaxLines(cc)
		case KindFilesMinCount:
			return checkFilesMinCount(cc)
		case KindCSVParse:
			return checkCSVParse(cc)
		case KindCSVRows:
			return checkCSVRows(cc)
		case KindCSVUniqueColumn:
			return checkCSVUniqueColumn(cc)
		case KindJSONParse:
			return checkJSONParse(cc)
		default:
			if s.Kind == KindEngineCheck {
				return engineCheck(ctx, cc)
			}
			return runExtended(cc)
		}
	}

	status, detail, ev := run()
	res.Status = status
	res.Detail = detail
	res.Evidence = ev
	return res
}

// —— 具体检查实现 ——

func (cc *CheckContext) read(rel string) ([]byte, error) {
	if b, ok := cc.Loaded[rel]; ok {
		return b, nil
	}
	full, err := cc.safePath(rel)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	if cc.Loaded == nil {
		cc.Loaded = map[string][]byte{}
	}
	cc.Loaded[rel] = b
	return b, nil
}

// safePath 保证检查只读项目根内的文件（docs/06 §5.4）。
func (cc *CheckContext) safePath(rel string) (string, error) {
	if rel == "" {
		return "", fmt.Errorf("空路径")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("检查路径不能是绝对路径: %q", rel)
	}
	for _, seg := range strings.Split(rel, string(os.PathSeparator)) {
		if seg == ".." {
			return "", fmt.Errorf("检查路径含 .. 段: %q", rel)
		}
	}
	full := filepath.Join(cc.Root, filepath.Clean(rel))
	if full != cc.Root && !strings.HasPrefix(full, cc.Root+string(os.PathSeparator)) {
		return "", fmt.Errorf("检查路径逃出项目根: %q", rel)
	}
	return full, nil
}

func checkFileExists(cc *CheckContext) (string, string, []Evidence) {
	if len(cc.Spec.Paths) == 0 {
		return StatusError, "检查项未声明 paths", nil
	}
	var missing []string
	var ev []Evidence
	for _, p := range cc.Spec.Paths {
		full, err := cc.safePath(p)
		if err != nil {
			return StatusError, err.Error(), nil
		}
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			missing = append(missing, p)
			ev = append(ev, Evidence{Kind: "file", Label: "缺失", Path: p})
			continue
		}
		ev = append(ev, Evidence{Kind: "file", Label: "存在", Path: p, Value: info.Size()})
	}
	if len(missing) > 0 {
		return StatusFail, "缺少文件: " + strings.Join(missing, ", "), ev
	}
	return StatusPass, fmt.Sprintf("%d 个文件均存在", len(cc.Spec.Paths)), ev
}

func checkFileMinChars(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	b, err := cc.read(rel)
	if err != nil {
		return readFailure(rel, err)
	}
	n := utf8.RuneCount(b)
	ev := []Evidence{{Kind: "metric", Label: "字符数", Value: n, Path: rel}}
	if n < cc.Spec.Min {
		return StatusFail, fmt.Sprintf("%s 只有 %d 字符，要求 ≥ %d", rel, n, cc.Spec.Min), ev
	}
	return StatusPass, fmt.Sprintf("%s 共 %d 字符", rel, n), ev
}

func checkFileMaxLines(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	b, err := cc.read(rel)
	if err != nil {
		return readFailure(rel, err)
	}
	lines := strings.Count(string(b), "\n")
	if len(b) > 0 && !strings.HasSuffix(string(b), "\n") {
		lines++
	}
	ev := []Evidence{{Kind: "metric", Label: "行数", Value: lines, Path: rel}}
	if cc.Spec.Max > 0 && lines > cc.Spec.Max {
		return StatusFail, fmt.Sprintf("%s 有 %d 行，超过上限 %d", rel, lines, cc.Spec.Max), ev
	}
	return StatusPass, fmt.Sprintf("%s 共 %d 行", rel, lines), ev
}

func checkFilesMinCount(cc *CheckContext) (string, string, []Evidence) {
	if cc.Spec.Pattern == "" {
		return StatusError, "检查项未声明 pattern", nil
	}
	full := filepath.Join(cc.Root, filepath.Clean(cc.Spec.Pattern))
	matches, err := filepath.Glob(full)
	if err != nil {
		return StatusError, "glob 失败: " + err.Error(), nil
	}
	// 只统计文件。
	var files []string
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil && !info.IsDir() {
			rel, _ := filepath.Rel(cc.Root, m)
			files = append(files, filepath.ToSlash(rel))
		}
	}
	sort.Strings(files)
	ev := []Evidence{{Kind: "metric", Label: "匹配文件数", Value: len(files)}}
	if len(files) < cc.Spec.Min {
		return StatusFail, fmt.Sprintf("匹配 %d 个文件，要求 ≥ %d", len(files), cc.Spec.Min), ev
	}
	return StatusPass, fmt.Sprintf("匹配 %d 个文件", len(files)), ev
}

func checkCSVParse(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	rows, err := cc.readCSV(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return StatusFail, "缺少文件: " + rel, []Evidence{{Kind: "file", Label: "缺失", Path: rel}}
		}
		return StatusFail, fmt.Sprintf("%s 不是合法 CSV: %v", rel, err), nil
	}
	if len(rows) == 0 || len(rows[0]) == 0 || strings.TrimSpace(rows[0][0]) == "" {
		return StatusFail, fmt.Sprintf("%s 缺少表头", rel), nil
	}
	ev := []Evidence{{Kind: "table", Label: "行数", Value: len(rows), Path: rel}}
	if len(rows)-1 < max(cc.Spec.Min, 1) {
		return StatusFail, fmt.Sprintf("%s 数据行不足（%d）", rel, len(rows)-1), ev
	}
	return StatusPass, fmt.Sprintf("%s 可解析，%d 列 %d 行", rel, len(rows[0]), len(rows)-1), ev
}

func checkCSVRows(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	rows, err := cc.readCSV(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return StatusFail, "缺少文件: " + rel, []Evidence{{Kind: "file", Label: "缺失", Path: rel}}
		}
		return StatusFail, fmt.Sprintf("%s 不是合法 CSV: %v", rel, err), nil
	}
	n := len(rows) - 1 // 去掉表头
	ev := []Evidence{{Kind: "metric", Label: "数据行数", Value: n, Path: rel}}
	if n < cc.Spec.Min {
		return StatusFail, fmt.Sprintf("%s 数据行 %d，要求 ≥ %d", rel, n, cc.Spec.Min), ev
	}
	if cc.Spec.Max > 0 && n > cc.Spec.Max {
		return StatusFail, fmt.Sprintf("%s 数据行 %d，要求 ≤ %d", rel, n, cc.Spec.Max), ev
	}
	return StatusPass, fmt.Sprintf("%s 数据行 %d", rel, n), ev
}

func checkCSVUniqueColumn(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	rows, err := cc.readCSV(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return StatusFail, "缺少文件: " + rel, []Evidence{{Kind: "file", Label: "缺失", Path: rel}}
		}
		return StatusFail, fmt.Sprintf("%s 不是合法 CSV: %v", rel, err), nil
	}
	if len(rows) == 0 {
		return StatusFail, fmt.Sprintf("%s 为空", rel), nil
	}
	idx := -1
	for i, h := range rows[0] {
		if strings.TrimSpace(h) == cc.Spec.Column {
			idx = i
			break
		}
	}
	if idx < 0 {
		return StatusError, fmt.Sprintf("%s 找不到列 %q", rel, cc.Spec.Column), nil
	}
	seen := map[string]bool{}
	var dup []string
	for _, r := range rows[1:] {
		if idx >= len(r) {
			continue
		}
		v := strings.TrimSpace(r[idx])
		if v == "" {
			continue
		}
		if seen[v] {
			dup = append(dup, v)
		}
		seen[v] = true
	}
	ev := []Evidence{{Kind: "table", Label: "唯一值", Value: len(seen), Path: rel}}
	if len(dup) > 0 {
		return StatusFail, fmt.Sprintf("列 %q 有重复值: %s", cc.Spec.Column, strings.Join(dup, ", ")), ev
	}
	return StatusPass, fmt.Sprintf("列 %q 共 %d 个唯一值", cc.Spec.Column, len(seen)), ev
}

func checkJSONParse(cc *CheckContext) (string, string, []Evidence) {
	rel := first(cc.Spec.Paths)
	b, err := cc.read(rel)
	if err != nil {
		return readFailure(rel, err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return StatusFail, fmt.Sprintf("%s 不是合法 JSON: %v", rel, err), nil
	}
	return StatusPass, rel + " 可解析", []Evidence{{Kind: "file", Path: rel}}
}

func (cc *CheckContext) readCSV(rel string) ([][]string, error) {
	b, err := cc.read(rel)
	if err != nil {
		return nil, err
	}
	r := csv.NewReader(strings.NewReader(string(b)))
	r.FieldsPerRecord = -1 // 允许列数不一致，交给更具体的检查处理
	var rows [][]string
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		rows = append(rows, rec)
	}
	return rows, nil
}

// readFailure 把读取错误映射为检查状态：
//   - 文件不存在 → fail（内容问题：产出没交）
//   - 其他（权限/IO/路径越界） → error（无法检查，绝不当作通过）
func readFailure(rel string, err error) (string, string, []Evidence) {
	if errors.Is(err, os.ErrNotExist) {
		return StatusFail, "缺少文件: " + rel, []Evidence{{Kind: "file", Label: "缺失", Path: rel}}
	}
	return StatusError, fmt.Sprintf("无法读取 %s: %v", rel, err), nil
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
