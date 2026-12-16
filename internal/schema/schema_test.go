// Package schema 校验"真实落盘的 JSON"与 docs/06 §3 的契约是否一致。
//
// 为什么需要：其他测试校验的是 Go struct 或生成物，而**磁盘上的文件才是真相**。
// struct 有 tag、omitempty、嵌套结构，实际写出来的形状可能和文档示例不同
// （例如 omitempty 会让字段消失，而文档示例里它是 null）。
//
// 这些测试构造真实项目、驱动真实命令、读取真实文件，再逐字段核对。
package schema_test

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// coreBin 找不到就跳过（这些测试需要能构建 Core）。
func coreBin(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		// 这些测试校验"真实落盘文件与 docs/06 schema 一致"，
		// 是重要保证。在 `go test` 环境里找不到 go 本身就是异常。
		t.Fatalf("找不到 go 可执行文件，无法构建 Core 做落盘校验（环境异常而非预期跳过）")
	}
	bin := filepath.Join(t.TempDir(), "gameflow-core")
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/gameflow-core")
	cmd.Dir = repoRoot(t)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("构建 Core 失败: %v\n%s", err, out)
	}
	return bin
}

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

// runCore 把命令序列喂给 Core，返回它处理完后磁盘上的项目根。
func runCore(t *testing.T, bin, proj string, cmds []string) {
	t.Helper()
	script := strings.Join(cmds, "\n") + "\n"
	cmd := exec.Command(bin, "--project", proj)
	cmd.Stdin = strings.NewReader(script)
	_ = cmd.Run() // Core 在 stdin EOF 时正常退出，退出码不总是 0
}

func writeStage1Fixtures(t *testing.T, proj string) {
	t.Helper()
	dir := filepath.Join(proj, "context")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"01_pitch.md":         "# 简介\n\n" + strings.Repeat("这是项目简介。", 40),
		"01_competitors.md":   "# 竞品\n\n" + strings.Repeat("竞品分析内容。", 60),
		"01_scope.md":         "# 范围\n\n- A\n- B\n- C\n",
		"01_type_decision.md": "# 类型决策\n\n" + strings.Repeat("选择横版动作。", 20),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// setupSignedStage 建项目并把阶段 1 推到签署，返回项目根。
func setupSignedStage(t *testing.T) string {
	t.Helper()
	bin := coreBin(t)
	proj := t.TempDir()
	writeStage1Fixtures(t, proj)

	cmds := []string{
		`{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}`,
		`{"jsonrpc":"2.0","id":2,"method":"core/command","params":{"type":"project/init","name":"schema"}}`,
		`{"jsonrpc":"2.0","id":10,"method":"core/command","params":{"type":"stage/apply","stageId":1,"event":"START","requestId":"s1"}}`,
		`{"jsonrpc":"2.0","id":11,"method":"core/command","params":{"type":"stage/apply","stageId":1,"event":"AGENT_END","stopReason":"end_turn","requestId":"s2"}}`,
		// 门禁走真实求值（落盘报告），避免自报事实；gatable → reviewing 自动推进。
		`{"jsonrpc":"2.0","id":12,"method":"core/command","params":{"type":"gate/run","stageId":1,"requestId":"s3"}}`,
		// 审查走 review/submit（真实落盘报告并驱动 REVIEW_END）。
		`{"jsonrpc":"2.0","id":13,"method":"core/command","params":{"type":"review/submit","stageId":1,"report":{"schemaVersion":1,"stage":1,"round":1,"dimensions":{"完整性":{"score":3},"一致性":{"score":3},"可执行性":{"score":3}},"issues":[],"summary":"schema 校验"},"requestId":"s4"}}`,
		`{"jsonrpc":"2.0","id":14,"method":"core/command","params":{"type":"stage/apply","stageId":1,"event":"SIGN","hasSignPermission":true,"warningsAcknowledged":true,"requestId":"s5"}}`,
		`{"jsonrpc":"2.0","id":99,"method":"core/command","params":{"type":"gate/run","stageId":1,"requestId":"g1"}}`,
	}
	runCore(t, bin, proj, cmds)
	return proj
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s: %v", path, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("解析 %s: %v", path, err)
	}
	return m
}

func hasKeys(t *testing.T, label string, got map[string]any, want []string) {
	t.Helper()
	for _, k := range want {
		if _, ok := got[k]; !ok {
			t.Errorf("%s 缺字段 %q（docs/06 §3 要求）", label, k)
		}
	}
}

// TestStageDocSchema 校验 stages/<n>.json 与 docs/06 §3.2 一致。
func TestStageDocSchema(t *testing.T) {
	proj := setupSignedStage(t)
	doc := readJSON(t, filepath.Join(proj, "gameflow", "stages", "01.json"))

	required := []string{
		"schemaVersion", "id", "name", "revision", "status",
		"flags", "rounds", "sessions", "usage", "updatedAt",
	}
	hasKeys(t, "阶段文档", doc, required)

	// 已签署的阶段必须有 currentGate / currentReview / signoff
	for _, k := range []string{"currentGate", "currentReview", "signoff"} {
		if doc[k] == nil {
			t.Errorf("已签署阶段应有 %s", k)
		}
	}

	// flags 的三个标志位
	if flags, ok := doc["flags"].(map[string]any); ok {
		hasKeys(t, "flags", flags, []string{"stale", "paused", "needsHuman"})
	}
	// rounds 的两位计数
	if rounds, ok := doc["rounds"].(map[string]any); ok {
		hasKeys(t, "rounds", rounds, []string{"production", "review"})
	}
	// usage 四个字段
	if usage, ok := doc["usage"].(map[string]any); ok {
		hasKeys(t, "usage", usage, []string{"inputTokens", "outputTokens", "runMs"})
	}
	// signoff 必须绑定 gateRevision + baselineHash（缺失就无法做影响分析）
	if so, ok := doc["signoff"].(map[string]any); ok {
		hasKeys(t, "signoff", so, []string{"gateRevision", "baselineHash"})
		if bh, _ := so["baselineHash"].(string); !strings.HasPrefix(bh, "sha256:") {
			t.Errorf("baselineHash 应以 sha256: 开头，实际 %q", bh)
		}
	}
	// currentGate.path 是相对 gameflow/ 的路径（第 42 轮修正）
	if cg, ok := doc["currentGate"].(map[string]any); ok {
		if p, _ := cg["path"].(string); strings.HasPrefix(p, "gameflow/") {
			t.Errorf("currentGate.path 应相对 gameflow/，实际 %q", p)
		}
	}
}

// TestGateReportSchema 校验 gates/<stage>/<rev>.json 与 docs/06 §3.3 一致。
func TestGateReportSchema(t *testing.T) {
	proj := setupSignedStage(t)
	path := filepath.Join(proj, "gameflow", "gates", "1", "1.json")
	doc := readJSON(t, path)

	hasKeys(t, "门禁报告", doc, []string{
		"schemaVersion", "stage", "gateRevision", "evaluatedAt",
		"layers", "overall", "blocking", "warnings",
	})

	// 逐层结果必须存在（L0-L3 或至少实际求值的层）
	layers, ok := doc["layers"].(map[string]any)
	if !ok || len(layers) == 0 {
		t.Fatal("门禁报告应有 layers")
	}
	// 每条检查要有 id/status 这类可判定字段
	for name, l := range layers {
		lm, ok := l.(map[string]any)
		if !ok {
			t.Errorf("层 %s 不是对象", name)
			continue
		}
		hasKeys(t, "层 "+name, lm, []string{"status"})
	}
}

// TestSignoffLedgerSchema 校验 signoffs/<stage>.jsonl 与 docs/06 §3.5 一致。
func TestSignoffLedgerSchema(t *testing.T) {
	proj := setupSignedStage(t)
	path := filepath.Join(proj, "gameflow", "signoffs", "1.jsonl")

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("签署账本不存在: %v", err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	count := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		count++
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("第 %d 行不是合法 JSON: %v", count, err)
		}
		// 每条记录必有的字段
		hasKeys(t, "签署记录", rec, []string{"type", "at"})

		switch rec["type"] {
		case "signed":
			hasKeys(t, "signed 记录", rec, []string{"by", "gateRevision", "baselineHash"})
			if bh, _ := rec["baselineHash"].(string); !strings.HasPrefix(bh, "sha256:") {
				t.Errorf("signed.baselineHash 应以 sha256: 开头")
			}
		case "revoked":
			// reason 只允许两个值
			reason, _ := rec["reason"].(string)
			if reason != "upstream_changed" && reason != "integrity_check_failed" {
				t.Errorf("revoked.reason = %q，只允许 upstream_changed / integrity_check_failed", reason)
			}
			if reason == "upstream_changed" {
				if _, ok := rec["upstream"]; !ok {
					t.Error("upstream_changed 必须带 upstream 字段")
				}
			}
			if reason == "integrity_check_failed" {
				if _, ok := rec["detail"]; !ok {
					t.Error("integrity_check_failed 必须带 detail 字段")
				}
			}
		case "reopened":
			hasKeys(t, "reopened 记录", rec, []string{"by"})
		case "reconfirmed":
			hasKeys(t, "reconfirmed 记录", rec, []string{"by", "gateRevision"})
		default:
			t.Errorf("未知的签署记录类型: %v", rec["type"])
		}
	}
	if count == 0 {
		t.Fatal("签署账本为空（阶段 1 已签署，应有记录）")
	}
}

// TestBaselineManifestSchema 校验 baseline/<stage>/<hash>/manifest.json。
func TestBaselineManifestSchema(t *testing.T) {
	proj := setupSignedStage(t)
	baseDir := filepath.Join(proj, "gameflow", "baseline", "1")
	entries, err := os.ReadDir(baseDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("基线目录为空: %v", err)
	}
	var manifestPath string
	for _, e := range entries {
		if e.IsDir() {
			manifestPath = filepath.Join(baseDir, e.Name(), "manifest.json")
			break
		}
	}
	if manifestPath == "" {
		t.Fatal("找不到 manifest.json")
	}
	doc := readJSON(t, manifestPath)
	hasKeys(t, "baseline manifest", doc, []string{
		"schemaVersion", "stage", "contentHash", "signedAt", "gateRevision", "files",
	})
	// contentHash 是内容寻址的锚点，必须非空
	if ch, _ := doc["contentHash"].(string); ch == "" {
		t.Error("contentHash 不能为空（影响分析依赖它）")
	}
}
