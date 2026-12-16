package mcpserver

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gameflow/internal/gate"
	"gameflow/internal/projectstore"
	"gameflow/internal/signoff"
	"gameflow/internal/vision"
	"gameflow/internal/workflow"
)

func setup(t *testing.T) (*Tools, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "context"), 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := projectstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return &Tools{Root: store.Root(), Store: store, Registry: gate.DefaultRegistry()}, store.Root()
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// driveToReviewing 把阶段 1 推到 reviewing。
func driveToReviewing(t *testing.T, tl *Tools) {
	t.Helper()
	ctx := context.Background()
	if _, err := workflow.Save(ctx, tl.Store, workflow.NewStage(1, "立项"), "c1", nil); err != nil {
		t.Fatal(err)
	}
	steps := []workflow.Event{workflow.EvStart, workflow.EvAgentEnd, workflow.EvEvaluate}
	in := workflow.Input{
		StopReason: "end_turn",
		Gate:       &workflow.GateFacts{Overall: "pass", Revision: 1},
	}
	for i, ev := range steps {
		if _, _, err := workflow.ApplyAndSave(ctx, tl.Store, 1, ev, in, projectstore.RequestID("r"+string(rune('1'+i)))); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStageGet(t *testing.T) {
	tl, root := setup(t)
	writeFile(t, root, "context/01_pitch.md", strings.Repeat("想法", 150))
	ctx := context.Background()
	if _, err := workflow.Save(ctx, tl.Store, workflow.NewStage(1, "立项"), "c1", nil); err != nil {
		t.Fatal(err)
	}

	out, err := tl.StageGet(ctx, 1)
	if err != nil {
		t.Fatalf("stage_get: %v", err)
	}
	if out.Stage == nil || out.Stage.ID != 1 {
		t.Fatalf("阶段信息缺失: %+v", out)
	}
	if len(out.Checks) == 0 {
		t.Fatal("应返回该阶段的检查要求")
	}
	if out.OutputGlob != "context/01_*" {
		t.Errorf("OutputGlob = %q", out.OutputGlob)
	}
	// 阶段 1 无上游
	if len(out.Upstream) != 0 {
		t.Errorf("阶段 1 不应有上游: %+v", out.Upstream)
	}

	// 未知阶段应报错
	if _, err := tl.StageGet(ctx, 99); err == nil {
		t.Fatal("非法 stage 应报错")
	}
}

func TestGateRunWritesReport(t *testing.T) {
	tl, root := setup(t)
	writeFile(t, root, "context/01_pitch.md", strings.Repeat("想法", 150))
	writeFile(t, root, "context/01_competitors.md", strings.Repeat("竞品", 200))
	writeFile(t, root, "context/01_scope.md", "范围\n")
	ctx := context.Background()

	out, err := tl.GateRun(ctx, 1, "g1")
	if err != nil {
		t.Fatalf("gate_run: %v", err)
	}
	if out.Overall != gate.OverallPass {
		t.Fatalf("overall = %s, blocking=%v", out.Overall, out.Blocking)
	}
	if out.GateRevision != 1 {
		t.Errorf("gateRevision = %d", out.GateRevision)
	}
	if _, err := os.Stat(filepath.Join(root, "gameflow", "gates", "1", "1.json")); err != nil {
		t.Fatalf("门禁报告未落盘: %v", err)
	}
	// 再跑一次：修订号递增
	out2, err := tl.GateRun(ctx, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if out2.GateRevision != 2 {
		t.Errorf("第二次 gateRevision = %d, want 2", out2.GateRevision)
	}
}

func TestArtifactRead(t *testing.T) {
	tl, root := setup(t)
	writeFile(t, root, "context/01_pitch.md", "这是 pitch 内容")
	writeFile(t, root, "context/01_scope.md", "范围")
	ctx := context.Background()

	out, err := tl.ArtifactRead(ctx, 1, "")
	if err != nil {
		t.Fatalf("artifact_read: %v", err)
	}
	if len(out.Files) != 2 {
		t.Fatalf("应列出 2 个产出: %+v", out.Files)
	}
	if !strings.Contains(out.Files[0].Preview, "pitch") && !strings.Contains(out.Files[1].Preview, "pitch") {
		t.Errorf("预览应包含内容: %+v", out.Files)
	}

	// 指定路径
	one, err := tl.ArtifactRead(ctx, 1, "context/01_scope.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(one.Files) != 1 || one.Files[0].Path != "context/01_scope.md" {
		t.Fatalf("指定路径读取错误: %+v", one.Files)
	}

	// 路径逃逸必须被拒
	if _, err := tl.ArtifactRead(ctx, 1, "../../etc/passwd"); err == nil {
		t.Fatal("越界路径应被拒绝")
	}
	if _, err := tl.ArtifactRead(ctx, 1, "/etc/passwd"); err == nil {
		t.Fatal("绝对路径应被拒绝")
	}
}

func TestReviewSubmitDrivesTransition(t *testing.T) {
	tl, root := setup(t)
	_ = root
	driveToReviewing(t, tl)
	ctx := context.Background()

	out, err := tl.ReviewSubmit(ctx, reviewSubmitIn{
		Stage:      1,
		Dimensions: map[string]scoreIn{"完整性": {Score: 3}, "一致性": {Score: 3}},
		Summary:    "通过",
	})
	if err != nil {
		t.Fatalf("review_submit: %v", err)
	}
	if out.Verdict != "pass" {
		t.Fatalf("verdict = %s", out.Verdict)
	}
	if out.Transition != "T9" || out.StageState != "signable" {
		t.Fatalf("应驱动 T9 → signable: %+v", out)
	}
	if _, err := os.Stat(filepath.Join(root, "gameflow", "reviews", "1", "r1.json")); err != nil {
		t.Fatalf("审查报告未落盘: %v", err)
	}
}

// TestReviewSubmitRejectsWhenNotReviewing 验证工具不会在错误状态推进状态机。
func TestReviewSubmitRejectsWhenNotReviewing(t *testing.T) {
	tl, _ := setup(t)
	ctx := context.Background()
	if _, err := workflow.Save(ctx, tl.Store, workflow.NewStage(1, "立项"), "c1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := tl.ReviewSubmit(ctx, reviewSubmitIn{
		Stage:      1,
		Dimensions: map[string]scoreIn{"完整性": {Score: 3}},
	}); err == nil {
		t.Fatal("idle 阶段提交审查应被拒绝")
	}
}

func TestProjectStatus(t *testing.T) {
	tl, _ := setup(t)
	ctx := context.Background()
	if _, err := workflow.Save(ctx, tl.Store, workflow.NewStage(1, "立项"), "c1", nil); err != nil {
		t.Fatal(err)
	}
	out, err := tl.ProjectStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Stages) != 10 {
		t.Fatalf("应返回 10 个阶段: %d", len(out.Stages))
	}
	if out.Stages[0].Status != "idle" {
		t.Errorf("阶段 1 状态 = %s", out.Stages[0].Status)
	}
	if !out.Stages[1].Missing {
		t.Errorf("阶段 2 应标记为 missing")
	}
}

// TestSignoffRequestOnlyWhenSignable 验证：只有 signable 才能请求签署，
// 且请求**不推进状态机**（签署是人的动作）。
func TestSignoffRequestOnlyWhenSignable(t *testing.T) {
	tl, root := setup(t)
	ctx := context.Background()

	// 先造一个 reviewing 阶段（不能请求签署）
	driveToReviewing(t, tl)
	if _, err := tl.SignoffRequest(ctx, signoffRequestIn{Stage: 1}); err == nil {
		t.Fatal("reviewing 阶段请求签署应被拒绝")
	}

	// 提交 pass 审查 → signable
	if _, err := tl.ReviewSubmit(ctx, reviewSubmitIn{
		Stage: 1, Dimensions: map[string]scoreIn{"完整性": {Score: 3}, "一致性": {Score: 3}}, Summary: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	st, _ := workflow.Load(tl.Store, 1)
	if st.Status != workflow.StatusSignable {
		t.Fatalf("前置状态 = %s", st.Status)
	}

	out, err := tl.SignoffRequest(ctx, signoffRequestIn{Stage: 1, Summary: "产出已就绪"})
	if err != nil {
		t.Fatalf("signable 阶段应允许请求: %v", err)
	}
	if !out.Ready || out.StageState != "signable" {
		t.Fatalf("返回不对: %+v", out)
	}
	if out.Path == "" {
		t.Error("应返回请求日志路径")
	}

	// 关键：状态没被推进（仍是 signable，不是 signed）
	after, _ := workflow.Load(tl.Store, 1)
	if after.Status != workflow.StatusSignable {
		t.Fatalf("请求签署不应改变状态: %s", after.Status)
	}
	if after.Signoff != nil {
		t.Error("请求签署绝不能产生签署记录")
	}

	// 请求落盘
	reqs, err := signoff.ReadRequests(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 || reqs[0].Summary != "产出已就绪" {
		t.Fatalf("请求记录不对: %+v", reqs)
	}
}

// TestVisionSheetAndSubmit 验证 L2 视觉验收的两步：
// 生成拼图 → 提交评分卡（verdict 由引擎计算、落盘）。
func TestVisionSheetAndSubmit(t *testing.T) {
	tl, root := setup(t)
	ctx := context.Background()

	// 造三张 PNG（用 vision 包生成纯色图）
	dir := filepath.Join(root, "context", "08_sprites")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		writePNG(t, filepath.Join(dir, fmt.Sprintf("f%d.png", i)))
	}

	// 1) 拼图
	sheet, err := tl.VisionSheet(ctx, visionSheetIn{
		Stage: 8, Pattern: "context/08_sprites/*.png", Name: "frames", Cols: 3,
	})
	if err != nil {
		t.Fatalf("vision_sheet: %v", err)
	}
	if sheet.Cells != 3 {
		t.Fatalf("拼图格数 = %d", sheet.Cells)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(sheet.Path))); err != nil {
		t.Fatalf("拼图未落盘: %v", err)
	}

	// 2) 提交评分卡（全 3 分 → pass）
	out, err := tl.VisionSubmit(ctx, visionSubmitIn{
		Stage: 8, CheckID: "s8.frame.continuity", Subject: "walk",
		Sheet:      sheet.Path,
		Dimensions: map[string]int{"帧连续性": 3, "无滑步": 3},
	})
	if err != nil {
		t.Fatalf("vision_submit: %v", err)
	}
	if out.Verdict != "pass" {
		t.Fatalf("verdict = %s", out.Verdict)
	}
	if _, err := os.Stat(filepath.Join(root, "gameflow", "evidence", "stage-8", "L2", "s8.frame.continuity.json")); err != nil {
		t.Fatalf("评分卡未落盘: %v", err)
	}

	// 3) 带 P0 异常 → fail + 警告列表
	out2, err := tl.VisionSubmit(ctx, visionSubmitIn{
		Stage: 8, CheckID: "s8.loop", Dimensions: map[string]int{"帧连续性": 3},
		Anomalies: []visionAnomalyIn{
			{Region: "f2", Description: "背景未抠干净", Severity: "P0"},
			{Region: "f3", Description: "轻微色差", Severity: "P1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out2.Verdict != "fail" {
		t.Fatalf("P0 应 fail: %s", out2.Verdict)
	}
	if len(out2.Warnings) != 1 {
		t.Fatalf("非 P0 异常应进警告: %v", out2.Warnings)
	}
}

// writePNG 写一张最小 PNG 到指定路径。
func writePNG(t *testing.T, path string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 8), G: uint8(y * 8), B: 0x40, A: 0xff})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestCanvasTools 验证画布三个工具：读取、upsert、校验。
func TestCanvasTools(t *testing.T) {
	tl, root := setup(t)
	ctx := context.Background()

	// 建一个空画板（语义文件）
	if err := os.MkdirAll(filepath.Join(root, "canvas", "boards"), 0o755); err != nil {
		t.Fatal(err)
	}
	emptyBoard := `{"schemaVersion":1,"revision":1,"id":"b_concept","title":"概念板","nodes":[],"edges":[]}`
	if err := os.WriteFile(filepath.Join(root, "canvas", "boards", "b_concept.json"), []byte(emptyBoard), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1) 读画板
	got, err := tl.CanvasGet(ctx, canvasGetIn{BoardID: "b_concept"})
	if err != nil {
		t.Fatalf("canvas_get: %v", err)
	}
	if got.Board.Title != "概念板" {
		t.Fatalf("标题不对: %+v", got.Board)
	}

	// 2) upsert 节点
	const nodeID = "01HZ3K8N9VXQ2R7M4T6B8C0D2E"
	out, err := tl.CanvasUpsertNode(ctx, canvasUpsertIn{
		BoardID: "b_concept",
		Node: canvasNodeIn{
			ID: nodeID, Type: "image", Title: "C002 定妆照",
			Ref: "context/07_素材/C002.png", Tags: []string{"concept"},
		},
	})
	if err != nil {
		t.Fatalf("canvas_upsert_node: %v", err)
	}
	if out.Action != "created" || out.Revision < 2 {
		t.Fatalf("upsert 结果不对: %+v", out)
	}

	// 再 upsert 同 id → updated，不新增
	out2, err := tl.CanvasUpsertNode(ctx, canvasUpsertIn{
		BoardID: "b_concept",
		Node:    canvasNodeIn{ID: nodeID, Type: "image", Title: "改过的标题", Ref: "context/07_素材/C002.png"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out2.Action != "updated" {
		t.Fatalf("同 id 应为 updated: %+v", out2)
	}

	got2, _ := tl.CanvasGet(ctx, canvasGetIn{BoardID: "b_concept"})
	if len(got2.Board.Nodes) != 1 {
		t.Fatalf("节点数应为 1（upsert 不重复）: %d", len(got2.Board.Nodes))
	}
	if got2.Board.Nodes[0].Title != "改过的标题" {
		t.Errorf("标题未更新: %+v", got2.Board.Nodes[0])
	}
	// ref 文件不存在 → missingRefs 报告
	if len(got2.Missing) == 0 {
		t.Error("应报告缺失的 ref 文件")
	}

	// 3) 校验：非 ULID 应被拒
	if _, err := tl.CanvasUpsertNode(ctx, canvasUpsertIn{
		BoardID: "b_concept",
		Node:    canvasNodeIn{ID: "bad-id", Type: "note", Text: "x"},
	}); err == nil {
		t.Fatal("非 ULID id 应被拒绝")
	}

	// 4) canvas_check
	chk, err := tl.CanvasCheck(ctx, canvasCheckIn{BoardID: "b_concept"})
	if err != nil {
		t.Fatalf("canvas_check: %v", err)
	}
	if chk.OK {
		t.Errorf("有缺失 ref 时 ok 应为 false: %+v", chk)
	}
}

// TestVisionRenderSVGTool 验证 agent 能通过 MCP 把 SVG 渲染成 PNG 证据。
//
// 这补齐了一个真实缺口：L2 检查要 PNG，但 agent 环境常常没有绘图库；
// SVG 是纯文本，agent 能写，Core 用 Go 标准库栅格化。
func TestVisionRenderSVGTool(t *testing.T) {
	tl, root := setup(t)
	ctx := context.Background()

	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="320" height="200">
	  <rect x="20" y="20" width="120" height="60" fill="#4a90d9"/>
	  <rect x="180" y="20" width="120" height="60" fill="#d94a4a"/>
	  <line x1="140" y1="50" x2="180" y2="50" stroke="black" stroke-width="3"/>
	  <text x="80" y="120" font-size="14" text-anchor="middle">关卡一</text>
	  <text x="240" y="120" font-size="14" text-anchor="middle">关卡二</text>
	</svg>`

	out, err := tl.VisionRenderSVG(ctx, renderSVGIn{
		Stage: 5, Name: "05_流程图", SVG: svg,
	})
	if err != nil {
		t.Fatalf("render_svg: %v", err)
	}
	if out.Path != "context/05_流程图.png" {
		t.Errorf("路径 = %q", out.Path)
	}
	if out.Width != 320 || out.Height != 200 {
		t.Errorf("尺寸 = %dx%d", out.Width, out.Height)
	}

	// 文件真的落盘且可解码
	full := filepath.Join(root, filepath.FromSlash(out.Path))
	img, err := vision.LoadImage(full)
	if err != nil {
		t.Fatalf("PNG 无法读取: %v", err)
	}
	if img.Bounds().Dx() != 320 {
		t.Errorf("实际宽度 = %d", img.Bounds().Dx())
	}

	// 蓝色矩形区域应真是蓝的
	r, g, b, _ := img.At(40, 40).RGBA()
	if b>>8 < 150 || r>>8 > 150 {
		t.Errorf("蓝色矩形颜色 = (%d,%d,%d)", r>>8, g>>8, b>>8)
	}

	// 用这张 PNG 做 L2 检查的证据：gate 应该能看到它存在
	if _, err := os.Stat(full); err != nil {
		t.Errorf("证据文件不存在: %v", err)
	}
}

// TestVisionRenderSVGReportsUnsupported 验证不支持的图元被明确报告（不静默画空图）。
func TestVisionRenderSVGReportsUnsupported(t *testing.T) {
	tl, _ := setup(t)
	out, err := tl.VisionRenderSVG(context.Background(), renderSVGIn{
		Stage: 5, Name: "partial",
		SVG: `<svg width="100" height="100"><path d="M0 0 L10 10"/></svg>`,
	})
	if err != nil {
		t.Fatalf("应渲染成功（部分图元跳过）: %v", err)
	}
	if len(out.Warnings) == 0 {
		t.Fatal("应报告被跳过的图元")
	}
	joined := strings.Join(out.Warnings, " ")
	if !strings.Contains(joined, "path") {
		t.Errorf("应指出 path 被跳过: %v", out.Warnings)
	}
}

// TestGateRunIncludesL2LikeOrchestrator 是重要回归守卫：
// MCP 侧的 gate_run 必须与编排器**同一套 L2 规则**。
//
// 实测发现的缺陷：MCP 侧写死 `HasL2:false`，导致 agent 自检看到 "pass"
// 而编排器判 "error"（缺视觉评分卡）。agent 会误以为可以收工，实际门禁过不去。
// 这种"两边结论不一致"最难排查——因为 agent 只是如实转述它看到的。
func TestGateRunIncludesL2LikeOrchestrator(t *testing.T) {
	tl, root := setup(t)
	ctx := context.Background()

	// 项目配置默认启用视觉验收；阶段 8 有 L2 检查项
	// 先写齐阶段 8 的 L0/L1 产出（否则 L0 短路看不到 L2）
	for rel, content := range map[string]string{
		"context/08_sprites/f1.png":      "x",
		"context/08_动画配置表.json":          `{"clips":[]}`,
		"context/08_reports/report.json": `{"worst_bg_purity":0.95,"loop_diff":0.05,"baseline_drift_px":1}`,
	} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 缺视觉评分卡 → L2 必须是 error，overall 不能是 pass
	out, err := tl.GateRun(ctx, 8, "mcp-l2-probe-1")
	if err != nil {
		t.Fatalf("GateRun: %v", err)
	}
	l2, ok := out.Layers["L2"]
	if !ok {
		t.Fatal("MCP gate_run 结果缺 L2 层（应与编排器一致地求值 L2）")
	}
	if l2.Status == "not_applicable" {
		t.Error("项目启用了视觉验收，L2 不应是 not_applicable")
	}
	if out.Overall == "pass" {
		t.Error("缺视觉评分卡时 overall 不能是 pass（agent 会误判可收工）")
	}

	// 落一张 pass 评分卡后，两边都应给出 L2 pass
	cardDir := filepath.Join(root, "gameflow", "evidence", "stage-8", "L2")
	if err := os.MkdirAll(cardDir, 0o755); err != nil {
		t.Fatal(err)
	}
	card := `{"schemaVersion":1,"stage":8,"checkId":"s8.frame.continuity",
	  "dimensions":{"帧连续性":3,"无滑步":3},"verdict":"pass","submittedBy":"test"}`
	if err := os.WriteFile(filepath.Join(cardDir, "s8.frame.continuity.json"), []byte(card), 0o644); err != nil {
		t.Fatal(err)
	}
	out2, err := tl.GateRun(ctx, 8, "mcp-l2-probe-2")
	if err != nil {
		t.Fatal(err)
	}
	if l2b, ok := out2.Layers["L2"]; !ok || l2b.Status != "pass" {
		t.Errorf("有 pass 评分卡时 L2 应为 pass，实际 %+v", l2b)
	}
}

// TestStageGetGuidance 验证机器可读的"下一步指引"随状态正确变化。
//
// 动机：agent 读到 stage_get 后不该自己推理"现在该做什么"。guidance 把
// "环节 → 动作"显式给出，agent 只做一件事：按 action 执行。映射错了会
// 让 agent 白跑一轮（实测：阶段已 signable，agent 还在改文件）。
func TestStageGetGuidance(t *testing.T) {
	tl, _ := setup(t)
	ctx := context.Background()

	// 阶段 2 依赖阶段 1；1 未签署时 guidance 应 blocked 且带 outputs。
	save := func(id int, status workflow.Status) {
		st := workflow.NewStage(id, "s")
		st.Status = status
		if _, err := workflow.Save(ctx, tl.Store, st, requestIDOr(""), nil); err != nil {
			t.Fatal(err)
		}
	}
	save(1, workflow.StatusIdle)
	save(2, workflow.StatusIdle)

	out, err := tl.StageGet(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if out.Guidance.Phase != "blocked" || !out.Guidance.Blocked {
		t.Errorf("上游未签署应 blocked，实际 %+v", out.Guidance)
	}
	if len(out.Guidance.Outputs) == 0 {
		t.Error("guidance 应带该阶段的产出路径")
	}

	// 阶段 1 已签署；阶段 2 idle → produce，动作为 gate_run。
	save(1, workflow.StatusSigned)
	out, _ = tl.StageGet(ctx, 2)
	if out.Guidance.Phase != "produce" || out.Guidance.Action != "gate_run" {
		t.Errorf("依赖就绪的 idle 阶段应为 produce/gate_run，实际 %+v", out.Guidance)
	}

	// 各状态的 action 映射（阶段 1 无依赖，直接改状态验证）。
	cases := []struct {
		status workflow.Status
		phase  string
		action string
	}{
		{workflow.StatusRunning, "wait", "none"},
		{workflow.StatusGatable, "selfcheck", "gate_run"},
		{workflow.StatusReviewing, "wait_review", "none"},
		{workflow.StatusSignable, "sign_wait", "signoff_request"},
		{workflow.StatusSigned, "done", "none"},
	}
	for _, c := range cases {
		save(1, c.status)
		out, _ := tl.StageGet(ctx, 1)
		if out.Guidance.Phase != c.phase || out.Guidance.Action != c.action {
			t.Errorf("状态 %s → 期望 %s/%s，实际 %s/%s",
				c.status, c.phase, c.action, out.Guidance.Phase, out.Guidance.Action)
		}
	}
}
