package graph_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"gameflow/internal/graph"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("找不到仓库根")
	return ""
}

// TestDocsDependencyTableMatchesCode 是 docs/03 §1.1 依赖表的守护。
//
// 起因：上一轮审计发现文档表格写错了四处（5/6/9/10 的依赖），
// 而且它**与本节的散文自相矛盾**。表格看起来比散文"权威"，最容易误导读者。
//
// 这个测试把表格变成可校验的：解析 docs 里的 Markdown 表格，
// 与 internal/graph 的单一事实来源逐行比对。
func TestDocsDependencyTableMatchesCode(t *testing.T) {
	root := repoRoot(t)
	b, err := os.ReadFile(filepath.Join(root, "docs", "03-工作流引擎设计.md"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)

	// 定位依赖表：从"| 阶段 | 硬依赖"开始
	start := strings.Index(src, "| 阶段 | 硬依赖")
	if start < 0 {
		t.Fatal("找不到依赖表（docs/03 §1.1）")
	}
	tail := src[start:]
	end := strings.Index(tail, "\n\n")
	if end > 0 {
		tail = tail[:end]
	}

	rowRe := regexp.MustCompile(`(?m)^\|\s*(\d+)\s*\|\s*([^|]*)\|\s*([^|]*)\|`)
	rows := rowRe.FindAllStringSubmatch(tail, -1)
	if len(rows) != 10 {
		t.Fatalf("依赖表应有 10 行，解析到 %d 行", len(rows))
	}

	for _, m := range rows {
		stage, _ := strconv.Atoi(m[1])
		docHard := parseDepCell(m[2])
		docSoft := parseDepCell(m[3])
		wantHard := graph.Hard(stage)
		wantSoft := graph.Soft(stage)

		if !equalInts(docHard, wantHard) {
			t.Errorf("阶段 %d 硬依赖：文档 %v ≠ 代码 %v", stage, docHard, wantHard)
		}
		if !equalInts(docSoft, wantSoft) {
			t.Errorf("阶段 %d 软依赖：文档 %v ≠ 代码 %v", stage, docSoft, wantSoft)
		}
	}
}

// parseDepCell 解析表格单元格（"3, 4" / "—" / "— "）。
func parseDepCell(cell string) []int {
	cell = strings.TrimSpace(cell)
	cell = strings.Trim(cell, "*` ")
	if cell == "—" || cell == "-" || cell == "" {
		return []int{}
	}
	var out []int
	for _, part := range strings.FieldsFunc(cell, func(r rune) bool {
		return r == ',' || r == '，' || r == ' '
	}) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if n, err := strconv.Atoi(part); err == nil {
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestGraphIsAcyclic 验证依赖图无环（有环会导致影响分析无限传播）。
func TestGraphIsAcyclic(t *testing.T) {
	const visiting, done = 1, 2
	state := map[int]int{}
	var visit func(int) error
	visit = func(s int) error {
		switch state[s] {
		case visiting:
			return fmt.Errorf("依赖图有环：阶段 %d", s)
		case done:
			return nil
		}
		state[s] = visiting
		for _, d := range graph.HardDeps[s] {
			if err := visit(d); err != nil {
				return err
			}
		}
		state[s] = done
		return nil
	}
	for s := 1; s <= 10; s++ {
		if err := visit(s); err != nil {
			t.Fatal(err)
		}
	}
}

// TestGraphConsistency 验证依赖图自洽：
// 依赖的阶段号必须在 1..10，且不能依赖自己。
func TestGraphConsistency(t *testing.T) {
	for s := 1; s <= 10; s++ {
		for _, d := range graph.HardDeps[s] {
			if d < 1 || d > 10 {
				t.Errorf("阶段 %d 硬依赖越界: %d", s, d)
			}
			if d == s {
				t.Errorf("阶段 %d 依赖自己", s)
			}
			if d > s {
				t.Errorf("阶段 %d 依赖了更靠后的阶段 %d（阶段图应向前依赖）", s, d)
			}
		}
		for _, d := range graph.SoftDeps[s] {
			if d < 1 || d > 10 || d == s || d > s {
				t.Errorf("阶段 %d 软依赖非法: %d", s, d)
			}
		}
	}
}

// TestClosureCorrect 验证影响传播闭包。
func TestClosureCorrect(t *testing.T) {
	// 阶段 3 变更 → 4,5,6,7,8,9,10 全部受影响
	got := graph.Closure(3)
	want := []int{4, 5, 6, 7, 8, 9, 10}
	if !equalInts(got, want) {
		t.Errorf("阶段 3 的下游闭包 = %v，want %v", got, want)
	}
	// 阶段 10 没有下游
	if got := graph.Closure(10); len(got) != 0 {
		t.Errorf("阶段 10 不应有下游，得到 %v", got)
	}
	// 阶段 7 → 8,9,10（8→9 经 5+8，10 经 9）
	got7 := graph.Closure(7)
	want7 := []int{8, 9, 10}
	if !equalInts(got7, want7) {
		t.Errorf("阶段 7 的下游闭包 = %v，want %v", got7, want7)
	}
}
