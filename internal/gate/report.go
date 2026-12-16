package gate

import (
	"context"
	"fmt"

	"gameflow/internal/vision"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gameflow/internal/projectstore"
)

// 层名与层状态。
const (
	LayerL0 = "L0"
	LayerL1 = "L1"
	LayerL2 = "L2"
	LayerL3 = "L3"

	// LayerPass/Fail/Error 与检查结果同义；Skipped 表示上层短路未执行；
	// NotApplicable 表示"本阶段不适用该层"（模板事实，不是能力缺失）。
	LayerSkipped       = "skipped"
	LayerNotApplicable = "not_applicable"
	LayerPending       = "pending"
)

// overall 取值（与 workflow.GateFacts.Overall 对齐）。
const (
	OverallPass          = "pass"
	OverallFail          = "fail"
	OverallError         = "error"
	OverallNotApplicable = "not_applicable"
)

// Layer 是一层的求值结果。
type Layer struct {
	Status string        `json:"status"`
	Checks []CheckResult `json:"checks,omitempty"`
	Reason string        `json:"reason,omitempty"`
}

// Report 是一次门禁求值的产物（docs/03 §3.5、docs/06 §3.3）。
//
// 它同时是 projectstore.Document：revision 由存储层分配，gateRevision 是
// "第几次门禁求值"（文件名的一部分），两者不同义。
type Report struct {
	SchemaVersionValue int64            `json:"schemaVersion"`
	Stage              int              `json:"stage"`
	RevisionValue      int64            `json:"revision"`
	GateRevision       int64            `json:"gateRevision"`
	EvaluatedAt        string           `json:"evaluatedAt"`
	Layers             map[string]Layer `json:"layers"`
	Overall            string           `json:"overall"`
	Blocking           []string         `json:"blocking"`
	Warnings           []string         `json:"warnings"`
	DependsOnFiles     []string         `json:"dependsOnFiles,omitempty"`
	Reason             string           `json:"reason,omitempty"`
}

func (r *Report) SchemaVersion() int64 { return r.SchemaVersionValue }
func (r *Report) Revision() int64      { return r.RevisionValue }
func (r *Report) SetRevision(v int64)  { r.RevisionValue = v }

// Options 是求值选项（全部来自模板与运行时能力，不由检查项自行决定）。
type Options struct {
	// GateModeNone 对应模板声明的"本阶段无机器门禁"（docs/03 §3.6 G12）。
	GateModeNone bool
	// HasL2 表示视觉评审会话是否可用；L2 有检查项但不可用时必须 error（G8）。
	HasL2 bool
	// Now 由调用方注入，保证求值不读时钟（docs/02 A5）。
	Now time.Time
	// StageStatus 供跨阶段检查（如 stages.all_signed）查询阶段状态；
	// 为 nil 时这类检查会记 error（绝不当作通过）。
	StageStatus func(stage int) (status string, ok bool)
	// IsStageDisabled 判断某阶段是否被项目显式禁用（docs/03 §3.6 G9）。
	// 禁用阶段在跨阶段验收中记 n/a，不参与阻塞。
	IsStageDisabled func(stage int) bool
	// Vision 配置 L2 视觉验收的来源（docs/03 §6.4）。
	// 为 nil 表示项目没有视觉评审能力 → L2 检查记 error（G8），绝不跳过。
	Vision *VisionOptions
}

// VisionOptions 是 L2 求值所需的视觉评审上下文。
type VisionOptions struct {
	// Cards 是已落盘的评分卡：checkID → 评分卡。
	Cards map[string]*vision.Scorecard
	// CheckIDs 是本阶段声明的 L2 检查项（按注册表 WithVision 得到）。
	CheckIDs []string
}

// Evaluate 执行一次门禁求值。
//
// 逐层短路 + 独立聚合：
//   - L0 有 blocking fail/error → L1/L2 记 skipped
//   - L1 同上 → L2 skipped
//   - L2 有检查项但没有视觉评审能力 → error（绝不当作通过）
func Evaluate(ctx context.Context, root string, stage int, specs []Spec, opts Options) Report {
	rep := Report{
		SchemaVersionValue: 1,
		Stage:              stage,
		EvaluatedAt:        opts.Now.UTC().Format(time.RFC3339),
		Layers:             map[string]Layer{},
		Blocking:           []string{},
		Warnings:           []string{},
	}

	// G12：模板声明无门禁 → not_applicable，且不得伪造 pass。
	if opts.GateModeNone {
		for _, l := range []string{LayerL0, LayerL1, LayerL2} {
			rep.Layers[l] = Layer{Status: LayerNotApplicable, Reason: "模板声明 gateMode: none"}
		}
		rep.Layers[LayerL3] = Layer{Status: LayerPending}
		rep.Overall = OverallNotApplicable
		rep.Reason = "模板声明 gateMode: none；签署需显式确认本阶段无机器门禁"
		return rep
	}

	// G12：没有检查项又不是 gateMode:none → error，不能当通过。
	if len(specs) == 0 {
		rep.Layers[LayerL0] = Layer{Status: "error", Reason: "模板未声明该阶段的检查项"}
		rep.Layers[LayerL1] = Layer{Status: LayerSkipped, Reason: "L0 不可用"}
		rep.Layers[LayerL2] = Layer{Status: LayerSkipped, Reason: "L0 不可用"}
		rep.Layers[LayerL3] = Layer{Status: LayerPending}
		rep.Overall = OverallError
		rep.Reason = "没有该阶段的检查项，且模板未声明 gateMode: none（docs/03 §3.6 G12）"
		return rep
	}

	byLayer := map[int][]Spec{}
	for _, s := range specs {
		byLayer[s.Layer] = append(byLayer[s.Layer], s)
	}
	// 固定顺序，保证结果可复现（docs/03 §3.4）。
	for l := range byLayer {
		sl := byLayer[l]
		sort.Slice(sl, func(i, j int) bool { return sl[i].ID < sl[j].ID })
		byLayer[l] = sl
	}

	cc := &CheckContext{
		Root: root, Loaded: map[string][]byte{},
		StageStatus:     opts.StageStatus,
		IsStageDisabled: opts.IsStageDisabled,
	}
	deps := map[string]bool{}

	overall := OverallPass
	shortCircuitAt := -1

	for _, layerNo := range []int{0, 1, 2} {
		name := layerName(layerNo)
		sl := byLayer[layerNo]

		if shortCircuitAt >= 0 {
			rep.Layers[name] = Layer{Status: LayerSkipped, Reason: fmt.Sprintf("%s 未通过", layerName(shortCircuitAt))}
			continue
		}
		if len(sl) == 0 {
			// 本阶段不适用该层（模板事实），≠ 能力缺失（docs/03 §3.6）。
			rep.Layers[name] = Layer{Status: LayerNotApplicable, Reason: "本阶段无该层检查项"}
			continue
		}
		// L2：有视觉评审上下文就用评分卡判定；没有则 error（G8），绝不跳过。
		if layerNo == 2 {
			if opts.Vision == nil {
				rep.Layers[name] = Layer{Status: "error", Reason: "视觉评审会话未配置"}
				overall = OverallError
				shortCircuitAt = layerNo
				continue
			}
			results := L2Results(opts.Vision.Cards, opts.Vision.CheckIDs)
			status := aggregate(results, &rep)
			rep.Layers[name] = Layer{Status: status, Checks: results}
			switch status {
			case "error":
				overall = OverallError
				shortCircuitAt = layerNo
			case "fail":
				if overall != OverallError {
					overall = OverallFail
				}
				shortCircuitAt = layerNo
			}
			continue
		}

		results := make([]CheckResult, 0, len(sl))
		for _, sp := range sl {
			res := sp.Run(ctx, cc)
			results = append(results, res)
			for _, p := range sp.Paths {
				deps[p] = true
			}
			if sp.Pattern != "" {
				if full, err := filepath.Glob(filepath.Join(root, filepath.Clean(sp.Pattern))); err == nil {
					for _, m := range full {
						if rel, err := filepath.Rel(root, m); err == nil {
							deps[filepath.ToSlash(rel)] = true
						}
					}
				}
			}
		}

		status := aggregate(results, &rep)
		rep.Layers[name] = Layer{Status: status, Checks: results}

		switch status {
		case "error":
			overall = OverallError
			shortCircuitAt = layerNo
		case "fail":
			if overall != OverallError {
				overall = OverallFail
			}
			shortCircuitAt = layerNo
		}
	}

	rep.Layers[LayerL3] = Layer{Status: LayerPending}
	rep.Overall = overall
	rep.DependsOnFiles = keys(deps)
	return rep
}

// aggregate 按层聚合检查结果，并把 fail/error 的 ID 记入报告。
// 关键：warning 的 fail 只进 warnings，绝不覆盖同层 blocking 的 fail（旧原型缺陷）。
func aggregate(results []CheckResult, rep *Report) string {
	status := "pass"
	for _, r := range results {
		switch r.Status {
		case StatusError:
			status = "error"
			rep.Blocking = append(rep.Blocking, r.CheckID)
		case StatusFail:
			if r.Severity == SeverityWarning {
				rep.Warnings = append(rep.Warnings, r.CheckID)
				continue
			}
			if status != "error" {
				status = "fail"
			}
			rep.Blocking = append(rep.Blocking, r.CheckID)
		}
	}
	return status
}

func layerName(n int) string {
	switch n {
	case 0:
		return LayerL0
	case 1:
		return LayerL1
	case 2:
		return LayerL2
	default:
		return LayerL3
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// —— 落盘（docs/06 §3.3：gameflow/gates/<stage>/<rev>.json）——

// DocID 返回门禁报告的磁盘路径。
func DocID(stage int, gateRev int64) projectstore.DocID {
	return projectstore.DocID(fmt.Sprintf("gameflow/gates/%d/%d.json", stage, gateRev))
}

// RelPath 返回写入阶段文档 currentGate.path 的相对路径。
//
// docs/06 §3.2 的示例是 "gates/4/7.json"——**相对 gameflow/ 目录**，
// 而 DocID 是相对项目根的存储路径（"gameflow/gates/..."）。
// 两者用途不同，混用会让磁盘上的字段与文档契约不一致（实测发现过）。
func RelPath(stage int, gateRev int64) string {
	return fmt.Sprintf("gates/%d/%d.json", stage, gateRev)
}

func gatesDir(root string, stage int) string {
	return filepath.Join(root, "gameflow", "gates", strconv.Itoa(stage))
}

// NextGateRevision 扫描已有报告，返回下一个 gateRevision（从 1 开始）。
func NextGateRevision(root string, stage int) (int64, error) {
	entries, err := os.ReadDir(gatesDir(root, stage))
	if err != nil {
		if os.IsNotExist(err) {
			return 1, nil
		}
		return 0, err
	}
	var maxRev int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".json"), 10, 64)
		if err != nil {
			continue
		}
		if n > maxRev {
			maxRev = n
		}
	}
	return maxRev + 1, nil
}

// Save 把报告写入磁盘（只增不改：每次求值一个 <gateRev>.json 新文件）。
//
// gateRev 由调用方经 NextGateRevision 取号；报告自身的 revision 字段是
// projectstore 的文档修订号（新文件恒为 1），与 gateRev 不同义。
func Save(ctx context.Context, s *projectstore.Store, rep *Report, gateRev int64,
	requestID projectstore.RequestID,
) (projectstore.Outcome[*Report], error) {
	rep.GateRevision = gateRev
	return projectstore.Write(ctx, s, projectstore.WriteInput{
		DocID:     DocID(rep.Stage, gateRev),
		RequestID: requestID,
		InputHash: fmt.Sprintf("gate:%d:%d:%s", rep.Stage, gateRev, rep.Overall),
	}, &Report{SchemaVersionValue: 1, Stage: rep.Stage}, func(next *Report) error {
		rev := next.RevisionValue
		*next = *rep
		next.RevisionValue = rev
		return nil
	})
}

// Latest 读取某阶段最新一次门禁报告。
func Latest(s *projectstore.Store, stage int) (*Report, error) {
	entries, err := os.ReadDir(gatesDir(s.Root(), stage))
	if err != nil {
		return nil, err
	}
	var maxRev int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".json"), 10, 64)
		if err != nil {
			continue
		}
		if n > maxRev {
			maxRev = n
		}
	}
	if maxRev == 0 {
		return nil, fmt.Errorf("阶段 %d 还没有门禁报告", stage)
	}
	return projectstore.ReadDoc[*Report](s, DocID(stage, maxRev))
}
