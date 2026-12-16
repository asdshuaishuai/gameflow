package safety

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNoSilentTestSkips 是本项目的"测试诚实性"守护。
//
// 背景（第 71 轮）：审查发现 4 处 `t.Skip`，其中 3 处会在环境不满足时
// **静默跳过关键回归守卫**。例如字形渲染测试（防"文字退化成色块"）
// 在本机有字体时通过，但换台机器会被跳过——日志显示"ok"，
// 实际上这项保证根本没验证。
//
// **静默跳过比没有测试更糟**：它让人以为有保障。
//
// 规则：允许的 skip 只有两类：
//  1. 需要显式环境变量承认（`GAMEFLOW_*`），这样 CI 日志能看到"本次未验证"
//  2. 明确标注为"环境能力探测"且有注释说明
//
// 这条测试扫描全仓 *_test.go，任何未经许可的 t.Skip 都会失败。
func TestNoSilentTestSkips(t *testing.T) {
	root := codeRoot(t)

	// 允许的 skip：必须同时出现对应的显式开关环境变量
	allowed := []struct {
		file    string
		envGate string
	}{
		{"internal/vision/svg_test.go", "GAMEFLOW_ALLOW_NO_FONT"},
		{"internal/projectstore/store_test.go", "GAMEFLOW_NO_SYMLINK"},
	}

	allowedByFile := map[string]string{}
	for _, a := range allowed {
		allowedByFile[filepath.Join(root, filepath.FromSlash(a.file))] = a.envGate
	}

	skipRe := regexp.MustCompile(`t\.Skip(f|Now)?\(`)
	var violations []string

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if info.Name() == ".tmpbuild" || info.Name() == "node_modules" || info.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		src := string(b)
		if !skipRe.MatchString(src) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)

		if gate, ok := allowedByFile[path]; ok {
			// 白名单文件：必须真的引用了那个环境变量
			if !strings.Contains(src, gate) {
				violations = append(violations,
					rel+": 白名单要求的显式开关 "+gate+" 未出现")
			}
			return nil
		}
		violations = append(violations,
			rel+": 存在未许可的 t.Skip —— 守护测试不允许静默跳过；"+
				"若确需跳过，请加显式环境变量开关并更新本白名单")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, v := range violations {
		t.Error(v)
	}
}
