package acpclient_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoSDKLeak 是架构守护（docs/02 §3.1 / P1）：
// 只有 internal/acpclient/** 与 cmd/mock-acp-agent（agent 侧测试替身）允许
// import ACP SDK；任何其他包一旦 import，就说明"上层不需要知道 ACP 存在"的边界破了。
func TestNoSDKLeak(t *testing.T) {
	root := moduleRoot()
	const sdkPath = "github.com/coder/acp-go-sdk"

	allowedPrefixes := []string{
		filepath.Join(root, "internal", "acpclient"),
		filepath.Join(root, "cmd", "mock-acp-agent"),
	}

	skipDirs := map[string]bool{
		"tools": true, ".git": true, "node_modules": true, "testdata": true,
		// 构建/测试临时目录：测试运行期间会被并发写入，
		// 遍历它会读到半写的 Go 文件（实测导致本测试偶发失败）。
		".tmpbuild": true, "dist": true,
	}

	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		allowed := false
		for _, p := range allowedPrefixes {
			if strings.HasPrefix(path, p+string(os.PathSeparator)) || path == p {
				allowed = true
				break
			}
		}
		if allowed {
			return nil
		}

		f, perr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if perr != nil {
			return perr
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p == sdkPath || strings.HasPrefix(p, sdkPath+"/") {
				rel, _ := filepath.Rel(root, path)
				t.Errorf("架构违规：%s 直接 import 了 %s；请改用 internal/acpclient 的领域类型（docs/02 §3.1）", rel, p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
}
