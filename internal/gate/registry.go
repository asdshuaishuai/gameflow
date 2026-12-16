package gate

// Registry 是一组阶段检查清单（数据驱动：docs/03 §3.1 的 checks 数据）。
//
// M1 只落阶段 1 的完整 L0/L1（这是 07 §2 的 M1 验收项），另附阶段 2 的部分
// 检查项作为"可扩展"的样例；阶段 4–10 的清单属于 M2，尚未声明——此时求值会
// 按 G12 返回 error（而不是静默通过），这是刻意的。
type Registry struct {
	specs map[int][]Spec
	l2    map[int]bool
	// VisionEnabled 为真时把 L2（视觉验收）检查项纳入清单。
	// M1/M2 没有视觉评审会话，默认关闭；打开后 Evaluate 必须 HasL2=true，
	// 否则按 G8 返回 error（而不是静默通过）。
	VisionEnabled bool
}

// For 返回某阶段的检查项（副本，防止调用方改动注册表）。
func (r *Registry) For(stage int) []Spec {
	sl := r.specs[stage]
	out := make([]Spec, len(sl))
	copy(out, sl)
	return out
}

// WithVision 返回一份打开了 L2 检查项的注册表副本（视觉评审会话可用时使用）。
func (r *Registry) WithVision() *Registry {
	n := &Registry{specs: make(map[int][]Spec, len(r.specs)), l2: make(map[int]bool), VisionEnabled: true}
	for k, v := range r.specs {
		n.specs[k] = append([]Spec(nil), v...)
	}
	for k, v := range r.l2 {
		n.l2[k] = v
	}
	for stage, specs := range l2Specs() {
		n.specs[stage] = append(n.specs[stage], specs...)
		n.l2[stage] = true
	}
	return n
}

// HasL2 报告某阶段是否声明了 L2（视觉）检查项。
func (r *Registry) HasL2(stage int) bool { return r.l2[stage] }

// Build 按阶段分组构造注册表。
func Build(byStage map[int][]Spec) *Registry {
	r := &Registry{specs: make(map[int][]Spec), l2: make(map[int]bool)}
	for stage, specs := range byStage {
		r.specs[stage] = append([]Spec(nil), specs...)
		for _, s := range specs {
			if s.Layer == 2 {
				r.l2[stage] = true
			}
		}
	}
	return r
}

// AllStages 返回 1..10（供遍历与测试）。
func AllStages() []int {
	return []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
}

// DefaultRegistry 返回当前内置的检查清单（十阶段全覆盖）。
func DefaultRegistry() *Registry {
	base := map[int][]Spec{
		// 阶段 1 · 立项与类型选择
		1: {
			{ID: "s1.pitch.exists", Layer: 0, Title: "pitch 文档存在",
				Severity: SeverityBlocking, Kind: KindFileExists,
				Paths: []string{"context/01_pitch.md"}},
			{ID: "s1.pitch.length", Layer: 0, Title: "pitch ≥ 200 字",
				Severity: SeverityBlocking, Kind: KindFileMinChars,
				Paths: []string{"context/01_pitch.md"}, Min: 200},
			{ID: "s1.docs.count", Layer: 0, Title: "立项文档至少 3 份",
				Severity: SeverityBlocking, Kind: KindFilesMinCount,
				Pattern: "context/01_*.md", Min: 3},
			{ID: "s1.competitors", Layer: 1, Title: "竞品拆解有实质内容（≥ 300 字）",
				Severity: SeverityBlocking, Kind: KindFileMinChars,
				Paths: []string{"context/01_competitors.md"}, Min: 300},
			{ID: "s1.scope.one_page", Layer: 1, Title: "Demo 范围不超过一页",
				Severity: SeverityWarning, Kind: KindFileMaxLines,
				Paths: []string{"context/01_scope.md"}, Max: 60},
		},

		// 阶段 2 · 剧情与世界观
		2: {
			{ID: "s2.lore.exists", Layer: 0, Title: "世界观 bible 存在",
				Severity: SeverityBlocking, Kind: KindFileExists,
				Paths: []string{"context/02_lore.md"}},
			{ID: "s2.glossary.parse", Layer: 0, Title: "术语表可解析",
				Severity: SeverityBlocking, Kind: KindCSVParse,
				Paths: []string{"context/02_术语表.csv"}, Min: 1},
			{ID: "s2.glossary.unique", Layer: 1, Title: "术语无重复定义",
				Severity: SeverityBlocking, Kind: KindCSVUniqueColumn,
				Paths: []string{"context/02_术语表.csv"}, Column: "术语"},
			{ID: "s2.factions.range", Layer: 1, Title: "势力 3–5 个",
				Severity: SeverityBlocking, Kind: KindCSVRows,
				Paths: []string{"context/02_势力.csv"}, Min: 3, Max: 5},
		},

		// 阶段 3 · 玩法设计
		3: {
			{ID: "s3.gdd.exists", Layer: 0, Title: "GDD 存在",
				Severity: SeverityBlocking, Kind: KindFileExists,
				Paths: []string{"context/03_GDD.md"}},
			{ID: "s3.pillars.count", Layer: 1, Title: "设计支柱恰好 3 条",
				Severity: SeverityBlocking, Kind: KindSectionCount,
				Paths: []string{"context/03_GDD.md"}, SectionPrefix: "设计支柱", Min: 3, Max: 3},
			{ID: "s3.loop.three_layers", Layer: 1, Title: "核心循环三层成图",
				Severity: SeverityBlocking, Kind: KindSectionCount,
				Paths: []string{"context/03_GDD.md"}, SectionPrefix: "循环层", Min: 3},
		},
	}

	// 阶段 4–10 的清单在同目录的 registry_stages.go 里（按行组织，便于对照文档）。
	for stage, specs := range stageSpecs4to10() {
		base[stage] = specs
	}
	return Build(base)
}
