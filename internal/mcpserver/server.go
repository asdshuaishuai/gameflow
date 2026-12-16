// Package mcpserver 实现 gameflow-tools MCP 服务器（docs/02 §3.5）。
//
// agent 通过 MCP 工具**读取**编排状态并**请求**动作，而不是直接改状态文件：
//   - gameflow_project_status 整个项目一眼看全（只读）
//   - gameflow_stage_get     读阶段定义、状态、门禁要求、上游摘要（只读）
//   - gameflow_gate_run      跑一次门禁求值并落报告（不推进状态）
//   - gameflow_artifact_read 读上游产出摘要（省 token，只读）
//   - gameflow_review_submit 提交结构化审查报告（写，驱动 REVIEW_END）
//
// 写工具都接受 requestId：同 ID 同输入重放，不同输入返回冲突（由 Project Store 保证）。
//
// 业务逻辑在 Tools 的普通方法里（可直接单测），MCP 只是很薄的一层适配。
package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gameflow/internal/canvas"
	"gameflow/internal/diagnose"
	"gameflow/internal/gate"
	"gameflow/internal/graph"
	"gameflow/internal/project"
	"gameflow/internal/projectstore"
	"gameflow/internal/review"
	"gameflow/internal/signoff"
	"gameflow/internal/vision"
	"gameflow/internal/workflow"
)

// Tools 是工具实现持有的上下文。
type Tools struct {
	Root     string
	Store    *projectstore.Store
	Registry *gate.Registry
}

// NewServer 构造一个注册好全部 M1 工具的 MCP 服务器。
func NewServer(t *Tools) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{
		Name:    "gameflow-tools",
		Version: "0.1.0-m1",
	}, nil)
	t.register(s)
	return s
}

func (t *Tools) register(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "gameflow_project_status",
		Description: "查看整个十阶段项目的状态：每个阶段的状态/标记/门禁结论。只读。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, projectStatusOut, error) {
		out, err := t.ProjectStatus(ctx)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_stage_get",
		Description: "读取某个阶段的定义、当前状态、门禁检查要求与上游阶段摘要。" +
			"开始工作前先调它，按返回的检查项去产出。只读。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in stageGetIn) (*mcp.CallToolResult, stageGetOut, error) {
		out, err := t.StageGet(ctx, in.Stage)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_gate_run",
		Description: "对指定阶段跑一次门禁求值（L0/L1），返回逐项结果与证据。" +
			"产出完成后先自检，有失败项先修。不推进阶段状态。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in gateRunIn) (*mcp.CallToolResult, gateRunOut, error) {
		out, err := t.GateRun(ctx, in.Stage, in.RequestID)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_artifact_read",
		Description: "读取某阶段产出文件的摘要（前 2000 字符 + 大小），比读全文省 token。" +
			"不传 path 时返回该阶段全部产出的清单。只读。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in artifactReadIn) (*mcp.CallToolResult, artifactReadOut, error) {
		out, err := t.ArtifactRead(ctx, in.Stage, in.Path)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_signoff_request",
		Description: "产出者声明本阶段产出已就绪，请求人工签署。只能对已进入 signable 的阶段调用。" +
			"它不会推进状态——签署永远是人的动作（T12），这只是把\"我这边好了\"告诉编排器。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in signoffRequestIn) (*mcp.CallToolResult, signoffRequestOut, error) {
		out, err := t.SignoffRequest(ctx, in)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_session_status",
		Description: "列出各阶段的会话健康状况（是否活着、是否可续接）。" +
			"用于判断 agent 断线后哪些会话需要恢复。只读。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in sessionStatusIn) (*mcp.CallToolResult, sessionStatusOut, error) {
		out, err := t.SessionStatus(ctx)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_stage_diagnose",
		Description: "诊断某个阶段为什么无法推进：一次列出全部阻塞原因（依赖未签署/门禁失败/" +
			"审查未通过/视觉缺卡/环境问题），每条带可执行的下一步建议。只读。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in diagnoseIn) (*mcp.CallToolResult, diagnoseOut, error) {
		out, err := t.StageDiagnose(ctx, in)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_canvas_get",
		Description: "读取画板：语义节点、边、以及每个节点的陈旧标记与缺失引用。" +
			"语义与布局分离，这里只返回语义 + 诊断。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in canvasGetIn) (*mcp.CallToolResult, canvasGetOut, error) {
		out, err := t.CanvasGet(ctx, in)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_canvas_upsert_node",
		Description: "在画板上新增或更新一个节点（按 id upsert）。id 必须是 ULID；" +
			"新增时由调用方生成。删除后的 id 永不复用。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in canvasUpsertIn) (*mcp.CallToolResult, canvasUpsertOut, error) {
		out, err := t.CanvasUpsertNode(ctx, in)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_canvas_check",
		Description: "只读校验画板：schema、边引用、upstream 引用、ref 文件是否存在。" +
			"返回问题清单（空 = 通过）。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in canvasCheckIn) (*mcp.CallToolResult, canvasCheckOut, error) {
		out, err := t.CanvasCheck(ctx, in)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_vision_render_svg",
		Description: "把一段 SVG 文本渲染成 PNG 证据文件（纯 Go 标准库，无需外部图形库）。" +
			"用于产出 L2 视觉验收需要的图（流程图/剪影图/拼图等）。" +
			"支持 rect/circle/ellipse/line/polyline/polygon/text/g；不支持的图元会在 warnings 里报告。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in renderSVGIn) (*mcp.CallToolResult, renderSVGOut, error) {
		out, err := t.VisionRenderSVG(ctx, in)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_vision_sheet",
		Description: "把多张图拼成一张拼图（contact sheet），供视觉评审一次看完。" +
			"纯确定性输出，写在 evidence/stage-<n>/ 下。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in visionSheetIn) (*mcp.CallToolResult, visionSheetOut, error) {
		out, err := t.VisionSheet(ctx, in)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_vision_submit",
		Description: "视觉评审者提交结构化评分卡。verdict 由引擎计算：存在 P0 异常或任一维度 ≤1 即 fail；" +
			"自报不一致会被拒绝。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in visionSubmitIn) (*mcp.CallToolResult, visionSubmitOut, error) {
		out, err := t.VisionSubmit(ctx, in)
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "gameflow_review_submit",
		Description: "审查者提交结构化审查报告。verdict 由引擎根据 issues 与维度分数计算：" +
			"存在 P0 或任一维度 ≤1 即 fail；P1/P2 作为警告进入证据卡。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in reviewSubmitIn) (*mcp.CallToolResult, reviewSubmitOut, error) {
		out, err := t.ReviewSubmit(ctx, in)
		return nil, out, err
	})
}

// —— gameflow_project_status ——

type projectStatusOut struct {
	ProjectRoot string         `json:"projectRoot"`
	Stages      []stageSummary `json:"stages"`
}

type stageSummary struct {
	Stage        int    `json:"stage"`
	Name         string `json:"name,omitempty"`
	Status       string `json:"status,omitempty"`
	Revision     int64  `json:"revision,omitempty"`
	Stale        bool   `json:"stale,omitempty"`
	NeedsHuman   bool   `json:"needsHuman,omitempty"`
	Paused       bool   `json:"paused,omitempty"`
	GateOverall  string `json:"gateOverall,omitempty"`
	GateRevision int64  `json:"gateRevision,omitempty"`
	HaltedReason string `json:"haltedReason,omitempty"`
	Missing      bool   `json:"missing,omitempty"`
}

// ProjectStatus 返回十阶段总览。
func (t *Tools) ProjectStatus(ctx context.Context) (projectStatusOut, error) {
	out := projectStatusOut{ProjectRoot: t.Root}
	for i := 1; i <= 10; i++ {
		st, err := workflow.Load(t.Store, i)
		if err != nil {
			out.Stages = append(out.Stages, stageSummary{Stage: i, Missing: true})
			continue
		}
		out.Stages = append(out.Stages, summaryOf(i, st))
	}
	return out, nil
}

func summaryOf(stage int, st *workflow.Stage) stageSummary {
	s := stageSummary{
		Stage: stage, Name: st.Name, Status: string(st.Status), Revision: st.RevisionValue,
		Stale: st.Flags.Stale, NeedsHuman: st.Flags.NeedsHuman, Paused: st.Flags.Paused,
		HaltedReason: st.HaltedReason,
	}
	if st.CurrentGate != nil {
		s.GateOverall = st.CurrentGate.Overall
		s.GateRevision = st.CurrentGate.Revision
	}
	return s
}

// —— gameflow_stage_get ——

type stageGetIn struct {
	Stage int `json:"stage" jsonschema:"阶段编号（1-10）"`
}

type checkSummary struct {
	ID       string   `json:"id"`
	Layer    int      `json:"layer"`
	Title    string   `json:"title"`
	Severity string   `json:"severity"`
	Kind     string   `json:"kind"`
	Paths    []string `json:"paths,omitempty"`
	Pattern  string   `json:"pattern,omitempty"`
}

type stageGetOut struct {
	Stage      *workflow.Stage `json:"stage"`
	Checks     []checkSummary  `json:"checks"`
	Upstream   []stageSummary  `json:"upstream"`
	OutputGlob string          `json:"outputGlob"`
	Guidance   stageGuidance   `json:"guidance"`
}

// stageGuidance 是给 agent 的**机器可读下一步指引**。
//
// 为什么需要：agent 读到 stage_get 后仍需自行推理"我现在该做什么"——
// 是补产出、自检门禁、等审查，还是已经可以请求签署？推理错了就会白跑
// 一轮（实测：阶段早已 signable，agent 却还在改文件）。
//
// 把"当前环节 → 下一步动作"显式给出，让 agent 只做**一件事**：
// 按 action 执行。判断逻辑在编排器侧集中维护，agent 侧零推理。
type stageGuidance struct {
	// Phase 是当前所处环节：produce | selfcheck | wait_review | sign_wait | done | blocked
	Phase string `json:"phase"`
	// Action 是下一步应调用的工具/动作：gate_run | review_wait | signoff_request | none | diagnose
	Action string `json:"action"`
	// Hint 是一句话说明（人也能读）。
	Hint string `json:"hint"`
	// Outputs 是本阶段应产出的路径（来自 Templates，供 agent 直接照抄）。
	Outputs []string `json:"outputs,omitempty"`
	// Blocked 为真时 agent 不应再尝试产出（如上游未签署）。
	Blocked bool `json:"blocked,omitempty"`
}

// stageOutputs 是各阶段的产出路径清单（与 registry 检查项、AGENTS.md 对齐）。
//
// 单一意图：让 agent **不必猜路径**。猜错的代价是一整轮返工。
var stageOutputs = map[int][]string{
	1:  {"context/01_pitch.md", "context/01_competitors.md", "context/01_scope.md", "context/01_type_decision.md"},
	2:  {"context/02_lore.md", "context/02_术语表.csv", "context/02_势力.csv"},
	3:  {"context/03_GDD.md"},
	4:  {"context/04_属性表.csv", "context/04_实体表.csv", "context/04_公式表.csv", "context/04_成长曲线.csv", "context/04_掉落经济表.csv"},
	5:  {"context/05_关卡设计文档.md", "context/05_难度曲线.csv", "context/05_节奏曲线.csv"},
	6:  {"context/06_角色设计.md", "context/06_怪物设计.md", "context/06_角色表.csv"},
	7:  {"context/07_素材/", "context/07_配方库.json"},
	8:  {"context/08_sprites/", "context/08_动画配置表.json", "context/08_reports/report.json"},
	9:  {"game/package.json", "game/src/"},
	10: {"context/10_验收报告.md"},
}

// guidanceFor 依阶段状态推导"当前环节 + 下一步动作"。
//
// 状态映射（与 docs/03 §2.1 状态机一致）：
//
//	idle/halted → produce（补产出，必要时先 START）
//	running     → wait（agent 回合进行中，不要重复发指令）
//	gatable     → selfcheck（跑门禁自检）
//	reviewing   → wait_review（等审查者提交，不要改产出）
//	signable    → signoff_request（声明就绪，等人签）
//	signed      → done
func guidanceFor(st *workflow.Stage, depsSigned bool) stageGuidance {
	outs := stageOutputs[st.ID]
	base := stageGuidance{Outputs: outs}
	if !depsSigned && st.Status != workflow.StatusSigned {
		base.Phase = "blocked"
		base.Action = "none"
		base.Blocked = true
		base.Hint = "上游阶段尚未签署，不能开始本阶段。先完成依赖阶段。"
		return base
	}
	switch st.Status {
	case workflow.StatusIdle, workflow.StatusHalted:
		base.Phase = "produce"
		base.Action = "gate_run"
		base.Hint = "按 outputs 补齐产出，然后调用 gameflow_gate_run 自检到 pass。"
	case workflow.StatusRunning:
		base.Phase = "wait"
		base.Action = "none"
		base.Hint = "本阶段正在执行中，等这一轮结束（不要重复发起产出）。"
	case workflow.StatusGatable:
		base.Phase = "selfcheck"
		base.Action = "gate_run"
		base.Hint = "调用 gameflow_gate_run 自检门禁；有 blocking 项就先修，通过后编排器会自动进入审查。"
	case workflow.StatusReviewing:
		base.Phase = "wait_review"
		base.Action = "none"
		base.Hint = "审查者正在审核。不要修改产出——改了会让审查依据失效。"
	case workflow.StatusSignable:
		base.Phase = "sign_wait"
		base.Action = "signoff_request"
		base.Hint = "门禁与审查均已通过。调用 gameflow_signoff_request 声明就绪，等人签署（你不能自签）。"
	case workflow.StatusSigned:
		base.Phase = "done"
		base.Action = "none"
		base.Hint = "本阶段已签署。除非上游变更导致 stale，否则无需再动。"
	}
	return base
}

// StageGet 返回阶段定义、检查要求与上游摘要。
func (t *Tools) StageGet(ctx context.Context, stage int) (stageGetOut, error) {
	if stage < 1 || stage > 10 {
		return stageGetOut{}, fmt.Errorf("stage 必须在 1..10")
	}
	st, err := workflow.Load(t.Store, stage)
	if err != nil {
		return stageGetOut{}, fmt.Errorf("阶段 %d 还没有状态文档（编排器尚未创建）", stage)
	}
	out := stageGetOut{
		Stage:      st,
		OutputGlob: fmt.Sprintf("context/%02d_*", stage),
	}
	for _, sp := range t.Registry.For(stage) {
		out.Checks = append(out.Checks, checkSummary{
			ID: sp.ID, Layer: sp.Layer, Title: sp.Title,
			Severity: string(sp.Severity), Kind: string(sp.Kind),
			Paths: sp.Paths, Pattern: sp.Pattern,
		})
	}
	for _, up := range upstreamOf(stage) {
		ust, uerr := workflow.Load(t.Store, up)
		if uerr != nil {
			out.Upstream = append(out.Upstream, stageSummary{Stage: up, Missing: true})
			continue
		}
		out.Upstream = append(out.Upstream, summaryOf(up, ust))
	}

	// 依赖是否全部签署——决定 guidance 是否 blocked。
	depsSigned := true
	for _, up := range upstreamOf(stage) {
		ust, uerr := workflow.Load(t.Store, up)
		if uerr != nil || ust.Status != workflow.StatusSigned {
			depsSigned = false
			break
		}
	}
	out.Guidance = guidanceFor(st, depsSigned)
	return out, nil
}

// upstreamOf 返回阶段的直接上游（与 internal/impact 的阶段图一致）。
func upstreamOf(stage int) []int {
	switch stage {
	case 2:
		return []int{1}
	case 3:
		return []int{2}
	case 4, 6:
		return []int{3}
	case 5:
		return []int{4}
	case 7:
		return []int{6}
	case 8:
		return []int{7}
	case 9:
		return []int{5, 8}
	case 10:
		return []int{9}
	}
	return nil
}

// —— gameflow_gate_run ——

type gateRunIn struct {
	Stage     int    `json:"stage" jsonschema:"要跑门禁的阶段编号（1-10）"`
	RequestID string `json:"requestId,omitempty" jsonschema:"幂等键；重试时复用同一个"`
}

type gateRunOut struct {
	Overall      string                `json:"overall"`
	GateRevision int64                 `json:"gateRevision"`
	Blocking     []string              `json:"blocking"`
	Warnings     []string              `json:"warnings"`
	Layers       map[string]gate.Layer `json:"layers"`
	Path         string                `json:"path"`
}

// GateRun 跑一次门禁求值并落报告（不推进状态）。
func (t *Tools) GateRun(ctx context.Context, stage int, requestID string) (gateRunOut, error) {
	if stage < 1 || stage > 10 {
		return gateRunOut{}, fmt.Errorf("stage 必须在 1..10")
	}
	nextRev, err := gate.NextGateRevision(t.Root, stage)
	if err != nil {
		return gateRunOut{}, err
	}
	// L2（视觉验收）是否进入清单，必须与编排器**同一套规则**：
	// 由项目配置 project.vision.enabled 决定，缺评分卡时记 error。
	//
	// 早期这里写死 HasL2:false，导致 agent 自检看到 "pass"
	// 而编排器判 "error"——agent 会误以为可以收工，实际门禁过不去（实测发现）。
	opts := gate.Options{
		Now: time.Now(),
		StageStatus: func(s int) (string, bool) {
			st, err := workflow.Load(t.Store, s)
			if err != nil {
				return "", false
			}
			return string(st.Status), true
		},
	}
	specs := t.Registry.For(stage)
	if t.visionEnabled() {
		visionReg := t.Registry.WithVision()
		specs = visionReg.For(stage)
		var l2IDs []string
		for _, sp := range specs {
			if sp.Layer == 2 {
				l2IDs = append(l2IDs, sp.ID)
			}
		}
		if len(l2IDs) > 0 {
			opts.Vision = &gate.VisionOptions{
				CheckIDs: l2IDs,
				Cards:    vision.LoadCards(t.Root, stage, l2IDs),
			}
		}
	}
	rep := gate.Evaluate(ctx, t.Root, stage, specs, opts)
	if _, err := gate.Save(ctx, t.Store, &rep, nextRev, requestIDOr(requestID)); err != nil {
		return gateRunOut{}, err
	}
	return gateRunOut{
		Overall:      rep.Overall,
		GateRevision: nextRev,
		Blocking:     rep.Blocking,
		Warnings:     rep.Warnings,
		Layers:       rep.Layers,
		Path:         gate.RelPath(stage, nextRev),
	}, nil
}

// —— gameflow_artifact_read ——

type artifactReadIn struct {
	Stage int    `json:"stage" jsonschema:"产出的阶段编号（1-10）"`
	Path  string `json:"path,omitempty" jsonschema:"可选：相对项目根的文件路径；不传则列出该阶段全部产出"`
}

type artifactFile struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Preview string `json:"preview,omitempty"`
}

type artifactReadOut struct {
	Files []artifactFile `json:"files"`
}

const artifactPreview = 2000

// ArtifactRead 返回产出摘要（不传 path 时列出该阶段全部产出）。
func (t *Tools) ArtifactRead(ctx context.Context, stage int, path string) (artifactReadOut, error) {
	if stage < 1 || stage > 10 {
		return artifactReadOut{}, fmt.Errorf("stage 必须在 1..10")
	}
	var paths []string
	if path != "" {
		safe, err := safeRelPath(path)
		if err != nil {
			return artifactReadOut{}, err
		}
		paths = []string{safe}
	} else {
		matches, err := filepath.Glob(filepath.Join(t.Root, "context", fmt.Sprintf("%02d_*", stage)))
		if err != nil {
			return artifactReadOut{}, err
		}
		sort.Strings(matches)
		for _, m := range matches {
			if info, err := os.Stat(m); err == nil && !info.IsDir() {
				if rel, err := filepath.Rel(t.Root, m); err == nil {
					paths = append(paths, filepath.ToSlash(rel))
				}
			}
		}
	}
	out := artifactReadOut{}
	for _, rel := range paths {
		full := filepath.Join(t.Root, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			continue
		}
		f := artifactFile{Path: rel, Size: info.Size()}
		if b, rerr := os.ReadFile(full); rerr == nil {
			s := string(b)
			if utf8.RuneCountInString(s) > artifactPreview {
				s = string([]rune(s)[:artifactPreview]) + "…"
			}
			f.Preview = s
		}
		out.Files = append(out.Files, f)
	}
	return out, nil
}

// safeRelPath 保证工具只能读项目内的相对路径（docs/06 §5.4）。
func safeRelPath(rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path 必须是相对项目根的路径")
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == ".." {
			return "", fmt.Errorf("path 不能包含 .. 段")
		}
	}
	clean := filepath.ToSlash(filepath.Clean(rel))
	if clean == "." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path 非法: %q", rel)
	}
	return clean, nil
}

// —— gameflow_review_submit ——

type issueIn struct {
	ID         string `json:"id"`
	Severity   string `json:"severity" jsonschema:"P0 | P1 | P2"`
	Title      string `json:"title"`
	Evidence   string `json:"evidence,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
}

type scoreIn struct {
	Score int    `json:"score" jsonschema:"0-3 分"`
	Notes string `json:"notes,omitempty"`
}

type rereviewIn struct {
	FinalVerdict string `json:"finalVerdict" jsonschema:"pass | fail"`
	Notes        string `json:"notes,omitempty"`
}

type reviewSubmitIn struct {
	Stage      int                `json:"stage"`
	Dimensions map[string]scoreIn `json:"dimensions" jsonschema:"维度名 → 0..3 分"`
	Issues     []issueIn          `json:"issues,omitempty"`
	Summary    string             `json:"summary,omitempty"`
	Rereview   *rereviewIn        `json:"rereview,omitempty"`
	RequestID  string             `json:"requestId,omitempty"`
}

type reviewSubmitOut struct {
	Verdict    string           `json:"verdict"`
	Warnings   []string         `json:"warnings"`
	Round      int              `json:"round"`
	Transition string           `json:"transition"`
	StageState string           `json:"stageStatus"`
	Path       string           `json:"path"`
	Result     *workflow.Result `json:"result,omitempty"`
}

// ReviewSubmit 校验并落盘审查报告，然后驱动 REVIEW_END（T9/T10/T11）。
func (t *Tools) ReviewSubmit(ctx context.Context, in reviewSubmitIn) (reviewSubmitOut, error) {
	if in.Stage < 1 || in.Stage > 10 {
		return reviewSubmitOut{}, fmt.Errorf("stage 必须在 1..10")
	}
	st, err := workflow.Load(t.Store, in.Stage)
	if err != nil {
		return reviewSubmitOut{}, fmt.Errorf("阶段不存在: %w", err)
	}
	if st.Status != workflow.StatusReviewing {
		return reviewSubmitOut{}, fmt.Errorf("当前阶段状态是 %s，只有 reviewing 才能提交审查", st.Status)
	}

	round := st.Rounds.Review + 1
	rep := &review.Report{
		SchemaVersionValue: 1,
		Stage:              in.Stage,
		Round:              round,
		Dimensions:         map[string]review.Score{},
		Summary:            in.Summary,
	}
	for name, sc := range in.Dimensions {
		rep.Dimensions[name] = review.Score{Score: sc.Score, Notes: sc.Notes}
	}
	for _, is := range in.Issues {
		rep.Issues = append(rep.Issues, review.Issue{
			ID: is.ID, Severity: is.Severity, Title: is.Title,
			Evidence: is.Evidence, Suggestion: is.Suggestion,
		})
	}
	if in.Rereview != nil {
		rep.Rereview = &review.Rereview{FinalVerdict: in.Rereview.FinalVerdict, Notes: in.Rereview.Notes}
	}
	if err := review.Validate(rep, in.Stage, round); err != nil {
		return reviewSubmitOut{}, err
	}
	if _, err := review.Save(ctx, t.Store, rep, requestIDOr(in.RequestID)); err != nil {
		return reviewSubmitOut{}, err
	}

	res, saved, err := workflow.ApplyAndSave(ctx, t.Store, in.Stage, workflow.EvReviewEnd,
		workflow.Input{
			Review:          &workflow.ReviewFacts{Verdict: rep.Verdict, Path: review.RelPath(in.Stage, round)},
			MaxReviewRounds: t.maxReviewRounds(),
		}, requestIDOr(""))
	if err != nil {
		return reviewSubmitOut{}, err
	}
	out := reviewSubmitOut{
		Verdict:    rep.Verdict,
		Warnings:   rep.Warnings,
		Round:      round,
		Transition: res.Transition,
		Path:       review.RelPath(in.Stage, round),
		Result:     &res,
	}
	if saved != nil {
		out.StageState = string(saved.Status)
	}
	return out, nil
}

// requestIDOr 生成/复用幂等键。
func requestIDOr(given string) projectstore.RequestID {
	if given != "" {
		return projectstore.RequestID(given)
	}
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return projectstore.RequestID(fmt.Sprintf("mcp-%d", time.Now().UnixNano()))
	}
	return projectstore.RequestID("mcp-" + hex.EncodeToString(b[:]))
}

// —— gameflow_signoff_request ——

type signoffRequestIn struct {
	Stage   int    `json:"stage" jsonschema:"阶段编号（1-10）"`
	Summary string `json:"summary,omitempty" jsonschema:"一段话说明产出就绪情况，会显示在证据卡上"`
}

type signoffRequestOut struct {
	Stage      int      `json:"stage"`
	StageState string   `json:"stageStatus"`
	Ready      bool     `json:"ready"`
	Warnings   []string `json:"pendingWarnings,omitempty"`
	Path       string   `json:"path"`
	Message    string   `json:"message"`
}

// SignoffRequest 记录一次"产出就绪、请求签署"。
//
// 语义边界（重要）：
//   - **不推进状态机**：签署是人的动作（T12），agent 只能请求，不能自签。
//   - 只有 signable 阶段可请求；其它状态返回明确错误。
//   - 请求落盘为 append-only 的请求记录，供 UI 通知与审计。
func (t *Tools) SignoffRequest(ctx context.Context, in signoffRequestIn) (signoffRequestOut, error) {
	if in.Stage < 1 || in.Stage > 10 {
		return signoffRequestOut{}, fmt.Errorf("stage 必须在 1..10")
	}
	st, err := workflow.Load(t.Store, in.Stage)
	if err != nil {
		return signoffRequestOut{}, fmt.Errorf("阶段不存在: %w", err)
	}
	if st.Status != workflow.StatusSignable {
		return signoffRequestOut{}, fmt.Errorf(
			"当前阶段状态是 %s，只有 signable（门禁+审查都通过）才能请求签署", st.Status)
	}

	// 待确认的警告：给 agent 与人的共同上下文（人签署时要逐条确认）。
	var warnings []string
	if rep, rerr := projectstore.ReadDoc[*review.Report](t.Store,
		review.DocID(in.Stage, st.Rounds.Review)); rerr == nil {
		warnings = rep.Warnings
	}

	rec := signoff.Request{
		Stage:   in.Stage,
		At:      time.Now().UTC().Format(time.RFC3339),
		By:      "agent",
		Summary: in.Summary,
		GateRevision: func() int64 {
			if st.CurrentGate != nil {
				return st.CurrentGate.Revision
			}
			return 0
		}(),
		Warnings: warnings,
	}
	path, err := signoff.AppendRequest(t.Store.Root(), rec)
	if err != nil {
		return signoffRequestOut{}, fmt.Errorf("记录签署请求失败: %w", err)
	}

	return signoffRequestOut{
		Stage:      in.Stage,
		StageState: string(st.Status),
		Ready:      true,
		Warnings:   warnings,
		Path:       path,
		Message:    "已记录签署请求；请等待人工在证据卡中确认警告并签署",
	}, nil
}

// —— L2 视觉验收工具（docs/03 §6.4）——

type visionSheetIn struct {
	Stage   int    `json:"stage" jsonschema:"阶段编号（1-10）"`
	Pattern string `json:"pattern" jsonschema:"相对项目根的 glob，如 context/08_sprites/f_*.png"`
	Name    string `json:"name" jsonschema:"输出文件名（不含扩展名），如 frames_continuity"`
	Cols    int    `json:"cols,omitempty" jsonschema:"网格列数，默认 4"`
	Rows    int    `json:"rows,omitempty" jsonschema:"网格行数；0 表示按图片数量自适应"`
}

type visionSheetOut struct {
	Path    string   `json:"path"`
	Width   int      `json:"width"`
	Height  int      `json:"height"`
	Cells   int      `json:"cells"`
	Missing []string `json:"missing,omitempty"`
}

// VisionSheet 收集图片并拼图，写在 evidence/stage-<n>/ 下。
func (t *Tools) VisionSheet(ctx context.Context, in visionSheetIn) (visionSheetOut, error) {
	if in.Stage < 1 || in.Stage > 10 {
		return visionSheetOut{}, fmt.Errorf("stage 必须在 1..10")
	}
	if in.Pattern == "" {
		return visionSheetOut{}, fmt.Errorf("pattern 必填")
	}
	if in.Name == "" {
		in.Name = "sheet"
	}
	images, err := vision.CollectImages(t.Root, in.Pattern)
	if err != nil {
		return visionSheetOut{}, err
	}
	if len(images) == 0 {
		return visionSheetOut{}, fmt.Errorf("pattern %q 没有匹配到图片", in.Pattern)
	}

	layout := vision.Layout{Cols: in.Cols, Rows: in.Rows, Gap: 6, Pad: 6}
	if layout.Cols <= 0 {
		layout.Cols = 4
	}
	outRel := vision.EvidencePath(in.Stage, in.Name+".png")
	sheet, err := vision.Compose(t.Root, images, layout, outRel)
	if err != nil {
		return visionSheetOut{}, err
	}
	return visionSheetOut{
		Path: sheet.Path, Width: sheet.Width, Height: sheet.Height,
		Cells: sheet.Cells, Missing: sheet.Missing,
	}, nil
}

type visionAnomalyIn struct {
	Region      string `json:"region"`
	Description string `json:"description"`
	Severity    string `json:"severity" jsonschema:"P0 | P1 | P2"`
}

type visionSubmitIn struct {
	Stage      int               `json:"stage"`
	CheckID    string            `json:"checkId" jsonschema:"对应 L2 检查项的 id，例如 s8.frame.continuity"`
	Subject    string            `json:"subject,omitempty" jsonschema:"评审对象，如动画 clip 名"`
	Sheet      string            `json:"sheet,omitempty" jsonschema:"拼图路径"`
	Dimensions map[string]int    `json:"dimensions" jsonschema:"维度名 → 0..3 分"`
	Anomalies  []visionAnomalyIn `json:"anomalies,omitempty"`
	Reason     string            `json:"reason,omitempty"`
}

type visionSubmitOut struct {
	CheckID  string   `json:"checkId"`
	Verdict  string   `json:"verdict"`
	Computed string   `json:"computed"`
	Path     string   `json:"path"`
	Warnings []string `json:"warnings,omitempty"`
}

// VisionSubmit 校验并落盘视觉评分卡（不推进状态；L2 结论在门禁求值时被消费）。
func (t *Tools) VisionSubmit(ctx context.Context, in visionSubmitIn) (visionSubmitOut, error) {
	if in.Stage < 1 || in.Stage > 10 {
		return visionSubmitOut{}, fmt.Errorf("stage 必须在 1..10")
	}
	card := &vision.Scorecard{
		SchemaVersion: 1,
		Stage:         in.Stage,
		CheckID:       in.CheckID,
		Subject:       in.Subject,
		Sheet:         in.Sheet,
		Dimensions:    in.Dimensions,
		Reason:        in.Reason,
		EvaluatedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	for _, a := range in.Anomalies {
		card.Anomalies = append(card.Anomalies, vision.Anomaly{
			Region: a.Region, Description: a.Description, Severity: a.Severity,
		})
	}
	if err := vision.Validate(card); err != nil {
		return visionSubmitOut{}, err
	}

	card.SubmittedBy = "agent"
	if _, err := vision.SaveCard(ctx, t.Store, t.Root, card, requestIDOr("")); err != nil {
		return visionSubmitOut{}, err
	}

	var warnings []string
	for _, a := range card.Anomalies {
		if a.Severity != vision.SeverityP0 {
			warnings = append(warnings, fmt.Sprintf("%s %s：%s", a.Severity, a.Region, a.Description))
		}
	}
	return visionSubmitOut{
		CheckID: in.CheckID, Verdict: card.Verdict, Computed: vision.Compute(card),
		Path: string(vision.DocID(in.Stage, in.CheckID)), Warnings: warnings,
	}, nil
}

// —— 画布工具（docs/04 §1） ——

type canvasGetIn struct {
	BoardID string `json:"boardId" jsonschema:"画板 id，例如 b_concept"`
}

type canvasGetOut struct {
	Board    *canvas.Board      `json:"board"`
	Layout   *canvas.Layout     `json:"layout,omitempty"`
	Stale    []canvas.StaleNode `json:"stale,omitempty"`
	Missing  []string           `json:"missingRefs,omitempty"`
	Problems []string           `json:"problems,omitempty"`
}

// CanvasGet 读取画板语义 + 布局 + 诊断。
func (t *Tools) CanvasGet(ctx context.Context, in canvasGetIn) (canvasGetOut, error) {
	if in.BoardID == "" {
		return canvasGetOut{}, fmt.Errorf("boardId 必填")
	}
	var b canvas.Board
	if err := readJSONDoc(t.Store, canvas.BoardDocID(in.BoardID), &b); err != nil {
		return canvasGetOut{}, err
	}
	var l canvas.Layout
	layoutOK := readJSONDoc(t.Store, canvas.LayoutDocID(in.BoardID), &l) == nil

	combined := canvas.Combine(t.Root, &b, func() *canvas.Layout {
		if layoutOK {
			return &l
		}
		return nil
	}())
	return canvasGetOut{
		Board: combined.Board, Layout: combined.Layout,
		Stale: combined.Stale, Missing: combined.Missing, Problems: combined.Problems,
	}, nil
}

type canvasNodeIn struct {
	ID       string         `json:"id" jsonschema:"ULID 节点 id"`
	Type     string         `json:"type" jsonschema:"image | media | shot | note | param | doc | frame_seq"`
	Title    string         `json:"title,omitempty"`
	Ref      string         `json:"ref,omitempty" jsonschema:"相对项目根的引用路径，可带 #fragment"`
	Recipe   string         `json:"recipe,omitempty"`
	Text     string         `json:"text,omitempty"`
	Upstream []string       `json:"upstream,omitempty" jsonschema:"上游节点 id 列表（用于陈旧传播）"`
	Tags     []string       `json:"tags,omitempty"`
	Meta     map[string]any `json:"meta,omitempty"`
}

type canvasUpsertIn struct {
	BoardID   string       `json:"boardId"`
	Node      canvasNodeIn `json:"node"`
	RequestID string       `json:"requestId,omitempty"`
}

type canvasUpsertOut struct {
	BoardID  string `json:"boardId"`
	NodeID   string `json:"nodeId"`
	Action   string `json:"action"` // created | updated
	Revision int64  `json:"revision"`
}

// CanvasUpsertNode 按 id upsert 节点（经 Project Store，带乐观并发与幂等）。
func (t *Tools) CanvasUpsertNode(ctx context.Context, in canvasUpsertIn) (canvasUpsertOut, error) {
	if in.BoardID == "" {
		return canvasUpsertOut{}, fmt.Errorf("boardId 必填")
	}
	var b canvas.Board
	if err := readJSONDoc(t.Store, canvas.BoardDocID(in.BoardID), &b); err != nil {
		return canvasUpsertOut{}, err
	}
	expected := b.RevisionValue
	b.RevisionValue = 0

	node := canvas.Node{
		ID: in.Node.ID, Type: canvas.NodeType(in.Node.Type), Title: in.Node.Title,
		Ref: in.Node.Ref, Recipe: in.Node.Recipe, Text: in.Node.Text,
		Upstream: in.Node.Upstream, Tags: in.Node.Tags, Meta: in.Node.Meta,
	}

	action := "created"
	found := false
	for i := range b.Nodes {
		if b.Nodes[i].ID == node.ID {
			// 保留生成历史，避免 upsert 把陈旧传播的记录抹掉
			if node.LastGeneratedFrom == nil {
				node.LastGeneratedFrom = b.Nodes[i].LastGeneratedFrom
			}
			b.Nodes[i] = node
			found = true
			action = "updated"
			break
		}
	}
	if !found {
		b.Nodes = append(b.Nodes, node)
	}

	if err := canvas.Validate(&b); err != nil {
		return canvasUpsertOut{}, err
	}

	out, err := projectstore.Write(ctx, t.Store, projectstore.WriteInput{
		DocID:            projectstore.DocID(canvas.BoardDocID(in.BoardID)),
		RequestID:        requestIDOr(in.RequestID),
		InputHash:        fmt.Sprintf("canvas:%s:%s:%s", in.BoardID, node.ID, node.Title),
		ExpectedRevision: &expected,
	}, &canvas.Board{SchemaVersionValue: canvas.SchemaVersion, ID: in.BoardID},
		func(next *canvas.Board) error {
			rev := next.RevisionValue
			*next = b
			next.RevisionValue = rev
			return nil
		})
	if err != nil {
		return canvasUpsertOut{}, err
	}
	if out.Status != projectstore.StatusOK {
		return canvasUpsertOut{}, fmt.Errorf("写入画板失败: %s", out.Status)
	}
	return canvasUpsertOut{
		BoardID: in.BoardID, NodeID: node.ID, Action: action, Revision: out.Revision,
	}, nil
}

type canvasCheckIn struct {
	BoardID string `json:"boardId"`
}

type canvasCheckOut struct {
	OK       bool     `json:"ok"`
	Problems []string `json:"problems,omitempty"`
	Missing  []string `json:"missingRefs,omitempty"`
}

// CanvasCheck 只读校验画板（等价于 docs/01 §F2 的 canvas_check）。
func (t *Tools) CanvasCheck(ctx context.Context, in canvasCheckIn) (canvasCheckOut, error) {
	var b canvas.Board
	if err := readJSONDoc(t.Store, canvas.BoardDocID(in.BoardID), &b); err != nil {
		return canvasCheckOut{}, err
	}
	out := canvasCheckOut{OK: true}
	if err := canvas.Validate(&b); err != nil {
		out.OK = false
		out.Problems = strings.Split(strings.TrimPrefix(err.Error(), "画布校验失败："), "；")
	}
	out.Missing = canvas.CheckReferences(t.Root, &b)
	if len(out.Missing) > 0 {
		out.OK = false
	}
	return out, nil
}

// readJSONDoc 读一个 JSON 文档到目标结构。
func readJSONDoc(store *projectstore.Store, docID string, v any) error {
	b, err := store.Read(projectstore.DocID(docID))
	if err != nil {
		return fmt.Errorf("读取 %s 失败: %w", docID, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("解析 %s 失败: %w", docID, err)
	}
	return nil
}

// —— SVG 渲染工具（补 L2 图像产出能力）——

type renderSVGIn struct {
	Stage  int    `json:"stage" jsonschema:"阶段编号（1-10）"`
	Name   string `json:"name" jsonschema:"证据文件名（不含扩展名），如 05_流程图"`
	OutDir string `json:"outDir,omitempty" jsonschema:"输出目录，默认 context/"`
	SVG    string `json:"svg" jsonschema:"完整 SVG 文本"`
}

type renderSVGOut struct {
	Path     string   `json:"path"`
	Width    int      `json:"width"`
	Height   int      `json:"height"`
	Warnings []string `json:"warnings,omitempty"`
}

// VisionRenderSVG 把 SVG 文本渲染成 PNG（供 agent 生成 L2 证据图）。
func (t *Tools) VisionRenderSVG(ctx context.Context, in renderSVGIn) (renderSVGOut, error) {
	if in.Stage < 1 || in.Stage > 10 {
		return renderSVGOut{}, fmt.Errorf("stage 必须在 1..10")
	}
	if strings.TrimSpace(in.SVG) == "" {
		return renderSVGOut{}, fmt.Errorf("svg 内容不能为空")
	}
	if in.Name == "" {
		return renderSVGOut{}, fmt.Errorf("name 必填（证据文件名）")
	}
	dir := in.OutDir
	if dir == "" {
		dir = "context"
	}
	dir = strings.TrimSuffix(dir, "/")
	pngRel := dir + "/" + in.Name + ".png"

	rel, warnings, err := vision.RenderSVGString(t.Root, in.SVG, pngRel)
	if err != nil {
		return renderSVGOut{}, err
	}
	img, ierr := vision.LoadImage(filepath.Join(t.Root, filepath.FromSlash(rel)))
	if ierr != nil {
		return renderSVGOut{}, ierr
	}
	return renderSVGOut{
		Path: rel, Width: img.Bounds().Dx(), Height: img.Bounds().Dy(),
		Warnings: warnings,
	}, nil
}

// StageDeps 是阶段硬依赖图——直接来自 internal/graph（单一事实来源）。
var StageDeps = graph.HardDeps

// —— 诊断工具 ——

type diagnoseIn struct {
	Stage int `json:"stage" jsonschema:"阶段编号（1-10）"`
}

type diagnoseOut struct {
	Stage    int                `json:"stage"`
	Name     string             `json:"name"`
	Status   string             `json:"status"`
	Blocked  bool               `json:"blocked"`
	Findings []diagnose.Finding `json:"findings"`
	NextStep string             `json:"nextStep,omitempty"`
}

// StageDiagnose 只读诊断（与 Core 的 stage/diagnose 同源逻辑）。
func (t *Tools) StageDiagnose(ctx context.Context, in diagnoseIn) (diagnoseOut, error) {
	if in.Stage < 1 || in.Stage > 10 {
		return diagnoseOut{}, fmt.Errorf("stage 必须在 1..10")
	}
	st, err := workflow.Load(t.Store, in.Stage)
	if err != nil {
		return diagnoseOut{}, fmt.Errorf("阶段不存在: %w", err)
	}
	din := diagnose.Input{
		Stage: st, DependsOn: StageDeps[in.Stage], Deps: map[int]*workflow.Stage{},
	}
	for _, d := range din.DependsOn {
		if ds, derr := workflow.Load(t.Store, d); derr == nil {
			din.Deps[d] = ds
		}
	}
	if st.CurrentGate != nil {
		din.GateOverall = st.CurrentGate.Overall
	}
	if st.Rounds.Review > 0 {
		if rep, rerr := projectstore.ReadDoc[*review.Report](t.Store,
			review.DocID(in.Stage, st.Rounds.Review)); rerr == nil {
			din.ReviewExists = true
			din.ReviewVerdict = rep.Verdict
			din.ReviewWarnings = rep.Warnings
			din.ReviewRound = st.Rounds.Review
		}
	}
	if st.CurrentReview != nil && din.ReviewVerdict == "" {
		din.ReviewVerdict = st.CurrentReview.Verdict
		din.ReviewRound = st.CurrentReview.Round
	}
	// 视觉检查项
	reg := gate.DefaultRegistry().WithVision()
	for _, sp := range reg.For(in.Stage) {
		if sp.Layer == 2 {
			din.VisionCheckIDs = append(din.VisionCheckIDs, sp.ID)
		}
	}
	if len(din.VisionCheckIDs) > 0 {
		din.VisionCards = vision.LoadCards(t.Root, in.Stage, din.VisionCheckIDs)
	}
	din.AgentAvailable = true // 能从 MCP 调用说明有 agent 在工作
	din.ToolsBinOK = true
	din.MaxReviewRounds = 3

	rep := diagnose.Analyze(din)
	return diagnoseOut{
		Stage: rep.Stage, Name: rep.Name, Status: rep.Status,
		Blocked: rep.Blocked, Findings: rep.Findings, NextStep: rep.NextStep,
	}, nil
}

// —— 会话健康工具 ——

type sessionStatusIn struct{}

type sessionRow struct {
	Stage     int    `json:"stage"`
	Role      string `json:"role"`
	Agent     string `json:"agent"`
	NativeID  string `json:"nativeSessionId,omitempty"`
	Live      bool   `json:"live"`
	Resumable bool   `json:"resumable"`
}

type sessionStatusOut struct {
	Sessions []sessionRow `json:"sessions"`
}

// SessionStatus 报告存盘的会话记录（MCP 侧没有内存会话表，只能报磁盘状态）。
func (t *Tools) SessionStatus(ctx context.Context) (sessionStatusOut, error) {
	var rows []sessionRow
	for i := 1; i <= 10; i++ {
		st, err := workflow.Load(t.Store, i)
		if err != nil {
			continue
		}
		add := func(role string, ref *workflow.SessionRef) {
			if ref == nil {
				return
			}
			rows = append(rows, sessionRow{
				Stage: i, Role: role, Agent: ref.Agent,
				NativeID: ref.NativeSessionID,
				// MCP 侧看不到 Core 的内存会话，live 一律报 false 更诚实
				Live: false,
			})
		}
		add("producer", st.Sessions.Producer)
		add("reviewer", st.Sessions.Reviewer)
		add("vision", st.Sessions.Vision)
	}
	return sessionStatusOut{Sessions: rows}, nil
}

// visionEnabled 报告项目是否启用 L2 视觉验收（读项目配置，与 Core 同一套规则）。
func (t *Tools) visionEnabled() bool {
	cfg, _, err := project.Load(t.Root)
	if err != nil || cfg == nil {
		return false
	}
	return cfg.Project.Vision.IsEnabled()
}

// maxReviewRounds 返回项目的审查轮次上限（与 Core 同一来源、同一缺省值）。
//
// 早期此处写死 3，与 Core 的 `config/set` 脱节：用户把上限调到 5，
// agent 通过 MCP 提交审查时仍按 3 轮升级人工。
func (t *Tools) maxReviewRounds() int {
	cfg, _, err := project.Load(t.Root)
	if err == nil && cfg != nil && cfg.Limits.MaxReviewRounds > 0 {
		return cfg.Limits.MaxReviewRounds
	}
	return 3
}
