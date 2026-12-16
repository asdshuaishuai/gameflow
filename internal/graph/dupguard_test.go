package graph_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNoDuplicateDependencyMaps 是"单一事实来源"的守护：
// 除 internal/graph 外，不允许再出现手写的阶段依赖图字面量。
//
// 起因：这份图曾散在三处（impact.Deps、cmd stageDeps、mcpserver.StageDeps），
// 三份手工副本正是漂移的温床——上一轮审计就发现过文档表格与代码不一致。
// 合并后加这个测试，防止有人图方便又写一份。
func TestNoDuplicateDependencyMaps(t *testing.T) {
	root := repoRoot(t)
	allowed := filepath.Join(root, "internal", "graph")

	// 匹配形如 "var XxxDeps = map[int][]int{" 或 "var Deps = map[int][]int{"
	re := regexp.MustCompile(`(?m)var\s+\w*[Dd]eps\w*\s*=\s*map\[int\]\[\]int\{`)

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			if info != nil && info.IsDir() && (info.Name() == "node_modules" || info.Name() == ".tmpbuild" || info.Name() == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if strings.HasPrefix(path, allowed) {
			return nil // 允许：这是单一事实来源
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		if re.Match(b) {
			rel, _ := filepath.Rel(root, path)
			t.Errorf("%s 里手写了阶段依赖图 —— 应引用 internal/graph（单一事实来源）", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
