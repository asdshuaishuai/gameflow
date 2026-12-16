package mcpserver_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gameflow/internal/projectstore"
	"gameflow/internal/workflow"
)

// TestMCPStdioEndToEnd 真正起一个 gameflow-tools 进程，按 MCP 协议握手、列工具、调用工具。
//
// 这是"agent 侧能真的用上工具"的证据：不是直接调 Go 方法，而是走 stdio JSON-RPC。
func TestMCPStdioEndToEnd(t *testing.T) {
	bin := buildTools(t)

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "context"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 写一份能让阶段 1 门禁通过的产出
	for name, content := range map[string]string{
		"01_pitch.md":       strings.Repeat("想法", 150),
		"01_competitors.md": strings.Repeat("竞品", 200),
		"01_scope.md":       "范围\n",
	} {
		if err := os.WriteFile(filepath.Join(root, "context", name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.Save(context.Background(), store, workflow.NewStage(1, "立项"), "c1", nil); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{
		Command: exec.Command(bin, "--project", root),
	}, nil)
	if err != nil {
		t.Fatalf("连接 MCP 服务器: %v", err)
	}
	defer session.Close()

	// 1) tools/list 应包含五个 M1 工具
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
	}
	for _, want := range []string{
		"gameflow_project_status", "gameflow_stage_get", "gameflow_gate_run",
		"gameflow_artifact_read", "gameflow_review_submit",
	} {
		if !names[want] {
			t.Errorf("缺少工具 %s（实际：%v）", want, names)
		}
	}

	// 2) 调 gameflow_stage_get
	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "gameflow_stage_get",
		Arguments: map[string]any{"stage": 1},
	})
	if err != nil {
		t.Fatalf("stage_get: %v", err)
	}
	if res.IsError {
		t.Fatalf("stage_get 返回错误: %+v", res.Content)
	}
	body := contentText(t, res)
	if !strings.Contains(body, "s1.pitch.length") {
		t.Errorf("stage_get 结果应包含检查项清单: %s", body)
	}

	// 3) 调 gameflow_gate_run，应通过并落盘
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "gameflow_gate_run",
		Arguments: map[string]any{"stage": 1, "requestId": "e2e-gate-1"},
	})
	if err != nil {
		t.Fatalf("gate_run: %v", err)
	}
	if res.IsError {
		t.Fatalf("gate_run 返回错误: %+v", res.Content)
	}
	body = contentText(t, res)
	if !strings.Contains(body, `"overall":"pass"`) && !strings.Contains(body, `"overall": "pass"`) {
		t.Errorf("gate_run 应返回 pass: %s", body)
	}
	if _, err := os.Stat(filepath.Join(root, "gameflow", "gates", "1", "1.json")); err != nil {
		t.Fatalf("门禁报告未落盘: %v", err)
	}

	// 4) 调 gameflow_artifact_read（不传 path → 列产出）
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "gameflow_artifact_read",
		Arguments: map[string]any{"stage": 1},
	})
	if err != nil {
		t.Fatalf("artifact_read: %v", err)
	}
	body = contentText(t, res)
	if !strings.Contains(body, "01_pitch.md") {
		t.Errorf("artifact_read 应列出产出文件: %s", body)
	}

	// 5) 非法参数应被 schema 校验拒绝（不是 panic）
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "gameflow_stage_get",
		Arguments: map[string]any{"stage": "not-a-number"},
	})
	if err == nil && !res.IsError {
		t.Errorf("非法参数应失败: %+v", res)
	}
}

func buildTools(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "gameflow-tools")
	wd, _ := os.Getwd()
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/gameflow-tools")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("构建 gameflow-tools: %v\n%s", err, out)
	}
	return bin
}

func contentText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	if sb.Len() == 0 {
		b, _ := json.Marshal(res)
		return string(b)
	}
	return sb.String()
}
