package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PhaserAdapter 是 Phaser 4.x 适配器（docs/02 §4.4 的 P0）。
//
// 它只负责：工程模板、依赖版本锁、构建、dev server、回放桥注入、证据采集。
// **不复制引擎代码**——Phaser 由 npm 依赖提供。
type PhaserAdapter struct {
	// Version 是锁定的引擎版本（docs/02 §5.1：4.2.1，禁止 floating）。
	Version string
	// ViteVersion 是配套构建工具版本。
	ViteVersion string
}

// enginePhaserID 便于在模板里替换。
const enginePhaserID = "phaser"

// NewPhaserAdapter 返回默认配置的 Phaser 适配器。
func NewPhaserAdapter() *PhaserAdapter {
	return &PhaserAdapter{Version: "4.2.1", ViteVersion: "7.1.0"}
}

func (a *PhaserAdapter) ID() EngineID           { return EnginePhaser }
func (a *PhaserAdapter) DisplayName() string    { return "Phaser 4.x" }
func (a *PhaserAdapter) Support() EngineSupport { return EnginePriority }

// ProjectFiles 是"工程就绪"的最小文件集（阶段 9 的 L0）。
func (a *PhaserAdapter) ProjectFiles() []string {
	return []string{
		"game/package.json",
		"game/index.html",
		"game/src/main.ts",
	}
}

func (a *PhaserAdapter) Describe(ctx context.Context, in EngineContext) (EngineDescription, error) {
	version := in.EngineVersion
	if version == "" {
		version = a.Version
	}
	return EngineDescription{
		ID: EnginePhaser, Name: a.DisplayName(), Support: EnginePriority, Version: version,
		CanScaffold: true, CanBuild: true, CanDevServer: true, CanReplay: true, CanCapture: true,
		ProjectFiles: a.ProjectFiles(),
	}, nil
}

// Scaffold 生成一个最小可跑的 Phaser 工程（版本锁定，不 floating）。
func (a *PhaserAdapter) Scaffold(ctx context.Context, in EngineContext, opts ScaffoldOptions) (EngineResult, error) {
	dir := gameDirOf(in)
	start := time.Now()
	res := EngineResult{Engine: EnginePhaser}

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
		"_comment": "scripts.replay 驱动确定性回放（docs/03 §6.1）",
		"name":     "gameflow-game",
		"private":  true,
		"type":     "module",
		"scripts": map[string]string{
			"dev":    "vite",
			"build":  "vite build",
			"prev":   "vite preview",
			"replay": "node --experimental-strip-types scripts/replay.ts",
		},
		"dependencies": map[string]string{
			"phaser": version,
		},
		"devDependencies": map[string]string{
			"vite":       a.ViteVersion,
			"typescript": "5.9.3",
		},
	}
	pkgJSON, _ := json.MarshalIndent(pkg, "", "  ")

	files := map[string][]byte{
		"package.json":      pkgJSON,
		"index.html":        []byte(phaserIndexHTML),
		"src/main.ts":       []byte(phaserMainTS),
		"src/logic.ts":      []byte(logicTemplateTS),
		"scripts/replay.ts": []byte(strings.ReplaceAll(replayScriptTS, "${ENGINE_ID}", enginePhaserID)),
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

func (a *PhaserAdapter) Build(ctx context.Context, in EngineContext, opts BuildOptions) (EngineResult, error) {
	argv := opts.Command
	if len(argv) == 0 {
		argv = []string{"npm", "run", "build"}
	}
	return runCommand(ctx, EnginePhaser, gameDirOf(in), argv, opts.Timeout), nil
}

func (a *PhaserAdapter) StartDevServer(ctx context.Context, in EngineContext, opts DevOptions) (DevServerHandle, error) {
	return startDevServer(ctx, EnginePhaser, gameDirOf(in), opts)
}

func (a *PhaserAdapter) StopDevServer(ctx context.Context, handle DevServerHandle) error {
	return stopDevServer(handle)
}

func (a *PhaserAdapter) RunScenario(ctx context.Context, in EngineContext, scenario ScenarioScript) (ReplayResult, error) {
	return runScenarioViaNode(ctx, EnginePhaser, gameDirOf(in), scenario)
}

func (a *PhaserAdapter) Capture(ctx context.Context, in EngineContext, frame int) (EvidenceFile, error) {
	// 截图需要真实渲染环境（Wails WebView 或系统浏览器）。这里只声明能力，
	// 具体采集由 Core 的浏览器适配层完成——适配器不假装能自己截图。
	rel := fmt.Sprintf("evidence/stage-9/capture_%d.png", frame)
	return EvidenceFile{Path: rel, Kind: "screenshot"}, nil
}

func (a *PhaserAdapter) Diagnostics(ctx context.Context, in EngineContext) ([]Diagnostic, error) {
	diags := VerifyProjectFiles(in.ProjectRoot, a.ProjectFiles())
	return diags, nil
}

// —— 工程模板（最小可跑）——

const phaserIndexHTML = `<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>GameFlow Game</title>
    <style>html,body{margin:0;height:100%;background:#111}canvas{display:block}</style>
  </head>
  <body>
    <div id="game"></div>
    <script type="module" src="/src/main.ts"></script>
  </body>
</html>
`

// phaserMainTS 注入确定性回放桥（docs/03 §6.1）：
//   - 固定 tick，不依赖渲染帧率
//   - reset/step/input/snapshot 四个动作，状态哈希可导出
const phaserMainTS = `import Phaser from "phaser";

// —— GameFlow 确定性回放桥（docs/03 §6.1）——
// 固定 tick、可注入输入、可导出状态哈希。门禁的 L1 回放依赖这个契约。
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

class Scene extends Phaser.Scene {
  private acc = 0;

  update(_time: number, delta: number): void {
    // 固定步长累积：渲染帧率变化不影响逻辑
    this.acc += Math.min(delta, 250);
    while (this.acc >= TICK_MS) {
      this.acc -= TICK_MS;
      bridge.tick += 1;
    }
  }
}

new Phaser.Game({
  type: Phaser.AUTO,
  parent: "game",
  width: 960,
  height: 540,
  backgroundColor: "#111111",
  scene: Scene,
});
`

const phaserTSConfig = `{
  "compilerOptions": {
    "target": "ES2022",
    "module": "ESNext",
    "moduleResolution": "bundler",
    "strict": true,
    "skipLibCheck": true,
    "types": []
  },
  "include": ["src"]
}
`
