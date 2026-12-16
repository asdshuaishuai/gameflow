#!/bin/sh
# 真实并行冒烟（M2）：两个真实 Claude 会话同时跑阶段 4 与 6（并行组 {4,6}）。
#
# 前置：本机已装 claude 且能登录；有网络拉 npx 包。
# 用法：./scripts/real-parallel-smoke.sh [项目目录]
#
# 注意：真实 agent 回合约 2–4 分钟，两个并行也要留足总时间（本脚本 420s）。
# 若中途 SIGTERM，会话会被取消（haltedReason=cancelled）——那是超时而非并行缺陷。
set -e
PROJ="${1:-$WORK/gameflow-real-parallel}"
AGENT_CMD="${AGENT_CMD:-npx -y @agentclientprotocol/claude-agent-acp@0.114.0}"

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# 不依赖 /tmp（可能被其他项目占满；曾导致连 bash 都无法启动）。
# WORK 必须按项目隔离：共享目录会让并发运行的多个脚本互相覆盖
# $WORK/gf-core / $WORK/gf-tools 二进制，导致"跑着跑着换了版本"——
# 表现为状态被推进、但对应版本的代码路径完全不同，极难排查（实测踩到过）。
WORK="${GAMEFLOW_WORK:-$ROOT/.tmpbuild/real/$$-$(date +%s)}"
mkdir -p "$WORK"
export TMPDIR="$WORK"
go build -o "$WORK/gf-core" ./cmd/gameflow-core
go build -o "$WORK/gf-tools" ./cmd/gameflow-tools
rm -rf "$PROJ"; mkdir -p "$PROJ"

AGENT_JSON="["; first=1
for w in $AGENT_CMD; do
  [ $first -eq 1 ] || AGENT_JSON="$AGENT_JSON,"
  AGENT_JSON="$AGENT_JSON\"$w\""; first=0
done
AGENT_JSON="$AGENT_JSON]"

{
  echo '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}'
  echo '{"jsonrpc":"2.0","id":2,"method":"core/command","params":{"type":"project/init","name":"真实并行冒烟"}}'
  # 先把阶段 1–3 推到 signed（占位数据，让 4/6 的依赖满足）
  echo '{"jsonrpc":"2.0","id":3,"method":"core/command","params":{"type":"stage/apply","stageId":1,"event":"START","requestId":"p1"}}'
  echo '{"jsonrpc":"2.0","id":4,"method":"core/command","params":{"type":"stage/apply","stageId":1,"event":"AGENT_END","stopReason":"end_turn","requestId":"p2"}}'
  echo '{"jsonrpc":"2.0","id":5,"method":"core/command","params":{"type":"stage/apply","stageId":1,"event":"EVALUATE","gate":{"overall":"pass","revision":1},"requestId":"p3"}}'
  echo '{"jsonrpc":"2.0","id":6,"method":"core/command","params":{"type":"stage/apply","stageId":1,"event":"REVIEW_END","review":{"verdict":"pass"},"requestId":"p4"}}'
  echo '{"jsonrpc":"2.0","id":7,"method":"core/command","params":{"type":"stage/apply","stageId":1,"event":"SIGN","hasSignPermission":true,"warningsAcknowledged":true,"requestId":"p5"}}'
  for st in 2 3; do
    b=$((st*10))
    echo "{\"jsonrpc\":\"2.0\",\"id\":$((b+1)),\"method\":\"core/command\",\"params\":{\"type\":\"stage/apply\",\"stageId\":$st,\"event\":\"START\",\"requestId\":\"q$st-1\"}}"
    echo "{\"jsonrpc\":\"2.0\",\"id\":$((b+2)),\"method\":\"core/command\",\"params\":{\"type\":\"stage/apply\",\"stageId\":$st,\"event\":\"AGENT_END\",\"stopReason\":\"end_turn\",\"requestId\":\"q$st-2\"}}"
    echo "{\"jsonrpc\":\"2.0\",\"id\":$((b+3)),\"method\":\"core/command\",\"params\":{\"type\":\"stage/apply\",\"stageId\":$st,\"event\":\"EVALUATE\",\"gate\":{\"overall\":\"pass\",\"revision\":1},\"requestId\":\"q$st-3\"}}"
    echo "{\"jsonrpc\":\"2.0\",\"id\":$((b+4)),\"method\":\"core/command\",\"params\":{\"type\":\"stage/apply\",\"stageId\":$st,\"event\":\"REVIEW_END\",\"review\":{\"verdict\":\"pass\"},\"requestId\":\"q$st-4\"}}"
    echo "{\"jsonrpc\":\"2.0\",\"id\":$((b+5)),\"method\":\"core/command\",\"params\":{\"type\":\"stage/apply\",\"stageId\":$st,\"event\":\"SIGN\",\"hasSignPermission\":true,\"warningsAcknowledged\":true,\"requestId\":\"q$st-5\"}}"
  done
  sleep 1
  echo "{\"jsonrpc\":\"2.0\",\"id\":50,\"method\":\"core/command\",\"params\":{\"type\":\"agent/connect\",\"id\":\"claude\",\"command\":$AGENT_JSON}}"
  sleep 16
  echo '{"jsonrpc":"2.0","id":51,"method":"core/command","params":{"type":"session/open","stageId":4,"agentId":"claude"}}'
  echo '{"jsonrpc":"2.0","id":52,"method":"core/command","params":{"type":"session/open","stageId":6,"agentId":"claude"}}'
  sleep 3
  echo '{"jsonrpc":"2.0","id":53,"method":"core/command","params":{"type":"session/prompt","stageId":4,"text":"用 MCP 工具 gameflow_stage_get(stage=4) 读取阶段 4 检查要求，在 context/ 创建 04_属性表.csv（属性ID,名称,基础值）、04_实体表.csv、04_公式表.csv、04_成长曲线.csv（等级,所需经验，单调递增）、04_掉落经济表.csv（关卡,产出,消耗，总产出≈总消耗）。然后 gameflow_gate_run(stage=4) 自检到 pass。简短汇报。"}}'
  echo '{"jsonrpc":"2.0","id":54,"method":"core/command","params":{"type":"session/prompt","stageId":6,"text":"用 MCP 工具 gameflow_stage_get(stage=6) 读取阶段 6 检查要求，在 context/ 创建 06_角色设计.md、06_怪物设计.md、06_角色表.csv（角色ID,名称，唯一）。然后 gameflow_gate_run(stage=6) 自检到 pass。简短汇报。"}}'
  sleep 420
  echo '{"jsonrpc":"2.0","id":99,"method":"core/state/get","params":{}}'
  sleep 1
} | "$WORK/gf-core" --project "$PROJ" --tools-bin "$WORK/gf-tools" --permission-policy allow_contract 2>/dev/null \
  | grep -E '"type":"(gate.reported|orchestrator.advanced)"' || true

echo "--- 结果 ---"
python3 - "$PROJ" <<'PY'
import json,os,sys
for s in (4,6):
    d=json.load(open(os.path.join(sys.argv[1],"gameflow","stages",f"{s:02d}.json")))
    print(f"阶段 {s}: {d['status']}")
print("产出:", sorted(os.listdir(os.path.join(sys.argv[1],"context"))) if os.path.isdir(os.path.join(sys.argv[1],"context")) else "(无)")
PY
