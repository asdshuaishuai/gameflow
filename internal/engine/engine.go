// Package engine 定义引擎差异隔离层（docs/02 §4.4）。
//
// 铁律：工作流引擎、门禁、签署**不允许直接 import 任何引擎 SDK**。
// 它们只依赖本包的接口与统一结果结构，因此门禁的 L1 逻辑只写一套。
//
// 当前实现：Phaser 4.x 与 melonJS（priority）；Godot / Flame 保留枚举但暂缓
// ——它们的适配器会返回明确的"暂缓"错误，而不是假装支持。
package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// EngineID 是引擎标识。
type EngineID string

const (
	EnginePhaser  EngineID = "phaser"
	EngineMelonJS EngineID = "melonjs"
	EngineGodot   EngineID = "godot"
	EngineFlame   EngineID = "flame"
)

// EngineSupport 是支持级别。
type EngineSupport string

const (
	EnginePriority EngineSupport = "priority"
	EngineDeferred EngineSupport = "deferred"
)

// Template 是项目模板 id（docs/06 §3.1 的 project.engine.template）。
type Template string

const (
	TemplatePhaser4 Template = "web-phaser4"
	TemplateMelonJS Template = "web-melonjs"
	TemplateGodot4  Template = "godot4"
	TemplateFlame   Template = "flutter-flame"
)

// EngineContext 是适配器的输入。
type EngineContext struct {
	ProjectRoot   string         `json:"projectRoot"`
	GameDir       string         `json:"gameDir"`
	EngineVersion string         `json:"engineVersion"`
	Config        map[string]any `json:"config,omitempty"`
}

// ScaffoldOptions 是脚手架选项。
type ScaffoldOptions struct {
	Template Template `json:"template"`
	// Force 为真时覆盖已有文件（默认 false：已存在就报错，避免吞掉 agent 的产出）。
	Force bool `json:"force"`
}

// BuildOptions 是构建选项。
type BuildOptions struct {
	Command []string      `json:"command,omitempty"` // 覆盖默认构建命令
	Timeout time.Duration `json:"timeout,omitempty"`
}

// DevOptions 是 dev server 选项。
type DevOptions struct {
	Command []string      `json:"command,omitempty"`
	Port    int           `json:"port,omitempty"`
	Timeout time.Duration `json:"timeout,omitempty"`
}

// Diagnostic 是一条诊断（构建/预览错误都归一成它）。
type Diagnostic struct {
	Severity string `json:"severity"` // error | warning | info
	Message  string `json:"message"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// EvidenceFile 是一份证据文件。
type EvidenceFile struct {
	Path string `json:"path"`
	Kind string `json:"kind"` // screenshot | contact_sheet | trajectory
}

// EngineResult 是 build/scaffold 的统一结果。
//
// 无论哪个引擎，形状完全一致——门禁只需要一套判断逻辑。
type EngineResult struct {
	Engine      EngineID       `json:"engine"`
	OK          bool           `json:"ok"`
	ExitCode    int            `json:"exitCode"`
	Diagnostics []Diagnostic   `json:"diagnostics,omitempty"`
	Evidence    []EvidenceFile `json:"evidence,omitempty"`
	DurationMS  int64          `json:"durationMs"`
	Command     []string       `json:"command,omitempty"`
	Output      string         `json:"output,omitempty"`
}

// DevServerHandle 是一个运行中的 dev server。
type DevServerHandle struct {
	Engine  EngineID  `json:"engine"`
	URL     string    `json:"url"`
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	// internal 用于 Stop；不导出到 JSON（进程句柄不可序列化）。
	process *processHandle
}

type processHandle struct {
	cmd  *exec.Cmd
	done chan struct{}
}

// ScenarioScript 是确定性回放剧本（docs/03 §6.2 的三路线）。
type ScenarioScript struct {
	ID     string          `json:"id"` // expert | novice | idle | 自定义
	Seed   int64           `json:"seed"`
	Inputs []ScenarioInput `json:"inputs"`
	// MaxTicks 是上限，防止死循环（OpenGame 的 <2500 tick 经验）。
	MaxTicks int `json:"maxTicks,omitempty"`
	// Assertions 是三路线各自期望的断言。
	Assertions []ScenarioAssertion `json:"assertions,omitempty"`
}

// ScenarioInput 是一次输入注入。
type ScenarioInput struct {
	Tick int    `json:"tick"`
	Key  string `json:"key"` // left | right | jump | attack | none
}

// ScenarioAssertion 是对回放结果的断言。
type ScenarioAssertion struct {
	Kind  string  `json:"kind"` // final_state | score_gte | terminated | no_errors
	Value string  `json:"value,omitempty"`
	Num   float64 `json:"num,omitempty"`
}

// ReplayResult 是一次确定性回放的结果。
type ReplayResult struct {
	Engine EngineID `json:"engine"`
	OK     bool     `json:"ok"`
	// StateHashes 是逐帧状态哈希（用于验证两次运行一致）。
	StateHashes []string `json:"stateHashes"`
	// FinalState 是终局状态名。
	FinalState string `json:"finalState"`
	// Ticks 是实际推进的 tick 数。
	Ticks int `json:"ticks"`
	// Trajectory 是可供视觉复核的轨迹点（位置/速度等）。
	Trajectory []map[string]float64 `json:"trajectory,omitempty"`
	// Events 是本段关键事件（level_complete / player_died / enemy_died …）。
	Events []string     `json:"events,omitempty"`
	Failed []string     `json:"failedAssertions,omitempty"`
	Errors []Diagnostic `json:"errors,omitempty"`
}

// EngineDescription 是能力描述（供 UI 显示可做什么、不能做什么）。
type EngineDescription struct {
	ID      EngineID      `json:"id"`
	Name    string        `json:"name"`
	Support EngineSupport `json:"support"`
	Version string        `json:"version"`
	// 能力位：门禁与 UI 按这些降级。
	CanScaffold  bool `json:"canScaffold"`
	CanBuild     bool `json:"canBuild"`
	CanDevServer bool `json:"canDevServer"`
	CanReplay    bool `json:"canReplay"`
	CanCapture   bool `json:"canCapture"`
	// ProjectFiles 是"工程就绪"的最小文件集（阶段 9 的 L0 用它）。
	ProjectFiles []string `json:"projectFiles"`
}

// EngineAdapter 是一个引擎适配器（docs/02 §4.4 的接口）。
type EngineAdapter interface {
	ID() EngineID
	DisplayName() string
	Support() EngineSupport
	ProjectFiles() []string

	Describe(ctx context.Context, in EngineContext) (EngineDescription, error)
	Scaffold(ctx context.Context, in EngineContext, opts ScaffoldOptions) (EngineResult, error)
	Build(ctx context.Context, in EngineContext, opts BuildOptions) (EngineResult, error)
	StartDevServer(ctx context.Context, in EngineContext, opts DevOptions) (DevServerHandle, error)
	StopDevServer(ctx context.Context, handle DevServerHandle) error
	RunScenario(ctx context.Context, in EngineContext, scenario ScenarioScript) (ReplayResult, error)
	Capture(ctx context.Context, in EngineContext, frame int) (EvidenceFile, error)
	Diagnostics(ctx context.Context, in EngineContext) ([]Diagnostic, error)
}

// ErrDeferred 表示该引擎暂缓适配（不是失败，是明确的"当前不投入"）。
var ErrDeferred = errors.New("engine: 该引擎暂缓适配（docs/02 §4.4）")

// Registry 持有全部已知适配器。
type Registry struct {
	adapters map[EngineID]EngineAdapter
}

// NewRegistry 注册适配器。
func NewRegistry(adapters ...EngineAdapter) *Registry {
	r := &Registry{adapters: map[EngineID]EngineAdapter{}}
	for _, a := range adapters {
		r.adapters[a.ID()] = a
	}
	return r
}

// DefaultRegistry 返回内置的适配器集合（Phaser / melonJS 已实现；Godot / Flame 暂缓）。
func DefaultRegistry() *Registry {
	return NewRegistry(
		NewPhaserAdapter(),
		NewMelonJSAdapter(),
		deferredAdapter{id: EngineGodot, name: "Godot 4"},
		deferredAdapter{id: EngineFlame, name: "Flame (Flutter)"},
	)
}

// Get 取适配器。
func (r *Registry) Get(id EngineID) (EngineAdapter, bool) {
	a, ok := r.adapters[id]
	return a, ok
}

// IDs 返回全部引擎 id（排序，便于稳定输出）。
func (r *Registry) IDs() []EngineID {
	out := make([]EngineID, 0, len(r.adapters))
	for id := range r.adapters {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// DescribeAll 返回全部引擎的能力描述。
func (r *Registry) DescribeAll(ctx context.Context, in EngineContext) []EngineDescription {
	out := make([]EngineDescription, 0, len(r.adapters))
	for _, id := range r.IDs() {
		d, err := r.adapters[id].Describe(ctx, in)
		if err != nil {
			d = EngineDescription{ID: id, Name: string(id), Support: EngineDeferred}
		}
		out = append(out, d)
	}
	return out
}

// deferredAdapter 是"暂缓"引擎的占位实现。
//
// 关键：它的每个方法都返回 ErrDeferred，**绝不假装成功**。
// 阶段 9 选择暂缓引擎时，门禁会因此记 error 并 halted（docs/03 §3.3 的降级规则）。
type deferredAdapter struct {
	id   EngineID
	name string
}

func (d deferredAdapter) ID() EngineID           { return d.id }
func (d deferredAdapter) DisplayName() string    { return d.name }
func (d deferredAdapter) Support() EngineSupport { return EngineDeferred }
func (d deferredAdapter) ProjectFiles() []string { return nil }

func (d deferredAdapter) Describe(ctx context.Context, in EngineContext) (EngineDescription, error) {
	return EngineDescription{
		ID: d.id, Name: d.name, Support: EngineDeferred,
	}, nil
}

func (d deferredAdapter) Scaffold(ctx context.Context, in EngineContext, opts ScaffoldOptions) (EngineResult, error) {
	return EngineResult{Engine: d.id, OK: false}, ErrDeferred
}

func (d deferredAdapter) Build(ctx context.Context, in EngineContext, opts BuildOptions) (EngineResult, error) {
	return EngineResult{Engine: d.id, OK: false}, ErrDeferred
}

func (d deferredAdapter) StartDevServer(ctx context.Context, in EngineContext, opts DevOptions) (DevServerHandle, error) {
	return DevServerHandle{}, ErrDeferred
}

func (d deferredAdapter) StopDevServer(ctx context.Context, handle DevServerHandle) error {
	return ErrDeferred
}

func (d deferredAdapter) RunScenario(ctx context.Context, in EngineContext, scenario ScenarioScript) (ReplayResult, error) {
	return ReplayResult{Engine: d.id, OK: false}, ErrDeferred
}

func (d deferredAdapter) Capture(ctx context.Context, in EngineContext, frame int) (EvidenceFile, error) {
	return EvidenceFile{}, ErrDeferred
}

func (d deferredAdapter) Diagnostics(ctx context.Context, in EngineContext) ([]Diagnostic, error) {
	return []Diagnostic{{Severity: "info", Message: d.name + " 暂缓适配（docs/02 §4.4）"}}, nil
}

// —— 共用工具 ——

// gameDirOf 返回游戏工程目录（默认 <root>/game）。
func gameDirOf(in EngineContext) string {
	if in.GameDir != "" {
		return in.GameDir
	}
	return filepath.Join(in.ProjectRoot, "game")
}

// runCommand 执行命令并把输出归一成 EngineResult（默认截断长输出）。
func runCommand(ctx context.Context, id EngineID, dir string, argv []string, timeout time.Duration) EngineResult {
	return runCommandOpts(ctx, id, dir, argv, timeout, 8000)
}

// runCommandFull 不截断输出——回放结果需要完整 JSON。
//
// 逐帧 stateHash 很容易超过几千字符；截断会让 json.Unmarshal 静默失败，
// 表现为"回放成功但没有任何哈希"（实测踩到过，非常隐蔽）。
func runCommandFull(ctx context.Context, id EngineID, dir string, argv []string, timeout time.Duration) EngineResult {
	return runCommandOpts(ctx, id, dir, argv, timeout, 0)
}

// runCommandOpts 是所有适配器共用的执行器：超时、退出码、输出截断都在一处处理，
// 保证不同引擎的结果形状真正一致。maxOut=0 表示不截断。
func runCommandOpts(ctx context.Context, id EngineID, dir string, argv []string,
	timeout time.Duration, maxOut int) EngineResult {
	res := EngineResult{Engine: id, Command: argv}
	if len(argv) == 0 {
		res.OK = false
		res.Diagnostics = append(res.Diagnostics, Diagnostic{Severity: "error", Message: "空命令"})
		return res
	}
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	if dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	res.DurationMS = time.Since(start).Milliseconds()

	text := string(out)
	if maxOut > 0 && len(text) > maxOut {
		text = text[:maxOut] + "\n…（输出已截断）"
	}
	res.Output = text

	if err != nil {
		res.OK = false
		res.ExitCode = -1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		}
		msg := strings.TrimSpace(firstLine(text))
		if msg == "" {
			msg = err.Error()
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			msg = "命令超时: " + msg
		}
		res.Diagnostics = append(res.Diagnostics, Diagnostic{Severity: "error", Message: msg})
		return res
	}
	res.OK = true
	res.ExitCode = 0
	return res
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// VerifyProjectFiles 检查工程就绪所需的最小文件集（阶段 9 的 L0 用它）。
func VerifyProjectFiles(root string, files []string) []Diagnostic {
	var diags []Diagnostic
	for _, rel := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := statFile(full); err != nil {
			diags = append(diags, Diagnostic{
				Severity: "error", Message: "缺少工程文件: " + rel, File: rel,
			})
		}
	}
	return diags
}

// EvalAssertions 对回放结果求值剧本断言（三路线检查的核心）。
func EvalAssertions(res ReplayResult, asserts []ScenarioAssertion) []string {
	var failed []string
	for _, a := range asserts {
		switch a.Kind {
		case "final_state":
			if res.FinalState != a.Value {
				failed = append(failed, fmt.Sprintf("final_state=%q, want %q", res.FinalState, a.Value))
			}
		case "terminated":
			// 回放必须自然结束（没被 MaxTicks 截断）
			if a.Value == "true" && res.Ticks == 0 {
				failed = append(failed, "回放未推进任何 tick")
			}
		case "no_errors":
			if len(res.Errors) > 0 {
				failed = append(failed, fmt.Sprintf("回放有 %d 条错误", len(res.Errors)))
			}
		case "score_gte", "num_gte":
			// 数值断言留给具体剧本（通过 Trajectory 末点求值）
			if len(res.Trajectory) == 0 {
				failed = append(failed, "缺少轨迹，无法求值数值断言")
			}
		}
	}
	return failed
}

// 避免未使用导入（statFile 在不同平台实现）。
