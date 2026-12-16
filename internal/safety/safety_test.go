// Package safety 装的是"设计约束不可被绕过"的守门测试。
//
// 这些测试不测功能，测**反功能**：确认某些东西不存在。
// docs/07 M1 的验收标准明确要求：
//
//	"安全测试：代码库 grep 不到跳过/强制参数，
//	  且配置无法降级或关闭模板基线检查项"
//
// 这类测试的价值在于：它把"设计原则"变成 CI 会失败的硬约束。
// 否则某次"临时加个 force 参数方便调试"就会悄悄破坏门禁强制性。
package safety

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gameflow/internal/ipc"
)

// codeRoot 返回仓库根目录。
func codeRoot(t *testing.T) string {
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
	t.Fatal("找不到仓库根（go.mod）")
	return ""
}

// sourceFiles 收集产品代码（排除测试与工具目录）。
func sourceFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, sub := range []string{"cmd", "internal"} {
		filepath.Walk(filepath.Join(root, sub), func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			out = append(out, path)
			return nil
		})
	}
	return out
}

// TestNoBypassParameters 是 docs/07 M1 的安全验收项：
// 产品代码里不能出现"跳过门禁 / 强制签署 / 忽略审查"这类参数。
//
// 为什么用 grep 而不是接口检查：这类后门往往以"一个小参数"的形式存在，
// 接口上看不出来。grep 能抓住命名上的信号。
func TestNoBypassParameters(t *testing.T) {
	root := codeRoot(t)
	// 匹配"绕过"语义的标识符（不是注释里的否定说法）
	patterns := []struct {
		name string
		re   *regexp.Regexp
	}{
		{"跳过门禁参数", regexp.MustCompile(`(?i)\b(skipGate|SkipGate|skip_gate)\b`)},
		{"强制签署参数", regexp.MustCompile(`(?i)\b(forceSign|ForceSign|force_sign)\b`)},
		{"忽略门禁失败", regexp.MustCompile(`(?i)\b(ignoreGate|IgnoreGate|ignore_gate|ignoreFail|IgnoreFail)\b`)},
		{"绕过校验", regexp.MustCompile(`(?i)\b(bypassValid|BypassValid|bypass_check|bypassCheck)\b`)},
	}

	files := sourceFiles(t, root)
	if len(files) == 0 {
		t.Fatal("没找到源码文件")
	}

	for _, p := range patterns {
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			if loc := p.re.FindIndex(b); loc != nil {
				rel, _ := filepath.Rel(root, f)
				line := 1 + strings.Count(string(b[:loc[0]]), "\n")
				t.Errorf("发现绕过机制 %q 于 %s:%d —— 门禁/签署的强制性不允许后门",
					p.name, rel, line)
			}
		}
	}
}

// TestNoSeverityDowngradeFromConfig 守护 docs/03 §8 的"不可配置"：
// 检查项严重度不能通过配置降级。
func TestNoSeverityDowngradeFromConfig(t *testing.T) {
	root := codeRoot(t)
	files := sourceFiles(t, root)

	// 危险模式：从配置读 severity 覆盖模板定义的 severity
	bad := regexp.MustCompile(`(?i)Severity\s*=\s*(cfg|config|conf)\.[A-Za-z]*[Ss]everity`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if loc := bad.FindIndex(b); loc != nil {
			rel, _ := filepath.Rel(root, f)
			line := 1 + strings.Count(string(b[:loc[0]]), "\n")
			t.Errorf("发现从配置覆盖检查项严重度的代码 %s:%d —— 严重度不可配置（docs/03 §8）", rel, line)
		}
	}
}

// TestGateHasNoEnableSwitch 守护"模板基线检查项不能被配置关闭"。
func TestGateHasNoEnableSwitch(t *testing.T) {
	root := codeRoot(t)
	// Spec 是检查项定义；它不应有 Enabled 字段（否则可被配置关掉）
	b, err := os.ReadFile(filepath.Join(root, "internal", "gate", "check.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	// 找到 Spec 结构体定义
	start := strings.Index(src, "type Spec struct {")
	if start < 0 {
		t.Fatal("找不到 Spec 定义")
	}
	end := strings.Index(src[start:], "\n}")
	if end < 0 {
		t.Fatal("Spec 定义不完整")
	}
	specBody := src[start : start+end]
	if regexp.MustCompile(`(?i)\benabled\b`).MatchString(specBody) {
		t.Error("Spec 结构体含 Enabled 字段 —— 基线检查项不允许被配置关闭（docs/03 §3.6）")
	}
}

// TestSignedRequiresT12 用静态检查辅助验证"签署唯一路径"。
// 动态保证在 workflow 的属性测试里；这里从符号层面再确认一次。
func TestSignedRequiresT12(t *testing.T) {
	root := codeRoot(t)
	b, err := os.ReadFile(filepath.Join(root, "internal", "workflow", "machine.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	// 统计把 Status 设为 Signed 的地方（状态机内部只应有一处：T12）
	n := strings.Count(src, "s.Status = StatusSigned")
	if n != 1 {
		t.Errorf("直接设置 StatusSigned 的位置有 %d 处，应恰好 1 处（T12 的 Apply）", n)
	}
}

// TestNoAdHocEventTypes 验证事件类型只能来自 ipc 包的封闭集
// （上一轮的教训：实现曾自行发明 stage.changed）。
func TestNoAdHocEventTypes(t *testing.T) {
	root := codeRoot(t)
	files := sourceFiles(t, root)
	// 只允许 internal/ipc/events.go 里字面量定义事件类型
	allowedFile := filepath.Join(root, "internal", "ipc", "events.go")
	re := regexp.MustCompile(`"type":\s*"([a-z][a-z._]+)"`)

	for _, f := range files {
		if f == allowedFile {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, m := range re.FindAllSubmatch(b, -1) {
			typ := string(m[1])
			// 非事件类型（如 agent.event 的载荷 type）不在封闭集内是正常的，
			// 这里只检查看起来像编排事件的名字
			if !strings.Contains(typ, ".") {
				continue
			}
			if isKnownOrAllowed(typ) {
				continue
			}
			rel, _ := filepath.Rel(root, f)
			t.Errorf("%s 里出现未登记的事件类型 %q（应在 internal/ipc/events.go 登记）", rel, typ)
		}
	}
}

// isKnownOrAllowed 判断事件类型是否已登记或属于允许的载荷类型。
//
// 直接查 ipc 包的真实登记表——**不维护镜像表**。
// （实测教训：镜像表必然漂移，第一次写就漏了 config.changed、多了 tool_call_update。）
func isKnownOrAllowed(typ string) bool {
	switch typ {
	case "tool_call", "tool_call_update", "agent.event":
		return true // 载荷级 type，不是编排事件
	}
	return ipc.IsRegistered(typ)
}
