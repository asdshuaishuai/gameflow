#!/bin/sh
# 真实修改回路冒烟（M2）：产出 → 门禁 → 审查(pass) → 人带意见要求修改(T13)
#   → agent 按结构化意见改 → 自动门禁 → 回到 reviewing。
#
# 用法：./scripts/real-revise-loop.sh [项目目录]
set -e
PROJ="${1:-$WORK/gameflow-real-revise}"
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
  echo '{"jsonrpc":"2.0","id":2,"method":"core/command","params":{"type":"project/init","name":"真实修改回路"}}'
  echo "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"core/command\",\"params\":{\"type\":\"agent/connect\",\"id\":\"claude\",\"command\":$AGENT_JSON}}"
  sleep 15
  echo '{"jsonrpc":"2.0","id":4,"method":"core/command","params":{"type":"session/open","stageId":1,"agentId":"claude"}}'
  sleep 2
  echo '{"jsonrpc":"2.0","id":5,"method":"core/command","params":{"type":"session/prompt","stageId":1,"text":"用 MCP 工具 gameflow_stage_get(stage=1) 读取阶段 1 检查要求，在 context/ 补齐必需产出，然后 gameflow_gate_run(stage=1) 自检到 overall=pass。简短汇报。"}}'
  sleep 180
  echo '{"jsonrpc":"2.0","id":6,"method":"core/command","params":{"type":"review/request","stageId":1,"agentId":"claude"}}'
  sleep 180
  echo '{"jsonrpc":"2.0","id":7,"method":"core/command","params":{"type":"revise/request","stageId":1,"agentId":"claude","text":"请把 pitch 扩写到 400 字以上，并补充目标玩家的具体画像"}}'
  sleep 180
  echo '{"jsonrpc":"2.0","id":8,"method":"core/command","params":{"type":"stage/get","stageId":1}}'
  sleep 1
} | "$WORK/gf-core" --project "$PROJ" --tools-bin "$WORK/gf-tools" --permission-policy allow_contract 2>/dev/null \
  | grep -E '"type":"(gate.reported|review.completed|orchestrator.advanced)"' || true

echo "--- 结果 ---"
python3 - "$PROJ" <<'PY'
import json,os,sys
d=json.load(open(os.path.join(sys.argv[1],"gameflow","stages","01.json")))
print("stage1:", d["status"], "| rounds:", d["rounds"], "| revision:", d["revision"])
g=os.path.join(sys.argv[1],"gameflow","gates","1")
print("门禁次数:", len(os.listdir(g)) if os.path.isdir(g) else 0)
PY
