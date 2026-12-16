package gate

import (
	"errors"
	"fmt"
	"strings"
)

// CustomSpec 是项目追加的自定义检查项（docs/03 §8）。
//
// 规则（规范原文）：「追加的检查项 ID 必须以 `custom.` 前缀命名，
// 且**不得与模板基线检查项同名**——同名即等于覆盖，schema 校验直接拒绝
// （否则"追加"就能变成"降级覆盖"，绕开 severity 不可配置的保护）」
//
// 为什么这条规则重要：如果允许 `custom.s4.attr.unique` 这种同名，
// 用户就能用低 severity 的定义"覆盖"基线检查项——那是一条
// 不需要任何 skip 开关的绕过链。
type CustomSpec struct {
	ID       string `yaml:"id" json:"id"`
	Stage    int    `yaml:"stage" json:"stage"`
	Layer    int    `yaml:"layer" json:"layer"`
	Title    string `yaml:"title" json:"title"`
	Severity string `yaml:"severity" json:"severity"` // blocking | warning
	// Kind 复用内置检查类型；不引入"带脚本的自定义检查"——
	// 那等于允许项目自带执行逻辑，安全边界会失控。
	Kind string `yaml:"kind" json:"kind"`
	// Paths / Column / SectionPrefix 等按 Kind 语义传入。
	Paths         []string    `yaml:"paths,omitempty" json:"paths,omitempty"`
	Column        string      `yaml:"column,omitempty" json:"column,omitempty"`
	Columns       []string    `yaml:"columns,omitempty" json:"columns,omitempty"`
	SectionPrefix string      `yaml:"sectionPrefix,omitempty" json:"sectionPrefix,omitempty"`
	Min           int         `yaml:"min,omitempty" json:"min,omitempty"`
	Max           int         `yaml:"max,omitempty" json:"max,omitempty"`
	Pattern       string      `yaml:"pattern,omitempty" json:"pattern,omitempty"`
	Thresholds    []Threshold `yaml:"thresholds,omitempty" json:"thresholds,omitempty"`
}

const CustomPrefix = "custom."

// ValidateCustomSpecs 校验自定义检查项是否合法。
//
// 三条规则：
//  1. ID 必须以 custom. 前缀（否则会被误认为基线检查项）
//  2. ID 不得与任何基线检查项同名（同名即覆盖 = 绕过 severity 保护）
//  3. Severity 只能是 blocking/warning，且**不允许声明为"关闭"**
//     （没有 enabled 字段——这是有意的，见 G2/G3）
func ValidateCustomSpecs(specs []CustomSpec, baseline []Spec) error {
	baseByID := map[string]bool{}
	for _, b := range baseline {
		baseByID[b.ID] = true
	}
	seen := map[string]bool{}
	for i, cs := range specs {
		if cs.ID == "" {
			return fmt.Errorf("custom[%d]: 缺少 id", i)
		}
		// 先判同名：这是最危险的情形（"追加"变成"降级覆盖"），
		// 错误信息必须点明它，而不是泛泛地说"前缀不对"。
		if baseByID[cs.ID] {
			return fmt.Errorf("custom[%d] %q: 与模板基线检查项同名——"+
				"同名即等于覆盖，会绕开'severity 不可配置'的保护（docs/03 §8）", i, cs.ID)
		}
		if !strings.HasPrefix(cs.ID, CustomPrefix) {
			return fmt.Errorf("custom[%d] %q: 自定义检查项 ID 必须以 %q 开头"+
				"（docs/03 §8：否则会被误认为基线检查项）", i, cs.ID, CustomPrefix)
		}
		if seen[cs.ID] {
			return fmt.Errorf("custom[%d] %q: ID 重复", i, cs.ID)
		}
		seen[cs.ID] = true

		if cs.Stage < 1 || cs.Stage > 10 {
			return fmt.Errorf("custom[%d] %q: stage 必须在 1..10", i, cs.ID)
		}
		if cs.Layer < 0 || cs.Layer > 2 {
			return fmt.Errorf("custom[%d] %q: layer 只能是 0/1/2（L3 是人工签署，不能自定义）", i, cs.ID)
		}
		switch cs.Severity {
		case string(SeverityBlocking), string(SeverityWarning):
			// ok
		case "":
			return fmt.Errorf("custom[%d] %q: severity 必填（blocking 或 warning）", i, cs.ID)
		default:
			// 特别拒绝"关闭"语义
			return fmt.Errorf("custom[%d] %q: severity 只能是 blocking 或 warning，"+
				"不能是 %q——没有'关闭检查项'这个选项（docs/03 §3.6 G2/G3）", i, cs.ID, cs.Severity)
		}
		if cs.Kind == "" {
			return fmt.Errorf("custom[%d] %q: kind 必填（复用内置检查类型）", i, cs.ID)
		}
		if !IsKnownKind(cs.Kind) {
			return fmt.Errorf("custom[%d] %q: 未知检查类型 %q"+
				"（不引入脚本式自定义检查：那会让安全边界失控）", i, cs.ID, cs.Kind)
		}
		// 各 Kind 的必填参数：缺了会让检查在运行时记 error，
		// 而 error 同样阻塞签署——但错误信息会变成"空路径"这类噪音。
		// 在配置阶段就拒绝，让问题在写得时候暴露。
		if err := checkKindArgs(cs); err != nil {
			return fmt.Errorf("custom[%d] %q: %w", i, cs.ID, err)
		}
	}
	return nil
}

// ToSpec 把自定义定义转成门禁规格。
func (cs CustomSpec) ToSpec() Spec {
	return Spec{
		ID:            cs.ID,
		Layer:         cs.Layer,
		Title:         cs.Title,
		Severity:      Severity(cs.Severity),
		Kind:          Kind(cs.Kind),
		Paths:         cs.Paths,
		Column:        cs.Column,
		Columns:       cs.Columns,
		SectionPrefix: cs.SectionPrefix,
		Min:           cs.Min,
		Max:           cs.Max,
		Pattern:       cs.Pattern,
		Thresholds:    cs.Thresholds,
	}
}

// SpecsFor 返回某阶段的自定义检查项（已转为 Spec）。
func SpecsFor(specs []CustomSpec, stage int) []Spec {
	var out []Spec
	for _, cs := range specs {
		if cs.Stage == stage {
			out = append(out, cs.ToSpec())
		}
	}
	return out
}

// knownKinds 是允许在自定义检查项里复用的内置类型。
//
// 刻意**不包含** engine.check / stages.all_signed 这类需要外部上下文的类型：
// 它们的语义依赖引擎适配器或跨阶段状态，项目自己声明容易产生误导性结论。
var knownKinds = map[Kind]bool{
	KindFileExists:      true,
	KindFileMinChars:    true,
	KindFileMaxLines:    true,
	KindFilesMinCount:   true,
	KindCSVParse:        true,
	KindCSVRows:         true,
	KindCSVUniqueColumn: true,
	KindCSVMonotonic:    true,
	KindCSVNumericRatio: true,
	KindCSVMaxRun:       true,
	KindJSONParse:       true,
	KindSectionCount:    true,
	KindFileNoPatterns:  true,
}

// IsKnownKind 报告某检查类型是否可用于自定义检查项。
func IsKnownKind(k string) bool {
	return knownKinds[Kind(k)]
}

// KnownKinds 返回可用于自定义检查项的类型列表（供文档与错误提示）。
func KnownKinds() []string {
	out := make([]string, 0, len(knownKinds))
	for k := range knownKinds {
		out = append(out, string(k))
	}
	return out
}

// checkKindArgs 校验某检查类型的必填参数。
func checkKindArgs(cs CustomSpec) error {
	switch Kind(cs.Kind) {
	case KindSectionCount:
		if len(cs.Paths) == 0 {
			return errors.New("md.section_count 需要 paths")
		}
		if cs.SectionPrefix == "" {
			return errors.New("md.section_count 需要 sectionPrefix")
		}
	case KindCSVMonotonic, KindCSVUniqueColumn:
		if len(cs.Paths) == 0 {
			return fmt.Errorf("%s 需要 paths", cs.Kind)
		}
		if cs.Column == "" {
			return fmt.Errorf("%s 需要 column", cs.Kind)
		}
	case KindCSVNumericRatio:
		if len(cs.Columns) != 2 {
			return errors.New("csv.numeric_ratio 需要恰好 2 个 columns")
		}
	case KindJSONThresholds:
		if len(cs.Thresholds) == 0 {
			return errors.New("thresholds 需要至少 1 项")
		}
	}
	if requiresPaths(Kind(cs.Kind)) && len(cs.Paths) == 0 {
		return fmt.Errorf("%s 需要 paths", cs.Kind)
	}
	return nil
}

// requiresPaths 报告该类型是否必须给 paths。
func requiresPaths(k Kind) bool {
	switch k {
	case KindFileExists, KindFileMinChars, KindFileMaxLines,
		KindCSVParse, KindCSVRows, KindJSONParse, KindFileNoPatterns,
		KindFilesMinCount:
		return true
	}
	return false
}
