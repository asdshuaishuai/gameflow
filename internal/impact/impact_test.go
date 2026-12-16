package impact_test

import (
	"os"
	"path/filepath"
	"testing"

	"gameflow/internal/gate"
	"gameflow/internal/impact"
)

func TestDownstreamClosure(t *testing.T) {
	cases := map[int][]int{
		1:  {2, 3, 4, 5, 6, 7, 8, 9, 10},
		3:  {4, 5, 6, 7, 8, 9, 10},
		4:  {5, 9, 10},
		8:  {9, 10},
		10: {},
	}
	for stage, want := range cases {
		got := impact.Downstream(stage)
		if len(got) != len(want) {
			t.Fatalf("Downstream(%d) = %v, want %v", stage, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("Downstream(%d) = %v, want %v", stage, got, want)
			}
		}
	}
}

func TestUpstreamClosure(t *testing.T) {
	got := impact.Upstream(9)
	want := []int{1, 2, 3, 4, 5, 6, 7, 8}
	if len(got) != len(want) {
		t.Fatalf("Upstream(9) = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Upstream(9) = %v, want %v", got, want)
		}
	}
}

func TestOwnerStage(t *testing.T) {
	cases := map[string]int{
		"context/01_pitch.md":      1,
		"context/04_属性表.csv":       4,
		"context/08_sprites/a.png": 8,
		"gameflow/stages/01.json":  0,
		"context/99_unknown.md":    0,
	}
	for path, want := range cases {
		if got := impact.OwnerStage(path); got != want {
			t.Errorf("OwnerStage(%q) = %d, want %d", path, got, want)
		}
	}
}

func TestContentHashStable(t *testing.T) {
	a := map[string]string{"context/01_a.md": "sha256:aaa", "context/01_b.md": "sha256:bbb"}
	b := map[string]string{"context/01_b.md": "sha256:bbb", "context/01_a.md": "sha256:aaa"}
	if impact.ContentHash(a) != impact.ContentHash(b) {
		t.Fatal("同一内容集合的哈希应与 map 顺序无关")
	}
	c := map[string]string{"context/01_a.md": "sha256:ccc", "context/01_b.md": "sha256:bbb"}
	if impact.ContentHash(a) == impact.ContentHash(c) {
		t.Fatal("内容变化后哈希必须变化")
	}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHashStageOutputs(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"context/01_pitch.md":       "pitch",
		"context/01_competitors.md": "comp",
		"context/02_lore.md":        "lore",
	})
	got, err := impact.HashStageOutputs(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("阶段 1 产出数 = %d, want 2: %v", len(got), got)
	}
	if _, ok := got["context/02_lore.md"]; ok {
		t.Fatal("阶段 1 的产出不应包含阶段 2 的文件")
	}
}

func TestAnalyzeExplicitChanged(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"context/04_属性表.csv": "a,b\n1,2\n",
		"context/05_关卡.md":   "level",
	})

	res, err := impact.Analyze(impact.Options{
		Root:    root,
		Changed: []string{"context/04_属性表.csv"},
		Stages: map[int]impact.StageState{
			4: {Stage: 4, Status: "signed"},
			5: {Stage: 5, Status: "idle"},
			9: {Stage: 9, Status: "idle"},
		},
		Specs: func(stage int) []gate.Spec {
			if stage != 4 {
				return nil
			}
			return []gate.Spec{
				{ID: "attr.unique", Layer: 1, Paths: []string{"context/04_属性表.csv"}},
				{ID: "unrelated", Layer: 1, Paths: []string{"context/04_其他.csv"}},
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(res.ChangedFiles) != 1 || res.ChangedFiles[0] != "context/04_属性表.csv" {
		t.Fatalf("ChangedFiles = %v", res.ChangedFiles)
	}

	// 阶段 4 自身 + 下游 5、9、10 受影响（依赖图里 4→5→9→10）
	found := map[int]impact.AffectedStage{}
	for _, a := range res.AffectedStages {
		found[a.Stage] = a
	}
	if _, ok := found[4]; !ok {
		t.Error("阶段 4 应受影响（自身产出变更）")
	}
	if found[4].Kind != impact.KindOwnOutput {
		t.Errorf("阶段 4 kind = %s", found[4].Kind)
	}
	if !found[4].Signed {
		t.Error("阶段 4 应为 signed")
	}
	if _, ok := found[5]; !ok {
		t.Error("阶段 5 应受影响（下游）")
	}
	if found[5].Kind != impact.KindUpstream || found[5].Upstream != 4 {
		t.Errorf("阶段 5 来源错误: %+v", found[5])
	}
	if _, ok := found[9]; !ok {
		t.Error("阶段 9 应受影响（传递下游）")
	}
	if _, ok := found[10]; !ok {
		t.Error("阶段 10 应受影响（传递下游）")
	}

	// 只列出依赖变更文件的检查项
	if len(res.AffectedChecks) != 1 || res.AffectedChecks[0].CheckID != "attr.unique" {
		t.Fatalf("AffectedChecks = %+v", res.AffectedChecks)
	}
}

func TestAnalyzeFromBaselineDiff(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"context/01_pitch.md": "新内容",
	})
	h, err := impact.HashFile(root, "context/01_pitch.md")
	if err != nil {
		t.Fatal(err)
	}

	// 基线记录的哈希与当前不同 → 应检测到变更
	baseline := &impact.Manifest{
		Stage: 1,
		Files: map[string]string{"context/01_pitch.md": "sha256:old"},
	}
	res, err := impact.Analyze(impact.Options{
		Root:      root,
		Baselines: map[int]*impact.Manifest{1: baseline},
		Stages:    map[int]impact.StageState{1: {Stage: 1, Status: "signed"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ChangedFiles) != 1 {
		t.Fatalf("应检测到 1 个变更文件，实际 %v (当前哈希 %s)", res.ChangedFiles, h)
	}
	if res.AffectedStages[0].Stage != 1 || !res.AffectedStages[0].Signed {
		t.Fatalf("受到影响错误: %+v", res.AffectedStages)
	}
}

func TestAnalyzeUnattributed(t *testing.T) {
	root := t.TempDir()
	res, err := impact.Analyze(impact.Options{
		Root:    root,
		Changed: []string{"gameflow.yaml", "context/01_pitch.md"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.UnattributedFiles) != 1 || res.UnattributedFiles[0] != "gameflow.yaml" {
		t.Fatalf("UnattributedFiles = %v", res.UnattributedFiles)
	}
	// 阶段 1 是根节点：改它应波及自身 + 全部 9 个下游阶段。
	if len(res.AffectedStages) != 10 {
		t.Fatalf("阶段 1 变更应波及 10 个阶段，实际 %d: %+v", len(res.AffectedStages), res.AffectedStages)
	}
	if res.AffectedStages[0].Stage != 1 || res.AffectedStages[0].Kind != impact.KindOwnOutput {
		t.Fatalf("第一个受影响阶段应为阶段 1 自身: %+v", res.AffectedStages[0])
	}
}
