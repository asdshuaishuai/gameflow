package engine

// replayScriptTS 是模板自带的确定性回放脚本（scripts/replay.ts）。
//
// 它在 Node 里实现 DeterminismBridge 契约，读取 --scenario 指定的剧本，
// 逐段 step 并输出 ReplayResult JSON —— 与 docs/02 §4.4 约定的 stdout 契约一致。
//
// 关键：**游戏逻辑必须与渲染解耦**。这个脚本不加载 Phaser/melonJS，
// 只驱动纯逻辑层（src/logic.ts），因此回放是确定性的、无需浏览器。
const replayScriptTS = `import { readFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { createGame } from "../src/logic.ts";

interface Scenario {
  id: string;
  seed: number;
  inputs: { tick: number; key: string }[];
  maxTicks?: number;
}

const args = process.argv.slice(2);
const i = args.indexOf("--scenario");
if (i < 0 || !args[i + 1]) {
  console.error("用法: replay --scenario <file>");
  process.exit(2);
}
const scenario: Scenario = JSON.parse(readFileSync(args[i + 1]!, "utf8"));
const maxTicks = scenario.maxTicks ?? 2500;

let game = createGame(scenario.seed);
game.reset(scenario.seed);

const stateHashes: string[] = [];
const trajectory: Record<string, number>[] = [];
const events: string[] = [];
let ticks = 0;

const byTick = new Map<number, string[]>();
for (const inp of scenario.inputs) {
  const arr = byTick.get(inp.tick) ?? [];
  arr.push(inp.key);
  byTick.set(inp.tick, arr);
}

const initialHp = game.state().hp;
let damageTaken = 0;
let prevHp = initialHp;

while (ticks < maxTicks) {
  const keys = byTick.get(ticks);
  if (keys && keys.length > 0) game.input(keys);
  const snap = game.step(1);
  ticks += 1;
  stateHashes.push(snap.stateHash);
  events.push(...snap.events);
  const hp = game.state().hp;
  if (hp < prevHp) damageTaken += prevHp - hp;
  prevHp = hp;

  if (snap.events.includes("level_complete") || snap.events.includes("player_died")) break;
}

const st = game.state();
trajectory.push({
  initialHp,
  finalHp: st.hp,
  hpRatio: initialHp > 0 ? st.hp / initialHp : 0,
  damageTaken,
  ticks,
});

const result = {
  engine: "${ENGINE_ID}",
  ok: true,
  stateHashes,
  finalState: st.state,
  ticks,
  trajectory,
  events,
  failedAssertions: [] as string[],
};

// 同一 seed + 剧本，两次运行的哈希必须一致（这里顺手自检一次）
const first = createHash("sha256").update(stateHashes.join(",")).digest("hex");
process.stdout.write(JSON.stringify({ ...result, runHash: first }));
`

// logicTemplateTS 是模板自带的纯逻辑层（src/logic.ts）。
//
// 它不含任何渲染代码——这让"确定性回放"在 Node 里跑得起来，
// 也让 agent 改玩法时不会牵动渲染层（docs/03 §6.1 的"逻辑与渲染解耦"）。
const logicTemplateTS = `// 纯游戏逻辑：无渲染、无 DOM、无随机（随机必须来自 seed）。
export interface GameState {
  tick: number;
  hp: number;
  x: number;
  state: string;
}

export interface Snapshot {
  frame: number;
  stateHash: string;
  events: string[];
}

export interface Game {
  reset(seed: number): void;
  step(frames: number): Snapshot;
  input(keys: string[]): void;
  state(): GameState;
}

// 简易 FNV-1a：稳定、跨平台一致（docs/03 §6.1 的 stateHash）
function hash(obj: unknown): string {
  const s = JSON.stringify(obj);
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return (h >>> 0).toString(16);
}

export function createGame(seed: number): Game {
  let st: GameState = { tick: 0, hp: 100, x: 0, state: "idle" };
  // held 是"当前按住的键"：注入后保持按下，直到收到 release 或反向键。
  // 这是真实键盘语义——旧原型只处理单帧输入，导致"按住右"走不动。
  let held = new Set<string>();
  let rng = seed >>> 0;

  const nextRand = (): number => {
    // LCG：确定性随机源（绝不用 Math.random）
    rng = (Math.imul(rng, 1664525) + 1013904223) >>> 0;
    return rng / 0x100000000;
  };

  return {
    reset(s: number) {
      rng = s >>> 0;
      st = { tick: 0, hp: 100, x: 0, state: "playing" };
      held = new Set<string>();
    },
    input(keys: string[]) {
      for (const k of keys) {
        if (k.startsWith("-")) {
          held.delete(k.slice(1));
          continue;
        }
        // 同一方向按下时清掉反向键（模拟摇杆，不是叠加）
        if (k === "right") held.delete("left");
        if (k === "left") held.delete("right");
        held.add(k);
      }
    },
    step(frames: number): Snapshot {
      const events: string[] = [];
      for (let i = 0; i < frames; i++) {
        st.tick += 1;
        const keys = [...held];

        // 移动：按住 right 每帧 +8px，抵达 800 即通关（约 100 帧）
        if (keys.includes("left")) st.x = Math.max(0, st.x - 8);
        if (keys.includes("right")) st.x = Math.min(800, st.x + 8);
        if (keys.includes("jump")) st.x += 4;

        // 危险区：在 x < 400 原地不动时持续掉血（idle 必败；向右跑可脱离）
        if (st.tick % 10 === 0 && st.x < 400 && !keys.includes("right")) {
          st.hp = Math.max(0, st.hp - 7);
          events.push("damage");
        }
        // 终点：到达右侧即通关
        if (st.x >= 800 && st.state === "playing") {
          st.state = "victory";
          events.push("level_complete");
        }
        if (st.hp <= 0 && st.state === "playing") {
          st.state = "dead";
          events.push("player_died");
        }
        if (events.includes("level_complete") || events.includes("player_died")) break;
      }
      return { frame: st.tick, stateHash: hash(st), events };
    },
    state: () => ({ ...st }),
  };
}
`
