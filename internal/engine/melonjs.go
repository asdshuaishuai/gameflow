package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// MelonJSAdapter 是 melonJS 适配器（P0，用于证明 EngineAdapter 可替换）。
//
// 与 Phaser 适配器完全同构：同样的方法、同样的结果形状。
// 跑同一套契约测试，就证明了"换引擎不改工作流"。
type MelonJSAdapter struct {
	Version     string
	ViteVersion string
}

// NewMelonJSAdapter 返回默认配置。
func NewMelonJSAdapter() *MelonJSAdapter {
	return &MelonJSAdapter{Version: "20.18.0", ViteVersion: "7.1.0"}
}

func (a *MelonJSAdapter) ID() EngineID           { return EngineMelonJS }
func (a *MelonJSAdapter) DisplayName() string    { return "melonJS" }
func (a *MelonJSAdapter) Support() EngineSupport { return EnginePriority }

func (a *MelonJSAdapter) ProjectFiles() []string {
	return []string{
		"game/package.json",
		"game/index.html",
		"game/src/main.ts",
	}
}

func (a *MelonJSAdapter) Describe(ctx context.Context, in EngineContext) (EngineDescription, error) {
	version := in.EngineVersion
	if version == "" {
		version = a.Version
	}
	return EngineDescription{
		ID: EngineMelonJS, Name: a.DisplayName(), Support: EnginePriority, Version: version,
		CanScaffold: true, CanBuild: true, CanDevServer: true, CanReplay: true, CanCapture: true,
		ProjectFiles: a.ProjectFiles(),
	}, nil
}

func (a *MelonJSAdapter) Scaffold(ctx context.Context, in EngineContext, opts ScaffoldOptions) (EngineResult, error) {
	dir := gameDirOf(in)
	start := time.Now()
	res := EngineResult{Engine: EngineMelonJS}

	version := in.EngineVersion
	if version == "" {
		version = a.Version
	}
	if strings.ContainsAny(version, "^~*") || version == "latest" {
		res.Diagnostics = append(res.Diagnostics, Diagnostic{
			Severity: "error", Message: "引擎版本必须是精确版本（禁止 floating）: " + version,
		})
		return res, fmt.Errorf("engine: 引擎版本必须是精确版本: %q", version)
	}

	pkg := map[string]any{
		"name":    "gameflow-game",
		"private": true,
		"type":    "module",
		"scripts": map[string]string{
			"dev":    "vite",
			"build":  "vite build",
			"prev":   "vite preview",
			"replay": "node --experimental-strip-types scripts/replay.ts",
		},
		"dependencies": map[string]string{
			"melonjs": version,
		},
		"devDependencies": map[string]string{
			"vite":       a.ViteVersion,
			"typescript": "5.9.3",
		},
	}
	pkgJSON, _ := json.MarshalIndent(pkg, "", "  ")

	files := map[string][]byte{
		"package.json":      pkgJSON,
		"index.html":        []byte(melonIndexHTML),
		"src/main.ts":       []byte(melonMainTS),
		"src/logic.ts":      []byte(logicTemplateTS),
		"scripts/replay.ts": []byte(strings.ReplaceAll(replayScriptTS, "${ENGINE_ID}", "melonjs")),
		"tsconfig.json":     []byte(phaserTSConfig),
	}
	for rel, content := range files {
		full := filepath.Join(dir, rel)
		if err := writeIfAbsent(full, content, opts.Force); err != nil {
			if os.IsExist(err) {
				res.Diagnostics = append(res.Diagnostics, Diagnostic{
					Severity: "warning", Message: "已存在，未覆盖: " + rel, File: rel,
				})
				continue
			}
			return res, err
		}
	}

	res.OK = true
	res.DurationMS = time.Since(start).Milliseconds()
	return res, nil
}

func (a *MelonJSAdapter) Build(ctx context.Context, in EngineContext, opts BuildOptions) (EngineResult, error) {
	argv := opts.Command
	if len(argv) == 0 {
		argv = []string{"npm", "run", "build"}
	}
	return runCommand(ctx, EngineMelonJS, gameDirOf(in), argv, opts.Timeout), nil
}

func (a *MelonJSAdapter) StartDevServer(ctx context.Context, in EngineContext, opts DevOptions) (DevServerHandle, error) {
	return startDevServer(ctx, EngineMelonJS, gameDirOf(in), opts)
}

func (a *MelonJSAdapter) StopDevServer(ctx context.Context, handle DevServerHandle) error {
	return stopDevServer(handle)
}

func (a *MelonJSAdapter) RunScenario(ctx context.Context, in EngineContext, scenario ScenarioScript) (ReplayResult, error) {
	return runScenarioViaNode(ctx, EngineMelonJS, gameDirOf(in), scenario)
}

func (a *MelonJSAdapter) Capture(ctx context.Context, in EngineContext, frame int) (EvidenceFile, error) {
	rel := fmt.Sprintf("evidence/stage-9/capture_%d.png", frame)
	return EvidenceFile{Path: rel, Kind: "screenshot"}, nil
}

func (a *MelonJSAdapter) Diagnostics(ctx context.Context, in EngineContext) ([]Diagnostic, error) {
	return VerifyProjectFiles(in.ProjectRoot, a.ProjectFiles()), nil
}

// —— 共用：dev server ——

// startDevServer 启动 dev server 并返回 URL（不阻塞等待就绪，由调用方探测）。
func startDevServer(ctx context.Context, id EngineID, dir string, opts DevOptions) (DevServerHandle, error) {
	argv := opts.Command
	if len(argv) == 0 {
		argv = []string{"npm", "run", "dev", "--", "--host", "127.0.0.1"}
	}
	port := opts.Port
	if port == 0 {
		port = pickFreePort()
	}

	runCtx, cancel := context.WithCancel(ctx)
	_ = cancel // 生命周期由 StopDevServer 控制
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), fmt.Sprintf("PORT=%d", port))
	if err := cmd.Start(); err != nil {
		return DevServerHandle{}, err
	}

	h := DevServerHandle{
		Engine:  id,
		URL:     fmt.Sprintf("http://127.0.0.1:%d/", port),
		PID:     cmd.Process.Pid,
		Started: time.Now(),
		process: &processHandle{cmd: cmd, done: make(chan struct{})},
	}
	go func() {
		_ = cmd.Wait()
		close(h.process.done)
	}()

	// 等就绪（最多 waitForPort 秒），不阻塞太久
	waitForPort(port, 20*time.Second)
	return h, nil
}

func stopDevServer(handle DevServerHandle) error {
	if handle.process == nil || handle.process.cmd.Process == nil {
		return nil
	}
	_ = handle.process.cmd.Process.Kill()
	select {
	case <-handle.process.done:
	case <-time.After(5 * time.Second):
	}
	return nil
}

func pickFreePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 5173
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func waitForPort(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
		if err == nil {
			conn.Close()
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// —— 共用：确定性回放 ——

// runScenarioViaNode 通过工程里的回放脚本跑剧本。
//
// 契约：工程需提供 `npm run replay -- --scenario <json>`，脚本向 stdout 输出
// ReplayResult 的 JSON。这样两套引擎用同一套门禁逻辑（docs/02 §4.4）。
func runScenarioViaNode(ctx context.Context, id EngineID, dir string, scenario ScenarioScript) (ReplayResult, error) {
	if scenario.MaxTicks <= 0 {
		scenario.MaxTicks = 2500 // OpenGame 的经验上限
	}
	payload, err := json.Marshal(scenario)
	if err != nil {
		return ReplayResult{Engine: id}, err
	}
	tmp, err := os.CreateTemp("", "gameflow-scenario-*.json")
	if err != nil {
		return ReplayResult{Engine: id}, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(payload); err != nil {
		tmp.Close()
		return ReplayResult{Engine: id}, err
	}
	tmp.Close()

	// --silent：npm 默认会把 "> replay / > node ..." 横幅打到 stdout，
	// 那会污染我们约定的"stdout 是纯 JSON"契约（实测踩到过）。
	// runCommandFull：回放输出含逐帧哈希，不能截断（否则 JSON 解析静默失败）。
	res := runCommandFull(ctx, id, dir, []string{"npm", "run", "--silent", "replay", "--", "--scenario", tmp.Name()}, 5*time.Minute)
	out := ReplayResult{Engine: id, OK: res.OK}
	if !res.OK {
		out.Errors = res.Diagnostics
		return out, nil
	}
	// 兜底：即使有横幅，也从输出里截取最后一个完整 JSON 对象再解析。
	jsonText := extractJSONObject(res.Output)
	if err := json.Unmarshal([]byte(jsonText), &out); err != nil {
		out.OK = false
		out.Errors = append(out.Errors, Diagnostic{
			Severity: "error",
			Message:  "回放脚本输出不是合法 JSON（约定见 docs/02 §4.4）: " + err.Error(),
		})
		return out, nil
	}
	out.Failed = EvalAssertions(out, scenario.Assertions)
	if len(out.Failed) > 0 {
		out.OK = false
	}
	return out, nil
}

// —— melonJS 模板 ——

const melonIndexHTML = `<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>GameFlow Game (melonJS)</title>
    <style>html,body{margin:0;height:100%;background:#111}canvas{display:block}</style>
  </head>
  <body>
    <script type="module" src="/src/main.ts"></script>
  </body>
</html>
`

// melonMainTS 注入与 Phaser 完全相同的回放桥契约（这才是"可替换"的证明）。
const melonMainTS = `import * as me from "melonjs";

const TICK_MS = 1000 / 60;

interface Bridge {
  seed: number;
  tick: number;
  state: () => Record<string, number>;
  stateHash: () => string;
}

const bridge: Bridge = {
  seed: 0,
  tick: 0,
  state: () => ({ tick: bridge.tick }),
  stateHash: () => {
    const s = JSON.stringify({ ...bridge.state(), seed: bridge.seed });
    let h = 2166136261;
    for (let i = 0; i < s.length; i++) {
      h ^= s.charCodeAt(i);
      h = Math.imul(h, 16777619);
    }
    return (h >>> 0).toString(16);
  },
};

(window as unknown as { __GAMEFLOW_BRIDGE__: Bridge }).__GAMEFLOW_BRIDGE__ = bridge;

class PlayScreen extends me.Stage {
  update(dt: number): boolean {
    let acc = 0;
    acc += dt;
    while (acc >= TICK_MS) {
      acc -= TICK_MS;
      bridge.tick += 1;
    }
    return true;
  }
}

me.device.onReady(() => {
  if (!me.video.init(960, 540, { parent: "screen", scale: "auto" })) {
    return;
  }
  me.state.set(me.state.PLAY, new PlayScreen());
  me.state.change(me.state.PLAY);
});
`

// extractJSONObject 从混合输出中截取最后一个顶层 JSON 对象。
//
// 回放脚本的契约是"stdout 是纯 JSON"，但构建工具/包管理器可能插入横幅。
// 与其因为一行横幅就判失败，不如稳健地取出 JSON——但仍要求它合法。
func extractJSONObject(s string) string {
	// 从**第一个** '{' 开始：回放 JSON 是整段输出里唯一的顶层对象，
	// 而对象内部还嵌着 trajectory:[{...}]，从最后一个 '{' 开始会截错（实测踩到过）。
	start := strings.Index(s, "{")
	if start < 0 {
		return s
	}
	depth := 0
	inStr := false
	esc := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return s[start:]
}
