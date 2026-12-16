#!/bin/sh
# 十阶段全链路端到端（M2–M4 收口）：
#   project/init → 每阶段 门禁 → 审查(pass) → 签署 → 最后验证阶段 1..10 全 signed。
#
# 这是"整条流水线能产出一个通过全部门禁与签署的工程"的证明。
# 不启动真实 agent（产物由脚本造），所以几秒内可重复运行；
# 真实 agent 版本见 real-full-loop.sh。
set -e
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# 一律不依赖 /tmp：它可能被其他项目占满，导致本脚本以误导性的方式失败
# （实测：/tmp 满时连 `bash -c` 都起不来，报 ENOSPC）。
WORK="${GAMEFLOW_WORK:-$ROOT/.tmpbuild/e2e}"
mkdir -p "$WORK"
export TMPDIR="$WORK"
PROJ="${1:-$WORK/gameflow-e2e-full}"
go build -o "$WORK/gf-core" ./cmd/gameflow-core
go build -o "$WORK/gf-tools" ./cmd/gameflow-tools
CORE="$WORK/gf-core"
TOOLS="$WORK/gf-tools"
rm -rf "$PROJ"; mkdir -p "$PROJ"

python3 - "$PROJ" <<'PY'
import json, os, pathlib, struct, zlib, sys
root = pathlib.Path(sys.argv[1])
ctx = root / "context"

def w(rel, text):
    p = root / rel
    p.parent.mkdir(parents=True, exist_ok=True)
    p.write_text(text, encoding="utf-8")

def png(path, wpx, hpx, rgb):
    raw = b"".join(b"\x00" + bytes(rgb) * wpx for _ in range(hpx))
    def chunk(t, d):
        c = t + d
        return struct.pack(">I", len(d)) + c + struct.pack(">I", zlib.crc32(c) & 0xffffffff)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", struct.pack(">IIBBBBB", wpx, hpx, 8, 6, 0, 0, 0))
        + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b""))

# —— 阶段 1 ——
w("context/01_pitch.md", "# 项目简介\n\n" + "这是一款以节奏战斗为核心的横版动作游戏，玩家操作主角阿岚穿越五座废墟关卡，通过精准格挡累积能量释放终结技。\n" * 6)
w("context/01_competitors.md", "# 竞品分析\n\n" + "同类产品在格挡手感上普遍偏软，本项目通过 120ms 判定窗口与三层反馈（顿帧、粒子、音效）建立差异化。\n" * 8)
w("context/01_scope.md", "# 范围\n\n- 5 关\n- 3 个 Boss\n- 不做联机\n")
w("context/01_type_decision.md", "# 类型决策\n\n选择横版动作而非 Roguelike：核心乐趣在节奏判定，随机关卡会稀释该反馈。\n" * 4)

# —— 阶段 2 ——
w("context/02_lore.md", "# 世界观\n\n" + "废墟纪元第三年，机械潮汐吞没旧城，幸存者以共鸣晶体对抗。\n" * 8)
w("context/02_术语表.csv", "术语,定义\n共鸣,角色与晶体共振的状态\n潮汐,敌人波次\n格挡,精准时机防御\n")
w("context/02_势力.csv", "势力,立场,描述\n守夜人,中立,守护旧城遗迹\n机械潮,敌对,无差别吞噬\n拾荒团,友善,交易与情报\n")

# —— 阶段 3 ——
w("context/03_GDD.md", "# GDD\n\n" +
  "## 设计支柱一\n节奏至上\n\n## 设计支柱二\n反馈即奖励\n\n## 设计支柱三\n可读性优先\n\n" +
  "## 循环层 战斗\n10 秒级：格挡-反击\n\n## 循环层 关卡\n5 分钟级：清怪-推进\n\n## 循环层 元进程\n小时级：解锁技能\n")

# —— 阶段 4 ——
w("context/04_属性表.csv", "属性ID,名称,基础值\nHP,生命,100\nATK,攻击,12\nDEF,防御,5\n")
w("context/04_实体表.csv", "实体ID,名称,HP,ATK\nE001,游荡者,60,8\nE002,哨兵,120,14\n")
w("context/04_公式表.csv", "公式ID,表达式\nDMG,ATK-DEF\nHP_MAX,100+等级*10\n")
w("context/04_成长曲线.csv", "等级,所需经验\n1,0\n2,100\n3,250\n4,450\n5,700\n")
w("context/04_掉落经济表.csv", "关卡,产出,消耗\n1,100,95\n2,150,140\n3,200,190\n4,260,250\n5,320,310\n")

# —— 阶段 5 ——
w("context/05_关卡设计文档.md", "# 关卡设计\n\n五关递进：废墟入口 → 地下列车 → 塔楼 → 潮汐核心 → 最终对峙。\n" * 5)
w("context/05_难度曲线.csv", "关卡,难度\n1,1.0\n2,1.3\n3,1.6\n4,2.0\n5,2.5\n")
w("context/05_节奏曲线.csv", "段落,强度\n1,2\n2,4\n3,7\n4,5\n5,3\n")

# —— 阶段 6 ——
w("context/06_角色设计.md", "# 角色设计\n\n阿岚：敏捷型，格挡窗口宽。\n" * 10)
w("context/06_怪物设计.md", "# 怪物设计\n\n游荡者：近战冲锋。哨兵：远程压制。\n" * 10)
w("context/06_角色表.csv", "角色ID,名称,定位\nC001,阿岚,主角\nC002,守夜人长老,引导者\n")

# —— 阶段 7 ——
png(root / "context/07_素材/C001_head_front.png", 32, 32, (200, 120, 90))
png(root / "context/07_素材/C001_body.png", 32, 32, (60, 90, 160))
w("context/07_配方库.json", json.dumps({"items": [
    {"id": "C001_head_front", "model": "flux-dev", "seed": 42, "prompt": "young warrior portrait, front view"},
    {"id": "C001_body", "model": "flux-dev", "seed": 43, "prompt": "young warrior body, front view"},
]}, ensure_ascii=False, indent=2))

# —— 阶段 8 ——
for i in range(6):
    png(root / f"context/08_sprites/f{i}.png", 32, 32, (200 - i * 20, 60 + i * 10, 120))
w("context/08_动画配置表.json", json.dumps({"schemaVersion": 1, "clips": [
    {"id": "C001_walk", "frames": [f"context/08_sprites/f{i}.png" for i in range(6)], "fps": 12, "loop": True}
]}, ensure_ascii=False, indent=2))
w("context/08_reports/report.json", json.dumps({
    "worst_bg_purity": 0.97, "loop_diff": 0.04, "baseline_drift_px": 0.8}))

# —— 阶段 5 的三路线剧本（阶段 9 回放消费）——
os.makedirs(root / "context/05_scenarios", exist_ok=True)
w("context/05_scenarios/expert.json", json.dumps({
    "id": "expert", "seed": 12345, "inputs": [{"tick": 0, "key": "right"}], "maxTicks": 600}))
w("context/05_scenarios/novice.json", json.dumps({
    "id": "novice", "seed": 12345,
    "inputs": [{"tick": 0, "key": "right"}, {"tick": 30, "key": "-right"}, {"tick": 70, "key": "right"}],
    "maxTicks": 600}))
w("context/05_scenarios/idle.json", json.dumps({
    "id": "idle", "seed": 12345, "inputs": [], "maxTicks": 600}))

# —— 阶段 10 ——
w("context/10_验收报告.md", "# Demo 验收报告\n\n" +
  "".join(f"## 维度{i}：验收项{i}\n结论：通过\n\n" for i in range(1, 11)))
print("fixtures written")
PY

# 阶段 9 需要引擎工程（脚手架 + 依赖）
{
  echo '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}'
  echo '{"jsonrpc":"2.0","id":2,"method":"core/command","params":{"type":"project/init","name":"十阶段全链路"}}'
  echo '{"jsonrpc":"2.0","id":3,"method":"core/command","params":{"type":"engine/scaffold","engineId":"phaser","engineVersion":"4.2.1"}}'
  sleep 2
} | "$CORE" --project "$PROJ" >/dev/null 2>&1

(cd "$PROJ/game" && npm install --silent >/dev/null 2>&1 || true)

# 逐阶段：门禁 → 审查(pass) → 签署
python3 - "$PROJ" "$WORK" <<'PY'
import json, subprocess, sys
proj = sys.argv[1]
work = sys.argv[2]
lines, exp = [], {"jsonrpc": "2.0"}
def add(id_, body):
    lines.append(json.dumps({"jsonrpc": "2.0", "id": id_, "method": "core/command", "params": body}, ensure_ascii=False))

add(1, {"type": "core/hello"})
lines[0] = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "core/hello", "params": {"protocolVersion": 1}})
n = 10

# 各阶段的 L2 视觉检查项 ID（docs/03 §3.3）。
L2_CHECKS = {
    5: "s5.flow.readable",
    6: "s6.silhouette",
    7: "s7.character.consistency",
    8: "s8.frame.continuity",
    9: "s9.scene.layers",
    10: "s10.demo.contact_sheet",
}

for stage in range(1, 11):
    # 阶段 5–10 都有 L2 视觉检查项。按 G8，缺评分卡时门禁记 **error**
    # 而**不是**静默通过——所以每个阶段开工前必须先提交真实评分卡。
    #
    # 时机很关键：vision/submit 也受依赖门岗约束（阶段 N 要求上游已签署），
    # 所以必须放在该阶段自己的循环里，而不是开头一次性提交。
    l2 = L2_CHECKS.get(stage)
    if l2:
        add(n, {"type": "vision/submit", "stageId": stage, "checkId": l2,
                "dimensions": {"可读性": 3, "一致性": 3},
                "by": "human:e2e-fixture"}); n += 1

    add(n, {"type": "stage/apply", "stageId": stage, "event": "START", "requestId": f"start-{stage}"}); n += 1
    add(n, {"type": "stage/apply", "stageId": stage, "event": "AGENT_END", "stopReason": "end_turn", "requestId": f"end-{stage}"}); n += 1
    # gate/run 只求值并落盘报告；要进入 reviewing 需显式 EVALUATE 事件。
    add(n, {"type": "gate/run", "stageId": stage, "requestId": f"gate-{stage}"}); n += 1
    add(n, {"type": "stage/apply", "stageId": stage, "event": "EVALUATE",
            "gate": {"overall": "pass", "revision": 1, "path": f"gameflow/gates/{stage}/1.json"},
            "requestId": f"eval-{stage}"}); n += 1
    # 审查：全部维度 3 分
    dims = {k: {"score": 3} for k in ("完整性", "一致性", "可执行性", "证据")}
    add(n, {"type": "review/submit", "stageId": stage,
            "report": {"schemaVersion": 1, "stage": stage, "round": 1,
                       "dimensions": dims, "summary": "验收通过"},
            "requestId": f"review-{stage}"}); n += 1
    add(n, {"type": "stage/apply", "stageId": stage, "event": "SIGN",
            "hasSignPermission": True, "warningsAcknowledged": True,
            "requestId": f"sign-{stage}"}); n += 1

open(work + "/e2e-commands.ndjson", "w").write("\n".join(lines) + "\n")
print("commands:", len(lines))
PY

{
  cat "$WORK/e2e-commands.ndjson"
  sleep 30
  echo '{"jsonrpc":"2.0","id":999,"method":"core/state/get","params":{}}'
  sleep 1
} | timeout 120 "$CORE" --project "$PROJ" --tools-bin "$TOOLS" 2>/dev/null \
  | python3 "$ROOT/scripts/report_pipeline.py"

echo "--- 结论 ---"
python3 - "$PROJ" <<'PY'
import json, glob, os, sys
proj = sys.argv[1]
signed = 0
for i in range(1, 11):
    p = os.path.join(proj, "gameflow", "stages", f"{i:02d}.json")
    if not os.path.exists(p):
        print(f"阶段 {i}: (缺失)"); continue
    d = json.load(open(p))
    if d["status"] == "signed": signed += 1
print(f"已签署阶段: {signed}/10")
led = sorted(glob.glob(os.path.join(proj, "gameflow", "signoffs", "*.jsonl")))
print(f"签署账本文件: {len(led)} 个")
PY
