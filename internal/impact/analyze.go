package impact

import (
	"path/filepath"
	"sort"

	"gameflow/internal/gate"
)

// 影响类型。
const (
	KindOwnOutput = "own_output_changed"
	KindUpstream  = "upstream_changed"
)

// AffectedStage 是一个受影响的阶段。
type AffectedStage struct {
	Stage int    `json:"stage"`
	Kind  string `json:"kind"`
	// Upstream 是导致它受影响的来源阶段（Kind=KindUpstream 时有效）。
	Upstream int    `json:"upstream,omitempty"`
	Signed   bool   `json:"signed"`
	Reason   string `json:"reason"`
}

// AffectedCheck 是一个"依赖变更文件"的检查项（docs/03 §5.3 的选择性重跑依据）。
type AffectedCheck struct {
	Stage   int    `json:"stage"`
	CheckID string `json:"checkId"`
	Because string `json:"because"`
}

// StageState 是分析所需的阶段状态（避免 impact 直接依赖 workflow 包）。
type StageState struct {
	Stage  int
	Status string
}

// Options 是影响分析的输入。
type Options struct {
	Root string
	// Changed 是显式变更文件列表（相对项目根）；为空时与基线做差集。
	Changed   []string
	Baselines map[int]*Manifest
	Stages    map[int]StageState
	// Specs 返回某阶段的检查项（用于列出受影响的检查）。
	Specs func(stage int) []gate.Spec
}

// Result 是分析结果。
type Result struct {
	ChangedFiles   []string        `json:"changedFiles"`
	AffectedStages []AffectedStage `json:"affectedStages"`
	AffectedChecks []AffectedCheck `json:"affectedChecks"`
	// UnattributedFiles 是改了但不属于任何阶段产出的文件（例如 context 之外的配置）。
	UnattributedFiles []string `json:"unattributedFiles,omitempty"`
}

// Analyze 执行影响分析（docs/03 §5.2 的 1–4 步）。
func Analyze(opts Options) (Result, error) {
	res := Result{
		ChangedFiles:   []string{},
		AffectedStages: []AffectedStage{},
		AffectedChecks: []AffectedCheck{},
	}

	changed := map[string]bool{}
	if len(opts.Changed) > 0 {
		for _, f := range opts.Changed {
			changed[filepath.ToSlash(f)] = true
		}
	} else {
		// 没有显式变更列表：逐阶段与基线做差集。
		stages := make([]int, 0, len(opts.Baselines))
		for s := range opts.Baselines {
			stages = append(stages, s)
		}
		sort.Ints(stages)
		for _, s := range stages {
			base := opts.Baselines[s]
			if base == nil {
				continue
			}
			current, err := HashStageOutputs(opts.Root, s)
			if err != nil {
				return Result{}, err
			}
			for f, h := range current {
				if base.Files[f] != h {
					changed[f] = true
				}
			}
			for f := range base.Files {
				if _, ok := current[f]; !ok {
					changed[f] = true // 删除也算变更
				}
			}
		}
	}

	// 归属：变更文件属于哪个阶段的产出。
	sourceStages := map[int]bool{}
	for f := range changed {
		res.ChangedFiles = append(res.ChangedFiles, f)
		owner := OwnerStage(f)
		if owner == 0 {
			res.UnattributedFiles = append(res.UnattributedFiles, f)
			continue
		}
		sourceStages[owner] = true
	}
	sort.Strings(res.ChangedFiles)
	sort.Strings(res.UnattributedFiles)

	// 传递闭包：自身 + 全部下游。
	affected := map[int]*AffectedStage{}
	sources := make([]int, 0, len(sourceStages))
	for s := range sourceStages {
		sources = append(sources, s)
	}
	sort.Ints(sources)

	for _, src := range sources {
		// 自身：产出被改，签署不再可信。
		affected[src] = &AffectedStage{
			Stage:  src,
			Kind:   KindOwnOutput,
			Signed: opts.Stages[src].Status == "signed",
			Reason: "本阶段产出内容发生变更",
		}
		for _, ds := range Downstream(src) {
			if existing, ok := affected[ds]; ok {
				// 多个上游同时变更：保留第一个来源，但补记原因。
				if !containsReason(existing.Reason, src) {
					existing.Reason += "；还受阶段 " + itoa(src) + " 影响"
				}
				continue
			}
			affected[ds] = &AffectedStage{
				Stage:    ds,
				Kind:     KindUpstream,
				Upstream: src,
				Signed:   opts.Stages[ds].Status == "signed",
				Reason:   "上游阶段 " + itoa(src) + " 的产出发生变更",
			}
		}
	}

	stages := make([]int, 0, len(affected))
	for s := range affected {
		stages = append(stages, s)
	}
	sort.Ints(stages)
	for _, s := range stages {
		res.AffectedStages = append(res.AffectedStages, *affected[s])
	}

	// 受影响检查项：只列出依赖了变更文件的检查（docs/03 §5.3）。
	if opts.Specs != nil {
		for _, s := range stages {
			for _, sp := range opts.Specs(s) {
				if because, ok := dependsOnAny(sp, res.ChangedFiles); ok {
					res.AffectedChecks = append(res.AffectedChecks, AffectedCheck{
						Stage: s, CheckID: sp.ID, Because: because,
					})
				}
			}
		}
		sort.Slice(res.AffectedChecks, func(i, j int) bool {
			if res.AffectedChecks[i].Stage != res.AffectedChecks[j].Stage {
				return res.AffectedChecks[i].Stage < res.AffectedChecks[j].Stage
			}
			return res.AffectedChecks[i].CheckID < res.AffectedChecks[j].CheckID
		})
	}

	return res, nil
}

// dependsOnAny 判断检查项是否依赖任一变更文件。
func dependsOnAny(sp gate.Spec, changed []string) (string, bool) {
	for _, f := range changed {
		for _, p := range sp.Paths {
			if matchPath(p, f) {
				return f, true
			}
		}
		if sp.Pattern != "" && matchPath(sp.Pattern, f) {
			return f, true
		}
	}
	return "", false
}

func matchPath(pattern, file string) bool {
	if pattern == file {
		return true
	}
	ok, err := filepath.Match(pattern, file)
	return err == nil && ok
}

func containsReason(reason string, stage int) bool {
	return len(reason) > 0 && (contains(reason, "阶段 "+itoa(stage)))
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
