package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DeterminismBridge 契约（docs/03 §6.1）：游戏侧要暴露的最小接口。
//
//	reset(seed) → 重置到已知状态
//	step(n)     → 推进 n 帧，返回快照
//	input(seq)  → 注入输入（下一次 step 生效）
//	snapshot()  → 当前快照
//
// 回放脚本（模板生成的 scripts/replay.ts）负责在 Node 里实现它，
// 读剧本 → 逐段 step → 把 ReplayResult 打到 stdout。
const BridgeContractDoc = "# GameFlow Determinism Bridge\n\n" +
	"游戏必须暴露 `window.__GAMEFLOW_BRIDGE__`（docs/03 §6.1）：\n\n" +
	"    interface DeterminismBridge {\n" +
	"      reset(seed: number): void;\n" +
	"      step(frames: number): Snapshot;\n" +
	"      input(seq: {tick:number;key:string}[]): void;\n" +
	"      snapshot(): Snapshot;\n" +
	"    }\n\n" +
	"    interface Snapshot {\n" +
	"      frame: number;\n" +
	"      stateHash: string;   // 全部\"影响玩法\"的状态的哈希\n" +
	"      entities: {id:string;x:number;y:number;hp:number;state:string}[];\n" +
	"      events: string[];    // 本段关键事件，如 \"enemy_died\"、\"level_complete\"\n" +
	"    }\n\n" +
	"约定：\n" +
	"- 同一 seed + 同一剧本，两次回放必须逐帧 stateHash 一致（确定性）\n" +
	"- stateHash 只包含影响玩法的状态，不含渲染细节\n" +
	"- events 让剧本能断言\"发生了什么\"，而不是\"画面长什么样\"\n"

// RouteExpectation 是一条路线的期望（docs/03 §6.2）。
type RouteExpectation struct {
	// Route 是 expert | novice | idle。
	Route string `json:"route"`
	// MustComplete 为真要求通关（expert/novice）。
	MustComplete bool `json:"mustComplete"`
	// MustDie 为真要求在 MaxTicks 内死亡/失败（idle）。
	MustDie bool `json:"mustDie"`
	// MinHpRatio 是通关时剩余血量下限（expert ≥ 0.5）。
	MinHpRatio float64 `json:"minHpRatio,omitempty"`
	// MinDamageMultiplier 是相对 expert 的伤害倍数下限（novice ≥ 2）。
	MinDamageMultiplier float64 `json:"minDamageMultiplier,omitempty"`
}

// DefaultRoutes 返回三路线的默认期望（与 docs/03 §6.2 的表格一致）。
func DefaultRoutes() []RouteExpectation {
	return []RouteExpectation{
		{Route: "expert", MustComplete: true, MinHpRatio: 0.5},
		{Route: "novice", MustComplete: true, MinDamageMultiplier: 2},
		{Route: "idle", MustDie: true},
	}
}

// RouteVerdict 是一条路线的判定结果。
type RouteVerdict struct {
	Route  string   `json:"route"`
	OK     bool     `json:"ok"`
	Reason string   `json:"reason,omitempty"`
	Frames int      `json:"frames"`
	Events []string `json:"events,omitempty"`
}

// JudgeRoute 对单条路线的回放结果做判定（纯函数，便于单测）。
//
// 判定只用"事件流 + 血量 + 帧数"，不用像素——这是状态哈希路线的核心优势。
func JudgeRoute(res ReplayResult, exp RouteExpectation) RouteVerdict {
	v := RouteVerdict{Route: exp.Route, Frames: res.Ticks, Events: res.Events}

	hasComplete := hasEvent(res.Events, "level_complete")
	hasDied := hasEvent(res.Events, "player_died") || res.FinalState == "dead"

	switch {
	case exp.MustComplete:
		if !hasComplete {
			v.Reason = "未通关（events 缺少 level_complete）"
			return v
		}
		if exp.MinHpRatio > 0 {
			ratio := hpRatio(res)
			if ratio < exp.MinHpRatio {
				v.Reason = fmt.Sprintf("通关但剩余血量比 %.2f < %.2f", ratio, exp.MinHpRatio)
				return v
			}
		}
	case exp.MustDie:
		if !hasDied {
			v.Reason = "应失败但没有死亡事件（可能无限挂机）"
			return v
		}
	}

	v.OK = true
	return v
}

// JudgeRoutes 判定多路线，并额外校验 novice 的伤害倍数（它依赖 expert 的结果）。
func JudgeRoutes(results map[string]ReplayResult, routes []RouteExpectation) []RouteVerdict {
	out := make([]RouteVerdict, 0, len(routes))
	expertDamage := 0.0
	if r, ok := results["expert"]; ok {
		expertDamage = damageTaken(r)
	}

	for _, exp := range routes {
		res, ok := results[exp.Route]
		if !ok {
			out = append(out, RouteVerdict{Route: exp.Route, Reason: "缺少该路线的回放结果"})
			continue
		}
		v := JudgeRoute(res, exp)
		if v.OK && exp.Route == "novice" && exp.MinDamageMultiplier > 0 {
			dmg := damageTaken(res)
			switch {
			case expertDamage > 0:
				// 常规判据：novice 伤害需 ≥ expert × N
				if dmg < expertDamage*exp.MinDamageMultiplier {
					v.OK = false
					v.Reason = fmt.Sprintf("novice 伤害 %.1f 不足 expert(%.1f) 的 %.1f 倍",
						dmg, expertDamage, exp.MinDamageMultiplier)
				}
			case dmg > 0:
				// expert 零伤害（完美路线）时倍数无意义（分母为 0），
				// 改用"novice 必须受到伤害"这条更基本的判据——
				// 否则完美的 expert 会让 novice 检查永远无法通过。
			default:
				v.OK = false
				v.Reason = "expert 与 novice 都没有伤害数据，难度曲线无法验证"
			}
		}
		out = append(out, v)
	}
	return out
}

// DeterminismCheck 校验两次回放的 stateHash 序列是否逐帧一致（docs/03 §6.2）。
//
// 返回 (一致, 第一个不一致的帧号, 说明)。第一条序列更短时，只比较公共前缀并说明。
func DeterminismCheck(a, b ReplayResult) (bool, int, string) {
	n := len(a.StateHashes)
	if len(b.StateHashes) < n {
		n = len(b.StateHashes)
	}
	if n == 0 {
		return false, -1, "两次回放都没有 stateHash（无法证明确定性）"
	}
	for i := 0; i < n; i++ {
		if a.StateHashes[i] != b.StateHashes[i] {
			return false, i, fmt.Sprintf("第 %d 帧 stateHash 不一致: %s vs %s",
				i, a.StateHashes[i], b.StateHashes[i])
		}
	}
	if len(a.StateHashes) != len(b.StateHashes) {
		return false, n, fmt.Sprintf("帧数不一致: %d vs %d", len(a.StateHashes), len(b.StateHashes))
	}
	return true, -1, fmt.Sprintf("%d 帧全部一致", n)
}

// —— 剧本文件 ——

// RouteScripts 是某关卡的三路线剧本（阶段 5 产出，阶段 9/10 消费）。
type RouteScripts struct {
	Level  string                    `json:"level"`
	Seed   int64                     `json:"seed"`
	Routes map[string]ScenarioScript `json:"routes"`
}

// LoadRouteScripts 从目录读取三路线剧本（expert.json / novice.json / idle.json）。
//
// 缺失的路线会返回明确错误——不能"少一条路线也当通过"。
func LoadRouteScripts(dir string) (RouteScripts, error) {
	out := RouteScripts{Routes: map[string]ScenarioScript{}}
	var missing []string
	for _, route := range []string{"expert", "novice", "idle"} {
		path := filepath.Join(dir, route+".json")
		b, err := os.ReadFile(path)
		if err != nil {
			missing = append(missing, route+".json")
			continue
		}
		var sc ScenarioScript
		if err := json.Unmarshal(b, &sc); err != nil {
			return out, fmt.Errorf("剧本 %s 解析失败: %w", route+".json", err)
		}
		if sc.ID == "" {
			sc.ID = route
		}
		out.Routes[route] = sc
	}
	if len(missing) > 0 {
		return out, fmt.Errorf("缺少剧本: %s（三路线是硬要求，docs/03 §6.2）", strings.Join(missing, "、"))
	}
	return out, nil
}

// —— 小工具 ——

func hasEvent(events []string, want string) bool {
	for _, e := range events {
		if e == want {
			return true
		}
	}
	return false
}

// hpRatio 从轨迹末点取血量比（回放脚本需在 trajectory 里写 finalHp/initialHp）。
func hpRatio(res ReplayResult) float64 {
	if len(res.Trajectory) == 0 {
		return 0
	}
	last := res.Trajectory[len(res.Trajectory)-1]
	if v, ok := last["hpRatio"]; ok {
		return v
	}
	if v, ok := last["finalHp"]; ok {
		if init, ok2 := last["initialHp"]; ok2 && init > 0 {
			return v / init
		}
	}
	return 0
}

func damageTaken(res ReplayResult) float64 {
	if len(res.Trajectory) == 0 {
		return 0
	}
	last := res.Trajectory[len(res.Trajectory)-1]
	return last["damageTaken"]
}
