#!/bin/sh
# 真实审查者冒烟（M2）：用真实的 Claude Code 作为独立审查者跑 review/request。
#
# 前置：本机已装 `claude` 且能登录；有网络拉 npx 包。
# 用法：./scripts/real-review-smoke.sh [项目目录]
#
# 注意：--permission-policy allow_all 仅用于受控自动化；交互式使用请保持默认 ask。
set -e
PROJ="${1:-$WORK/gameflow-real-review}"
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

{
  echo '{"jsonrpc":"2.0","id":1,"method":"core/hello","params":{"protocolVersion":1}}'
  echo '{"jsonrpc":"2.0","id":2,"method":"core/command","params":{"type":"project/init","name":"真实审查冒烟"}}'
  printf '{"jsonrpc":"2.0","id":3,"method":"core/command","params":{"type":"agent/connect","id":"claude","command":['
  first=1
  for w in $AGENT_CMD; do
    [ $first -eq 1 ] || printf ','
    printf '"%s"' "$w"
    first=0
  done
  printf ']}}\n'
  sleep 15
  echo '{"jsonrpc":"2.0","id":4,"method":"core/command","params":{"type":"session/open","stageId":1,"agentId":"claude"}}'
  sleep 2
  echo '{"jsonrpc":"2.0","id":5,"method":"core/command","params":{"type":"session/prompt","stageId":1,"text":"用 MCP 工具 gameflow_stage_get(stage=1) 读取阶段 1 的检查要求，在 context/ 下补齐所有必需产出，然后调用 gameflow_gate_run(stage=1) 自检直到 overall=pass。简短汇报。"}}'
  sleep 200
  echo '{"jsonrpc":"2.0","id":6,"method":"core/command","params":{"type":"review/request","stageId":1,"agentId":"claude"}}'
  sleep 200
} | "$WORK/gf-core" --project "$PROJ" --tools-bin "$WORK/gf-tools" --permission-policy allow_all 2>/dev/null \
  | grep -E '"type":"(gate.reported|orchestrator.advanced|review.completed)"' || true

echo "--- 结果 ---"
python3 - "$PROJ" <<'PY'
import json,os,sys
p=os.path.join(sys.argv[1],"gameflow","stages","01.json")
d=json.load(open(p))
print("stage1:", d["status"], "| review:", (d.get("currentReview") or {}).get("verdict"))
rp=os.path.join(sys.argv[1],"gameflow","reviews","1")
print("审查报告:", os.listdir(rp) if os.path.isdir(rp) else "(无)")
PY
