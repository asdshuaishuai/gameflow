package gate

// 阶段 4–10 的检查清单（docs/03 §3.3）。
//
// 关于 L2：文档要求阶段 5–10 有视觉验收。视觉评审会话属于 M3，当前没有实现。
// 为了不"静默跳过 L2"（那会违反 G5/G8），L2 检查项被单独登记，只有
// Registry.VisionEnabled 为真时才进入 For()/HasL2()；默认关闭，并在
// Evaluate 中由 Options.HasL2 保证"声明了 L2 但没有评审能力 → error"。
func stageSpecs4to10() map[int][]Spec {
	return map[int][]Spec{
		// 阶段 4 · 数值设计
		4: {
			{ID: "s4.attr.parse", Layer: 0, Title: "属性表可解析",
				Severity: SeverityBlocking, Kind: KindCSVParse,
				Paths: []string{"context/04_属性表.csv"}, Min: 1},
			{ID: "s4.entity.parse", Layer: 0, Title: "实体表可解析",
				Severity: SeverityBlocking, Kind: KindCSVParse,
				Paths: []string{"context/04_实体表.csv"}, Min: 1},
			{ID: "s4.formula.parse", Layer: 0, Title: "公式表可解析",
				Severity: SeverityBlocking, Kind: KindCSVParse,
				Paths: []string{"context/04_公式表.csv"}, Min: 1},
			{ID: "s4.growth.parse", Layer: 0, Title: "成长曲线表可解析",
				Severity: SeverityBlocking, Kind: KindCSVParse,
				Paths: []string{"context/04_成长曲线.csv"}, Min: 1},
			{ID: "s4.economy.parse", Layer: 0, Title: "掉落经济表可解析",
				Severity: SeverityBlocking, Kind: KindCSVParse,
				Paths: []string{"context/04_掉落经济表.csv"}, Min: 1},

			{ID: "s4.attr.unique", Layer: 1, Title: "属性 ID 唯一",
				Severity: SeverityBlocking, Kind: KindCSVUniqueColumn,
				Paths: []string{"context/04_属性表.csv"}, Column: "属性ID"},
			{ID: "s4.growth.monotonic", Layer: 1, Title: "成长曲线单调递增",
				Severity: SeverityBlocking, Kind: KindCSVMonotonic,
				Paths: []string{"context/04_成长曲线.csv"}, Column: "所需经验", Direction: "inc"},
			{ID: "s4.economy.balance", Layer: 1, Title: "经济收支平衡（0.8–1.2）",
				Severity: SeverityBlocking, Kind: KindCSVNumericRatio,
				Paths:   []string{"context/04_掉落经济表.csv"},
				Columns: []string{"产出", "消耗"}, MinRatio: 0.8, MaxRatio: 1.2},
		},

		// 阶段 5 · 关卡设计
		5: {
			{ID: "s5.doc.exists", Layer: 0, Title: "关卡设计文档存在",
				Severity: SeverityBlocking, Kind: KindFileExists,
				Paths: []string{"context/05_关卡设计文档.md"}},
			{ID: "s5.difficulty.parse", Layer: 0, Title: "难度曲线可解析",
				Severity: SeverityBlocking, Kind: KindCSVParse,
				Paths: []string{"context/05_难度曲线.csv"}, Min: 3},
			{ID: "s5.rhythm.parse", Layer: 0, Title: "节奏曲线可解析",
				Severity: SeverityBlocking, Kind: KindCSVParse,
				Paths: []string{"context/05_节奏曲线.csv"}, Min: 3},

			{ID: "s5.difficulty.monotonic", Layer: 1, Title: "难度单调递增",
				Severity: SeverityBlocking, Kind: KindCSVMonotonic,
				Paths: []string{"context/05_难度曲线.csv"}, Column: "难度", Direction: "inc"},
			{ID: "s5.rhythm.no_plateau", Layer: 1, Title: "节奏无连续 3 段同强度",
				Severity: SeverityBlocking, Kind: KindCSVMaxRun,
				Paths: []string{"context/05_节奏曲线.csv"}, Column: "强度", Max: 2},
		},

		// 阶段 6 · 人物设计
		6: {
			{ID: "s6.characters.exists", Layer: 0, Title: "角色设计文档存在",
				Severity: SeverityBlocking, Kind: KindFileExists,
				Paths: []string{"context/06_角色设计.md"}},
			{ID: "s6.monsters.exists", Layer: 0, Title: "怪物设计文档存在",
				Severity: SeverityBlocking, Kind: KindFileExists,
				Paths: []string{"context/06_怪物设计.md"}},

			{ID: "s6.characters.unique", Layer: 1, Title: "角色编号唯一",
				Severity: SeverityBlocking, Kind: KindCSVUniqueColumn,
				Paths: []string{"context/06_角色表.csv"}, Column: "角色ID"},
			{ID: "s6.no_empty_words", Layer: 1, Title: "外观描述不含空话",
				Severity: SeverityWarning, Kind: KindFileNoPatterns,
				Paths:  []string{"context/06_角色设计.md"},
				Forbid: []string{"看起来很酷", "霸气侧漏", "很炫酷"}},
		},

		// 阶段 7 · AI 素材生成
		7: {
			{ID: "s7.assets.dir", Layer: 0, Title: "素材目录非空",
				Severity: SeverityBlocking, Kind: KindDirMinFiles,
				Paths: []string{"context/07_素材"}, Min: 1},
			{ID: "s7.recipe.schema", Layer: 0, Title: "配方库 schema 合法",
				Severity: SeverityBlocking, Kind: KindJSONFields,
				Paths: []string{"context/07_配方库.json"}, Fields: []string{"items"}},

			{ID: "s7.naming", Layer: 1, Title: "素材命名规范（含类别与序号）",
				Severity: SeverityBlocking, Kind: KindDirMinFiles,
				Paths: []string{"context/07_素材"}, Min: 1},
		},

		// 阶段 8 · 抽帧动画
		8: {
			{ID: "s8.frames.dir", Layer: 0, Title: "帧目录非空",
				Severity: SeverityBlocking, Kind: KindDirMinFiles,
				Paths: []string{"context/08_sprites"}, Min: 1},
			{ID: "s8.anim.schema", Layer: 0, Title: "动画配置表 schema 合法",
				Severity: SeverityBlocking, Kind: KindJSONFields,
				Paths: []string{"context/08_动画配置表.json"}, Fields: []string{"clips"}},
			{ID: "s8.report.exists", Layer: 0, Title: "QC 报告存在",
				Severity: SeverityBlocking, Kind: KindFileExists,
				Paths: []string{"context/08_reports/report.json"}},

			{ID: "s8.qc.thresholds", Layer: 1, Title: "QC 指标达标",
				Severity: SeverityBlocking, Kind: KindJSONThresholds,
				Paths: []string{"context/08_reports/report.json"},
				Thresholds: []Threshold{
					{Key: "worst_bg_purity", Op: "ge", Value: 0.9},
					{Key: "loop_diff", Op: "le", Value: 0.10},
					{Key: "baseline_drift_px", Op: "le", Value: 2.0},
				}},
		},

		// 阶段 9 · 游戏骨架（引擎相关检查由 EngineAdapter 提供，M4）
		9: {
			{ID: "s9.project.exists", Layer: 0, Title: "引擎工程文件存在（Phaser / melonJS）",
				Severity: SeverityBlocking, Kind: KindFileExists,
				Paths: []string{"game/package.json"}},
			{ID: "s9.src.exists", Layer: 0, Title: "源码入口存在",
				Severity: SeverityBlocking, Kind: KindFilesMinCount,
				Pattern: "game/src/*", Min: 1},

			// L1：构建/预览/确定性回放由 EngineAdapter 提供（M4）；在适配器落地前，
			// 先要求"引擎依赖锁定"，避免用 floating 版本（docs/03 §3.3 阶段 9 行）。
			{ID: "s9.deps.locked", Layer: 1, Title: "引擎依赖版本已锁定",
				Severity: SeverityBlocking, Kind: KindFileNoPatterns,
				Paths:  []string{"game/package.json"},
				Forbid: []string{"\"latest\"", "\"^", "\"~"}},
		},

		// 阶段 10 · Demo 验收
		10: {
			{ID: "s10.report.exists", Layer: 0, Title: "验收报告存在",
				Severity: SeverityBlocking, Kind: KindFileExists,
				Paths: []string{"context/10_验收报告.md"}},

			{ID: "s10.upstream.signed", Layer: 1, Title: "上游阶段全部已签署",
				Severity: SeverityBlocking, Kind: KindStagesAllSigned,
				Stages: []int{1, 2, 3, 4, 5, 6, 7, 8, 9}},
			{ID: "s10.ten_dimensions", Layer: 1, Title: "验收报告十维逐项有结论",
				Severity: SeverityBlocking, Kind: KindSectionCount,
				Paths:         []string{"context/10_验收报告.md"},
				SectionPrefix: "维度", Min: 10},
		},
	}
}

// l2Specs 是视觉验收检查项（docs/03 §3.3 的 L2 列）。
//
// 它们只在 Registry.VisionEnabled 为真时进入清单；M1/M2 阶段视觉评审会话尚未
// 实现，关闭时**不是"跳过通过"**：阶段 5–10 的 L2 要求由模板显式声明为未启用，
// 与"能力缺失导致 error"区分开（docs/03 §3.6 的"不适用 vs 不可用"）。
func l2Specs() map[int][]Spec {
	return map[int][]Spec{
		5: {{ID: "s5.flow.readable", Layer: 2, Title: "流程图可读",
			Severity: SeverityBlocking, Kind: KindFileExists,
			Paths: []string{"context/05_流程图.png"}}},
		6: {{ID: "s6.silhouette", Layer: 2, Title: "剪影可区分",
			Severity: SeverityBlocking, Kind: KindFileExists,
			Paths: []string{"context/06_剪影图.png"}}},
		7: {{ID: "s7.character.consistency", Layer: 2, Title: "角色一致性 / 风格一致 / 抠像纯度",
			Severity: SeverityBlocking, Kind: KindFileExists,
			Paths: []string{"context/07_拼图.png"}}},
		8: {{ID: "s8.frame.continuity", Layer: 2, Title: "帧连续性 / 滑步 / 跳帧",
			Severity: SeverityBlocking, Kind: KindFileExists,
			Paths: []string{"context/08_胶片拼图.png"}}},
		9: {{ID: "s9.scene.layers", Layer: 2, Title: "场景分层渲染正确",
			Severity: SeverityBlocking, Kind: KindFileExists,
			Paths: []string{"context/09_场景截图.png"}}},
		10: {{ID: "s10.demo.contact_sheet", Layer: 2, Title: "Demo 拼图确认",
			Severity: SeverityBlocking, Kind: KindFileExists,
			Paths: []string{"context/10_demo拼图.png"}}},
	}
}
