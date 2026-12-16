package gate_test

import (
	"os"
	"path/filepath"
	"testing"

	"gameflow/internal/gate"
)

// TestSectionCountAcceptsMarkdownHeaders 是第 96 轮修复的回归守卫。
//
// 缺陷：`checkSectionCount` 原本用 `HasPrefix(TrimSpace(line), prefix)`，
// 行首的 `## ` 让 `## 设计支柱 1` 永远匹配不上——**而 Markdown 标题
// 是文档最自然的写法**。实测后果：e2e 阶段 3 卡死，报"条目 0，要求 ≥ 3"，
// 但 GDD 里明明写了 3 条。
//
// 检查语义是"有这个条目"，不应因它是不是标题而区别对待。
func TestSectionCountAcceptsMarkdownHeaders(t *testing.T) {
	cases := []struct {
		name string
		body string
		min  int
		want string // pass | fail
	}{
		{
			name: "二级标题",
			body: "## 设计支柱 1\n内容\n## 设计支柱 2\n内容\n## 设计支柱 3\n内容\n",
			min:  3, want: gate.StatusPass,
		},
		{
			name: "一级标题",
			body: "# 设计支柱 A\n# 设计支柱 B\n# 设计支柱 C\n",
			min:  3, want: gate.StatusPass,
		},
		{
			name: "三级标题",
			body: "### 设计支柱 x\n### 设计支柱 y\n### 设计支柱 z\n",
			min:  3, want: gate.StatusPass,
		},
		{
			name: "纯文本行（原实现唯一支持的写法）",
			body: "设计支柱 1\n设计支柱 2\n设计支柱 3\n",
			min:  3, want: gate.StatusPass,
		},
		{
			name: "标题与文本混用",
			body: "## 设计支柱 1\n设计支柱 2\n### 设计支柱 3\n",
			min:  3, want: gate.StatusPass,
		},
		{
			name: "带缩进的标题",
			body: "  ## 设计支柱 1\n    ## 设计支柱 2\n## 设计支柱 3\n",
			min:  3, want: gate.StatusPass,
		},
		{
			name: "条目不足仍应失败",
			body: "## 设计支柱 1\n## 设计支柱 2\n",
			min:  3, want: gate.StatusFail,
		},
		{
			name: "前缀不匹配的不算",
			body: "## 其它内容\n## 设计支柱 1\n## 设计原则 2\n",
			min:  3, want: gate.StatusFail,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "context")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "g.md"), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			spec := gate.Spec{
				ID: "t.sections", Layer: 1, Title: "章节数",
				Severity: gate.SeverityBlocking, Kind: gate.KindSectionCount,
				Paths: []string{"context/g.md"}, SectionPrefix: "设计支柱", Min: tc.min,
			}
			rep := gate.Evaluate(t.Context(), root, 1, []gate.Spec{spec}, gate.Options{})
			var got string
			for _, c := range rep.Layers["L1"].Checks {
				if c.CheckID == "t.sections" {
					got = c.Status
				}
			}
			if got != tc.want {
				t.Errorf("期望 %s，实际 %s（body=%q）", tc.want, got, tc.body)
			}
		})
	}
}
